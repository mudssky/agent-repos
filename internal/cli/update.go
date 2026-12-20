package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/spf13/cobra"

	"github.com/mudssky/agent-repos/internal/i18n"
	"github.com/mudssky/agent-repos/internal/ops"
	"github.com/mudssky/agent-repos/internal/ui"
)

type updateDeps struct {
	latestRelease  func(ctx context.Context) (ops.Release, error)
	resolveExe     func() (string, error)
	detectSource   func(exePath string) ops.InstallSource
	installBinary  func(ctx context.Context, rel ops.Release, target string) error
	previewManaged func(ctx context.Context, source ops.InstallSource) ([]string, error)
	runManaged     func(ctx context.Context, opts ops.ManagedUpdateOptions) ([]string, error)
	planSkillSync  func(lang i18n.Language) *ops.SkillSyncSummary
	syncSkill      func(ctx context.Context, binaryPath string, source ops.InstallSource, lang i18n.Language) *ops.SkillSyncSummary
}

func defaultUpdateDeps() updateDeps {
	return updateDeps{
		latestRelease: func(ctx context.Context) (ops.Release, error) {
			return ops.LatestReleaseContext(ctx, &http.Client{Timeout: 20 * time.Second})
		},
		resolveExe:   ops.ResolveCurrentExecutable,
		detectSource: ops.DetectInstallSource,
		installBinary: func(ctx context.Context, rel ops.Release, target string) error {
			return rel.InstallContext(ctx, &http.Client{Timeout: 15 * time.Minute}, target)
		},
		previewManaged: func(ctx context.Context, source ops.InstallSource) ([]string, error) {
			return ops.PreviewManagedUpdateCommand(ctx, source, nil)
		},
		runManaged:    ops.RunManagedUpdate,
		planSkillSync: ops.PlanGlobalSkillSync,
		syncSkill:     ops.SyncInstalledGlobalSkill,
	}
}

type updateJSONOutput struct {
	Current       string                `json:"current"`
	Latest        string                `json:"latest"`
	InstallSource string                `json:"installSource"`
	Updated       bool                  `json:"updated"`
	Available     bool                  `json:"available"`
	DryRun        bool                  `json:"dryRun,omitempty"`
	Target        string                `json:"target,omitempty"`
	Commands      []string              `json:"commands,omitempty"`
	Alias         *ops.AliasResult      `json:"alias,omitempty"`
	SkillSync     *ops.SkillSyncSummary `json:"skillSync,omitempty"`
}

func updateCommand() *cobra.Command {
	var check, dryRun, noSyncSkill bool
	cmd := &cobra.Command{
		Use:   "update",
		Short: "Check or install the latest stable GitHub release",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx := cmd.Context()
			if ctx == nil {
				ctx = context.Background()
			}
			return executeUpdate(ctx, cmd, ui.CommandLanguage(cmd), check, dryRun, noSyncSkill, defaultUpdateDeps())
		},
	}
	cmd.Flags().BoolVar(&check, "check", false, "check only, without installing")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "preview install source and update actions without modifying files")
	cmd.Flags().BoolVar(&noSyncSkill, "no-sync-skill", false, "skip refreshing the installed global agent-repos skill after upgrade")
	return cmd
}

func executeUpdate(ctx context.Context, cmd *cobra.Command, l i18n.Language, check, dryRun, noSyncSkill bool, deps updateDeps) error {
	rel, err := deps.latestRelease(ctx)
	if err != nil {
		return err
	}
	target, err := deps.resolveExe()
	if err != nil {
		return err
	}
	source := deps.detectSource(target)
	jsonMode, _ := cmd.Flags().GetBool("json")
	newer := rel.Newer()

	var commands []string
	var skillSync *ops.SkillSyncSummary
	installed := false
	switch {
	case !newer || check:
		// Skip binary installation. A current standalone install may still lack repos.
	case dryRun:
		if source != ops.InstallSourceStandalone {
			commands, err = deps.previewManaged(ctx, source)
			if err != nil {
				return err
			}
		}
		if !noSyncSkill && deps.planSkillSync != nil {
			skillSync = deps.planSkillSync(l)
		}
	case source != ops.InstallSourceStandalone:
		commands, err = deps.runManaged(ctx, ops.ManagedUpdateOptions{
			Source:  source,
			Stdout:  cmd.OutOrStdout(),
			Stderr:  cmd.ErrOrStderr(),
			Capture: jsonMode,
		})
		if err != nil {
			return err
		}
		installed = true
	default:
		if err := deps.installBinary(ctx, rel, target); err != nil {
			return err
		}
		installed = true
	}

	if installed && !noSyncSkill && deps.syncSkill != nil {
		skillSync = deps.syncSkill(ctx, target, source, l)
	}

	var alias *ops.AliasResult
	if source == ops.InstallSourceStandalone && !check {
		alias = ops.EnsureReposAlias(target, dryRun)
	}
	return renderUpdateOutput(cmd, l, jsonMode, updateRenderState{
		alias:     alias,
		rel:       rel,
		source:    source,
		target:    target,
		installed: installed,
		newer:     newer,
		dryRun:    dryRun,
		commands:  commands,
		skillSync: skillSync,
	})
}

