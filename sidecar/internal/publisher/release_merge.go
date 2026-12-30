package publisher

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"unicode/utf8"

	"github.com/launcher-sidecar/internal/releaseconfig"
)

// The private index contains HEAD plus only the chosen worktree files. Undo
// version-only edits *in this index* before the three-way merge. The final
// version is written on top of the merged dependency lists, never in place
// of them. Everything else is left to Git, including add/add and deletions.
func mergeReleaseTree(ctx context.Context, cand *releaseCandidate, groups []planVersionGroup, req CandidateRequest, snapshot *ReleaseSync, pf *Preflight) error {
	if err := normalizeCheckoutEOL(ctx, cand); err != nil {
		return err
	}
	if err := normalizeVersionEdits(ctx, cand, groups, snapshot, selectedSet(req.SelectedPaths)); err != nil {
		return err
	}
	local, err := isolatedGit(ctx, cand, "write-tree")
	if err != nil || !validObjectID(local) {
		return &Error{Code: "candidate_failed", Message: "无法读取本次选中的文件，请重新预览。"}
	}
	// An installed custom driver (e.g. Git LFS) must not block unrelated
	// files. Refuse the individual merge instead of running the program.
	var args []string
	configured, err := isolatedGit(ctx, cand, "config", "-z", "--name-only", "--get-regexp", `^merge\..+\.driver$`)
	if err != nil {
		var exit *exec.ExitError
		if configured != "" || !errors.As(err, &exit) || exit.ExitCode() != 1 {
			return &Error{Code: "release_sync_driver", Message: "无法核对自定义合并程序，请先单独同步代码。"}
		}
	}
	for _, key := range strings.Split(configured, "\x00") {
		if key == "" {
			continue
		}
		if strings.ContainsAny(key, "=\r\n") {
			return &Error{Code: "release_sync_driver", Message: "无法隔离自定义合并程序，请先单独同步代码。"}
		}
		args = append(args, "-c", key+"=false")
	}
	args = append(args, "-c", "merge.conflictStyle=diff3", "merge-tree", "--write-tree", "--merge-base="+snapshot.Base, "--messages", "-z", local, snapshot.RemoteHead)
	raw, err := isolatedGit(ctx, cand, args...)
	tree, records, ok := strings.Cut(raw, "\x00")
	if !ok || !validObjectID(tree) {
		return &Error{Code: "release_sync_merge", Message: "Git 无法生成安全的合并预览。请确认 Git 支持 merge-tree --merge-base。"}
	}
	var conflicts []string
	if err != nil {
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != 1 {
			return &Error{Code: "release_sync_merge", Message: "Git 无法完成合并预览，请检查仓库后重试。"}
		}
		var supported bool
		conflicts, _, supported = mergeContentPaths(records, true)
		if !supported {
			return &Error{Code: "release_sync_conflict", Message: "存在无法安全识别的冲突，可能涉及删除、改名、文件类型或权限变化。已停止预览，本地和远端都未改动。"}
		}
	}
	if _, err := isolatedGit(ctx, cand, "read-tree", tree); err != nil {
		return &Error{Code: "candidate_failed", Message: "无法载入合并后的发布文件。"}
	}
	// A fresh directory means paths deleted or renamed remotely cannot
	// survive in the workspace inspected by checks and build commands.
	chosenRoot := cand.Work
	cand.Work = filepath.Join(cand.Dir, "merged")
	if err := os.Mkdir(cand.Work, 0755); err != nil {
		return err
	}
	var include func(string) bool
	if len(conflicts) > 0 && req.MergeApproval == "" {
		if target, ok := projectMergeTarget(pf.config, req); ok {
			include = mergeReviewFiles(target.WorkingDir, conflicts, req.SelectedPaths)
		}
	}
	if err := readTreeSelection(ctx, cand, tree, include); err != nil {
		return err
	}
	err = reviewReleaseMerge(ctx, cand, pf, req, snapshot, groups, local, tree, chosenRoot, conflicts)
	if include != nil && err == nil {
		// A sparse first pass may only return a review or refusal, never a candidate.
		return syncStale()
	}
	return err
}

