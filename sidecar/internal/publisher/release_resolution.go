package publisher

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/launcher-sidecar/internal/releaseconfig"
	"github.com/tdewolff/parse/v2"
	"github.com/tdewolff/parse/v2/js"
)

func conflictIssue(paths []string, reason string) error {
	safe := make([]string, len(paths))
	escape := strings.NewReplacer("\r", `\r`, "\n", `\n`, "\t", `\t`)
	for i, path := range paths {
		safe[i] = escape.Replace(path)
	}
	return &Error{Code: "release_sync_conflict", Message: fmt.Sprintf("有 %d 个文件无法安全合并。%s 本地和远端都未改动。可复制诊断给开发者或 AI 处理。\n%s", len(paths), reason, strings.Join(safe, "\n"))}
}

func reviewReleaseMerge(ctx context.Context, cand *releaseCandidate, pf *Preflight, req CandidateRequest, plan *ReleaseSync, groups []planVersionGroup, local, tree, chosen string, paths []string) error {
	selected := selectedSet(req.SelectedPaths)
	pages, err := reviewMergedPages(ctx, cand, plan, chosen, pf, req, paths)
	if err != nil || len(paths)+len(pages) == 0 {
		return err
	}
	// Never downgrade an extension's tagged-baseline checks to a generic plan.
	if len(paths) > 0 && !isExtensionPage(pf, req, paths[0]) {
		resolution, err := resolveProjectConflicts(ctx, cand, pf, req, plan, local, tree, paths)
		if err != nil {
			return err
		}
		resolution.Pages = pages
		plan.Resolution = resolution
		paths = nil // Already staged from the combined bytes, not from one side.
	}
	if len(paths) > 0 {
		// This fallback is only for a complete extension based on a tagged
		// release. Version numbers alone do not establish that relationship.
		target, ok := extensionCheckTarget(pf.config, req)
		if !ok || !matchesReleasedExtension(ctx, cand, pf, target.WorkingDir, groups, plan, selected, local, tree, paths, pages) {
			return conflictIssue(paths, "无法确认本地扩展包含远端的改动，或缺少可用的测试和构建配置。")
		}
		if req.SkipChecks {
			return &Error{Code: "release_sync_checks_required", Message: fmt.Sprintf("发现 %d 个冲突文件。请开启检查并重新预览，RunDock 会在临时副本中验证原有功能、当前功能和构建。", len(paths))}
		}
		// Resolve only source text. A missing upstream literal must still
		// exist in a directly imported production module, never a comment.
		sources := make(map[string]string)
		for _, file := range paths {
			source, read := readMergeSource(chosen, file)
			if !read || len(source) == 0 {
				return conflictIssue(paths, "无法核对冲突文件的内容。")
			}
			sources[file] = source
		}
		for _, file := range paths {
			body, ok := readMergeSource(cand.Work, file)
			if !ok || !matchesForwardEdit(file, body, local, plan.RemoteHead, sources) {
				return conflictIssue(paths, "无法确认双方的功能都得到保留。")
			}
		}
	}
	// Keep Git's result for every other file. The selected files come from
	// the frozen sparse copy, never a fresh read of the user's workspace.
	repairs := slices.Clone(paths)
	for _, page := range pages {
		repairs = append(repairs, page.Path)
	}
	if len(repairs) == 0 {
		return nil
	}
	for _, path := range repairs {
		src, err := secureProjectPath(chosen, path, false)
		if err != nil {
			return syncStale()
		}
		raw, err := os.ReadFile(src)
		if err != nil || os.WriteFile(filepath.Join(cand.Work, filepath.FromSlash(path)), raw, 0644) != nil {
			return syncStale()
		}
	}
	// Restore the exact approved blobs in a single operation on the private
	// index. Never stage from disk through clean filters or re-read the repo.
	args := []string{"--literal-pathspecs", "restore", "--staged", "--source=" + local, "--"}
	if _, err := isolatedGit(ctx, cand, append(args, repairs...)...); err != nil {
		return syncStale()
	}
	if plan.Resolution == nil {
		plan.Resolution = &ReleaseResolution{Conflicts: paths, Pages: pages}
	}
	return nil
}

