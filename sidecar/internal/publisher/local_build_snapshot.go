package publisher

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/launcher-sidecar/internal/projectpath"
)

const localSnapshotFilesLimit = 100000
const localSnapshotBytesLimit int64 = 2 << 30

// This is source isolation, not a sandbox for arbitrary project commands. Only
// saved commands are executed; no dependencies are linked to the live project.
type localBuildSnapshot struct {
	scratch   *scratchWorkspace
	Dir, Root string
	Files     map[string]string
	SHA256    string
}

func localSnapshotExcluded(path string) bool {
	parts := strings.Split(filepath.ToSlash(path), "/")
	for _, part := range parts {
		switch strings.ToLower(part) {
		case ".git", "node_modules", ".cache", "cache", ".gradle", ".expo", ".next", ".turbo", ".tmp", "__pycache__", ".venv", "venv":
			return true
		}
	}
	return strings.HasPrefix(strings.ToLower(filepath.ToSlash(path)), ".launcher/diagnostics/")
}

func (s *Service) localSourceFiles(ctx context.Context, root string) ([]string, error) {
	out := []string{}
	if _, err := os.Stat(filepath.Join(root, ".git")); err == nil {
		gitCtx, cancel := commandContext(ctx, 30*time.Second)
		raw, gitErr := s.gitRaw(gitCtx, root, "-c", "core.fsmonitor=false", "ls-files", "--cached", "--others", "--exclude-standard", "-z")
		cancel()
		if gitErr != nil {
			return nil, &Error{Code: "local_snapshot_failed", Message: "无法只读列出源码文件；请检查 Git 是否可用"}
		}
		for _, rel := range strings.Split(raw, "\x00") {
			if rel != "" && !localSnapshotExcluded(rel) {
				out = append(out, filepath.ToSlash(rel))
			}
		}
		// A saved portable configuration is an explicit build input even when
		// the project keeps .launcher out of Git. No other ignored files are added.
		if _, err := secureProjectPath(root, ".launcher/release.yaml", false); err == nil {
			out = append(out, ".launcher/release.yaml")
		}
	} else {
		err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			if walkErr != nil {
				return walkErr
			}
			rel, err := filepath.Rel(root, path)
			if err != nil {
				return err
			}
			if rel == "." {
				return nil
			}
			if localSnapshotExcluded(rel) {
				if entry.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			info, err := os.Lstat(path)
			if err != nil || projectpath.IsLink(info) {
				return fmt.Errorf("源码包含目录链接或无法读取的文件：%s", rel)
			}
			if !entry.IsDir() {
				out = append(out, filepath.ToSlash(rel))
			}
			if len(out) > localSnapshotFilesLimit {
				return fmt.Errorf("源码文件超过安全快照上限，请缩小项目目录")
			}
			return nil
		})
		if err != nil {
			return nil, &Error{Code: "local_snapshot_failed", Message: err.Error()}
		}
	}
	if len(out) > localSnapshotFilesLimit {
		return nil, &Error{Code: "local_snapshot_failed", Message: "源码文件超过安全快照上限，请缩小项目目录"}
	}
	return dedupe(out), nil
}

func (s *Service) createLocalSnapshot(ctx context.Context, root string, outputPatterns []string) (*localBuildSnapshot, error) {
	files, err := s.localSourceFiles(ctx, root)
	if err != nil {
		return nil, err
	}
	workspace, err := newScratch("snapshot")
	if err != nil {
		return nil, &Error{Code: "local_snapshot_failed", Message: "无法创建独立构建目录"}
	}
	dir := workspace.Dir
	snapshot := &localBuildSnapshot{scratch: workspace, Dir: dir, Root: filepath.Join(dir, "source"), Files: map[string]string{}}
	if err = os.Mkdir(snapshot.Root, 0700); err != nil {
		snapshot.cleanup()
		return nil, err
	}
	failed := true
	defer func() {
		if failed {
			snapshot.cleanup()
		}
	}()
	buffer := make([]byte, 64*1024)
	outputs := compileArtifacts(outputPatterns)
	var total int64
	for _, rel := range files {
		if outputs.matches(rel) {
			continue // Old declared outputs are never accepted as a new build result.
		}
		path, pathErr := secureProjectPath(root, rel, false)
		if os.IsNotExist(pathErr) {
			continue // A tracked deletion is part of the current working state.
		}
		if pathErr != nil || strings.Contains(rel, ":") {
			return nil, &Error{Code: "local_snapshot_failed", Message: "源码路径无效或经过链接：" + rel}
		}
		destination := filepath.Join(snapshot.Root, filepath.FromSlash(rel))
		if err = os.MkdirAll(filepath.Dir(destination), 0700); err != nil {
			return nil, err
		}
		digest := sha256.New()
		err = readStableSource(ctx, path, func(in *os.File, info fs.FileInfo) error {
			if info.Size() > localSnapshotBytesLimit-total {
				return &Error{Code: "local_snapshot_failed", Message: "源码超过 2 GB 安全快照上限，请移除构建缓存或缩小项目目录"}
			}
			total += info.Size()
			return copySource(ctx, in, info, destination, digest, buffer)
		})
		if err != nil {
			if _, ok := err.(*Error); ok {
				return nil, err
			}
			return nil, &Error{Code: "local_snapshot_failed", Message: "复制源码失败：" + rel}
		}
		snapshot.Files[rel] = hex.EncodeToString(digest.Sum(nil))
	}
	current, err := s.localSourceFiles(ctx, root)
	if err != nil {
		return nil, err
	}
	// localSourceFiles returns sorted, unique paths. Verify the entire set,
	// including new files and tracked deletions, while hashing it in that order.
	hash := sha256.New()
	verified := 0
	for _, rel := range current {
		if outputs.matches(rel) {
			continue
		}
		path, err := secureProjectPath(root, rel, false)
		if os.IsNotExist(err) {
			continue
		}
		want, present := snapshot.Files[rel]
		if err != nil || !present {
			return nil, &Error{Code: "local_snapshot_changed", Message: "复制期间源码路径发生变化，请重新构建"}
		}
		digest, _, err := sourceDigest(ctx, path, buffer)
		if err != nil || digest != want {
			return nil, &Error{Code: "local_snapshot_changed", Message: "复制期间源码发生变化，请重新构建"}
		}
		fmt.Fprintf(hash, "%s\x00%s\x00", rel, digest)
		verified++
	}
	if verified != len(snapshot.Files) {
		return nil, &Error{Code: "local_snapshot_changed", Message: "复制期间源码文件消失，请重新构建"}
	}
	snapshot.SHA256 = hex.EncodeToString(hash.Sum(nil))
	failed = false
	return snapshot, nil
}

