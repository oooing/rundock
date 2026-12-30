package publisher

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"go/parser"
	"go/token"
	"os"
	"path"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/launcher-sidecar/internal/releaseconfig"
	"github.com/tdewolff/parse/v2"
	"github.com/tdewolff/parse/v2/js"
)

// Only the review fingerprint is accepted back from the UI. Recompute the plan
// from the frozen trees before executing any project code or loading a model.
type MergeReview struct {
	Fingerprint   string   `json:"fingerprint"`
	Files         []string `json:"files"`
	Commands      []string `json:"commands"`
	Samples       []string `json:"samples"`
	Python        []string `json:"python"`
	AIBlocks      int      `json:"aiBlocks"`
	RuleBlocks    int      `json:"ruleBlocks"`
	DownloadBytes int64    `json:"downloadBytes"`
}

type mergeChoice struct {
	Base   string `json:"base"`
	Local  string `json:"local"`
	Remote string `json:"remote"`
	First  string `json:"A"`
	Second string `json:"B,omitempty"`
}

type projectConflict struct {
	path   string
	body   string
	blocks []mergeChoice
}

func resolveProjectConflicts(ctx context.Context, cand *releaseCandidate, pf *Preflight, req CandidateRequest, plan *ReleaseSync, local, tree string, paths []string) (*ReleaseResolution, error) {
	if len(paths) > 32 || req.Intent != IntentFormal || !req.SmartSync {
		return nil, conflictIssue(paths, "本次冲突超出单次自动合并范围。")
	}
	target, ok := projectMergeTarget(pf.config, req)
	if !ok {
		return nil, conflictIssue(paths, "请选择一个已配置本机验证的发布目标。")
	}
	res := &ReleaseResolution{Conflicts: slices.Clone(paths)}
	files := make([]projectConflict, 0, len(paths))
	for _, rel := range paths {
		if !mergeSourceAllowed(rel, target.WorkingDir, pf.config.FileRules) || cand.FileModes[rel] != "100644" {
			return nil, conflictIssue(paths, "涉及目标外文件、测试、配置或受保护文件，无法自动取舍。")
		}
		body, read := readMergeSource(cand.Work, rel)
		if !read || len(scanSensitiveFile(rel, []byte(body))) != 0 {
			return nil, conflictIssue(paths, "发现不可读或可能含私密信息的文件，已停止合并。")
		}
		body = splitLineEndingConflict(ctx, cand, plan, local, rel, body)
		file := projectConflict{path: rel, body: body}
		view := &BranchSyncView{}
		_, err := resolveTextBlocks(rel, body, local, plan.RemoteHead, view, func(item *SyncBlock, block conflictText) string {
			if res.RuleBlocks+res.AIBlocks >= 64 {
				return ""
			}
			choice := mergeChoice{First: mergeByRule(item, block, body)}
			if choice.First != "" {
				res.RuleBlocks++
			} else {
				choice = proposeCombinedEdits(rel, block)
				if choice.First == "" || res.AIBlocks >= 8 {
					return ""
				}
				item.Resolution = "review"
				res.AIBlocks++
			}
			file.blocks = append(file.blocks, choice)
			return choice.First
		})
		if err != nil || unresolved(view.Conflicts) {
			return nil, conflictIssue(paths, "双方修改了同一处含义，或无法证明两边的改动都能保留。")
		}
		files = append(files, file)
	}
	if err := verifyMergeTestFiles(ctx, cand, target.WorkingDir, tree, local, plan.LocalHead, plan.RemoteHead); err != nil {
		return nil, err
	}
	validation, err := planMergeValidation(ctx, cand, pf, req, target, paths)
	if err != nil {
		return nil, err
	}
	if req.SkipChecks {
		return nil, &Error{Code: "release_sync_checks_required", Message: "合并冲突需要运行项目测试和构建。请开启检查并重新预览。"}
	}
	review := validation.review(res)
	if res.AIBlocks > 0 {
		if !localModelSupported() {
			return nil, conflictIssue(paths, "该冲突需要本机 AI，当前仅支持 Windows x64。")
		}
		review.DownloadBytes = missingModelBytes(cand.modelCache)
	}
	// Confirm again if an already cached model disappears before the retry.
	// Bind the actual script commands, sample bytes, both sides and the target.
	reqForReview := req
	reqForReview.MergeApproval = ""
	input, err := json.Marshal([]any{cand.AppID, cand.RepoRoot, plan, local, tree,
		candidateBinding(reqForReview, pf, pf.config), validation.profiles,
		validation.samples, validation.python, res, review.DownloadBytes})
	if err != nil {
		return nil, syncStale()
	}
	review.Fingerprint = fmt.Sprintf("%x", sha256.Sum256(input))
	if req.MergeApproval != review.Fingerprint {
		return nil, &Error{Code: "release_sync_merge_review", Message: "可在临时副本中尝试合并。请确认本次要运行的项目检查。", MergeReview: review}
	}
	if res.AIBlocks > 0 {
		model, err := prepareLocalModel(ctx, cand, review.DownloadBytes)
		if err != nil {
			return nil, err
		}
		defer model.close()
		for i := range files {
			for j, option := range files[i].blocks {
				if option.Local == "" {
					continue
				}
				selected, err := model.choose(ctx, option)
				if err != nil {
					return nil, err
				}
				files[i].blocks[j].First = selected
			}
		}
	}
	for _, file := range files {
		index := 0
		merged, err := resolveTextBlocks(file.path, file.body, local, plan.RemoteHead, &BranchSyncView{}, func(_ *SyncBlock, _ conflictText) string {
			index++
			return file.blocks[index-1].First
		})
		if err != nil || index != len(file.blocks) || !validMergedSource(file.path, merged) {
			return nil, conflictIssue(paths, "合并后仍有冲突标记、重复元素或语法问题。")
		}
		dst, err := secureProjectPath(cand.Work, file.path, false)
		if err != nil || os.WriteFile(dst, []byte(merged), 0644) != nil || stageCandidateBlob(ctx, cand, file.path) != nil {
			return nil, syncStale()
		}
	}
	cand.mergeValidation = validation
	for _, p := range validation.profiles {
		res.requiredChecks = append(res.requiredChecks, p.ID)
	}
	return res, nil
}

