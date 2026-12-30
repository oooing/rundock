package publisher

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"sync"
)

// Bound disk concurrency and memory, even for thousands of large local files.
// Missing-file markers and SHA-256 bytes match the existing snapshot format.
func fileHashesContext(ctx context.Context, repo string, changes []FileChange, excluded map[string]bool) (map[string]string, error) {
	results := make([]string, len(changes))
	jobs := make(chan int)
	var workers sync.WaitGroup
	for worker := 0; worker < min(4, len(changes)); worker++ {
		workers.Add(1)
		go func() {
			defer workers.Done()
			buffer := make([]byte, 64*1024)
			for index := range jobs {
				if ctx.Err() != nil {
					continue
				}
				path, err := secureProjectPath(repo, changes[index].Path, false)
				if os.IsNotExist(err) {
					results[index] = "<missing>"
				} else if err == nil {
					results[index], _, _ = sourceDigest(ctx, path, buffer)
				}
			}
		}()
	}
dispatch:
	for index, change := range changes {
		if excluded[filepath.ToSlash(change.Path)] {
			continue
		}
		select {
		case jobs <- index:
		case <-ctx.Done():
			break dispatch
		}
	}
	close(jobs)
	workers.Wait()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	out := make(map[string]string, len(changes))
	for index, change := range changes {
		path := filepath.ToSlash(change.Path)
		if excluded[path] {
			continue
		}
		if results[index] == "" {
			return nil, &Error{Code: "git_status_failed", Message: "文件无法读取或在检查期间发生变化，请重新检查：" + path}
		}
		out[path] = results[index]
	}
	return out, nil
}

type contextHashReader struct {
	ctx    context.Context
	reader io.Reader
}

func (r contextHashReader) Read(buffer []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.reader.Read(buffer)
}
