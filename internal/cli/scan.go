package cli

import (
	"context"
	"path/filepath"
	"strings"
	"time"

	"github.com/mudssky/agent-repos/internal/config"
	"github.com/mudssky/agent-repos/internal/gitx"
	"github.com/mudssky/agent-repos/internal/workspace"
)

const (
	menuAction   = "menu"
	tuiAction    = "tui"
	initAction   = "init"
	searchAction = "search"
)

type cliDiscoverRequest struct {
	action           string
	rootAction       string
	selectors        []string
	rf               workspace.Filter
	doInit           bool
	includeLazy      bool
	cloneRecursive   bool
	cloneNoRecursive bool
	includeDeferred  bool
	wakePaths        map[string]bool
	cacheTTL         time.Duration
	fresh            bool
	locked           bool
	localLimit       int
	scanTimeout      time.Duration
	observer         workspace.ScanObserver
	initObserver     workspace.BatchObserver
}

// resolveWakePathsFromDir returns workspace-relative paths owning dir (when dir is inside root)
// so running unscoped commands from inside a scan: explicit repository wakes that repository.
func resolveWakePathsFromDir(root, dir string) map[string]bool {
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return nil
	}
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return nil
	}
	if realRoot, rerr := filepath.EvalSymlinks(absRoot); rerr == nil {
		absRoot = realRoot
	}
	if realDir, rerr := filepath.EvalSymlinks(absDir); rerr == nil {
		absDir = realDir
	}
	rel, err := filepath.Rel(absRoot, absDir)
	if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
		return nil
	}
	relSlash := filepath.ToSlash(rel)
	wake := map[string]bool{relSlash: true}
	for p := filepath.ToSlash(filepath.Dir(rel)); p != "." && p != ""; p = filepath.ToSlash(filepath.Dir(p)) {
		wake[p] = true
	}
	return wake
}

type effectiveScanSettings struct {
	timeout     time.Duration
	concurrency int
	cacheTTL    time.Duration
	resolved    *config.Resolved
}

func resolveEffectiveScanSettings(
	root string,
	timeoutFlag time.Duration,
	timeoutSet bool,
	concurrencyFlag int,
	concurrencySet bool,
) (effectiveScanSettings, error) {
	out := effectiveScanSettings{
		timeout:     config.DefaultScanTimeout,
		concurrency: gitx.DefaultLocalConcurrency(),
	}
	resolved, err := config.Resolve(root, nil)
	if err != nil {
		// Propagate scan setting errors immediately; unrelated invalid local config
		// keys are validated lazily by commands that depend on them.
		if isScanSettingError(err) {
			return effectiveScanSettings{}, err
		}
		if timeoutSet {
			out.timeout = timeoutFlag
		}
		if concurrencySet {
			n, cerr := gitx.ResolveConcurrency(concurrencyFlag, true, out.concurrency)
			if cerr != nil {
				return effectiveScanSettings{}, cerr
			}
			out.concurrency = n
		}
		return out, nil
	}
	out.resolved = &resolved
	out.timeout = resolved.ScanTimeout
	out.concurrency = resolved.ScanConcurrency
	out.cacheTTL = resolved.ScanCacheTTL
	if timeoutSet {
		out.timeout = timeoutFlag
	}
	if concurrencySet {
		n, cerr := gitx.ResolveConcurrency(concurrencyFlag, true, out.concurrency)
		if cerr != nil {
			return effectiveScanSettings{}, cerr
		}
		out.concurrency = n
	}
	return out, nil
}

func isScanSettingError(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, config.EnvScanTimeout) ||
		strings.Contains(msg, "scan.timeout") ||
		strings.Contains(msg, config.EnvScanConcurrency) ||
		strings.Contains(msg, "scan.concurrency") ||
		strings.Contains(msg, config.EnvScanCacheTTL) ||
		strings.Contains(msg, "scan.cacheTTL")
}

func resolveEffectiveScanTimeout(root string, flagVal time.Duration, flagSet bool) (time.Duration, error) {
	st, err := resolveEffectiveScanSettings(root, flagVal, flagSet, 0, false)
	if err != nil {
		return 0, err
	}
	return st.timeout, nil
}

