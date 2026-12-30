package publisher

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/launcher-sidecar/internal/projectpath"
	"github.com/launcher-sidecar/internal/store"
)

func (s *Service) captureTargetArtifacts(ctx context.Context, run *store.ReleaseRun, target planTarget, workingDir string) error {
	canonicalRoot, err := secureProjectPath(run.RepoRoot, ".", true)
	if err != nil {
		return err
	}
	seen := map[string]bool{}
	patterns := target.artifactPatterns()
	if len(patterns) == 0 {
		return nil
	}
	buffer := make([]byte, 64*1024)
	var captured []store.ReleaseArtifact
	for _, raw := range patterns {
		pattern := expandTargetValues(run, target, raw)
		matcher := globPattern(pattern)
		base := artifactWalkBase(workingDir, pattern)
		if _, err := os.Stat(base); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return err
		}
		baseRel, err := filepath.Rel(canonicalRoot, base)
		if err != nil || baseRel == ".." || strings.HasPrefix(baseRel, ".."+string(filepath.Separator)) {
			return errors.New("产物路径通过符号链接跳出了项目目录")
		}
		base, err = secureProjectPath(canonicalRoot, baseRel, true)
		if err != nil {
			return errors.New("产物路径无效：" + err.Error())
		}
		err = filepath.WalkDir(base, func(path string, entry fs.DirEntry, walkErr error) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			if walkErr != nil {
				return walkErr
			}
			linkInfo, linkErr := os.Lstat(path)
			if linkErr != nil {
				return linkErr
			}
			if projectpath.IsLink(linkInfo) {
				return errors.New("产物目录包含符号链接或目录联接")
			}
			entryRel, relErr := filepath.Rel(canonicalRoot, path)
			if relErr != nil || entryRel == ".." || strings.HasPrefix(entryRel, ".."+string(filepath.Separator)) {
				return errors.New("产物目录包含指向项目外部的链接")
			}
			if entry.IsDir() {
				if entry.Name() == ".git" || entry.Name() == "node_modules" {
					return filepath.SkipDir
				}
				return nil
			}
			relWorking, err := filepath.Rel(workingDir, path)
			if err != nil || !matcher.MatchString(filepath.ToSlash(relWorking)) {
				return nil
			}
			if seen[entryRel] {
				return nil
			}
			seen[entryRel] = true
			if len(seen) > 2000 {
				return errors.New("产物文件超过 2000 个，请缩小产物匹配范围")
			}
			digest, size, err := sourceDigest(ctx, path, buffer)
			if err != nil {
				return err
			}
			captured = append(captured, store.ReleaseArtifact{Path: filepath.ToSlash(entryRel), SizeBytes: size, SHA256: digest})
			return nil
		})
		if err != nil {
			return err
		}
	}
	if len(target.Artifacts) > 0 && len(captured) == 0 {
		return errors.New(target.Name + " 未找到配置中声明的构建产物")
	}
	return s.store.ReplaceTargetArtifacts(ctx, run.ID, target.ID, captured)
}

func (s *Service) verifyFrozenTargetArtifacts(ctx context.Context, run *store.ReleaseRun, target planTarget) error {
	artifacts, err := s.store.ReleaseArtifacts(run.ID)
	if err != nil {
		return err
	}
	buffer := make([]byte, 64*1024)
	found := 0
	for _, artifact := range artifacts {
		if artifact.TargetID != target.ID {
			continue
		}
		found++
		path, pathErr := secureProjectPath(run.RepoRoot, artifact.Path, false)
		if pathErr != nil {
			return fmt.Errorf("%s 不可读取", artifact.Path)
		}
		hash, size, hashErr := sourceDigest(ctx, path, buffer)
		if hashErr != nil || size != artifact.SizeBytes {
			return fmt.Errorf("%s 的大小或类型与构建完成时不一致", artifact.Path)
		}
		if !strings.EqualFold(hash, artifact.SHA256) {
			return fmt.Errorf("%s 的内容与构建完成时不一致", artifact.Path)
		}
	}
	if len(target.Artifacts) > 0 && found == 0 {
		return errors.New("缺少构建完成时记录的产物")
	}
	return nil
}

func artifactWalkBase(workingDir, pattern string) string {
	pattern = filepath.FromSlash(pattern)
	index := strings.IndexAny(pattern, "*?")
	prefix := pattern
	if index >= 0 {
		prefix = pattern[:index]
	}
	base := ""
	if strings.HasSuffix(prefix, string(filepath.Separator)) {
		base = strings.TrimSuffix(prefix, string(filepath.Separator))
	} else {
		base = filepath.Dir(prefix)
	}
	if base == "" || base == "." {
		return workingDir
	}
	return filepath.Join(workingDir, base)
}

func expandTargetValues(run *store.ReleaseRun, target planTarget, pattern string) string {
	return strings.NewReplacer("${VERSION}", run.TargetVersion, "${TAG}", run.TagName, "${COMMIT_SHA}", run.CommitSHA, "${TARGET_ID}", target.ID).Replace(pattern)
}

type artifactMatch struct {
	name string
	file *store.ReleaseArtifact
}

// Apply the same frozen path and cardinality rules for local downloads,
// delivery and recovery. Overlapping rules count independently but emit once.
func matchedArtifacts(run *store.ReleaseRun, target planTarget, artifacts []*store.ReleaseArtifact) ([]artifactMatch, error) {
	patterns := make([]string, len(target.ArtifactRules))
	for i, rule := range target.ArtifactRules {
		patterns[i] = expandTargetValues(run, target, rule.Pattern)
	}
	rules := compileArtifacts(patterns)
	counts := make([]int, len(rules))
	var matches []artifactMatch
	for _, artifact := range artifacts {
		if artifact.ReleaseRunID != run.ID || artifact.TargetID != target.ID {
			continue
		}
		if !filepath.IsLocal(artifact.Path) || artifact.Path == "." || filepath.ToSlash(filepath.Clean(artifact.Path)) != artifact.Path || strings.ContainsAny(artifact.Path, "\\:\x00") {
			return nil, errors.New("数据库捕获元数据无效")
		}
		rel, err := filepath.Rel(filepath.Clean(target.WorkingDir), filepath.FromSlash(artifact.Path))
		name := filepath.ToSlash(rel)
		if err != nil || name == "." || name == ".." || strings.HasPrefix(name, "../") {
			return nil, errors.New("数据库捕获路径不属于目标目录")
		}
		selected := len(rules) == 0
		for i, rule := range rules {
			if rule.MatchString(name) {
				counts[i]++
				selected = true
			}
		}
		if selected {
			matches = append(matches, artifactMatch{name: name, file: artifact})
		}
	}
	for i, rule := range target.ArtifactRules {
		if counts[i] < rule.Min || counts[i] > rule.Max {
			return nil, &Error{Code: "required_artifact_missing", Message: fmt.Sprintf("%s 必需产物 %s 需要 %d–%d 个，实际 %d 个", target.Name, patterns[i], rule.Min, rule.Max, counts[i])}
		}
	}
	sort.Slice(matches, func(i, j int) bool { return matches[i].file.Path < matches[j].file.Path })
	return matches, nil
}

func stepLabel(step string) string {
	return map[string]string{"check": "检查", "build": "构建", "package": "打包", "publish": "上传", "deploy": "部署"}[step]
}

func truncateTargetOutput(value string) string {
	const limit = 64 * 1024
	if len(value) <= limit {
		return value
	}
	return strings.ToValidUTF8(value[:limit/2]+"\n…中间输出过长，已省略；保留开头和末尾…\n"+value[len(value)-limit/2:], "�")
}
