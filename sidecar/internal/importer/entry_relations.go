package importer

import (
	"crypto/sha256"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/launcher-sidecar/internal/entry"
)

// Include the directory: identical wrappers can start different projects when
// their relative paths or %~dp0 differ. This is a hint, never automatic merging.
func EntryFingerprint(path string) string {
	if !entry.IsScript(path) {
		return ""
	}
	body, _ := entry.ReadScript(path)
	if strings.TrimSpace(body) == "" {
		return ""
	}
	dir, err := filepath.EvalSymlinks(filepath.Dir(path))
	if err != nil {
		return ""
	}
	body = strings.ReplaceAll(strings.TrimPrefix(body, "\ufeff"), "\r\n", "\n")
	return fmt.Sprintf("%x", sha256.Sum256([]byte(strings.ToLower(dir)+"\n"+strings.ToLower(filepath.Ext(path))+"\n"+body)))
}

var batchCD = regexp.MustCompile(`(?im)^\s*@?cd\s+(?:/d\s+)?"?([^"\r\n]+)"?\s*$`)
var batchNode = regexp.MustCompile(`(?im)^\s*@?(?:call\s+)?node(?:\.exe)?\s+(?:"([^"]+)"|([^\s"&|]+))`)

// Only resolve an explicit local Node file from simple CMD wrappers. Complex
// shell expressions remain user-configured; no script is evaluated.
func EntryLaunchTarget(script string) string {
	text, _ := entry.ReadText(script)
	return EntryLaunchTargetIn(script, text)
}

func EntryLaunchTargetIn(script, text string) string {
	match := batchNode.FindStringSubmatch(text)
	if match == nil {
		return ""
	}
	target := match[1]
	if target == "" {
		target = match[2]
	}
	if !strings.HasSuffix(strings.ToLower(target), ".mjs") && !strings.HasSuffix(strings.ToLower(target), ".js") && !strings.HasSuffix(strings.ToLower(target), ".cjs") {
		return ""
	}
	dir := filepath.Dir(script)
	if cd := batchCD.FindStringSubmatch(text); cd != nil {
		cwd := strings.ReplaceAll(strings.TrimSpace(cd[1]), "%~dp0", dir+string(filepath.Separator))
		if strings.ContainsAny(cwd, "%!&|") {
			return ""
		}
		if !filepath.IsAbs(cwd) {
			cwd = filepath.Join(dir, cwd)
		}
		dir = cwd
	}
	target = strings.ReplaceAll(target, "%~dp0", filepath.Dir(script)+string(filepath.Separator))
	if strings.ContainsAny(target, "%!&|") {
		return ""
	}
	if !filepath.IsAbs(target) {
		target = filepath.Join(dir, target)
	}
	resolved, err := filepath.EvalSymlinks(target)
	if err != nil {
		return ""
	}
	return resolved
}