func discoverForCLI(ctx context.Context, root string, req cliDiscoverRequest) (*workspace.Workspace, error) {
	if req.doInit {
		return discoverForInit(ctx, root, req)
	}
	if isManifestOnlyAction(req) {
		return discoverManifestWithOptionalInspect(ctx, root, req, false)
	}
	if isDeferredInspectAction(req) {
		return discoverManifestWithOptionalInspect(ctx, root, req, true)
	}
	return workspace.DiscoverWithConfig(ctx, root, workspace.DiscoverConfig{
		Concurrency:     req.localLimit,
		Timeout:         req.scanTimeout,
		IncludeDeferred: req.includeDeferred,
		WakePaths:       req.wakePaths,
		CacheTTL:        req.cacheTTL,
		Fresh:           req.fresh,
		Observer:        req.observer,
	})
}

func isManifestOnlyAction(req cliDiscoverRequest) bool {
	if req.action == "catalog" {
		return true
	}
	switch req.action {
	case viewList, "workspace", searchAction, hooksActionRun, skillsAction, contextAction:
		return !req.rf.RequiresInspect() && req.rf.Remote == ""
	default:
		return false
	}
}

func isDeferredInspectAction(req cliDiscoverRequest) bool {
	if req.locked || req.action == req.rootAction || req.action == menuAction || req.action == hooksActionRun {
		return false
	}
	return len(req.selectors) > 0 || req.rf.Tag != "" || req.rf.Kind != ""
}

func discoverForInit(ctx context.Context, root string, req cliDiscoverRequest) (*workspace.Workspace, error) {
	pol, err := config.LoadCloneRecursivePolicyContext(ctx, root)
	if err != nil {
		return nil, err
	}
	pol = pol.WithCLIOverride(req.cloneRecursive, req.cloneNoRecursive)

	initOpts := workspace.InitOptions{
		IncludeLazy:     req.includeLazy,
		RecursivePolicy: &pol,
		Observer:        req.initObserver,
	}
	if (req.action == initAction || req.action == getAction || req.action == cloneAction) && len(req.selectors) > 0 {
		if err := resolveScopedInitTargets(ctx, root, req, &initOpts); err != nil {
			return nil, err
		}
	}
	includeDeferred := req.includeDeferred || workspace.HasExplicitTargetSelector(req.selectors, req.rf.Exact)
	return workspace.DiscoverWithConfig(ctx, root, workspace.DiscoverConfig{
		Init:            true,
		InitOpts:        initOpts,
		IncludeDeferred: includeDeferred,
		WakePaths:       req.wakePaths,
		Concurrency:     req.localLimit,
		Timeout:         req.scanTimeout,
		Observer:        req.observer,
	})
}

func discoverManifestWithOptionalInspect(ctx context.Context, root string, req cliDiscoverRequest, alwaysInspect bool) (*workspace.Workspace, error) {
	w, err := workspace.DiscoverWithConfig(ctx, root, workspace.DiscoverConfig{
		SkipInspect: true,
		Concurrency: req.localLimit,
		Timeout:     req.scanTimeout,
	})
	if err != nil {
		return nil, err
	}
	if alwaysInspect || req.rf.RequiresInspect() || req.rf.Remote != "" {
		if err := inspectFilteredCandidates(ctx, root, w, req); err != nil {
			return nil, err
		}
	}
	return w, nil
}

func inspectFilteredCandidates(ctx context.Context, root string, w *workspace.Workspace, req cliDiscoverRequest) error {
	cand, err := w.PreFilterStatic(req.selectors, req.rf)
	if err != nil {
		return err
	}
	targets := make(map[string]bool, len(cand))
	for _, r := range cand {
		targets[r.Path] = true
	}
	includeDeferred := req.includeDeferred || workspace.HasExplicitTargetSelector(req.selectors, req.rf.Exact)
	return w.InspectPathsWithOptions(ctx, root, targets, workspace.InspectOptions{
		Concurrency:     req.localLimit,
		Timeout:         req.scanTimeout,
		IncludeDeferred: includeDeferred,
		AllowDefer:      !includeDeferred,
		WakePaths:       req.wakePaths,
		CacheTTL:        req.cacheTTL,
		Fresh:           req.fresh,
		Observer:        req.observer,
	})
}

func wrapReadOnlyScanError(repos []workspace.Repository, asJSON bool) error {
	err := workspace.CheckReadOnlyScanHealth(repos)
	if err == nil {
		return nil
	}
	if asJSON {
		return workspace.ReportedError{Err: err}
	}
	return err
}
