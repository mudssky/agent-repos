package cli

import (
	"errors"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/mudssky/agent-repos/internal/config"
	"github.com/mudssky/agent-repos/internal/i18n"
	"github.com/mudssky/agent-repos/internal/ops"
	"github.com/mudssky/agent-repos/internal/runstate"
	"github.com/mudssky/agent-repos/internal/workspace"
)

type logsCLIConfig struct {
	dir        string
	dirSet     bool
	top        bool
	asJSON     bool
	failedOnly bool
	all        bool
	dryRun     bool
	limit      int
	keep       int
	keepSet    bool
	maxAge     string
	maxAgeSet  bool
}

func bindExecRunStateFlags(sub *cobra.Command, resumeRef, retryFailedRef *string, noVerifyDirty, noProgress, noRecord *bool) {
	sub.Flags().StringVar(resumeRef, "resume", "", "resume an interrupted/failed run (defaults to latest; pass --resume=<run-id> for a specific run)")
	sub.Flags().Lookup("resume").NoOptDefVal = "last"
	sub.Flags().StringVar(retryFailedRef, "retry-failed", "", "re-run only failed/timed-out/interrupted repositories from a previous run (defaults to latest; pass --retry-failed=<run-id>)")
	sub.Flags().Lookup("retry-failed").NoOptDefVal = "last"
	sub.Flags().BoolVar(noVerifyDirty, "no-verify-dirty", false, "with --resume, skip Git HEAD/dirty fingerprint checks and strictly skip previously succeeded repositories")
	sub.Flags().BoolVar(noProgress, "no-progress", false, "disable stderr progress output")
	sub.Flags().BoolVar(noRecord, "no-record", false, "do not persist run checkpoints or per-repository job logs")
}

func executeLogsCommand(l i18n.Language, cmd *cobra.Command, args []string, cfg logsCLIConfig) error {
	runsDir, err := runstate.RunsDir()
	if err != nil {
		return err
	}
	root := ""
	if !cfg.all {
		if r, rerr := workspace.ResolveRootWithOptions(cfg.dir, cfg.dirSet, cfg.top); rerr == nil {
			root = r
		}
	}

	if len(args) > 0 && args[0] == "prune" {
		if len(args) > 1 {
			return errors.New("usage: agent-repos logs prune [--keep N] [--max-age 14d] [--dry-run]")
		}
		return executeLogsPrune(l, cmd, runsDir, root, cfg)
	}

	if len(args) == 0 {
		runs, err := runstate.ListRuns(runsDir, root)
		if err != nil {
			return err
		}
		return ops.RenderRunsList(l, cmd.OutOrStdout(), runs, cfg.limit, cfg.asJSON)
	}

	if len(args) > 2 {
		return errors.New("usage: agent-repos logs [run-id|last [repo]] [--failed] | logs prune")
	}

	st, err := runstate.LoadRun(runsDir, args[0], root)
	if err != nil {
		return err
	}
	repoPath := ""
	if len(args) == 2 {
		repoPath = args[1]
	}
	showContent := repoPath != "" || cfg.failedOnly
	detail, err := ops.BuildRunLogsDetail(st, repoPath, cfg.failedOnly, showContent)
	if err != nil {
		return err
	}
	return ops.RenderRunLogsDetail(l, cmd.OutOrStdout(), detail, showContent, cfg.asJSON)
}

func executeLogsPrune(l i18n.Language, cmd *cobra.Command, runsDir, root string, cfg logsCLIConfig) error {
	policy := runstate.RetentionPolicy{
		Keep:   runstate.DefaultKeepRuns,
		MaxAge: runstate.DefaultMaxAge,
	}
	if root != "" {
		settings, err := config.Resolve(root, nil)
		if err != nil {
			return err
		}
		policy = settings.Retention
	}
	if cfg.keepSet {
		if cfg.keep < 0 {
			return errors.New("--keep must be non-negative")
		}
		policy.Keep = cfg.keep
	}
	if cfg.maxAgeSet {
		d, err := runstate.ParseMaxAge(strings.TrimSpace(cfg.maxAge))
		if err != nil {
			return fmt.Errorf("--max-age: %w", err)
		}
		policy.MaxAge = d
	}
	res, err := runstate.Prune(runsDir, policy, "", cfg.dryRun)
	if err != nil {
		return err
	}
	return ops.RenderPruneResult(l, cmd.OutOrStdout(), res, cfg.asJSON)
}
