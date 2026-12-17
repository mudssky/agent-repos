package cli

import (
	"context"
	"strings"
	"time"

	"github.com/mudssky/agent-repos/internal/config"
	"github.com/mudssky/agent-repos/internal/workspace"
)

const (
	menuAction   = "menu"
	initAction   = "init"
	searchAction = "search"
)

type cliDiscoverRequest struct {
	action      string
	rootAction  string
	selectors   []string
	rf          workspace.Filter
	doInit      bool
	includeLazy bool
	locked      bool
	localLimit  int
	scanTimeout time.Duration
	observer    workspace.ScanObserver
}

func resolveEffectiveScanTimeout(root string, flagVal time.Duration, flagSet bool) (time.Duration, *config.Resolved, error) {
	resolved, err := config.Resolve(root, nil)
	if err != nil {
		// Propagate scan-timeout configuration errors immediately; other invalid local config
		// keys are validated lazily by commands that depend on them.
		if strings.Contains(err.Error(), config.EnvScanTimeout) || strings.Contains(err.Error(), "scan.timeout") {
			return 0, nil, err
		}
		if flagSet {
			return flagVal, nil, nil
		}
		return config.DefaultScanTimeout, nil, nil
	}
	if flagSet {
		return flagVal, &resolved, nil
	}
	return resolved.ScanTimeout, &resolved, nil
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
		Concurrency: req.localLimit,
		Timeout:     req.scanTimeout,
		Observer:    req.observer,
	})
}

func isManifestOnlyAction(req cliDiscoverRequest) bool {
	if req.action == "catalog" {
		return true
	}
	switch req.action {
	case viewList, "workspace", searchAction, hooksActionRun:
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
	initOpts := workspace.InitOptions{IncludeLazy: req.includeLazy}
	if req.action == initAction && len(req.selectors) > 0 {
		pre, err := workspace.DiscoverManifestOnly(ctx, root, req.localLimit)
		if err != nil {
			return nil, err
		}
		picked, err := pre.SelectReposWithExcludes(req.selectors, false)
		if err != nil {
			return nil, err
		}
		targets := map[string]bool{}
		for _, r := range picked {
			targets[r.Path] = true
		}
		initOpts.Targets = targets
	}
	return workspace.DiscoverWithConfig(ctx, root, workspace.DiscoverConfig{
		Init:        true,
		InitOpts:    initOpts,
		Concurrency: req.localLimit,
		Timeout:     req.scanTimeout,
		Observer:    req.observer,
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
	return w.InspectPathsWithOptions(ctx, root, targets, workspace.InspectOptions{
		Concurrency: req.localLimit,
		Timeout:     req.scanTimeout,
		Observer:    req.observer,
	})
}

func wrapReadOnlyScanError(repos []workspace.Repository, asJSON bool) error {
	err := workspace.CheckOperationalScanHealth(repos)
	if err == nil {
		return nil
	}
	if asJSON {
		return workspace.ReportedError{Err: err}
	}
	return err
}
