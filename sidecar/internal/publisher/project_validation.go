package publisher

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/launcher-sidecar/internal/releaseconfig"
)

// The validation plan belongs to the private candidate. No command or local
// fixture path is taken from a confirmation request or a model response.
type mergeValidation struct {
	profiles []releaseconfig.CheckProfile
	samples  map[string]string
	python   []string
}

const (
	projectPrepare = "rundock:merge-dependencies"
	projectBuild   = "rundock:merge-compile"
	projectTest    = "rundock:merge-test"
)

func (v *mergeValidation) review(res *ReleaseResolution) *MergeReview {
	r := &MergeReview{Files: res.Conflicts, AIBlocks: res.AIBlocks, RuleBlocks: res.RuleBlocks, Samples: slices.Sorted(maps.Keys(v.samples)), Python: v.python}
	for _, p := range v.profiles {
		r.Commands = append(r.Commands, p.Command)
	}
	return r
}

func projectMergeTarget(cfg *releaseconfig.Config, req CandidateRequest) (releaseconfig.Target, bool) {
	var selected, local releaseconfig.Target
	if cfg == nil || cfg.Source != releaseconfig.SourceFile || len(req.SelectedTargets) != 1 {
		return local, false
	}
	for _, target := range cfg.Targets {
		if target.ID == req.SelectedTargets[0].TargetID {
			selected = target
		}
	}
	if !selected.Enabled || selected.Kind == "extension" || selected.VersionGroup == "" {
		return local, false
	}
	for _, target := range cfg.Targets {
		if !target.Enabled || target.Kind != selected.Kind || target.VersionGroup != selected.VersionGroup ||
			path.Clean(target.WorkingDir) != path.Clean(selected.WorkingDir) || target.Runner.Type != "local" || !osAllowed(target.Runner.OS) {
			continue
		}
		if target.ID == selected.ID {
			return target, true
		}
		if local.ID != "" {
			return local, false
		}
		local = target
	}
	return local, local.ID != ""
}

var (
	testPath       = regexp.MustCompile(`^(?:[a-zA-Z0-9_][a-zA-Z0-9_.-]*/)*[a-zA-Z0-9_*][a-zA-Z0-9_.*-]*\.(test|spec)\.[cm]?[jt]sx?$`)
	suiteName      = regexp.MustCompile(`^test:[a-zA-Z0-9_-]+$`)
	nodeBuild      = regexp.MustCompile(`^node scripts/build(?:-[A-Za-z0-9_-]+)?\.[cm]?js$`)
	webBuild       = regexp.MustCompile(`^(?:(?:vue-tsc|tsc)(?: --noEmit| -b)? && )?(?:vite|vinext|next) build$|^tsc(?: -b)?$`)
	typeCheck      = regexp.MustCompile(`^(?:vue-tsc|tsc) --noEmit$|^eslint (?:\.|src)(?: --max-warnings 0)?$`)
	validateScript = regexp.MustCompile(`(?i)^powershell(?:\.exe)? -NoProfile (?:-ExecutionPolicy Bypass )?-File (scripts/[a-z0-9_-]+\.ps1)(?: -TagName v?\$\{VERSION\})? -ValidateOnly$`)
)

var mergeTestFile = regexp.MustCompile(`(?i)(?:^|/)(?:tests?|__tests__|specs?)/|(?:^|/)test[^/]*\.py$|_test\.(?:go|py)$|\.(?:test|spec)\.[cm]?[jt]sx?$`)

// A clean Git deletion on either side can silently reduce test coverage even
// when the only reported conflict is in application code. Check both inputs
// and the original local commit, including renames and staged deletions.
func verifyMergeTestFiles(ctx context.Context, cand *releaseCandidate, dir, merged string, inputs ...string) error {
	dir = path.Clean(dir)
	for _, ref := range inputs {
		deleted, err := isolatedGit(ctx, cand, "diff-tree", "-r", "--no-commit-id", "--name-only", "-z", "--no-renames",
			"--no-ext-diff", "--no-textconv", "--diff-filter=D", ref, merged, "--")
		if err != nil {
			return syncStale()
		}
		for _, file := range strings.Split(deleted, "\x00") {
			if (dir == "." || strings.HasPrefix(file, dir+"/")) && mergeTestFile.MatchString(file) {
				return conflictIssue([]string{file}, "合并后有测试文件被移除或改名，无法确认原有测试仍会执行。")
			}
		}
	}
	return nil
}