// Always read from the handle we inspected. Reject replacements, links and
// concurrent writes before using the copied bytes or their digest.
func readStableSource(ctx context.Context, path string, read func(*os.File, fs.FileInfo) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	before, err := os.Lstat(path)
	if err != nil || !before.Mode().IsRegular() || projectpath.IsLink(before) {
		return fmt.Errorf("源码文件类型已变化")
	}
	in, err := os.Open(path)
	if err != nil {
		return err
	}
	defer in.Close()
	opened, err := in.Stat()
	if err != nil || !sameSource(before, opened) {
		return fmt.Errorf("源码在打开期间已被替换")
	}
	if err := read(in, opened); err != nil {
		return err
	}
	after, err := os.Lstat(path)
	if err != nil || projectpath.IsLink(after) || !sameSource(opened, after) {
		return fmt.Errorf("源码在读取期间已变化")
	}
	return ctx.Err()
}

func sameSource(before, after fs.FileInfo) bool {
	return os.SameFile(before, after) && before.Mode() == after.Mode() && before.Size() == after.Size() && before.ModTime().Equal(after.ModTime())
}

// A growing source must not exceed the inspected size or the snapshot budget.
// When writing a new file, optionally hash exactly the bytes that were copied.
func copySource(ctx context.Context, in *os.File, info fs.FileInfo, dest string, digest io.Writer, buffer []byte) error {
	out, err := os.OpenFile(dest, os.O_CREATE|os.O_EXCL|os.O_WRONLY, info.Mode().Perm())
	if err != nil {
		return err
	}
	var writer io.Writer = out
	if digest != nil {
		writer = io.MultiWriter(out, digest)
	}
	err = streamSource(ctx, writer, in, info.Size(), buffer)
	closeErr := out.Close()
	if err != nil {
		return err
	}
	return closeErr
}

func streamSource(ctx context.Context, out io.Writer, in *os.File, size int64, buffer []byte) error {
	reader := contextHashReader{ctx, io.LimitReader(in, size)}
	n, err := io.CopyBuffer(out, reader, buffer)
	if err == nil && n != size {
		return io.ErrUnexpectedEOF
	}
	return err
}

// Size and digest are observations of the same file.
func sourceDigest(ctx context.Context, path string, buffer []byte) (string, int64, error) {
	hash := sha256.New()
	var size int64
	err := readStableSource(ctx, path, func(in *os.File, info fs.FileInfo) error {
		size = info.Size()
		return streamSource(ctx, hash, in, size, buffer)
	})
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(hash.Sum(nil)), size, nil
}

func (snapshot *localBuildSnapshot) cleanup() {
	if snapshot != nil && snapshot.scratch != nil {
		_ = snapshot.scratch.cleanup()
		return
	}
	if snapshot == nil || snapshot.Dir == "" {
		return
	}
	abs, err := filepath.Abs(snapshot.Dir)
	temp, tempErr := filepath.Abs(os.TempDir())
	if err == nil && tempErr == nil && strings.EqualFold(filepath.Dir(abs), temp) && strings.HasPrefix(filepath.Base(abs), "rundock-local-build-") {
		_ = os.RemoveAll(abs)
	}
}
