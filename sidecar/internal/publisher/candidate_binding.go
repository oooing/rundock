package publisher

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"sort"
	"strings"
	"sync"

	"github.com/launcher-sidecar/internal/releaseconfig"
)

func normalizeCandidateRequest(req CandidateRequest, pf *Preflight) CandidateRequest {
	if req.Intent == "" {
		req.Intent = IntentFormal
	}
	if req.VersionMode == "" {
		req.VersionMode = pf.Profile.VersionMode
	}
	if req.CreateTag == nil {
		req.CreateTag = boolPtr(pf.Profile.CreateTag)
	}
	if req.PushRemote == nil {
		req.PushRemote = boolPtr(pf.Profile.SyncPolicy != "local" && githubRepository(pf.RemoteURL) != "")
	}
	if req.Intent == IntentSaveProgress {
		req.VersionMode = VersionModeUnchanged
		req.CreateTag = boolPtr(false)
		req.BuildMode = BuildModeNone
		req.SelectedTargets = nil
		req.TargetVersion = ""
		req.Versions = nil
	}
	if len(req.SelectedTargets) == 0 && req.BuildMode == "" {
		req.BuildMode = BuildModeNone
	}
	req.SelectedPaths = append([]string{}, req.SelectedPaths...)
	req.Versions = append([]ReleaseVersionInput(nil), req.Versions...)
	sort.Strings(req.SelectedPaths)
	return req
}

func candidateRequestFromCreate(req CreateRequest, intent string) CandidateRequest {
	return CandidateRequest{Intent: intent, SmartSync: req.SmartSync, SkipChecks: req.SkipChecks, StatusFingerprint: req.StatusFingerprint,
		SelectedPaths: req.SelectedPaths, ManualDecisions: req.ManualDecisions,
		SensitiveExceptions: req.SensitiveExceptions, TargetVersion: req.TargetVersion,
		Versions: req.Versions, VersionMode: req.VersionMode, CreateTag: req.CreateTag,
		PushRemote: req.PushRemote, BuildMode: req.BuildMode, SelectedTargets: req.SelectedTargets}
}

