package publisher

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/launcher-sidecar/internal/releaseconfig"
)

func projectScript(dir, rel string) bool {
	if dir != "." && !strings.HasPrefix(rel, dir+"/") {
		return false
	}
	switch path.Ext(rel) {
	case ".ts", ".js", ".mjs", ".cjs", ".tsx", ".ps1":
		return true
	}
	return false
}

func mergeReviewFiles(dir string, conflicts, selected []string) func(string) bool {
	dir = path.Clean(dir)
	required := selectedSet(conflicts)
	required[path.Join(dir, "package.json")] = true
	for _, rel := range selected {
		if isReleasePage(rel) {
			required[rel] = true
		}
	}
	return func(rel string) bool { return required[rel] || projectScript(dir, rel) }
}

var (
	// Support only literal, repo-relative test data. Never glob or copy an
	// ignored directory, executable, virtual environment or arbitrary path.
	sampleReference = regexp.MustCompile(`\breadFile\(\s*path\.join\(\s*root\s*,\s*['"]((?:work|fixtures|testdata)/[a-zA-Z0-9_/-]+\.json)['"]\s*\)`)
	pythonReference = regexp.MustCompile(`\bprocess\.env\.([A-Z][A-Z0-9_]{0,48}_PYTHON)\b`)
)

func (v *mergeValidation) discoverTestInputs(ctx context.Context, cand *releaseCandidate, dir string, rules []releaseconfig.FileRule) error {
	v.samples = map[string]string{}
	keys := map[string]bool{}
	bytesRead := 0
	for _, rel := range slices.Sorted(maps.Keys(cand.FileModes)) {
		if cand.FileModes[rel] != "100644" || !projectScript(dir, rel) || path.Ext(rel) == ".ps1" {
			continue
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		body, ok := readMergeSource(cand.Work, rel)
		if !ok {
			continue
		}
		bytesRead += len(body)
		if bytesRead > 32<<20 {
			return &Error{Code: "release_sync_conflict", Message: "项目脚本超过自动核验范围，已停止合并。"}
		}
		for _, match := range pythonReference.FindAllStringSubmatch(body, -1) {
			keys[match[1]] = true
			if len(keys) > 4 {
				return &Error{Code: "release_sync_conflict", Message: "测试环境无法自动确定，已停止合并。"}
			}
		}
		if !strings.Contains(rel, ".test.") && !strings.Contains(rel, ".spec.") {
			continue
		}
		for _, m := range sampleReference.FindAllStringSubmatch(body, -1) {
			data := m[1]
			if cand.FileModes[data] != "" || path.Clean(data) != data || len(v.samples) >= 8 {
				continue
			}
			// A remotely added test may never request files from this computer.
			trusted, ok := readMergeSource(cand.RepoRoot, rel)
			if !ok || trusted != body {
				continue
			}
			blocked := false
			for _, rule := range rules {
				if matchFileRule(rule.Pattern, data) && rule.Kind != releaseconfig.RuleRecommend {
					blocked = true
				}
			}
			if blocked {
				continue
			}
			ignored, err := gitOutput(ctx, cand.RepoRoot, "check-ignore", "--", data)
			if err != nil || ignored != data {
				continue
			}
			raw, ok := localTestSample(cand.RepoRoot, data)
			if ok {
				v.samples[data] = fmt.Sprintf("%x", sha256.Sum256(raw))
			}
		}
	}
	if len(keys) > 0 {
		if python, err := exec.LookPath("python"); err == nil {
			for _, key := range slices.Sorted(maps.Keys(keys)) {
				v.python = append(v.python, key+"="+python)
			}
		}
	}
	return nil
}

func localTestSample(root, rel string) ([]byte, bool) {
	dst, err := secureProjectPath(root, rel, false)
	if err != nil {
		return nil, false
	}
	info, err := os.Stat(dst)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 256<<10 {
		return nil, false
	}
	body, err := os.ReadFile(dst)
	if err != nil || len(body) > 256<<10 || !json.Valid(body) || len(scanSensitiveFile(rel, body)) != 0 {
		return nil, false
	}
	return body, true
}

// Run test-only inputs in the candidate workspace, outside its private index.
// Create exclusively and remove only the exact paths we created, even on error.
func (v *mergeValidation) mountSamples(cand *releaseCandidate) (func() error, error) {
	var mounted []string
	cleanup := func() error {
		var problem error
		for _, rel := range mounted {
			dst, err := secureProjectPath(cand.Work, rel, false)
			if err != nil || os.Remove(dst) != nil {
				problem = syncStale()
			}
		}
		return problem
	}
	for rel, digest := range v.samples {
		raw, ok := localTestSample(cand.RepoRoot, rel)
		if !ok || cand.FileModes[rel] != "" || fmt.Sprintf("%x", sha256.Sum256(raw)) != digest ||
			ensureLocalDirectory(cand.Work, path.Dir(rel)) != nil {
			cleanup()
			return nil, syncStale()
		}
		file, err := os.OpenFile(path.Join(cand.Work, rel), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			cleanup()
			return nil, err
		}
		mounted = append(mounted, rel)
		_, err = file.Write(raw)
		if closeErr := file.Close(); err != nil || closeErr != nil {
			cleanup()
			return nil, syncStale()
		}
	}
	return cleanup, nil
}