// A Windows checkout can convert every line of an LF blob to CRLF. Treat
// that as checkout noise only for uniformly converted UTF-8 text. Consult
// Git's index and attributes, without running any repository clean filters.
func normalizeCheckoutEOL(ctx context.Context, cand *releaseCandidate) error {
	raw, err := isolatedGit(ctx, cand, "ls-files", "--eol", "-z")
	if err != nil {
		return &Error{Code: "candidate_failed", Message: "无法检查发布文件的换行格式。"}
	}
	autocrlf, _ := isolatedGit(ctx, cand, "config", "--get", "core.autocrlf")
	for _, record := range strings.Split(raw, "\x00") {
		meta, rel, ok := strings.Cut(record, "\t")
		if !ok || !strings.Contains(meta, "w/crlf") {
			continue
		}
		_, attr, _ := strings.Cut(meta, "attr/")
		attr = strings.TrimSpace(attr)
		if attr == "-text" || strings.Contains(attr, "eol=crlf") || (attr == "" && !strings.EqualFold(autocrlf, "true")) {
			continue
		}
		// The private index already holds the selected blobs. Require a
		// matching LF baseline before normalizing a local edit.
		path, err := secureProjectPath(cand.Work, rel, false)
		if err != nil {
			return err
		}
		current, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if !utf8.Valid(current) || bytes.IndexByte(current, 0) >= 0 {
			continue
		}
		original, err := exec.CommandContext(ctx, "git", "-C", cand.RepoRoot, "cat-file", "blob", cand.HeadSHA+":"+rel).Output()
		if err != nil || !bytes.Contains(original, []byte("\n")) || bytes.Contains(original, []byte("\r")) {
			continue
		}
		if err := os.WriteFile(path, bytes.ReplaceAll(current, []byte("\r\n"), []byte("\n")), 0644); err != nil {
			return err
		}
		if err := stageCandidateBlob(ctx, cand, rel); err != nil {
			return err
		}
	}
	return nil
}

func normalizeVersionEdits(ctx context.Context, cand *releaseCandidate, groups []planVersionGroup, snapshot *ReleaseSync, selected map[string]bool) error {
	root := filepath.Join(cand.Dir, "base-versions")
	for _, group := range groups {
		// The initial work directory is sparse. A diverged branch may
		// already contain a version bump in a commit. Read unselected
		// sources from HEAD, never from the user's unchecked worktree.
		var committed planVersionGroup
		hasEdit := false
		for _, file := range group.VersionFiles {
			if selected[file.Path] {
				hasEdit = true
			} else if snapshot.Ahead > 0 && cand.FileModes[file.Path] != "" {
				committed.VersionFiles = append(committed.VersionFiles, file)
			}
		}
		if len(committed.VersionFiles) > 0 {
			if _, err := copyVersionBlobs(ctx, cand.RepoRoot, cand.HeadSHA, snapshot.Base, cand.Work, committed); err != nil {
				return err
			}
		} else if !hasEdit {
			continue
		}
		// Newly added version files have no common baseline. Git can still
		// accept identical additions, but a different addition must conflict.
		originalGroup, err := copyVersionBlobs(ctx, cand.RepoRoot, snapshot.Base, "", root, group)
		if err != nil {
			return err
		}
		for _, file := range originalGroup.VersionFiles {
			path, err := secureProjectPath(cand.Work, file.Path, false)
			if err != nil {
				continue
			}
			before, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			original, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(file.Path)))
			if err != nil {
				return err
			}
			value, err := readConfiguredVersion(root, file)
			if err != nil {
				continue
			}
			normalized, err := configuredVersionBytes(root, file, before, nil, value)
			if err != nil {
				continue
			}
			// Reuse the original bytes for version-only changes (including
			// Windows line endings). Never discard any other field or hunk.
			if bytes.Equal(bytes.ReplaceAll(normalized, []byte("\r\n"), []byte("\n")), bytes.ReplaceAll(original, []byte("\r\n"), []byte("\n"))) {
				normalized = original
			}
			if bytes.Equal(before, normalized) {
				continue
			}
			if err := checkVersionEdit(file, before, normalized, value); err != nil {
				return err
			}
			if err := os.WriteFile(path, normalized, 0644); err != nil {
				return err
			}
			if err := stageCandidateBlob(ctx, cand, file.Path); err != nil {
				return err
			}
		}
	}
	return nil
}

// Validate structural JSON ownership independently of the byte-preserving
// version writer. A dependency's own "version" can appear before the root.
func checkVersionEdit(file releaseconfig.VersionFile, before, after []byte, value string) error {
	if file.Format != "json" && file.Format != "npm-lock" {
		return nil
	}
	fail := &Error{Code: "release_sync_version", Message: "版本更新可能影响其他字段，已停止发布。请检查 " + file.Path}
	var expected, actual map[string]any
	decode := func(raw []byte, dst *map[string]any) bool {
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.UseNumber()
		return json.Valid(raw) && dec.Decode(dst) == nil && *dst != nil
	}
	if !decode(before, &expected) || !decode(after, &actual) {
		return fail
	}
	obj := expected
	if file.JSONPointer == "/package/version" {
		obj, _ = expected["package"].(map[string]any)
	}
	if _, ok := obj["version"].(string); !ok {
		return fail
	}
	obj["version"] = value
	if file.Format == "npm-lock" {
		packages, _ := expected["packages"].(map[string]any)
		if root, ok := packages[""].(map[string]any); ok {
			if _, ok := root["version"].(string); ok {
				root["version"] = value
			}
		}
	}
	if !reflect.DeepEqual(expected, actual) {
		return fail
	}
	return nil
}