// The local and online targets must refer to the same configured extension.
// Never infer a shell command from an untrusted project or run release hooks.
func extensionCheckTarget(cfg *releaseconfig.Config, req CandidateRequest) (releaseconfig.Target, bool) {
	var target releaseconfig.Target
	if cfg == nil || cfg.Source != releaseconfig.SourceFile || len(req.SelectedTargets) != 1 {
		return target, false
	}
	var selected releaseconfig.Target
	for _, item := range cfg.Targets {
		if item.ID == req.SelectedTargets[0].TargetID {
			selected = item
		}
	}
	if !selected.Enabled || selected.Kind != "extension" || selected.WorkingDir == "" || selected.VersionGroup == "" {
		return target, false
	}
	for _, item := range cfg.Targets {
		if item.Enabled && item.Kind == selected.Kind && item.VersionGroup == selected.VersionGroup &&
			item.WorkingDir == selected.WorkingDir && item.Runner.Type == "local" &&
			item.Steps.Check == "npm ci && npm test" && item.Steps.Build == "npm run build" {
			if target.ID != "" {
				return target, false
			}
			target = item
		}
	}
	return target, target.ID != "" && osAllowed(target.Runner.OS)
}

func matchesReleasedExtension(ctx context.Context, cand *releaseCandidate, pf *Preflight, dir string, groups []planVersionGroup, plan *ReleaseSync, selected map[string]bool, local, tree string, conflicts []string, pages []RepairedPage) bool {
	if plan.Ahead != 0 || plan.Base != plan.LocalHead || len(groups) != 1 || len(plan.Versions) != 1 || len(conflicts) > 64 {
		return false
	}
	v := plan.Versions[0]
	remote, ok := parseSemver(v.RemoteVersion)
	_, tagVersion := latestTagForPrefix([]string{v.RemoteTag}, v.Prefix)
	if !ok || v.RemoteTagCommit != plan.RemoteHead || v.RemoteTag == "" || v.LatestTag != v.RemoteTag ||
		strings.TrimPrefix(tagVersion, "v") != strings.TrimPrefix(v.RemoteVersion, "v") || v.GroupID != groups[0].ID {
		return false
	}
	prefix := dir + "/"
	versions := map[string]bool{prefix + "manifest.json": true, prefix + "package.json": true, prefix + "package-lock.json": true}
	if len(groups[0].VersionFiles) != len(versions) {
		return false
	}
	version := pf.CurrentVersions[prefix+"manifest.json"]
	current, ok := parseSemver(version)
	if !ok || compareSemver(current, remote) <= 0 {
		return false
	}
	seen := map[string]bool{}
	for _, f := range groups[0].VersionFiles {
		if !versions[f.Path] || seen[f.Path] || !selected[f.Path] || pf.CurrentVersions[f.Path] != version {
			return false
		}
		seen[f.Path] = true
		if f.Path == prefix+"package-lock.json" && f.Format != "npm-lock" ||
			f.Path != prefix+"package-lock.json" && (f.Format != "json" || f.JSONPointer != "/version") {
			return false
		}
		// Require version-only edits on the tagged side too. A clean merge
		// can otherwise import new permissions, hooks or dependencies.
		base, found := remoteMergeSource(ctx, cand, plan.Base, f.Path)
		original, ok := remoteMergeSource(ctx, cand, plan.RemoteHead, f.Path)
		merged, read := readMergeSource(cand.Work, f.Path)
		if !found || !ok || !read || original != merged ||
			checkVersionEdit(f, []byte(base), []byte(original), v.RemoteVersion) != nil {
			return false
		}
		value, err := readConfiguredVersion(cand.Work, f)
		if err != nil || value != v.RemoteVersion {
			return false
		}
	}
	for _, change := range pf.Changes {
		p := change.Path
		if !strings.HasPrefix(p, prefix) {
			if selected[p] {
				return false
			}
			continue
		}
		relative := strings.TrimPrefix(p, prefix)
		if !selected[p] || change.OldPath != "" || strings.ContainsAny(change.Status, "DRT") ||
			strings.HasPrefix(relative, "scripts/") || strings.HasPrefix(relative, "dist/") ||
			strings.HasPrefix(relative, "node_modules/") || strings.Contains(p, "/.") {
			return false
		}
	}
	for _, p := range conflicts {
		if !selected[p] || !strings.HasPrefix(p, prefix) || cand.FileModes[p] != "100644" {
			return false
		}
	}
	// Independent evidence of a shared snapshot: every upstream edit in
	// scope must be represented, with exact matches in unchanged files.
	diff := func(from, to string) ([]string, bool) {
		raw, err := isolatedGit(ctx, cand, "--literal-pathspecs", "diff", "--no-ext-diff", "--no-renames", "--name-only", "-z", from, to, "--", dir)
		if err != nil || raw == "" {
			return nil, err == nil
		}
		return strings.Split(strings.TrimSuffix(raw, "\x00"), "\x00"), true
	}
	remoteEdits, ok := diff(plan.Base, plan.RemoteHead)
	different, otherOK := diff(plan.RemoteHead, local)
	mergedEdits, mergeOK := diff(local, tree)
	if !ok || !otherOK || !mergeOK {
		return false
	}
	// The local version fields have already been normalized to their base
	// values. Any remaining change to permissions, scripts or dependencies
	// needs separate review, even if it happens to merge cleanly.
	versionDiff := []string{"--literal-pathspecs", "diff", "--quiet", "--no-ext-diff", plan.Base, local, "--"}
	if _, err := isolatedGit(ctx, cand, append(versionDiff, prefix+"manifest.json", prefix+"package.json", prefix+"package-lock.json")...); err != nil {
		return false
	}
	differ := selectedSet(different)
	matches := 0
	for _, p := range remoteEdits {
		if !selected[p] || cand.FileModes[p] != "100644" {
			return false
		}
		if !differ[p] && !versions[p] {
			matches++
		}
	}
	if matches < 2 {
		return false
	}
	if _, err := isolatedGit(ctx, cand, "--literal-pathspecs", "diff", "--quiet", "--no-ext-diff", plan.Base, plan.RemoteHead, "--", prefix+"scripts", prefix+".npmrc"); err != nil {
		return false
	}
	if tracked, err := isolatedGit(ctx, cand, "--literal-pathspecs", "ls-tree", "-z", tree, "--", prefix+"dist", prefix+"node_modules", prefix+".npmrc"); err != nil || tracked != "" {
		return false
	}
	allowed := selectedSet(conflicts)
	for _, page := range pages {
		allowed[page.Path] = true
	}
	for _, path := range mergedEdits {
		if !allowed[path] && !versions[path] {
			return false
		}
	}
	var pkg struct {
		Scripts map[string]string `json:"scripts"`
	}
	body, ok := readMergeSource(cand.Work, prefix+"package.json")
	if !ok || json.Unmarshal([]byte(body), &pkg) != nil || pkg.Scripts["test"] != "node --test tests/*.test.mjs" ||
		pkg.Scripts["build"] != "node scripts/build.mjs" {
		return false
	}
	for _, hook := range []string{"pretest", "posttest", "prebuild", "postbuild", "preinstall", "install", "postinstall", "prepare", "preprepare", "postprepare", "prepublish"} {
		if pkg.Scripts[hook] != "" {
			return false
		}
	}
	return true
}

