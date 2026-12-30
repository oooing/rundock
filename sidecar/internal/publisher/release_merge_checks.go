package publisher

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/launcher-sidecar/internal/releaseconfig"
)

const (
	mergePrevious = "rundock:merge-previous"
	mergeCurrent  = "rundock:merge-current"
	mergeBuild    = "rundock:merge-build"
)

func mergeCheckProfiles(profiles []releaseconfig.CheckProfile, target releaseconfig.Target) ([]releaseconfig.CheckProfile, error) {
	out := make([]releaseconfig.CheckProfile, 0, len(profiles)+3)
	for _, profile := range profiles {
		if strings.HasPrefix(profile.ID, "rundock:merge-") {
			return nil, &Error{Code: "release_config_invalid", Message: "项目检查与合并验证的标识冲突，请修改检查配置。"}
		}
		if profile.ID != "target:"+target.ID {
			out = append(out, profile)
		}
	}
	for _, check := range []struct{ id, name, command, step string }{
		{mergePrevious, "原有功能测试", target.Steps.Check, "check"},
		{mergeCurrent, "当前功能测试", target.Steps.Check, "check"},
		{mergeBuild, "扩展构建与页面检查", target.Steps.Build, "build"},
	} {
		out = append(out, releaseconfig.CheckProfile{
			ID: check.id, Name: check.name, WorkingDir: target.WorkingDir, Command: check.command,
			Required: true, OS: target.Runner.OS, TimeoutSeconds: target.Timeouts[check.step],
		})
	}
	return out, nil
}

func mergeChecksPassed(results []CheckResult) bool {
	required := map[string]bool{mergePrevious: true, mergeCurrent: true, mergeBuild: true}
	for _, result := range results {
		if !strings.HasPrefix(result.ID, "rundock:merge-") {
			continue
		}
		if !required[result.ID] || !result.Required || result.Status != CheckPassed {
			return false
		}
		delete(required, result.ID)
	}
	return len(required) == 0
}

type checkCommand func(context.Context, string, releaseconfig.CheckProfile) (string, string, string)

func runCandidateProfile(ctx context.Context, cand *releaseCandidate, profile releaseconfig.CheckProfile, command checkCommand) (string, string, string) {
	if cand.mergeValidation != nil {
		return runProjectValidation(ctx, cand, profile, command)
	}
	if cand.View.Sync == nil || cand.View.Sync.Resolution == nil || len(cand.View.Sync.Resolution.Conflicts) == 0 || !strings.HasPrefix(profile.ID, "rundock:merge-") {
		return command(ctx, cand.Work, profile)
	}
	root := cand.Work
	var previous *releaseCandidate
	if profile.ID == mergePrevious {
		var err error
		previous, err = previousTestCopy(ctx, cand, profile.WorkingDir)
		if err != nil {
			return CheckUnverified, "", "无法从上一个发布标签还原完整测试集，已停止放行。"
		}
		defer previous.cleanup()
		root = previous.Work
	}
	status, log, reason := command(ctx, root, profile)
	if status != CheckPassed {
		return status, log, reason
	}
	if previous != nil && validateCandidateBytes(ctx, previous) != nil {
		return CheckUnverified, log, "原有功能测试期间源码或测试文件发生变化，请重新预览。"
	}
	if profile.ID == mergeBuild {
		if err := checkExtensionOutput(root, profile.WorkingDir); err != nil {
			return CheckFailed, log, err.Error()
		}
		return CheckPassed, log, "构建通过，清单和弹窗页面与候选文件一致，未发现重复的元素 ID。"
	}
	count, ok := nodeTestCount(log)
	if !ok {
		return CheckUnverified, log, "未能确认全部用例通过，请检查测试是否为空、跳过或取消。"
	}
	return CheckPassed, log, fmt.Sprintf("%d 项测试全部通过", count)
}

