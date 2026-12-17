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
		runManaged: ops.RunManagedUpdate,
	}
}

type updateJSONOutput struct {
	Current       string   `json:"current"`
	Latest        string   `json:"latest"`
	InstallSource string   `json:"installSource"`
	Updated       bool     `json:"updated"`
	Available     bool     `json:"available"`
	DryRun        bool     `json:"dryRun,omitempty"`
	Target        string   `json:"target,omitempty"`
	Commands      []string `json:"commands,omitempty"`
}

func updateCommand() *cobra.Command {
	var check, dryRun bool
	cmd := &cobra.Command{
		Use:   "update",
		Short: "Check or install the latest stable GitHub release",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx := cmd.Context()
			if ctx == nil {
				ctx = context.Background()
			}
			return executeUpdate(ctx, cmd, ui.CommandLanguage(cmd), check, dryRun, defaultUpdateDeps())
		},
	}
	cmd.Flags().BoolVar(&check, "check", false, "check only, without installing")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "preview install source and update actions without modifying files")
	return cmd
}

func executeUpdate(ctx context.Context, cmd *cobra.Command, l i18n.Language, check, dryRun bool, deps updateDeps) error {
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
	installed := false
	switch {
	case !newer || check:
		// Read-only check or already up to date.
	case dryRun:
		if source != ops.InstallSourceStandalone {
			commands, err = deps.previewManaged(ctx, source)
			if err != nil {
				return err
			}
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

	return renderUpdateOutput(cmd, l, jsonMode, updateRenderState{
		rel:       rel,
		source:    source,
		target:    target,
		installed: installed,
		newer:     newer,
		dryRun:    dryRun,
		commands:  commands,
	})
}

type updateRenderState struct {
	rel       ops.Release
	source    ops.InstallSource
	target    string
	installed bool
	newer     bool
	dryRun    bool
	commands  []string
}

func renderUpdateOutput(cmd *cobra.Command, l i18n.Language, jsonMode bool, st updateRenderState) error {
	out := cmd.OutOrStdout()
	if jsonMode {
		payload := updateJSONOutput{
			Current:       ops.Version,
			Latest:        st.rel.Tag,
			InstallSource: string(st.source),
			Updated:       st.installed,
			Available:     st.newer && !st.installed,
			DryRun:        st.dryRun,
			Commands:      st.commands,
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
	return nil
}