// A proposal must retain all independently merged hunks. In overlapping
// hunks, require real additions on both sides and surviving upstream symbols.
// This is a filter, not a proof of behaviour: both suites and the build are
// mandatory even when every overlap passes it.
func matchesForwardEdit(file, body, local, remote string, sources map[string]string) bool {
	source := sources[file]
	ext := filepath.Ext(file)
	if ext != ".js" && ext != ".mjs" && ext != ".css" {
		return false
	}
	var all, imported mergeTokens
	if ext != ".css" {
		if _, err := js.Parse(parse.NewInputString(source), js.Options{}); err != nil {
			return false
		}
		all = mergeSymbols(source)
		imported = make(mergeTokens)
		for _, spec := range localJSImportSpecs(source) {
			if !strings.HasPrefix(spec, "./") && !strings.HasPrefix(spec, "../") {
				continue
			}
			dep := path.Join(path.Dir(file), spec)
			if code, ok := sources[dep]; ok && dep != file && filepath.Ext(dep) == ".js" && !strings.Contains(dep, "/tests/") {
				for token := range mergeSymbols(code) {
					imported[token] = true
				}
			}
		}
	}
	view := &BranchSyncView{}
	merged, err := resolveTextBlocks(file, body, local, remote, view, func(item *SyncBlock, b conflictText) string {
		if strings.TrimSpace(b.local) == "" || strings.TrimSpace(b.remote) == "" {
			return ""
		}
		if ext == ".css" {
			if !containsStyleLines(b.local, b.remote) {
				return ""
			}
		} else if !retainsAddedSymbols(b, all, imported) || !retainsGuards(b) {
			return ""
		}
		item.Resolution = "candidate"
		return b.local
	})
	return err == nil && !unresolved(view.Conflicts) && merged == source
}

