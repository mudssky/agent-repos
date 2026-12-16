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
	"github.com/mudssky/agent-repos/internal/workspace"
)

const (
	hooksActionStatus  = "status"
	hooksActionInstall = "install"
	hooksActionRun     = "run"
)

type hooksCLIConfig struct {
	dir        string
	dirSet     bool
	top        bool
	force      bool
	dryRun     bool
	asJSON     bool
	timeout    time.Duration
	localLimit int
	rf         workspace.Filter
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
	root, err := workspace.ResolveRootWithOptions(cfg.dir, cfg.dirSet, cfg.top)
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
	if sub == hooksActionStatus {
		return ops.RenderHooksStatusReport(l, cmd.OutOrStdout(), ops.RunHooksStatus(ctx, repos), cfg.asJSON)
	}
	rep, instErr := ops.RunHooksInstall(ctx, repos, ops.HooksInstallOptions{
		Force:  cfg.force,
		DryRun: cfg.dryRun,
	})
	if renderErr := ops.RenderHooksInstallReport(l, cmd.OutOrStdout(), rep, cfg.asJSON); renderErr != nil {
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
	case hooksActionStatus, hooksActionInstall:
		return runHooksWorkspaceCLI(ctx, l, cmd, sub, rest, cfg)
	default:
		return fmt.Errorf("unknown hooks action %q (expected: status, install, run)", sub)
	}
}
