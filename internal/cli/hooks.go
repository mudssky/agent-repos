package cli

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/mudssky/agent-repos/internal/gitx"
	"github.com/mudssky/agent-repos/internal/i18n"
	"github.com/mudssky/agent-repos/internal/ops"
	"github.com/mudssky/agent-repos/internal/ui"
	"github.com/mudssky/agent-repos/internal/workspace"
)

const (
	hooksActionStatus  = "status"
	hooksActionInstall = "install"
	hooksActionRun     = "run"
	hooksActionExport  = "export"
)

type hooksCLIConfig struct {
	dir          string
	dirSet       bool
	top          bool
	force        bool
	dryRun       bool
	writeFile    bool
	asJSON       bool
	progressMode string
	plainMode    bool
	debugLog     bool
	timeout      time.Duration
	localLimit   int
	rf           workspace.Filter
	listOpts     workspace.ListRenderOptions
}

func resolveCurrentGitRepo(ctx context.Context, dir string, explicit bool) (string, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	if explicit {
		return abs, nil
	}
	top, err := gitx.GitContext(ctx, abs, "rev-parse", "--show-toplevel")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(top), nil
}

func runHookStageCLI(ctx context.Context, l i18n.Language, cmd *cobra.Command, rest, hookArgs []string, cfg hooksCLIConfig) error {
	if len(rest) != 1 {
		return errors.New("expected hook stage name, e.g. agent-repos hooks run pre-commit")
	}
	repoDir, err := resolveCurrentGitRepo(ctx, cfg.dir, cfg.dirSet)
	if err != nil {
		return err
	}
	rep, runErr := ops.RunHookStage(ctx, repoDir, rest[0], hookArgs, ops.HookRunOptions{
		DryRun:  cfg.dryRun,
		Timeout: cfg.timeout,
	})
	if renderErr := ops.RenderHookRunReport(l, cmd.OutOrStdout(), rep, cfg.asJSON); renderErr != nil {
		return renderErr
	}
	if runErr != nil {
		if cfg.asJSON {
			return workspace.ReportedError{Err: runErr}
		}
		return runErr
	}
	return nil
}

func runHooksWorkspaceCLI(ctx context.Context, l i18n.Language, cmd *cobra.Command, sub string, selectors []string, cfg hooksCLIConfig) error {
	root, err := workspace.ResolveRootWithContext(ctx, cfg.dir, cfg.dirSet, cfg.top)
	if err != nil {
		return err
	}
	w, err := workspace.DiscoverManifestOnly(ctx, root, cfg.localLimit)
	if err != nil {
		return err
	}
	if cfg.rf.RequiresInspect() || cfg.rf.Remote != "" {
		cand, perr := w.PreFilterStatic(selectors, cfg.rf)
		if perr != nil {
			return perr
		}
		targets := make(map[string]bool, len(cand))
		for _, r := range cand {
			targets[r.Path] = true
		}
		if err := w.InspectPaths(ctx, root, targets, cfg.localLimit); err != nil {
			return err
		}
	}
	repos, err := w.SelectAndFilter(ctx, selectors, cfg.rf, cfg.localLimit)
	if err != nil {
		return err
	}
	policyCtx, err := ops.LoadHookPolicyContext(root, w.Groups)
	if err != nil {
		return err
	}
	if sub == hooksActionStatus {
		return ops.RenderHooksStatusReportWithOptions(l, cmd.OutOrStdout(), ops.RunHooksStatusWithPolicies(ctx, repos, policyCtx), cfg.asJSON, cfg.listOpts)
	}
	if err := workspace.CheckOperationalScanHealth(repos); err != nil {
		return err
	}
	if err := workspace.CheckOperationalLinkHealth(repos); err != nil {
		return err
	}
	batchProg := ui.NewBatchProgress(ui.BatchProgressOptions{
		Enabled:  !cfg.plainMode && !cfg.asJSON && !cfg.debugLog && !cfg.dryRun,
		Mode:     cfg.progressMode,
		Language: l,
		Writer:   cmd.ErrOrStderr(),
	})
	rep, instErr := ops.RunHooksInstallWithPolicies(ctx, repos, policyCtx, ops.HooksInstallOptions{
		Force:    cfg.force,
		DryRun:   cfg.dryRun,
		Observer: batchProg.Observer(),
	})
	batchProg.Finish()
	if renderErr := ops.RenderHooksInstallReportWithOptions(l, cmd.OutOrStdout(), rep, cfg.asJSON, cfg.listOpts); renderErr != nil {
		return renderErr
	}
	if instErr != nil {
		if cfg.asJSON {
			return workspace.ReportedError{Err: instErr}
		}
		return instErr
	}
	return nil
}

