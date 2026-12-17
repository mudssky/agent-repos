package workspace

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/mudssky/agent-repos/internal/gitx"
	"github.com/mudssky/agent-repos/internal/view"
)

// ResolveBoundedRoot applies a registered view boundary before any manifest
// recursion, including when an explicit -C is used from inside a view.
func ResolveBoundedRoot(dir string, explicit, top, noParent bool) (string, error) {
	return resolveBoundedRootContext(context.Background(), dir, explicit, top, noParent)
}

func resolveBoundedRootContext(ctx context.Context, dir string, explicit, top, noParent bool) (string, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	noParent = noParent || os.Getenv("AGENT_REPOS_NO_UPWARD") == "1"
	if top && noParent {
		return "", errors.New("--top conflicts with --no-parent")
	}
	physical, err := filepath.EvalSymlinks(abs)
	if err == nil {
		abs = physical
	}
	boundary, err := view.Boundary(abs)
	if err != nil {
		return "", err
	}
	if pinned := os.Getenv("AGENT_REPOS_VIEW_ROOT"); pinned != "" && pinned != boundary {
		return "", errors.New("outside the active view")
	}
	if explicit {
		cwd, err := os.Getwd()
		if err != nil {
			return "", err
		}
		if physical, err := filepath.EvalSymlinks(cwd); err == nil {
			cwd = physical
		}
		here, err := view.Boundary(cwd)
		if err != nil {
			return "", err
		}
		if here != "" && here != boundary {
			return "", errors.New("-C cannot leave the active view")
		}
	}
	if boundary != "" {
		if top {
			return "", errors.New("--top cannot leave a view")
		}
		return boundary, nil
	}
	if noParent && !explicit {
		return nearestGit(abs), nil
	}
	return resolveUnboundedRootContext(ctx, dir, explicit, top)
}

func nearestGit(abs string) string {
	for p := abs; ; p = filepath.Dir(p) {
		if gitx.Exists(filepath.Join(p, ".git")) {
			return p
		}
		if p == filepath.Dir(p) {
			return abs
		}
	}
}

func discoverView(ctx context.Context, v *view.View, cfg DiscoverConfig) (*Workspace, error) {
	if cfg.Init {
		return nil, errors.New("cannot initialize a view")
	}
	w := &Workspace{RootDesc: v.Name, Groups: map[string][]string{}}
	for _, m := range v.Members {
		r := Repository{Path: m.Path, Dir: filepath.Join(v.Root, m.Path), Kind: m.Kind, Tags: m.Tags, Desc: m.Desc, Remote: m.Remote}
		if m.Path == "." {
			w.viewParent = &r
			continue
		}
		w.Repos = append(w.Repos, r)
	}
	if !cfg.SkipInspect {
		if err := w.InspectPathsWithOptions(ctx, v.Root, nil, InspectOptions{
			Concurrency: cfg.Concurrency,
			Timeout:     cfg.Timeout,
			Observer:    cfg.Observer,
		}); err != nil {
			return nil, err
		}
	}
	return w, nil
}

// ViewMembers reuses normal selection but never projects the source root or
// an unresolved, linked or recursively managing checkout.
func ViewMembers(ctx context.Context, root string, selectors []string, filter Filter) ([]view.Member, error) {
	if len(selectors) == 0 && !filter.HasDynamic() {
		return nil, errors.New("view create requires explicit selectors or filters")
	}
	w, err := DiscoverManifestOnly(ctx, root, 0)
	if err != nil {
		return nil, err
	}
	if filter.RequiresInspect() || filter.Remote != "" {
		cand, err := w.PreFilterStatic(selectors, filter)
		if err != nil {
			return nil, err
		}
		targets := map[string]bool{}
		for _, r := range cand {
			targets[r.Path] = true
		}
		if err := w.InspectPaths(ctx, root, targets, 0); err != nil {
			return nil, err
		}
	}
	repos, err := w.SelectAndFilter(ctx, selectors, filter, 0)
	if err != nil {
		return nil, err
	}
	var members []view.Member
	for _, r := range repos {
		if r.Path == "." || r.Missing || !view.Independent(r.Kind) || isManagingWorkspaceContext(ctx, r.Dir) {
			return nil, fmt.Errorf("%s: select checked-out independent leaf repositories only", r.Path)
		}
		members = append(members, view.Member{Path: r.Path, Kind: r.Kind, Tags: r.Tags, Desc: r.Desc, Remote: r.Remote})
	}
	return members, nil
}