// Keep production files identical. Replace the entire tests subtree in a
// second private index so a locally deleted or weakened test cannot disappear
// from the upstream suite. No checkout, smudge filters or real index writes.
func previousTestCopy(ctx context.Context, cand *releaseCandidate, dir string) (*releaseCandidate, error) {
	scratch, err := newScratch("candidate")
	if err != nil {
		return nil, err
	}
	prev := &releaseCandidate{scratch: scratch, RepoRoot: cand.RepoRoot, GitDir: cand.GitDir,
		Dir: scratch.Dir, Index: filepath.Join(scratch.Dir, "index"), Work: filepath.Join(scratch.Dir, "tree")}
	keep := false
	defer func() {
		if !keep {
			prev.cleanup()
		}
	}()
	if err := os.Mkdir(prev.Work, 0755); err != nil {
		return nil, err
	}
	if _, err := isolatedGit(ctx, prev, "read-tree", cand.TreeHash); err != nil {
		return nil, err
	}
	if _, err := isolatedGit(ctx, prev, "--literal-pathspecs", "restore", "--staged", "--source="+cand.View.Sync.RemoteHead, "--", dir+"/tests"); err != nil {
		return nil, err
	}
	tree, err := isolatedGit(ctx, prev, "write-tree")
	if err != nil {
		return nil, err
	}
	if err := materializeTree(ctx, prev, tree); err != nil {
		return nil, err
	}
	// The normal binding check covers the main candidate, not this copy.
	// Reuse its source digests and fingerprint only the replaced test files.
	prev.TreeHash = tree
	prev.FileDigests = make(map[string]string, len(prev.FileModes))
	buffer := make([]byte, 64*1024)
	for rel := range prev.FileModes {
		digest, ok := cand.FileDigests[rel]
		if !ok || strings.HasPrefix(rel, dir+"/tests/") {
			digest, err = candidateFileDigest(ctx, prev.Work, rel, buffer, nil)
			if err != nil {
				return nil, err
			}
		}
		prev.FileDigests[rel] = digest
	}
	keep = true
	return prev, nil
}

var nodeSummary = regexp.MustCompile(`(?m)^(?:#|ℹ)\s+(tests|pass|fail|cancelled|skipped|todo) (\d+)\r?$`)

func nodeTestCount(log string) (int, bool) {
	totals := map[string]int{}
	for _, fields := range nodeSummary.FindAllStringSubmatch(log, -1) {
		n, err := strconv.Atoi(fields[2])
		if _, duplicate := totals[fields[1]]; err != nil || duplicate {
			return 0, false
		}
		totals[fields[1]] = n
	}
	count := totals["tests"]
	return count, len(totals) == 6 && count > 0 && totals["pass"] == count && totals["fail"] == 0 &&
		totals["cancelled"] == 0 && totals["skipped"] == 0 && totals["todo"] == 0
}

func checkExtensionOutput(root, dir string) error {
	fail := &Error{Code: "extension_output_invalid", Message: "扩展构建产物不完整，或清单、弹窗与候选文件不一致。"}
	source, ok := readMergeSource(root, dir+"/manifest.json")
	built, found := readMergeSource(root, dir+"/dist/manifest.json")
	var manifest struct {
		Action struct {
			Popup string `json:"default_popup"`
		} `json:"action"`
		Background struct {
			Worker string `json:"service_worker"`
		} `json:"background"`
	}
	if !ok || !found || source != built || json.Unmarshal([]byte(source), &manifest) != nil {
		return fail
	}
	popup, err := secureCandidateRel(manifest.Action.Popup)
	worker, workerErr := secureCandidateRel(manifest.Background.Worker)
	if err != nil || workerErr != nil || !isReleasePage(popup) {
		return fail
	}
	if content, ok := readMergeSource(root, dir+"/dist/"+worker); !ok || strings.TrimSpace(content) == "" {
		return fail
	}
	if err := validateReleasePage(root, dir+"/dist/"+popup); err != nil {
		return err
	}
	expected, ok := readMergeSource(root, dir+"/"+popup)
	actual, found := readMergeSource(root, dir+"/dist/"+popup)
	if !ok || !found || expected != actual {
		return fail
	}
	return nil
}