func resolveExportTargetRepo(ctx context.Context, root string, w *workspace.Workspace, rest []string, cfg hooksCLIConfig) (workspace.Repository, error) {
	if len(rest) == 1 {
		matched, err := w.SelectReposWithExcludes([]string{rest[0]}, true)
		if err != nil {
			return workspace.Repository{}, err
		}
		if len(matched) != 1 {
			return workspace.Repository{}, fmt.Errorf("hooks export expects one repository, matched %d for %q", len(matched), rest[0])
		}
		return matched[0], nil
	}
	repoDir, err := resolveCurrentGitRepo(ctx, cfg.dir, cfg.dirSet)
	if err != nil {
		return workspace.Repository{}, err
	}
	cleanDir := filepath.Clean(repoDir)
	for _, r := range w.Repos {
		if filepath.Clean(r.Dir) == cleanDir {
			return r, nil
		}
	}
	return workspace.Repository{}, fmt.Errorf("repository %q is not part of workspace %s", repoDir, root)
}

func runHooksExportCLI(ctx context.Context, l i18n.Language, cmd *cobra.Command, rest []string, cfg hooksCLIConfig) error {
	if len(rest) > 1 {
		return errors.New("usage: agent-repos hooks export [repo] [--write] [--force] [--dry-run]")
	}
	root, err := workspace.ResolveRootWithContext(ctx, cfg.dir, cfg.dirSet, cfg.top)
	if err != nil {
		return err
	}
	w, err := workspace.DiscoverManifestOnly(ctx, root, cfg.localLimit)
	if err != nil {
		return err
	}
	policyCtx, err := ops.LoadHookPolicyContext(root, w.Groups)
	if err != nil {
		return err
	}
	targetRepo, err := resolveExportTargetRepo(ctx, root, w, rest, cfg)
	if err != nil {
		return err
	}
	rep, err := ops.ExportRepoLefthook(policyCtx, targetRepo, ops.HookExportOptions{
		Write:  cfg.writeFile,
		Force:  cfg.force,
		DryRun: cfg.dryRun,
	})
	if err != nil {
		return err
	}
	return ops.RenderHookExportReport(l, cmd.OutOrStdout(), rep, cfg.asJSON)
}

func executeHooksCommand(l i18n.Language, cmd *cobra.Command, args []string, cfg hooksCLIConfig) error {
	ctx := cmd.Context()
	if ctx == nil {
		ctx = context.Background()
	}
	dash := cmd.ArgsLenAtDash()
	head := args
	var hookArgs []string
	if dash >= 0 {
		head = args[:dash]
		hookArgs = args[dash:]
	}

	sub := hooksActionStatus
	var rest []string
	if len(head) > 0 {
		sub = head[0]
		rest = head[1:]
	}

	switch sub {
	case hooksActionRun:
		return runHookStageCLI(ctx, l, cmd, rest, hookArgs, cfg)
	case hooksActionExport:
		return runHooksExportCLI(ctx, l, cmd, rest, cfg)
	case hooksActionStatus, hooksActionInstall:
		return runHooksWorkspaceCLI(ctx, l, cmd, sub, rest, cfg)
	default:
		return fmt.Errorf("unknown hooks action %q (expected: status, install, run, export)", sub)
	}
}
