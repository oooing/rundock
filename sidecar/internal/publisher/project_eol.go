package publisher

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// A reformatted checkout may turn the entire file into one conflict. Re-run
// Git's three-way text merge with uniform LF only when the base had CRLF and
// both sides switched to LF. Never trim source whitespace or use a clean
// result to bypass the normal conflict evidence and project checks.
func splitLineEndingConflict(ctx context.Context, cand *releaseCandidate, plan *ReleaseSync, local, rel, body string) string {
	if !strings.HasPrefix(body, "<<<<<<< ") || !strings.HasSuffix(strings.TrimSpace(body), ">>>>>>> "+plan.RemoteHead) {
		return body
	}
	dir, err := os.MkdirTemp(cand.Dir, "merge-text-")
	if err != nil {
		return body
	}
	defer removeScratchTree(context.Background(), dir)
	args := []string{"merge-file", "-p", "--diff3", "-L", local, "-L", plan.Base, "-L", plan.RemoteHead}
	for i, ref := range []string{local, plan.Base, plan.RemoteHead} {
		cmd := exec.CommandContext(ctx, "git", "-C", cand.RepoRoot, "cat-file", "blob", ref+":"+rel)
		raw := &limitedBuffer{max: maxMergeSource + 1}
		cmd.Stdout = raw
		if cmd.Run() != nil || raw.n > maxMergeSource {
			return body
		}
		text, ok := readMergeText(strings.NewReader(raw.String()))
		if !ok || !strings.Contains(text, "\n") || strings.Contains(text, "\r") {
			return body
		}
		expected := text
		if i == 1 {
			expected = strings.ReplaceAll(text, "\n", "\r\n")
		}
		if raw.String() != expected {
			return body
		}
		name := filepath.Join(dir, ref)
		if os.WriteFile(name, []byte(text), 0600) != nil {
			return body
		}
		args = append(args, name)
	}
	out, err := exec.CommandContext(ctx, "git", args...).Output()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() < 1 || exit.ExitCode() > 64 || len(out) > maxMergeSource {
		return body
	}
	return string(out)
}