func sameCheckScript(cand *releaseCandidate, rel string) bool {
	local, ok := readMergeSource(cand.RepoRoot, rel)
	candidate, found := readMergeSource(cand.Work, rel)
	return ok && found && local == candidate
}

// A configured check can itself contain a publish command or a shell chain.
// Keep unknown commands out of a conflict preview instead of guessing their
// purpose or silently omitting a project's required checks.
func supportedMergeCheck(cand *releaseCandidate, p releaseconfig.CheckProfile, dir, kind string, scripts map[string]string) bool {
	if path.Clean(p.WorkingDir) != dir {
		return false
	}
	switch kind {
	case "go":
		return p.Command == "go vet ./..." || p.Command == "go test ./..." || p.Command == "go test -mod=readonly ./..."
	case "python":
		return p.Command == "python -m compileall -q ." || p.Command == "python -m unittest discover -s tests"
	case "node":
		if match := validateScript.FindStringSubmatch(p.Command); match != nil {
			return strings.HasPrefix(p.ID, "target:") && sameCheckScript(cand, path.Join(dir, match[1]))
		}
		name, ok := strings.CutPrefix(p.Command, "npm run ")
		if !ok || scripts["pre"+name] != "" || scripts["post"+name] != "" {
			return false
		}
		switch name {
		case "type-check", "typecheck", "check", "lint":
			return typeCheck.MatchString(scripts[name])
		}
	}
	return false
}

// Preserve the project's test files and runner. Running one file at a time
// avoids starving tests with real time budgets on machines with many cores.
func isolatedNodeTests(scripts map[string]string, name string) (string, bool) {
	args := strings.Fields(scripts[name])
	if len(args) < 3 || args[1] != "--test" || scripts["pre"+name] != "" || scripts["post"+name] != "" {
		return "", false
	}
	runner := "node"
	switch args[0] {
	case "tsx":
		runner += " --import tsx"
	case "node":
	default:
		return "", false
	}
	for _, pattern := range args[2:] {
		if !testPath.MatchString(pattern) {
			return "", false
		}
	}
	return runner + " --test --test-concurrency=1 " + strings.Join(args[2:], " "), true
}

