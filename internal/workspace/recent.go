package workspace

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// RepoRecentActivity returns a fast, zero-subprocess local activity timestamp for r by
// inspecting `.git/logs/HEAD`, `.git/index`, and `.git/HEAD` via os.Stat (resolving linked
// worktree / submodule `.git` pointer files when present). Missing repositories return zero time.
func RepoRecentActivity(r Repository) time.Time {
	if r.Missing || strings.TrimSpace(r.Dir) == "" {
		return time.Time{}
	}
	gitDir := resolveDotGitDir(r.Dir)
	if gitDir == "" {
		return time.Time{}
	}
	candidates := []string{
		filepath.Join(gitDir, "logs", "HEAD"),
		filepath.Join(gitDir, "index"),
		filepath.Join(gitDir, "HEAD"),
	}
	var latest time.Time
	for _, p := range candidates {
		if info, err := os.Stat(p); err == nil {
			if mt := info.ModTime(); mt.After(latest) {
				latest = mt
			}
		}
	}
	// Linked worktrees may record reflogs under commondir if local logs/HEAD is absent.
	if latest.IsZero() {
		latest = commondirHeadLogMtime(gitDir)
	}
	return latest
}

func commondirHeadLogMtime(gitDir string) time.Time {
	raw, err := os.ReadFile(filepath.Join(gitDir, "commondir"))
	if err != nil {
		return time.Time{}
	}
	common := strings.TrimSpace(string(raw))
	if common == "" {
		return time.Time{}
	}
	if !filepath.IsAbs(common) {
		common = filepath.Join(gitDir, common)
	}
	root, err := os.OpenRoot(filepath.Clean(common))
	if err != nil {
		return time.Time{}
	}
	defer root.Close()
	info, err := root.Stat("logs/HEAD")
	if err != nil {
		return time.Time{}
	}
	return info.ModTime()
}

func resolveDotGitDir(repoDir string) string {
	dotGit := filepath.Join(repoDir, ".git")
	info, err := os.Stat(dotGit)
	if err != nil {
		return ""
	}
	if info.IsDir() {
		return dotGit
	}
	data, err := os.ReadFile(dotGit)
	if err != nil {
		return ""
	}
	line, _, _ := strings.Cut(string(data), "\n")
	line = strings.TrimSpace(line)
	const prefix = "gitdir:"
	if !strings.HasPrefix(strings.ToLower(line), prefix) {
		return ""
	}
	target := strings.TrimSpace(line[len(prefix):])
	if target == "" {
		return ""
	}
	if !filepath.IsAbs(target) {
		target = filepath.Join(repoDir, target)
	}
	return filepath.Clean(target)
}

// SortReposByRecent returns a copy of repos ordered by most recent local Git activity first,
// breaking ties deterministically by repository path.
func SortReposByRecent(repos []Repository) []Repository {
	if len(repos) <= 1 {
		return append([]Repository(nil), repos...)
	}
	type scored struct {
		repo Repository
		ts   time.Time
	}
	items := make([]scored, len(repos))
	for i, r := range repos {
		items[i] = scored{repo: r, ts: RepoRecentActivity(r)}
	}
	slices.SortStableFunc(items, func(a, b scored) int {
		if !a.ts.Equal(b.ts) {
			if a.ts.After(b.ts) {
				return -1
			}
			return 1
		}
		return strings.Compare(a.repo.Path, b.repo.Path)
	})
	out := make([]Repository, len(items))
	for i, it := range items {
		out[i] = it.repo
	}
	return out
}

// TopLevelBreakdown counts repositories by top-level directory segment (e.g. "apps", "libs", "root").
func TopLevelBreakdown(repos []Repository) map[string]int {
	if len(repos) == 0 {
		return nil
	}
	counts := map[string]int{}
	for _, r := range repos {
		if r.Path == "." || r.Path == "" {
			counts["root"]++
			continue
		}
		if idx := strings.IndexByte(r.Path, '/'); idx > 0 {
			counts[r.Path[:idx]]++
		} else {
			counts["root"]++
		}
	}
	return counts
}
