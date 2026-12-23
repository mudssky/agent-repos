package cli

import (
	"context"
	"path"
	"strings"

	"github.com/mudssky/agent-repos/internal/workspace"
)

const maxAncestorBootstrapRounds = 16

func splitInitSelectors(selectors []string) (includes, excludes []string) {
	for _, raw := range selectors {
		if after, ok := strings.CutPrefix(raw, "!"); ok {
			excludes = append(excludes, after)
		} else {
			includes = append(includes, raw)
		}
	}
	return includes, excludes
}

func expandSelectorPatterns(w *workspace.Workspace, selectors []string) (patterns, unresolvedGroups []string) {
	for _, raw := range selectors {
		norm := workspace.NormalizeSelector(raw)
		if norm == "" {
			continue
		}
		if strings.HasPrefix(norm, "@") {
			name := norm[1:]
			if groupPatterns, ok := w.Groups[name]; ok && len(groupPatterns) > 0 {
				patterns = append(patterns, groupPatterns...)
			} else if name != "" {
				unresolvedGroups = append(unresolvedGroups, name)
			}
			continue
		}
		patterns = append(patterns, norm)
	}
	return patterns, unresolvedGroups
}

func findMissingAncestorsForPatterns(w *workspace.Workspace, patterns, unresolvedGroups []string) map[string]bool {
	missing := make([]string, 0)
	for _, r := range w.Repos {
		if r.Missing && r.Path != "." && !r.IsDirLink() {
			missing = append(missing, r.Path)
		}
	}
	if len(missing) == 0 {
		return nil
	}
	ancestors := map[string]bool{}
	collectPrefixMatches := func(candidate string) {
		segs := strings.Split(strings.Trim(candidate, "/"), "/")
		for k := 1; k < len(segs); k++ {
			prefix := strings.Join(segs[:k], "/")
			for _, mPath := range missing {
				if hit, err := path.Match(prefix, mPath); err == nil && hit {
					ancestors[mPath] = true
				}
			}
		}
	}
	for _, p := range patterns {
		if p == "." {
			continue
		}
		collectPrefixMatches(p)
	}
	for _, g := range unresolvedGroups {
		collectPrefixMatches(g)
	}
	if len(ancestors) == 0 {
		return nil
	}
	return ancestors
}

// bootstrapMissingAncestors clones only uncloned ancestor repositories that are required to
// resolve cross-level @groups (e.g. @vaults) or deep nested paths (e.g. hubs/ek/career),
// leaving unselected sibling repositories untouched.
func bootstrapMissingAncestors(ctx context.Context, root string, req cliDiscoverRequest, includes []string) (*workspace.Workspace, error) {
	pre, err := workspace.DiscoverManifestOnly(ctx, root, req.localLimit)
	if err != nil {
		return nil, err
	}
	if len(includes) == 0 {
		return pre, nil
	}
	for range maxAncestorBootstrapRounds {
		patterns, unresolvedGroups := expandSelectorPatterns(pre, includes)
		ancestors := findMissingAncestorsForPatterns(pre, patterns, unresolvedGroups)
		if len(ancestors) == 0 {
			return pre, nil
		}
		if _, err := workspace.DiscoverWithConfig(ctx, root, workspace.DiscoverConfig{
			Init: true,
			InitOpts: workspace.InitOptions{
				HasTargets: true,
				Targets:    ancestors,
				Exact:      true,
				Observer:   req.initObserver,
			},
			SkipInspect: true,
			Concurrency: req.localLimit,
			Timeout:     req.scanTimeout,
		}); err != nil {
			return nil, err
		}
		pre, err = workspace.DiscoverManifestOnly(ctx, root, req.localLimit)
		if err != nil {
			return nil, err
		}
	}
	return pre, nil
}

func minimalRootPaths(repos []workspace.Repository) []string {
	present := make(map[string]bool, len(repos))
	for _, r := range repos {
		present[r.Path] = true
	}
	out := make([]string, 0, len(repos))
	for _, r := range repos {
		hasAncestor := false
		for cur := path.Dir(r.Path); cur != "." && cur != "/" && cur != ""; cur = path.Dir(cur) {
			if present[cur] {
				hasAncestor = true
				break
			}
		}
		if !hasAncestor {
			out = append(out, r.Path)
		}
	}
	return out
}

func matchesAnyInitExclude(excludePatterns []string, repoPath string) bool {
	for _, pat := range excludePatterns {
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

func resolveScopedInitTargets(ctx context.Context, root string, req cliDiscoverRequest, initOpts *workspace.InitOptions) error {
	includes, excludes := splitInitSelectors(req.selectors)
	pre, err := bootstrapMissingAncestors(ctx, root, req, includes)
	if err != nil {
		return err
	}
	if _, err := pre.SelectReposWithExcludes(req.selectors, false); err != nil {
		return err
	}
	excludePatterns, _ := expandSelectorPatterns(pre, excludes)
	initOpts.ExcludePatterns = excludePatterns

	if len(includes) == 0 {
		return nil
	}
	for _, raw := range includes {
		if workspace.NormalizeSelector(raw) == "." {
			return nil
		}
	}

	targets := map[string]bool{}
	for _, raw := range includes {
		matched, err := pre.SelectReposWithExcludes([]string{raw}, false)
		if err != nil {
			return err
		}
		for _, p := range minimalRootPaths(matched) {
			if !matchesAnyInitExclude(excludePatterns, p) {
				targets[p] = true
			}
		}
	}
	initOpts.HasTargets = true
	initOpts.Targets = targets
	return nil
}