func planMergeValidation(ctx context.Context, cand *releaseCandidate, pf *Preflight, req CandidateRequest, target releaseconfig.Target, files []string) (*mergeValidation, error) {
	dir := path.Clean(target.WorkingDir)
	v := &mergeValidation{}
	unsupported := conflictIssue(files, "缺少可核验的本机测试或构建。请在项目中配置检查，不会自动执行发布或安装包脚本。")
	profiles := candidateCheckProfiles(req, pf, pf.config)
	planned := plannedCheckResults(profiles, frozenTargetKinds(pf.config, req.SelectedTargets))
	seen := map[string]bool{}
	applicable := make([]releaseconfig.CheckProfile, 0, len(profiles))
	for i, p := range profiles {
		if strings.HasPrefix(p.ID, "rundock:merge-") || seen[p.ID] {
			return nil, unsupported
		}
		seen[p.ID] = true
		if planned[i].Status == CheckUnverified {
			return nil, unsupported
		}
		if planned[i].Status != CheckSkipped {
			applicable = append(applicable, p)
		}
	}
	add := func(id, name, command string) {
		v.profiles = append(v.profiles, releaseconfig.CheckProfile{ID: id, Name: name, Command: command, Required: true, WorkingDir: dir, OS: target.Runner.OS, TimeoutSeconds: 600})
	}
	kind := "node"
	for i, file := range files {
		current := "node"
		switch path.Ext(file) {
		case ".py":
			current = "python"
		case ".go":
			current = "go"
		}
		if i > 0 && current != kind {
			return nil, unsupported
		}
		kind = current
	}
	has := func(file string) bool { return cand.FileModes[path.Join(dir, file)] == "100644" }
	var scripts map[string]string
	switch kind {
	case "go":
		if !has("go.mod") {
			return nil, unsupported
		}
		add(projectBuild, "Go 构建", "go build -mod=readonly ./...")
		add(projectTest, "Go 测试", "go test -mod=readonly -count=1 -json ./...")
	case "python":
		if !has("pyproject.toml") && !has("requirements.txt") {
			return nil, unsupported
		}
		add(projectBuild, "Python 编译", "python -m compileall -q .")
		add(projectTest, "Python 测试", "python -m unittest discover -s tests")
	case "node":
		if !has("package.json") || !has("package-lock.json") || cand.FileModes[path.Join(dir, ".npmrc")] != "" {
			return nil, unsupported
		}
		content, ok := readMergeSource(cand.Work, path.Join(dir, "package.json"))
		var pkg struct {
			Scripts map[string]string `json:"scripts"`
		}
		if !ok || json.Unmarshal([]byte(content), &pkg) != nil {
			return nil, unsupported
		}
		// Only scripts already present in the trusted local checkout qualify.
		// Never turn a cleanly merged change to npm scripts into an invocation.
		trusted, ok := readMergeSource(cand.RepoRoot, path.Join(dir, "package.json"))
		var original struct {
			Scripts map[string]string `json:"scripts"`
		}
		if !ok || json.Unmarshal([]byte(trusted), &original) != nil || !maps.Equal(original.Scripts, pkg.Scripts) {
			return nil, unsupported
		}
		scripts = pkg.Scripts
		add(projectPrepare, "按锁文件准备依赖", "npm ci --ignore-scripts --no-audit --no-fund --prefer-offline")
		build := target.Steps.Build
		if !nodeBuild.MatchString(build) {
			if pkg.Scripts["prebuild"] != "" || pkg.Scripts["postbuild"] != "" {
				return nil, unsupported
			}
			build = pkg.Scripts["build"]
		}
		switch {
		case nodeBuild.MatchString(build):
			script := path.Join(dir, strings.TrimPrefix(build, "node "))
			if !sameCheckScript(cand, script) {
				return nil, unsupported
			}
		case webBuild.MatchString(build):
			build = "npm run build"
		default:
			return nil, unsupported
		}
		add(projectBuild, "项目构建", build)
		keys := []string{"test"}
		if pkg.Scripts["test"] == "" {
			keys = nil
			for _, name := range slices.Sorted(maps.Keys(pkg.Scripts)) {
				if suiteName.MatchString(name) {
					keys = append(keys, name)
				}
			}
		}
		if len(keys) == 0 || len(keys) > 12 {
			return nil, unsupported
		}
		for _, name := range keys {
			command, ok := isolatedNodeTests(pkg.Scripts, name)
			if !ok {
				return nil, unsupported
			}
			add(projectTest+":"+name, "项目测试 · "+name, command)
		}
		if err := v.discoverTestInputs(ctx, cand, dir, pf.config.FileRules); err != nil {
			return nil, err
		}
	}
	// Preserve the user's original checks after dependency preparation, before
	// the build. They remain subject to the normal scope and version rules.
	insert := 0
	if kind == "node" {
		insert = 1
	}
	var checks []releaseconfig.CheckProfile
	for _, p := range applicable {
		// The standard test suite is already in the plan, with strict accounting.
		if kind == "node" && path.Clean(p.WorkingDir) == dir && scripts["test"] != "" &&
			(p.Command == "npm test" || p.Command == "npm run test") {
			continue
		}
		if !supportedMergeCheck(cand, p, dir, kind, scripts) {
			return nil, conflictIssue(files, "项目检查包含无法安全识别的命令，已暂停，未运行项目脚本。")
		}
		p.Required = true
		checks = append(checks, p)
	}
	v.profiles = slices.Insert(v.profiles, insert, checks...)
	return v, nil
}

