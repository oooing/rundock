package publisher

import (
	"context"
	"errors"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/tdewolff/parse/v2"
	"github.com/tdewolff/parse/v2/js"
)

func unsupportedSync() *Error {
	return syncBlocked("无法自动合并这些文件，项目文件保持原样。请复制问题交给开发者或 AI 处理，完成后重新检查。")
}

// Use Git's merge result and structured conflict records. Accept only ordinary
// text/content conflicts, never guess a resolution for deletes or renames.
func (s *Service) mergeSyncTree(ctx context.Context, work *releaseCandidate, base, local, tip string, view *BranchSyncView) (string, error) {
	repo := work.RepoRoot
	raw, err := s.gitRaw(ctx, repo, "-c", "merge.conflictStyle=diff3", "merge-tree", "--write-tree", "--merge-base="+base, "-z", "--messages", local, tip)
	tree, info, ok := strings.Cut(raw, "\x00")
	if err == nil && ok {
		return tree, nil
	}
	var exit *exec.ExitError
	if !ok || !errors.As(err, &exit) || exit.ExitCode() != 1 {
		return "", syncBlocked("Git 试合并失败，请检查仓库并确认 Git 支持 merge-tree --merge-base。")
	}
	paths, modes, supported := mergeContentPaths(info, false)
	if !supported {
		return "", unsupportedSync()
	}
	work.Index = filepath.Join(work.Dir, "resolved")
	if _, err := isolatedGit(ctx, work, "read-tree", tree); err != nil {
		return "", unsupportedSync()
	}
	total := 0
	for _, path := range paths {
		ref := tree + ":" + path
		size, err := s.git(ctx, repo, "cat-file", "-s", ref)
		n, parseErr := strconv.Atoi(size)
		total += n
		if err != nil || parseErr != nil || n < 1 || total > 4<<20 {
			return "", unsupportedSync()
		}
		// gitRaw trims newlines. Here every byte, including the last LF, matters.
		body, err := s.runner.Run(ctx, repo, "git", "-C", repo, "cat-file", "blob", ref)
		if err != nil || len(body) != n || !utf8.ValidString(body) || strings.ContainsRune(body, 0) {
			return "", unsupportedSync()
		}
		mirror := strings.Contains(body[:min(len(body), 512)], "<!-- Generated with ") && s.hasMatchingCopy(ctx, repo, path, local, tip, tree)
		start := len(view.Conflicts)
		resolved, err := resolveBlocks(path, body, local, tip, view, mirror)
		if err != nil {
			return "", err
		}
		if unresolved(view.Conflicts[start:]) {
			continue
		}
		if filepath.Ext(path) == ".js" {
			if _, err := js.Parse(parse.NewInputString(resolved), js.Options{}); err != nil {
				view.Conflicts[start].Resolution = ""
				continue
			}
		}
		blob, err := s.gitRawWithInput(ctx, repo, []byte(resolved), "hash-object", "-w", "--stdin")
		if err != nil {
			return "", unsupportedSync()
		}
		if mirror {
			expected, err := s.git(ctx, repo, "rev-parse", local+":"+path)
			if err != nil || blob != expected {
				view.Conflicts[start].Resolution = ""
				continue
			}
		}
		if _, err = isolatedGit(ctx, work, "update-index", "--cacheinfo", modes[path], blob, path); err != nil {
			return "", unsupportedSync()
		}
	}
	if unresolved(view.Conflicts) {
		return "", nil
	}
	return isolatedGit(ctx, work, "write-tree")
}

// Parse the NUL-delimited stages and message types, never the localized
// descriptions. A release proposal may also compare two independent adds.
func mergeContentPaths(info string, allowAdds bool) ([]string, map[string]string, bool) {
	records, messages, ok := strings.Cut(info, "\x00\x00")
	if !ok || records == "" || !strings.HasSuffix(messages, "\x00") {
		return nil, nil, false
	}
	modes, stages := map[string]string{}, map[string]string{}
	var paths []string
	for _, record := range strings.Split(records, "\x00") {
		meta, path, ok := strings.Cut(record, "\t")
		fields := strings.Fields(meta)
		clean, err := secureCandidateRel(path)
		if !ok || len(fields) != 3 || (fields[0] != "100644" && fields[0] != "100755") ||
			!validObjectID(fields[1]) || !utf8.ValidString(path) || err != nil || clean != path {
			return nil, nil, false
		}
		if modes[path] == "" {
			paths = append(paths, path)
			modes[path] = fields[0]
		}
		if modes[path] != fields[0] || len(fields[2]) != 1 || !strings.Contains("123", fields[2]) {
			return nil, nil, false
		}
		stages[path] += fields[2]
	}
	fields := strings.Split(strings.TrimSuffix(messages, "\x00"), "\x00")
	for len(fields) > 0 {
		if len(fields) < 4 || fields[0] != "1" {
			return nil, nil, false
		}
		switch fields[2] {
		case "Auto-merging":
		case "CONFLICT (contents)":
			stage := stages[fields[1]]
			if stage != "123" && !(allowAdds && stage == "23") {
				return nil, nil, false
			}
			delete(stages, fields[1])
		default:
			return nil, nil, false
		}
		fields = fields[4:]
	}
	return paths, modes, len(stages) == 0
}

type conflictText struct {
	local, base, remote string
}

// Git's diff3 format includes the original text. A simultaneous insertion is
// different from two incompatible changes to an existing setting.
func resolveBlocks(path, body, local, remote string, view *BranchSyncView, mirror bool) (string, error) {
	start := len(view.Conflicts)
	merged, err := resolveTextBlocks(path, body, local, remote, view, func(item *SyncBlock, block conflictText) string {
		return combineIndependentChanges(item, block, body, mirror)
	})
	if err == nil && !mirror && filepath.Ext(path) == ".html" && !unresolved(view.Conflicts[start:]) && !uniqueHTMLIDs(merged, false) {
		for i := start; i < len(view.Conflicts); i++ {
			view.Conflicts[i].Resolution = ""
		}
		return "", nil
	}
	return merged, err
}

func resolveTextBlocks(path, body, local, remote string, view *BranchSyncView, combine func(*SyncBlock, conflictText) string) (string, error) {
	var result strings.Builder
	var left, original, right strings.Builder
	var block conflictText
	var item SyncBlock
	state := 0
	start := len(view.Conflicts)
	for i, line := range strings.SplitAfter(body, "\n") {
		text := strings.TrimRight(line, "\r\n")
		switch {
		case text == "<<<<<<< "+local && state == 0:
			item = SyncBlock{Path: path, Line: i + 1}
			left.Reset()
			original.Reset()
			right.Reset()
			state = 1
		case strings.HasPrefix(text, "||||||| ") && state == 1:
			state = 2
		case text == "=======" && state == 2:
			state = 3
		case text == ">>>>>>> "+remote && state == 3:
			block = conflictText{local: left.String(), base: original.String(), remote: right.String()}
			resolved := combine(&item, block)
			view.Conflicts = append(view.Conflicts, item)
			result.WriteString(resolved)
			state = 0
		default:
			if strings.HasPrefix(text, "<<<<<<<") || strings.HasPrefix(text, ">>>>>>>") || strings.HasPrefix(text, "|||||||") || text == "=======" {
				return "", unsupportedSync()
			}
			switch state {
			case 0:
				result.WriteString(line)
			case 1:
				left.WriteString(line)
			case 2:
				original.WriteString(line)
			case 3:
				right.WriteString(line)
			}
		}
	}
	if state != 0 || start == len(view.Conflicts) {
		return "", unsupportedSync()
	}
	return result.String(), nil
}
