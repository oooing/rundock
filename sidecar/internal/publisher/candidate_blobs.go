package publisher

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

// Read raw Git blobs instead of checking them out through repository filters,
// export attributes or working-tree encodings. The checked bytes are the bytes
// in the accepted tree, including version and lock files.
func materializeCandidate(ctx context.Context, cand *releaseCandidate) error {
	return materializeTree(ctx, cand, cand.HeadSHA)
}

func materializeTree(ctx context.Context, cand *releaseCandidate, tree string) error {
	return readCandidateTree(ctx, cand, tree, true)
}

// For a three-way merge the first tree supplies modes only. Materialize
// the final tree once, after Git has integrated the selected changes.
func readCandidateTree(ctx context.Context, cand *releaseCandidate, tree string, writeFiles bool) error {
	if !writeFiles {
		return readTreeSelection(ctx, cand, tree, func(string) bool { return false })
	}
	return readTreeSelection(ctx, cand, tree, nil)
}

// Even a partial preview validates every path and mode in the tree.
func readTreeSelection(ctx context.Context, cand *releaseCandidate, tree string, include func(string) bool) error {
	raw, err := gitOutput(ctx, cand.RepoRoot, "ls-tree", "-rz", "--full-tree", tree)
	if err != nil {
		return err
	}
	type entry struct{ mode, sha, path string }
	cand.FileModes = map[string]string{}
	entries := []entry{}
	var input strings.Builder
	for _, record := range strings.Split(raw, "\x00") {
		if record == "" {
			continue
		}
		parts := strings.SplitN(record, "\t", 2)
		if len(parts) != 2 {
			return fmt.Errorf("invalid Git tree entry")
		}
		fields := strings.Fields(parts[0])
		if len(fields) > 0 {
			switch fields[0] {
			case "160000":
				return &Error{Code: "submodule_unsupported", Message: "候选版本暂不支持 Git 子模块，已停止以免生成残缺副本"}
			case "120000":
				return &Error{Code: "symlink_unsupported", Message: "候选版本暂不支持符号链接，已停止以免生成残缺副本"}
			}
		}
		if len(fields) != 3 || fields[1] != "blob" || (fields[0] != "100644" && fields[0] != "100755") {
			return &Error{Code: "candidate_unsupported", Message: "候选暂不支持子模块或符号链接"}
		}
		rel, err := secureCandidateRel(parts[1])
		if err != nil {
			return err
		}
		cand.FileModes[rel] = fields[0]
		if include == nil || include(rel) {
			entries = append(entries, entry{fields[0], fields[2], rel})
			input.WriteString(fields[2] + "\n")
		}
	}
	if len(entries) == 0 {
		return nil
	}
	cmd := exec.CommandContext(ctx, "git", "-C", cand.RepoRoot, "cat-file", "--batch")
	cmd.Stdin = strings.NewReader(input.String())
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err = cmd.Start(); err != nil {
		return err
	}
	done := false
	defer func() {
		if !done {
			cmd.Process.Kill()
			cmd.Wait()
		}
	}()
	reader := bufio.NewReader(pipe)
	for _, item := range entries {
		header, err := reader.ReadString('\n')
		if err != nil {
			return err
		}
		fields := strings.Fields(header)
		if len(fields) != 3 || fields[0] != item.sha || fields[1] != "blob" {
			return fmt.Errorf("invalid Git blob response")
		}
		size, err := strconv.ParseInt(fields[2], 10, 64)
		if err != nil || size < 0 {
			return fmt.Errorf("invalid Git blob size")
		}
		if size >= int64(len(lfsHeader)) {
			prefix, err := reader.Peek(len(lfsHeader))
			if err != nil {
				return err
			}
			if isLFSPointer(prefix) {
				return &Error{Code: "lfs_unsupported", Message: "候选版本暂不支持 Git LFS 文件：" + item.path}
			}
		}
		path := filepath.Join(cand.Work, filepath.FromSlash(item.path))
		if err = os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			return err
		}
		mode := os.FileMode(0644)
		if item.mode == "100755" {
			mode = 0755
		}
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
		if err != nil {
			return err
		}
		_, copyErr := io.CopyN(f, reader, size)
		closeErr := f.Close()
		if copyErr != nil {
			return copyErr
		}
		if closeErr != nil {
			return closeErr
		}
		separator, err := reader.ReadByte()
		if err != nil || separator != '\n' {
			return fmt.Errorf("invalid Git blob delimiter")
		}
	}
	err = cmd.Wait()
	done = true
	return err
}

func stageCandidateBlob(ctx context.Context, cand *releaseCandidate, rel string) error {
	path, err := secureProjectPath(cand.Work, rel, false)
	if err != nil {
		return err
	}
	return readStableSource(ctx, path, func(file *os.File, info os.FileInfo) error {
		if info.Size() >= int64(len(lfsHeader)) {
			prefix := make([]byte, len(lfsHeader))
			if _, err := file.ReadAt(prefix, 0); err != nil {
				return err
			}
			if isLFSPointer(prefix) {
				return &Error{Code: "lfs_unsupported", Message: "候选版本暂不支持 Git LFS 文件：" + rel}
			}
		}
		cmd := exec.CommandContext(ctx, "git", "-C", cand.RepoRoot, "hash-object", "-w", "--no-filters", "--stdin")
		cmd.Stdin = file
		out, err := cmd.Output()
		if err != nil {
			return &Error{Code: "candidate_failed", Message: "无法读取候选文件：" + rel}
		}
		mode := cand.FileModes[rel]
		if mode == "" {
			mode = "100644"
		}
		if info.Mode().Perm()&0111 != 0 {
			mode = "100755"
		}
		if _, err = isolatedGit(ctx, cand, "update-index", "--add", "--cacheinfo", mode, strings.TrimSpace(string(out)), rel); err != nil {
			return &Error{Code: "candidate_failed", Message: "无法将 " + rel + " 加入候选索引"}
		}
		return nil
	})
}
