package publisher

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"

	"github.com/launcher-sidecar/internal/store"
)

// Local artifacts are a separate consumer of captured outputs. They do not
// enter the GitHub delivery vault or acquire any publication authority.
type LocalBuildArtifact struct {
	ID        string `json:"id"`
	TargetID  string `json:"targetId"`
	Name      string `json:"name"`
	SizeBytes int64  `json:"sizeBytes"`
	SHA256    string `json:"sha256"`
	Available bool   `json:"available"`
	Error     string `json:"error,omitempty"`
}

type localArtifactFile struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	SizeBytes int64  `json:"sizeBytes"`
	SHA256    string `json:"sha256"`
}

type localArtifactManifest struct {
	SchemaVersion int                 `json:"schemaVersion"`
	RunID         string              `json:"runId"`
	AppID         string              `json:"appId"`
	TargetID      string              `json:"targetId"`
	Files         []localArtifactFile `json:"files"`
}

func localArtifactID(runID, targetID, name string) string {
	sum := sha256.Sum256([]byte(runID + "\x00" + targetID + "\x00" + name))
	return hex.EncodeToString(sum[:])
}

// The caller supplies a run copy whose RepoRoot is the build snapshot. This
// captures final bytes only after project verification. The directory is owned
// exclusively; the immutable DB manifest makes it visible only after every
// file is flushed, closed and verified. Identical completion repairs a lost DB
// insert without replacing sealed bytes. Failed partial directories remain
// invisible and are retained for diagnosis rather than guessed safe to erase.
func (s *Service) sealLocalBuildArtifacts(ctx context.Context, run *store.ReleaseRun, target planTarget, workingDir string) (resultErr error) {
	defer func() {
		var typed *Error
		if resultErr != nil && !errors.As(resultErr, &typed) && !errors.Is(resultErr, context.Canceled) && !errors.Is(resultErr, context.DeadlineExceeded) {
			resultErr = &Error{Code: "local_artifact_save_failed", Message: "保存产物失败：" + redact(resultErr.Error())}
		}
	}()
	if err := ctx.Err(); err != nil {
		return err
	}
	authoritative, plan, err := s.localArtifactRun(run.ID)
	if err != nil {
		return err
	}
	if authoritative.AppID != run.AppID || !localArtifactTargetBelongs(plan, target.ID) {
		return &Error{Code: "local_artifact_identity_invalid", Message: "产物不属于此任务的本地构建目标"}
	}
	if err := s.captureTargetArtifacts(ctx, run, target, workingDir); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	artifacts, err := s.store.ReleaseArtifacts(run.ID)
	if err != nil {
		return err
	}
	manifest, sources, err := localArtifactPlan(run, target, artifacts)
	if err != nil {
		return err
	}
	dir, err := s.localArtifactTargetDirectory(run.ID, target.ID)
	if err != nil {
		return err
	}
	if err := ensureLocalDirectory(s.store.ReleaseDataDir(), filepath.Join("local-builds", run.ID)); err != nil {
		return err
	}
	lease, err := lockLocalArtifactVault(s.store.ReleaseDataDir(), run.ID)
	if err != nil {
		return err
	}
	defer lease.release()
	raw, err := json.Marshal(manifest)
	if err != nil {
		return err
	}
	if err := s.writeLocalArtifactDirectory(ctx, authoritative, plan, run, dir, target.ID, raw, manifest.Files, sources, lease); err != nil {
		return err
	}
	if err := lease.verifyAndHoldManifest(dir, raw); err != nil {
		return err
	}
	if err := lease.verifyAndHoldFiles(ctx, dir, manifest); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := s.store.SealLocalBuildArtifacts(run.ID, target.ID, raw); err == nil {
		return nil
	}
	// One bounded metadata retry repairs a transient DB failure. The first DB
	// insert is the API visibility commit; all files already passed verification.
	// Never rerun commands, recopy partial bytes or replace the saved directory.
	if err := lease.verifyAndHoldFiles(ctx, dir, manifest); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return s.store.SealLocalBuildArtifacts(run.ID, target.ID, raw)
}

// Normal saving and interrupted-build recovery must derive the exact same
// ordered manifest. Neither uses a directory listing as proof of completion.
func localArtifactPlan(run *store.ReleaseRun, target planTarget, artifacts []*store.ReleaseArtifact) (localArtifactManifest, []string, error) {
	manifest := localArtifactManifest{SchemaVersion: 1, RunID: run.ID, AppID: run.AppID, TargetID: target.ID, Files: []localArtifactFile{}}
	matches, err := matchedArtifacts(run, target, artifacts)
	if err != nil {
		return manifest, nil, err
	}
	if len(matches) == 0 || len(matches) > 2000 {
		return manifest, nil, &Error{Code: "local_artifacts_missing", Message: "没有找到可保存的最终产物，请检查产物配置"}
	}
	sources := make([]string, 0, len(matches))
	names := map[string]bool{}
	for _, match := range matches {
		name, file := match.name, match.file
		if !validLocalArtifactName(name) || file.SizeBytes <= 0 || !validLocalDigest(file.SHA256) {
			return manifest, nil, errors.New("产物必须是目标目录内的非空普通文件")
		}
		key := strings.ToLower(name)
		if names[key] {
			return manifest, nil, errors.New("产物名称冲突：" + name)
		}
		names[key] = true
		manifest.Files = append(manifest.Files, localArtifactFile{ID: localArtifactID(run.ID, target.ID, name), Name: name, SizeBytes: file.SizeBytes, SHA256: file.SHA256})
		sources = append(sources, file.Path)
	}
	return manifest, sources, nil
}
