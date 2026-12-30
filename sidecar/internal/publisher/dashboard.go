package publisher

import (
	"context"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/launcher-sidecar/internal/releaseconfig"
	"github.com/launcher-sidecar/internal/store"
)

// CardGit is advisory only. No check, release or synchronization decision
// accepts these values. Each request re-reads the worktree.
type CardGit struct {
	RemoteURL       string            `json:"remoteUrl"`
	DirtyCount      int               `json:"dirtyCount"`
	LatestTag       string            `json:"latestTag"`
	CurrentVersions map[string]string `json:"currentVersions,omitempty"`
}

type cardWorktree struct {
	root     string
	profiles []*store.ReleaseProfile
}

// Treat .git files (linked worktrees or submodules) as boundaries too. Do
// not walk through inaccessible paths or merge worktrees sharing a Git dir.
func cardRoot(cwd string) string {
	if cwd == "" {
		return ""
	}
	dir := canonicalRepositoryPath(cwd)
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		return ""
	}
	for {
		_, err := os.Lstat(filepath.Join(dir, ".git"))
		if err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if !os.IsNotExist(err) || dir == parent {
			return ""
		}
		dir = parent
	}
}

// DashboardGit groups the requested cards by checkout. A single slow repo
// must not delay results from other repos. Only this goroutine calls emit.
func (s *Service) DashboardGit(ctx context.Context, ids []string, emit func(map[string]CardGit) error) error {
	apps, err := s.store.ListApps()
	if err != nil {
		return err
	}
	profiles, err := s.store.ListReleaseProfiles()
	if err != nil {
		return err
	}
	requested := make(map[string]*store.ReleaseProfile, len(ids))
	for _, id := range ids {
		requested[id] = store.DefaultReleaseProfile(id)
	}
	for _, p := range profiles {
		if requested[p.AppID] != nil {
			requested[p.AppID] = p
		}
	}

	trees := map[string]*cardWorktree{}
	var ordered []*cardWorktree
	for _, app := range apps {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		profile := requested[app.ID]
		if profile == nil {
			continue
		}
		root := cardRoot(app.Cwd)
		if root == "" {
			continue
		}
		key := gitPathKey(root)
		if trees[key] == nil {
			trees[key] = &cardWorktree{root: root}
			ordered = append(ordered, trees[key])
		}
		trees[key].profiles = append(trees[key].profiles, profile)
	}

	ctx, cancel := context.WithCancel(ctx)
	jobs := make(chan *cardWorktree, len(ordered))
	for _, tree := range ordered {
		jobs <- tree
	}
	close(jobs)
	results := make(chan map[string]CardGit)
	var workers sync.WaitGroup
	defer func() {
		cancel()
		workers.Wait()
	}()
	for range min(cap(s.cardSlots), len(ordered)) {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for tree := range jobs {
				select {
				case s.cardSlots <- struct{}{}:
				case <-ctx.Done():
					return
				}
				result := s.readCardGit(ctx, tree)
				<-s.cardSlots
				select {
				case results <- result:
				case <-ctx.Done():
					return
				}
			}
		}()
	}
	for range ordered {
		select {
		case result := <-results:
			if len(result) > 0 {
				if err := emit(result); err != nil {
					return err
				}
			}
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return ctx.Err()
}

func (s *Service) readCardGit(parent context.Context, tree *cardWorktree) map[string]CardGit {
	ctx, cancel := commandContext(parent, 15*time.Second)
	defer cancel()
	root := tree.root
	verified, err := s.git(ctx, root, "rev-parse", "--show-toplevel")
	if err != nil || verified == "" || !samePath(verified, root) {
		return nil
	}
	raw, err := s.gitRaw(ctx, root, "--no-optional-locks", "status", "--porcelain=v1", "-z", "--untracked-files=all")
	if err != nil {
		return nil
	}
	changes := len(parseChanges(raw))
	tags, err := s.git(ctx, root, "tag", "--list")
	if err != nil {
		return nil
	}
	latest, _ := latestTagForPrefix(nonEmptyLines(tags), "")
	var cfg *releaseconfig.Config
	if latest == "" {
		cfg, _ = s.releaseConfig.ReadRoot(ctx, root, true)
	}
	versions := map[string]map[string]string{}
	remotes := map[string]string{}
	result := make(map[string]CardGit, len(tree.profiles))
	for _, profile := range tree.profiles {
		if ctx.Err() != nil {
			return nil
		}
		remote := profile.RemoteName
		if remote == "" {
			remote = "origin"
		}
		if _, ok := remotes[remote]; !ok {
			value, err := s.git(ctx, root, "remote", "get-url", "--", remote)
			if err == nil {
				remotes[remote] = cardRemote(value)
			} else {
				remotes[remote] = ""
			}
		}
		strategy := profile.VersionStrategy
		if latest == "" && versions[strategy] == nil {
			_, _, values := detectVersionStrategy(root, strategy)
			if cfg != nil {
				pf := Preflight{RepoRoot: root, CurrentVersions: values}
				pf.readConfiguredVersions(cfg)
			}
			versions[strategy] = values
		}
		result[profile.AppID] = CardGit{RemoteURL: remotes[remote], DirtyCount: changes, LatestTag: latest, CurrentVersions: versions[strategy]}
	}
	return result
}

// The card needs a web destination, never a password or query parameters.
func cardRemote(raw string) string {
	if !strings.Contains(raw, "://") {
		if filepath.IsAbs(raw) || strings.ContainsAny(raw, "\\?#") {
			return ""
		}
		host, path, ok := strings.Cut(raw, ":")
		if !ok || len(host) < 2 || strings.Contains(host, "/") {
			return ""
		}
		if _, name, found := strings.Cut(host, "@"); found {
			host = name
		}
		return host + ":" + path
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || !contains([]string{"http", "https", "git", "ssh"}, u.Scheme) {
		return ""
	}
	u.User = nil
	u.RawQuery = ""
	u.Fragment = ""
	u.ForceQuery = false
	return u.String()
}
