package links

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/mudssky/agent-repos/internal/config"
	"github.com/mudssky/agent-repos/internal/gitx"
	"github.com/mudssky/agent-repos/internal/manifest"
)

type workspaceContext struct {
	root        string
	canonRoot   string
	manifest    manifest.Manifest
	submodules  map[string]manifest.Child
	overrides   map[string]config.LinkOverride
	legacyLinks map[string]config.LocalLink
	ownedReals  map[string]string // canonical realPath -> workspace repo path
}

func loadWorkspaceContext(root string) (*workspaceContext, error) {
	return loadWorkspaceContextWithContext(context.Background(), root)
}

func loadWorkspaceContextWithContext(ctx context.Context, root string) (*workspaceContext, error) {
	canonRoot := canonicalWorkspaceRoot(root)
	m, err := manifest.Load(root)
	if err != nil {
		return nil, err
	}
	subs, err := manifest.SubmodulesContext(ctx, root)
	if err != nil {
		return nil, err
	}
	ovs, err := config.LoadLocalLinkOverridesContext(ctx, root)
	if err != nil {
		return nil, err
	}
	legacy, err := config.LoadLocalLinksContext(ctx, root)
	if err != nil {
		return nil, err
	}

	ovMap := make(map[string]config.LinkOverride, len(ovs))
	for _, ov := range ovs {
		ovMap[ov.Key] = ov
	}
	legacyMap := make(map[string]config.LocalLink, len(legacy))
	for _, lk := range legacy {
		legacyMap[lk.Key] = lk
	}

	// Detect hard configuration conflicts early so legacy links never silently shadow templates.
	for key := range m.LinkTemplates {
		if _, isSub := subs[key]; isSub {
			return nil, fmt.Errorf("linkTemplate %q conflicts with .gitmodules submodule path", key)
		}
		if _, isLegacy := legacyMap[key]; isLegacy {
			return nil, fmt.Errorf("link key %q conflicts between shared linkTemplates and local links (use linkOverrides instead)", key)
		}
	}
	for key := range ovMap {
		if _, isLegacy := legacyMap[key]; isLegacy {
			return nil, fmt.Errorf("link key %q conflicts between local linkOverrides and local links", key)
		}
	}

	owned := collectOwnedRepoRealPaths(root, m, subs)
	return &workspaceContext{
		root:        root,
		canonRoot:   canonRoot,
		manifest:    m,
		submodules:  subs,
		overrides:   ovMap,
		legacyLinks: legacyMap,
		ownedReals:  owned,
	}, nil
}

func collectOwnedRepoRealPaths(root string, m manifest.Manifest, subs map[string]manifest.Child) map[string]string {
	owned := map[string]string{}
	add := func(rel string) {
		dir := filepath.Join(root, filepath.FromSlash(rel))
		if !gitx.Exists(filepath.Join(dir, ".git")) {
			return
		}
		if realDir, err := filepath.EvalSymlinks(dir); err == nil {
			owned[filepath.Clean(realDir)] = rel
		}
	}
	for rel := range m.Repos {
		add(rel)
	}
	for rel := range subs {
		add(rel)
	}
	return owned
}

type probeResult struct {
	Status   string
	RealPath string
	Reason   string
}

func probeTarget(ctx *workspaceContext, rule ResolvedRule) probeResult {
	return probeTargetContext(context.Background(), ctx, rule)
}

func probeTargetContext(reqCtx context.Context, ctx *workspaceContext, rule ResolvedRule) probeResult {
	if rule.Disabled {
		return probeResult{Status: StatusDisabled, Reason: "disabled by linkOverrides"}
	}
	if rule.HitLayer == HitLayerNone {
		return probeResult{Status: StatusMissing, Reason: "no path declared for current platform"}
	}
	if rule.ResolveErr != nil {
		return probeResult{Status: StatusInvalid, Reason: rule.ResolveErr.Error()}
	}

	info, err := os.Stat(rule.ResolvedPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			if rule.HitLayer == HitLayerOverride {
				return probeResult{
					Status: StatusInvalid,
					Reason: fmt.Sprintf("local override path does not exist: %s", rule.ResolvedPath),
				}
			}
			return probeResult{Status: StatusMissing, Reason: "path does not exist"}
		}
		if errors.Is(err, os.ErrPermission) {
			return probeResult{Status: StatusInvalid, Reason: fmt.Sprintf("permission denied: %s", rule.ResolvedPath)}
		}
		return probeResult{Status: StatusInvalid, Reason: err.Error()}
	}
	if !info.IsDir() {
		return probeResult{Status: StatusInvalid, Reason: fmt.Sprintf("target is not a directory: %s", rule.ResolvedPath)}
	}

	var (
		realPath  string
		verifyErr error
	)
	if rule.Kind == manifest.LinkKindDir {
		realPath, verifyErr = verifyDirectoryTarget(rule.ResolvedPath)
	} else {
		realPath, _, verifyErr = verifyExactGitRootContext(reqCtx, rule.ResolvedPath)
	}
	if verifyErr != nil {
		return probeResult{Status: StatusInvalid, Reason: verifyErr.Error()}
	}
	if sameCanonicalPath(realPath, ctx.canonRoot) {
		return probeResult{Status: StatusInvalid, Reason: "target cannot point to the workspace root itself"}
	}
	for ownedReal, ownedKey := range ctx.ownedReals {
		if sameCanonicalPath(realPath, ownedReal) {
			return probeResult{
				Status:   StatusInvalid,
				RealPath: realPath,
				Reason:   fmt.Sprintf("target real path is already managed by workspace repository %q", ownedKey),
			}
		}
	}
	return probeResult{Status: StatusAvailable, RealPath: realPath}
}