func resolutionChecksPassed(res *ReleaseResolution, results []CheckResult) bool {
	if res.RuleBlocks == 0 && res.AIBlocks == 0 {
		return mergeChecksPassed(results)
	}
	needed := selectedSet(res.requiredChecks)
	if len(needed) != len(res.requiredChecks) || !needed[projectBuild] {
		return false
	}
	tested := false
	for _, result := range results {
		if !slices.Contains(res.requiredChecks, result.ID) && !strings.HasPrefix(result.ID, "rundock:merge-") {
			continue
		}
		if !needed[result.ID] || result.Status != CheckPassed || !result.Required {
			return false
		}
		delete(needed, result.ID)
		if result.ID == projectTest || strings.HasPrefix(result.ID, projectTest+":") {
			tested = true
		}
	}
	return tested && len(needed) == 0
}

var (
	pythonRan = regexp.MustCompile(`(?m)^Ran ([1-9]\d*) tests? in .*?\r?$`)
	pythonOK  = regexp.MustCompile(`(?m)^OK\r?$`)
)

type mergeCheckEnvKey struct{}

func runProjectValidation(ctx context.Context, cand *releaseCandidate, p releaseconfig.CheckProfile, command checkCommand) (status, log, reason string) {
	isNodeTest := strings.HasPrefix(p.ID, projectTest+":")
	if isNodeTest {
		cleanup, err := cand.mergeValidation.mountSamples(cand)
		if err != nil {
			return CheckUnverified, "", "本机测试样本已变更或无法隔离，请重新预览。"
		}
		defer func() {
			if cleanup() != nil {
				status, reason = CheckUnverified, "测试样本无法安全移除，已停止验证。"
			}
		}()
		env := append(slices.Clone(cand.mergeValidation.python), "PYTHONDONTWRITEBYTECODE=1", "OPENBLAS_NUM_THREADS=1", "OMP_NUM_THREADS=1")
		ctx = context.WithValue(ctx, mergeCheckEnvKey{}, env)
	} else if strings.HasPrefix(p.Command, "go ") {
		// The check environment omits LOCALAPPDATA. Share a private Go build
		// cache across the candidate's checks, outside the published tree.
		ctx = context.WithValue(ctx, mergeCheckEnvKey{}, []string{
			"GOCACHE=" + filepath.Join(cand.Dir, "go-cache"), "GOTOOLCHAIN=local",
		})
	}
	status, log, reason = command(ctx, cand.Work, p)
	if status != CheckPassed {
		if isNodeTest && status == CheckFailed {
			for _, match := range nodeSummary.FindAllStringSubmatch(log, -1) {
				if match[1] == "fail" && match[2] != "0" {
					reason = match[2] + " 项测试未通过，请查看执行日志。"
					break
				}
			}
		}
		return status, log, reason
	}
	if err := validateCandidateBytes(ctx, cand); err != nil {
		return CheckUnverified, log, "检查过程修改了候选源码，已暂停验证。"
	}
	switch {
	case isNodeTest:
		count, ok := nodeTestCount(log)
		if ok {
			return CheckPassed, log, fmt.Sprintf("%d 项测试全部通过", count)
		}
	case p.ID == projectTest && strings.HasPrefix(p.Command, "python "):
		if match := pythonRan.FindStringSubmatch(log); match != nil && pythonOK.MatchString(log) {
			return CheckPassed, log, match[1] + " 项测试全部通过"
		}
	case p.ID == projectTest && strings.HasPrefix(p.Command, "go "):
		if strings.Contains(log, "…中间构建日志过长") {
			return CheckUnverified, log, "Go 测试日志不完整，无法核对全部测试结果。"
		}
		count := 0
		for _, line := range strings.Split(log, "\n") {
			var event struct{ Action, Test string }
			if json.Unmarshal([]byte(line), &event) != nil || event.Test == "" {
				continue
			}
			if event.Action == "skip" || event.Action == "fail" {
				return CheckUnverified, log, "测试有跳过或失败。"
			}
			if event.Action == "pass" {
				count++
			}
		}
		if count > 0 {
			return CheckPassed, log, fmt.Sprintf("%d 项测试全部通过", count)
		}
	default:
		return status, log, reason
	}
	return CheckUnverified, log, "没有找到完整通过的测试结果，可能没有用例或存在跳过。"
}