type updateRenderState struct {
	alias     *ops.AliasResult
	rel       ops.Release
	source    ops.InstallSource
	target    string
	installed bool
	newer     bool
	dryRun    bool
	commands  []string
	skillSync *ops.SkillSyncSummary
}

func renderUpdateOutput(cmd *cobra.Command, l i18n.Language, jsonMode bool, st updateRenderState) error {
	out := cmd.OutOrStdout()
	if jsonMode {
		payload := updateJSONOutput{
			Alias:         st.alias,
			Current:       ops.Version,
			Latest:        st.rel.Tag,
			InstallSource: string(st.source),
			Updated:       st.installed,
			Available:     st.newer && !st.installed,
			DryRun:        st.dryRun,
			Commands:      st.commands,
			SkillSync:     st.skillSync,
		}
		if st.source == ops.InstallSourceStandalone && (st.dryRun || st.installed) {
			payload.Target = st.target
		}
		return json.NewEncoder(out).Encode(payload)
	}
	switch {
	case st.installed && st.source != ops.InstallSourceStandalone:
		fmt.Fprintf(out, l.T("update.updated_managed"), ops.Version, st.rel.Tag, st.source)
	case st.installed:
		fmt.Fprintf(out, l.T("update.updated"), ops.Version, st.rel.Tag)
	case st.dryRun && st.newer && st.source != ops.InstallSourceStandalone:
		fmt.Fprintf(out, l.T("update.dry_run_managed"), ops.Version, st.rel.Tag, st.source)
		for _, c := range st.commands {
			fmt.Fprintf(out, "  %s\n", c)
		}
	case st.dryRun && st.newer:
		fmt.Fprintf(out, l.T("update.dry_run_standalone"), ops.Version, st.rel.Tag, ops.BinaryName(), st.target)
	case st.newer && st.source != ops.InstallSourceStandalone:
		fmt.Fprintf(out, l.T("update.available_managed"), ops.Version, st.rel.Tag, st.source, ops.ManualUpgradeCommand(st.source))
	case st.newer:
		fmt.Fprintf(out, l.T("update.available"), ops.Version, st.rel.Tag)
	default:
		fmt.Fprintf(out, l.T("update.up_to_date"), ops.Version)
	}
	if a := st.alias; a != nil {
		switch a.Status {
		case "error":
			fmt.Fprintf(out, l.T("update.alias_error"), a.Path, a.Detail)
		case "created":
			fmt.Fprintf(out, l.T("update.alias_created"), a.Path)
		case "missing":
			fmt.Fprintf(out, l.T("update.alias_missing"), a.Path)
		case "conflict":
			fmt.Fprintf(out, l.T("update.alias_conflict"), a.Path)
		}
	}
	renderUpdateSkillSync(out, l, st.skillSync)
	return nil
}

func renderUpdateSkillSync(out interface{ Write([]byte) (int, error) }, l i18n.Language, s *ops.SkillSyncSummary) {
	if s == nil {
		return
	}
	switch s.Status {
	case "planned":
		fmt.Fprintf(out, l.T("update.skill_planned"), s.SkillFile)
	case "updated":
		fmt.Fprintf(out, l.T("update.skill_updated"), s.SkillFile)
	case "unchanged":
		fmt.Fprintf(out, l.T("update.skill_unchanged"), s.SkillFile)
	case "skipped_symlink":
		fmt.Fprintf(out, l.T("update.skill_skipped_symlink"), s.SkillFile)
	case "failed":
		fmt.Fprintf(out, l.T("update.skill_failed"), s.Error)
	}
}