// verifyDirectoryTarget confirms dir exists as a readable directory and returns its canonical
// EvalSymlinks path without requiring a Git repository root (used only for kind: dir links).
func verifyDirectoryTarget(dir string) (string, error) {
	realDir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", fmt.Errorf("resolve real path %s: %w", dir, err)
	}
	realDir = filepath.Clean(realDir)
	info, err := os.Stat(realDir)
	if err != nil {
		return "", fmt.Errorf("inspect directory %s: %w", realDir, err)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("target is not a directory: %s", realDir)
	}
	return realDir, nil
}

// verifyExactGitRootContext confirms dir exists as a non-bare Git worktree root (not a subdirectory
// inside an enclosing repository) and returns its canonical EvalSymlinks path and absolute git-dir.
func verifyExactGitRootContext(ctx context.Context, dir string) (string, string, error) {
	realDir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", "", fmt.Errorf("resolve real path %s: %w", dir, err)
	}
	realDir = filepath.Clean(realDir)
	if !gitx.Exists(filepath.Join(realDir, ".git")) {
		return "", "", fmt.Errorf("target is not a Git repository root (missing .git): %s", realDir)
	}
	id, err := gitx.InspectWorktreeContext(ctx, realDir)
	if err != nil {
		if ctx.Err() != nil {
			return "", "", err
		}
		if id.IsBare {
			return "", "", fmt.Errorf("bare Git repository is not supported: %s", realDir)
		}
		return "", "", fmt.Errorf("verify Git repository %s: %w", realDir, err)
	}
	realTop, err := filepath.EvalSymlinks(strings.TrimSpace(id.TopLevel))
	if err != nil {
		return "", "", fmt.Errorf("resolve Git top-level %s: %w", id.TopLevel, err)
	}
	if !sameCanonicalPath(realDir, realTop) {
		return "", "", fmt.Errorf("target %s is not the exact Git root (top-level is %s)", realDir, realTop)
	}
	return realDir, id.GitDir, nil
}

// checkMountParentSafe ensures no intermediate directory segment under root for key
// is a symlink or regular file before creating a mount point.
func checkMountParentSafe(root, key string) error {
	parent := filepath.Dir(filepath.FromSlash(key))
	if parent == "." || parent == "" {
		return nil
	}
	cur := root
	for seg := range strings.SplitSeq(filepath.ToSlash(parent), "/") {
		cur = filepath.Join(cur, seg)
		info, err := os.Lstat(cur)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return fmt.Errorf("parent path %s is not a regular directory", cur)
		}
	}
	return nil
}

func verifyActiveBinding(root string, rule ResolvedRule, cached EntryState) (string, string) {
	status, reason, _, _ := verifyActiveBindingContext(context.Background(), root, rule, cached)
	return status, reason
}

func verifyActiveBindingContext(ctx context.Context, root string, rule ResolvedRule, cached EntryState) (string, string, string, bool) {
	if cached.RuleFingerprint != rule.RuleFingerprint {
		return StatusStale, "rule, local override, or resolved path changed; re-run 'agent-repos links apply'", "", false
	}
	if cached.BoundRealPath == "" {
		return StatusDrifted, "active link binding is missing its target path", "", false
	}
	var (
		gitDir string
		err    error
	)
	if rule.Kind == manifest.LinkKindDir {
		_, err = verifyDirectoryTarget(cached.BoundRealPath)
	} else {
		_, gitDir, err = verifyExactGitRootContext(ctx, cached.BoundRealPath)
	}
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return StatusActive, err.Error(), "", true
		}
		return StatusDrifted, fmt.Sprintf("bound target is unavailable: %v", err), "", false
	}
	if cached.BoundMount {
		linkPath := filepath.Join(root, filepath.FromSlash(rule.Key))
		insp, err := inspectMount(linkPath)
		if err != nil {
			return StatusDrifted, fmt.Sprintf("inspect directory link %s: %v", rule.Key, err), gitDir, false
		}
		if !insp.Exists {
			return StatusDrifted, fmt.Sprintf("directory link %s is missing; re-run 'agent-repos links apply'", rule.Key), gitDir, false
		}
		if !insp.IsLink {
			return StatusDrifted, fmt.Sprintf("workspace path %s is no longer a managed link", rule.Key), gitDir, false
		}
		if insp.TargetBroken || !sameCanonicalPath(insp.RealTarget, cached.BoundRealPath) {
			return StatusDrifted, fmt.Sprintf("directory link %s target drifted from bound repository", rule.Key), gitDir, false
		}
	}
	return StatusActive, "", gitDir, false
}