func containsStyleLines(local, remote string) bool {
	lines := map[string]int{}
	for _, line := range strings.Split(local, "\n") {
		lines[line]++
	}
	for _, line := range strings.Split(remote, "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		lines[line]--
		if lines[line] < 0 {
			return false
		}
	}
	return true
}

type mergeTokens map[dependencyJSToken]bool

func mergeSymbols(text string) mergeTokens {
	result := make(mergeTokens)
	for _, tok := range dependencyJSTokens(text) {
		if js.IsIdentifier(tok.kind) || js.IsNumeric(tok.kind) || tok.kind == js.StringToken ||
			tok.kind == js.TrueToken || tok.kind == js.FalseToken || tok.kind == js.NullToken || tok.kind == js.RegExpToken ||
			tok.kind == js.TemplateToken || tok.kind == js.TemplateStartToken || tok.kind == js.TemplateEndToken || tok.kind == js.TemplateMiddleToken {
			result[tok] = true
		}
	}
	return result
}

func retainsAddedSymbols(b conflictText, source, imported mergeTokens) bool {
	before, after := mergeSymbols(b.base), mergeSymbols(b.local)
	original := mergeSymbols(b.remote)
	shared, added := 0, 0
	for name := range original {
		if before[name] {
			continue
		}
		if after[name] {
			shared++
			continue
		}
		// A numeric value or literal elsewhere in the file is not evidence
		// that the conflicting call uses that value.
		if js.IsIdentifier(name.kind) && source[name] {
			continue
		}
		if name.kind != js.StringToken || !imported[name] {
			return false
		}
	}
	for name := range after {
		if !original[name] && !before[name] {
			added++
		}
	}
	return shared > 0 && added > 0
}

// A similar vocabulary is insufficient if a conditional is removed or
// reversed. Reject changes to simple predicates and lost control flow.
func retainsGuards(b conflictText) bool {
	guards := func(code string) map[string]int {
		counts := map[string]int{}
		tokens := dependencyJSTokens(code)
		for i, token := range tokens {
			switch token.kind {
			case js.IfToken, js.ThrowToken, js.CatchToken, js.AwaitToken, js.ReturnToken, js.SwitchToken:
				counts[token.text]++
			}
			if token.kind != js.IfToken || i+3 >= len(tokens) || tokens[i+1].kind != js.OpenParenToken {
				continue
			}
			j := i + 2
			if tokens[j].kind == js.NotToken {
				j++
			}
			if j+1 < len(tokens) && js.IsIdentifier(tokens[j].kind) && tokens[j+1].kind == js.CloseParenToken {
				counts["if:"+tokens[i+2].text+":"+tokens[j].text]++
			}
		}
		return counts
	}
	local := guards(b.local)
	for key, count := range guards(b.remote) {
		if local[key] < count {
			return false
		}
	}
	return true
}
