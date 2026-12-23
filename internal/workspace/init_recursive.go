package workspace

import (
	"context"
	"path"
	"path/filepath"
	"strings"

	"github.com/mudssky/agent-repos/internal/config"
	"github.com/mudssky/agent-repos/internal/gitx"
	"github.com/mudssky/agent-repos/internal/manifest"
)

// SkippedNestedInfo reports a checked-out repository whose nested manifest children or Git
// submodules were not initialized because the recursive clone policy resolved to false.
type SkippedNestedInfo struct {
	ParentPath  string `json:"parentPath"`
	NestedRepos int    `json:"nestedRepos,omitempty"`
	Submodules  int    `json:"submodules,omitempty"`
	Reason      string `json:"reason,omitempty"`
}

// TotalSkipped returns the combined count of uninitialized nested repositories and submodules.
func (s SkippedNestedInfo) TotalSkipped() int {
	return s.NestedRepos + s.Submodules
}

type scopedPolicyRule struct {
	parentPath string
	patterns   []string
}

func matchesScopedPolicyRules(rules []scopedPolicyRule, repoPath string) bool {
	for _, rule := range rules {
		prefix := rule.parentPath + "/"
		if !strings.HasPrefix(repoPath, prefix) {
			continue
		}
		rel := strings.TrimPrefix(repoPath, prefix)
		if manifest.MatchesPathPatterns(rule.patterns, rel) {
			return true
		}
	}
	return false
}

func (o InitOptions) evalRecursive(r Repository) (bool, string) {
	if o.Exact {
		return false, "exact"
	}
	if o.RecursivePolicy == nil {
		return false, "default"
	}
	return o.RecursivePolicy.Resolve(config.CloneRecursiveTarget{
		Path:   r.Path,
		Remote: r.Remote,
		URL:    r.EffectiveURL(),
	})
}

func (o InitOptions) isExcluded(repoPath string) bool {
	if len(o.ExcludePatterns) == 0 {
		return false
	}
	for _, pat := range o.ExcludePatterns {
		if pat == "." && repoPath == "." {
			return true
		}
		if hit, err := path.Match(pat, repoPath); err == nil && hit {
			return true
		}
		if strings.HasPrefix(repoPath, pat+"/") {
			return true
		}
	}
	return false
}

func (o InitOptions) hasExplicitTargets() bool {
	return o.HasTargets || len(o.Targets) > 0
}

func (o InitOptions) shouldInitChild(subPath string, lazy bool, depth int, inheritedRecursive bool) bool {
	if o.isExcluded(subPath) {
		return false
	}
	if o.hasExplicitTargets() {
		if o.Targets[subPath] {
			return true
		}
		if inheritedRecursive {
			return !lazy || o.IncludeLazy
		}
		return false
	}
	if depth == 0 {
		return !lazy || o.IncludeLazy
	}
	return inheritedRecursive && (!lazy || o.IncludeLazy)
}

func countUninitializedChildren(parentPath, parentDir string, children []manifest.Child, opts InitOptions) (nestedRepos, submodules int) {
	for _, c := range children {
		if c.Skip || c.Discovered {
			continue
		}
		subPath := path.Join(parentPath, c.Path)
		if opts.isExcluded(subPath) {
			continue
		}
		if c.Lazy && !opts.IncludeLazy && !opts.Targets[subPath] {
			continue
		}
		if gitx.Exists(filepath.Join(parentDir, c.Path, ".git")) {
			continue
		}
		if c.Module != "" {
			submodules++
		} else {
			nestedRepos++
		}
	}
	return nestedRepos, submodules
}

func (w *Workspace) evaluateNodeRecursion(
	r Repository,
	children []manifest.Child,
	init bool,
	opts InitOptions,
	depth int,
	inheritedRecursive bool,
) (bool, *SkippedNestedInfo) {
	if !init || depth < 1 || len(children) == 0 || opts.isExcluded(r.Path) {
		return false, nil
	}
	selectedNode := (!opts.hasExplicitTargets() && (depth == 1 || inheritedRecursive)) || opts.Targets[r.Path] || inheritedRecursive
	if !selectedNode {
		return false, nil
	}
	enabled, reason := opts.evalRecursive(r)
	if enabled {
		return true, nil
	}
	nestedRepos, submodules := countUninitializedChildren(r.Path, r.Dir, children, opts)
	if nestedRepos+submodules == 0 {
		return false, nil
	}
	info := SkippedNestedInfo{
		ParentPath:  r.Path,
		NestedRepos: nestedRepos,
		Submodules:  submodules,
		Reason:      reason,
	}
	w.SkippedNested = append(w.SkippedNested, info)
	return false, &info
}

// InitializeSubtree evaluates the recursive clone policy for an already-cloned repository at repoDir
// and either recursively initializes its nested manifest children / Git submodules or returns
// SkippedNestedInfo describing any uninitialized children that were skipped by policy.
func InitializeSubtree(
	ctx context.Context,
	repoDir, repoPath, repoURL, remoteAlias string,
	opts InitOptions,
) ([]SkippedNestedInfo, error) {
	top := Repository{
		Path:   repoPath,
		Dir:    repoDir,
		Kind:   "clone",
		Remote: remoteAlias,
		URL:    repoURL,
	}
	if err := top.InspectContext(ctx); err != nil {
		return nil, err
	}
	m, err := manifest.Load(repoDir)
	if err != nil {
		return nil, err
	}
	children, err := m.ChildrenContext(ctx, repoDir)
	if err != nil {
		return nil, err
	}
	if len(children) == 0 {
		return nil, nil
	}
	enabled, reason := opts.evalRecursive(top)
	if !enabled {
		nestedRepos, submodules := countUninitializedChildren(repoPath, repoDir, children, opts)
		if nestedRepos+submodules == 0 {
			return nil, nil
		}
		return []SkippedNestedInfo{{
			ParentPath:  repoPath,
			NestedRepos: nestedRepos,
			Submodules:  submodules,
			Reason:      reason,
		}}, nil
	}

	subOpts := opts
	subOpts.Targets = nil
	w := &Workspace{Groups: map[string][]string{}}
	w.Repos = append(w.Repos, top)
	if err := w.visitChildren(ctx, top, children, true, subOpts, false, 1, true); err != nil {
		return nil, err
	}
	return w.SkippedNested, nil
}