// Bind the original development state as well as the plan. A newly refreshed
// status fingerprint must never make an older checked candidate current again.
func candidateBinding(req CandidateRequest, pf *Preflight, cfg *releaseconfig.Config) string {
	req = normalizeCandidateRequest(req, pf)
	req.StatusFingerprint = pf.StatusFingerprint
	data, _ := json.Marshal(struct {
		Request                       CandidateRequest
		Branch, RemoteName, RemoteURL string
		LegacyCheck                   string
		Rules                         []releaseconfig.FileRule
		Checks                        []releaseconfig.CheckProfile
		Targets                       []releaseconfig.Target
		Groups                        []releaseconfig.VersionGroup
		Automation                    *releaseconfig.Automation
	}{req, pf.Branch, pf.RemoteName, pf.RemoteURL, pf.Profile.PreReleaseCommand, cfg.FileRules, cfg.CheckProfiles, cfg.Targets, cfg.VersionGroups, cfg.Automation})
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func (s *Service) validateCandidateBinding(ctx context.Context, cand *releaseCandidate, req CandidateRequest) error {
	_, _, err := s.candidateBindingState(ctx, cand, req)
	return err
}

func (s *Service) candidateBindingState(ctx context.Context, cand *releaseCandidate, req CandidateRequest) (*Preflight, *releaseconfig.Config, error) {
	pf, err := s.PreflightLocal(ctx, cand.AppID)
	if err != nil {
		return nil, nil, err
	}
	cfg := pf.config
	if cfg == nil || !samePath(cfg.RepoRoot, cand.RepoRoot) || pf.HeadSHA != cand.HeadSHA || candidateBinding(req, pf, cfg) != cand.Binding {
		return nil, nil, &Error{Code: "candidate_stale", Message: "文件内容、选择、版本或发布配置已变化，请重新检查候选版本"}
	}
	return pf, cfg, validateCandidateBytes(ctx, cand)
}

// candidateScan exists only while preparing the view. A long-lived candidate
// retains the immutable digests, not the text or binary contents.
type candidateScan struct {
	paths    []string
	content  map[string]string
	findings []SensitiveFinding
	imports  map[string][]string
}

func scanCandidate(ctx context.Context, cand *releaseCandidate, selected map[string]bool, skip bool) (*candidateScan, error) {
	files, err := listCandidateFiles(ctx, cand.Work)
	if err != nil {
		return nil, err
	}
	scan := &candidateScan{paths: files, content: make(map[string]string, len(files)), findings: []SensitiveFinding{}, imports: map[string][]string{}}
	cand.FileDigests = make(map[string]string, len(files))
	buffer := make([]byte, 64*1024)
	for _, rel := range files {
		digest, err := candidateFileDigest(ctx, cand.Work, rel, buffer, func(reader io.Reader) error {
			plain := sha256.New()
			stream := io.TeeReader(reader, plain)
			header := buffer[:2048]
			n, err := io.ReadFull(stream, header)
			if err != nil && err != io.ErrUnexpectedEOF && err != io.EOF {
				return err
			}
			if isLFSPointer(header[:n]) {
				return &Error{Code: "lfs_unsupported", Message: "候选版本暂不支持 Git LFS 文件：" + rel}
			}
			if skip || looksBinary(header[:n]) {
				if _, err := io.CopyBuffer(io.Discard, stream, buffer); err != nil {
					return err
				}
				if selected[rel] {
					scan.imports[rel] = nil
				}
			} else {
				var content bytes.Buffer
				content.Write(header[:n])
				if _, err := content.ReadFrom(stream); err != nil {
					return err
				}
				scan.findings = append(scan.findings, scanSensitiveFile(rel, content.Bytes())...)
				if selected[rel] {
					scan.imports[rel] = localImportSpecs(rel, content.String())
				}
			}
			scan.content[rel] = hex.EncodeToString(plain.Sum(nil))
			return nil
		})
		if err != nil {
			return nil, err
		}
		cand.FileDigests[rel] = digest
	}
	return scan, nil
}

// Capture exactly the same mode + NUL + contents digest on initial inspection
// and on subsequent independent validation of the accepted snapshot.
func candidateFileDigest(ctx context.Context, root, rel string, buffer []byte, inspect func(io.Reader) error) (string, error) {
	path, err := secureProjectPath(root, rel, false)
	if err != nil {
		return "", &Error{Code: "candidate_stale", Message: "候选源码已消失或路径无效"}
	}
	hash := sha256.New()
	err = readStableSource(ctx, path, func(file *os.File, info os.FileInfo) error {
		io.WriteString(hash, info.Mode().String()+"\x00")
		if inspect == nil {
			return streamSource(ctx, hash, file, info.Size(), buffer)
		}
		reader := &io.LimitedReader{R: contextHashReader{ctx, file}, N: info.Size()}
		if err := inspect(io.TeeReader(reader, hash)); err != nil {
			return err
		}
		if reader.N != 0 {
			return io.ErrUnexpectedEOF
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

func validateCandidateBytes(ctx context.Context, cand *releaseCandidate) error {
	if err := verifyCandidateFiles(ctx, cand); err != nil {
		return err
	}

	// New build/test outputs are not in the immutable index and cannot be committed.
	// Changes to existing candidate files always invalidate the check, including locks.
	tree, err := isolatedGit(ctx, cand, "write-tree")
	if err != nil || strings.TrimSpace(tree) != cand.TreeHash {
		return &Error{Code: "candidate_stale", Message: "候选索引已变化，请重新检查"}
	}
	return nil
}

// Re-read every file after each check, including build steps. Bound the
// number of open files even when a project contains thousands of assets.
func verifyCandidateFiles(ctx context.Context, cand *releaseCandidate) error {
	files := make([]string, 0, len(cand.FileDigests))
	for rel := range cand.FileDigests {
		files = append(files, rel)
	}
	if len(files) < 128 {
		return verifyFileBatch(ctx, cand, files)
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var wg sync.WaitGroup
	var once sync.Once
	var first error
	batchSize := (len(files) + 3) / 4
	for i := 0; i < len(files); i += batchSize {
		batch := files[i:min(i+batchSize, len(files))]
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := verifyFileBatch(ctx, cand, batch); err != nil {
				once.Do(func() {
					first = err
					cancel()
				})
			}
		}()
	}
	wg.Wait()
	return first
}

func verifyFileBatch(ctx context.Context, cand *releaseCandidate, files []string) error {
	buffer := make([]byte, 64*1024)
	for _, rel := range files {
		if err := ctx.Err(); err != nil {
			return err
		}
		digest, err := candidateFileDigest(ctx, cand.Work, rel, buffer, nil)
		if err != nil {
			return err
		}
		if digest != cand.FileDigests[rel] {
			return &Error{Code: "candidate_stale", Message: "候选源码已变化，必须重新创建候选"}
		}
	}

	return nil
}