var protectedSource = regexp.MustCompile(`(?i)(^|/)(\.|tests?/|__tests__/|spec/|scripts?/|dist/|out/|generated/|build/|vendor/|node_modules/|migrations?/|fixtures?/)|([._-](test|spec|config|min|generated)\.|^test_|/test_)|(^|/)(auth|credential|secret|password|security|permission|payment|billing|deploy|release|install|setup|token|login)[./_-]`)

func mergeSourceAllowed(rel, dir string, rules []releaseconfig.FileRule) bool {
	if clean, err := secureCandidateRel(rel); err != nil || clean != rel || path.Clean(rel) != rel || protectedSource.MatchString(rel) ||
		strings.ContainsAny(rel, "\\\r\n\t") || (dir != "." && dir != "" && !strings.HasPrefix(rel, dir+"/")) {
		return false
	}
	for _, rule := range rules {
		if rule.Kind != releaseconfig.RuleRecommend && matchFileRule(rule.Pattern, rel) {
			return false
		}
	}
	switch path.Ext(rel) {
	case ".js", ".mjs", ".ts", ".tsx", ".jsx", ".vue", ".css", ".html", ".go", ".py":
		return true
	}
	return false
}

var (
	primitive       = regexp.MustCompile(`^(?:export )?(?:const|let) ([A-Za-z_]\w*)(?:: (?:boolean|string|number))? = (?:true|false|null|-?[0-9]+|'[\w ./-]*'|"[\w ./-]*");?$`)
	goPrimitive     = regexp.MustCompile(`^const ([A-Za-z_]\w*) = (?:true|false|-?[0-9]+|"[\w ./-]*")$`)
	pythonPrimitive = regexp.MustCompile(`^([A-Z_]\w*) = (?:True|False|None|-?[0-9]+|'[\w ./-]*'|"[\w ./-]*")$`)
)

func mergeByRule(item *SyncBlock, b conflictText, body string) string {
	ext := path.Ext(item.Path)
	kind := primitive
	switch ext {
	case ".go":
		kind = goPrimitive
	case ".py":
		kind = pythonPrimitive
	case ".js", ".mjs", ".ts", ".tsx", ".jsx":
		if merged := mergeLiteralObject(b); merged != "" {
			item.Resolution = "properties"
			return merged
		}
	default:
		return combineIndependentChanges(item, b, body, false)
	}
	if merged := mergeDeclarations(kind, b, body); merged != "" {
		item.Resolution = "declarations"
		return merged
	}
	return combineIndependentChanges(item, b, body, false)
}

func validMergedSource(rel, body string) bool {
	if body == "" || !utf8.ValidString(body) || strings.Contains(body, "<<<<<<<") || strings.Contains(body, ">>>>>>>") ||
		strings.Contains(body, "|||||||") || strings.Contains(body, "\n=======\n") || len(scanSensitiveFile(rel, []byte(body))) > 0 {
		return false
	}
	switch path.Ext(rel) {
	case ".js", ".mjs":
		_, err := js.Parse(parse.NewInputString(body), js.Options{})
		return err == nil
	case ".go":
		_, err := parser.ParseFile(token.NewFileSet(), rel, body, parser.AllErrors)
		return err == nil
	case ".html":
		return uniqueHTMLIDs(body, false)
	}
	return true
}
