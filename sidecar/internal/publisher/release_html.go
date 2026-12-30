package publisher

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/tdewolff/parse/v2"
	htmlparse "github.com/tdewolff/parse/v2/html"
)

const maxMergeSource = 4 << 20

func readMergeSource(root, rel string) (string, bool) {
	path, err := secureProjectPath(root, rel, false)
	if err != nil {
		return "", false
	}
	f, err := os.Open(path)
	if err != nil {
		return "", false
	}
	defer f.Close()
	return readMergeText(f)
}

func readMergeText(reader io.Reader) (string, bool) {
	body, err := io.ReadAll(io.LimitReader(reader, maxMergeSource+1))
	if err != nil || len(body) > maxMergeSource || !utf8.Valid(body) || bytes.IndexByte(body, 0) >= 0 {
		return "", false
	}
	return strings.ReplaceAll(string(body), "\r\n", "\n"), true
}

func remoteMergeSource(ctx context.Context, cand *releaseCandidate, revision, path string) (string, bool) {
	cmd := exec.CommandContext(ctx, "git", "-C", cand.RepoRoot, "cat-file", "blob", revision+":"+path)
	stdout, err := cmd.StdoutPipe()
	if err != nil || cmd.Start() != nil {
		return "", false
	}
	body, ok := readMergeText(stdout)
	if !ok {
		_ = cmd.Process.Kill()
	}
	err = cmd.Wait()
	return body, ok && err == nil
}

// Only a contiguous run of complete sibling sections can be rearranged.
// Compare original bytes, including attributes and content. Looking only at
// IDs or matching individual lines could lose a different URL or handler.
type pageSections struct {
	before, after string
	blocks        map[string]int
}

func splitPageSections(doc string) (pageSections, bool) {
	input := parse.NewInputString(doc)
	lexer := htmlparse.NewLexer(input)
	page := pageSections{blocks: make(map[string]int)}
	start, end := -1, -1
	for {
		at := input.Offset()
		kind, _ := lexer.Next()
		switch kind {
		case htmlparse.ErrorToken:
			if lexer.Err() != io.EOF || start >= 0 || end < 0 {
				return page, false
			}
			page.after = doc[end:]
			return page, true
		case htmlparse.StartTagToken:
			if string(lexer.Text()) != "section" {
				continue
			}
			if start >= 0 || (end >= 0 && strings.TrimSpace(doc[end:at]) != "") {
				return page, false
			}
			if end < 0 {
				page.before = doc[:at]
			}
			start = at
		case htmlparse.EndTagToken:
			if string(lexer.Text()) != "section" {
				continue
			}
			if start < 0 {
				return page, false
			}
			end = input.Offset()
			page.blocks[doc[start:end]]++
			start = -1
		}
	}
}

func onlyRepeatedSections(local, remote, merged string) bool {
	left, ok := splitPageSections(local)
	right, okRight := splitPageSections(remote)
	out, okOut := splitPageSections(merged)
	if !ok || !okRight || !okOut || left.before != right.before || left.before != out.before ||
		left.after != right.after || left.after != out.after || !maps.Equal(left.blocks, right.blocks) ||
		len(left.blocks) != len(out.blocks) {
		return false
	}
	repeated := false
	for section, count := range left.blocks {
		if count != 1 || out.blocks[section] < 1 {
			return false
		}
		if out.blocks[section] > 1 {
			ids, ok := inspectHTMLIDs(section, true)
			if !ok || len(ids) == 0 {
				return false
			}
			repeated = true
		}
	}
	return repeated
}

func isReleasePage(path string) bool {
	ext := strings.ToLower(filepath.Ext(path))
	return ext == ".html" || ext == ".htm"
}

func isExtensionPage(pf *Preflight, req CandidateRequest, path string) bool {
	if pf == nil || pf.config == nil {
		return false
	}
	for _, target := range pf.config.Targets {
		if target.Kind != "extension" || !target.Enabled {
			continue
		}
		dir := filepath.ToSlash(target.WorkingDir)
		if dir != "" && dir != "." && !strings.HasPrefix(path, dir+"/") {
			continue
		}
		for _, selection := range req.SelectedTargets {
			if selection.TargetID == target.ID {
				return true
			}
		}
	}
	return false
}

func validateReleasePage(root, path string) error {
	body, read := readMergeSource(root, path)
	ids, ok := inspectHTMLIDs(body, false)
	if !read || !ok || duplicateIDCount(ids) != 0 {
		return pageIssue(path, duplicateIDCount(ids))
	}
	return nil
}

func pageIssue(path string, count int) error {
	reason := "无法完整核对页面元素"
	if count > 0 {
		reason = fmt.Sprintf("发现 %d 个重复的页面元素 ID，无法确认哪些可以删除", count)
	}
	return &Error{Code: "release_sync_html", Message: path + " " + reason + "。已停止预览，原文件未改动。"}
}

// Check pages independently of Git's conflict list and of optional tests.
// Never delete a node from either input. Only reuse an intact selected page
// if both inputs have the same complete sections and unique IDs.
func reviewMergedPages(ctx context.Context, cand *releaseCandidate, plan *ReleaseSync, chosen string, pf *Preflight, req CandidateRequest, conflicts []string) ([]RepairedPage, error) {
	var repairs []RepairedPage
	unresolved := selectedSet(conflicts)
	for _, path := range slices.Sorted(maps.Keys(selectedSet(req.SelectedPaths))) {
		if !isReleasePage(path) || cand.FileModes[path] == "" || unresolved[path] {
			continue
		}
		body, read := readMergeSource(cand.Work, path)
		left, leftOK := readMergeSource(chosen, path)
		// A remote change elsewhere must not turn a local-only template or
		// generated document into a new validation requirement.
		if !isExtensionPage(pf, req, path) && read && leftOK && left == body {
			continue
		}
		ids, ok := inspectHTMLIDs(body, false)
		if !read || !ok {
			return nil, pageIssue(path, 0)
		}
		duplicates := duplicateIDCount(ids)
		if duplicates == 0 {
			continue
		}
		right, rightOK := remoteMergeSource(ctx, cand, plan.RemoteHead, path)
		localIDs, valid := inspectHTMLIDs(left, false)
		remoteIDs, otherValid := inspectHTMLIDs(right, false)
		if !leftOK || !rightOK || !valid || !otherValid || duplicateIDCount(localIDs) != 0 ||
			!maps.Equal(localIDs, remoteIDs) || len(localIDs) != len(ids) || !onlyRepeatedSections(left, right, body) {
			return nil, pageIssue(path, duplicates)
		}
		repairs = append(repairs, RepairedPage{Path: path, DuplicateIDs: duplicates, UniqueIDs: len(localIDs)})
	}
	return repairs, nil
}
