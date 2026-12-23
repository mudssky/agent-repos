package cli

import (
	"context"
	"errors"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/mudssky/agent-repos/internal/i18n"
	"github.com/mudssky/agent-repos/internal/ops"
)

const cloneFlagPath = "path"

type cloneFlags struct {
	ref      bool
	fork     bool
	path     string
	branch   string
	upstream string
	register bool
	desc     string
	tags     []string
}

func bindCloneFlags(sub *cobra.Command, f *cloneFlags, dryRun, includeLazy, recursive, noRecursive *bool) {
	sub.Use = "clone <url | path|@group ...>"
	sub.Example = "  agent-repos clone apps/api\n" +
		"  agent-repos clone @tools\n" +
		"  agent-repos clone hubs/eternity-kingdom --recursive\n" +
		"  agent-repos clone https://github.com/kenn-io/agentsview.git\n" +
		"  agent-repos clone https://codeberg.org/org/tool.git --ref --register --desc \"Reference tool\"\n" +
		"  agent-repos clone git@github.com:me/tool.git --fork --upstream https://github.com/org/tool.git --register"
	sub.Args = cobra.MinimumNArgs(1)
	sub.ValidArgsFunction = completeSelectors
	sub.Flags().BoolVar(&f.ref, "ref", false, "clone as a read-only reference into reference/<platform>/<owner>/<repo> (default)")
	sub.Flags().BoolVar(&f.fork, "fork", false, "clone as a personal fork into forks/<repo>")
	sub.Flags().StringVar(&f.path, cloneFlagPath, "", "override the target workspace-relative checkout path")
	sub.Flags().StringVar(&f.branch, "branch", "", "checkout a specific branch when cloning")
	sub.Flags().StringVar(&f.upstream, "upstream", "", "add an upstream remote URL after cloning (typically used with --fork)")
	sub.Flags().BoolVar(&f.register, "register", false, "register the cloned repository in agent-repos.yaml and update .gitignore")
	sub.Flags().StringVar(&f.desc, "desc", "", "short repository description recorded in agent-repos.yaml (used with --register)")
	sub.Flags().StringSliceVar(&f.tags, "tag", nil, "tags attached to the repository in agent-repos.yaml (used with --register)")
	sub.Flags().BoolVar(includeLazy, "include-lazy", false, "also clone lazy nested repositories when recursing")
	bindRecursiveCloneFlags(sub, recursive, noRecursive)
	sub.Flags().BoolVar(dryRun, "dry-run", false, "preview target path and clone actions without modifying files")
	sub.MarkFlagsMutuallyExclusive("ref", "fork")
}

// looksLikeCloneURL reports whether arg looks like a remote Git URL, SCP remote, or absolute local repo path
// rather than a workspace manifest path or @group selector.
func looksLikeCloneURL(arg string) bool {
	raw := strings.TrimSpace(arg)
	if raw == "" || strings.HasPrefix(raw, "@") || strings.HasPrefix(raw, "!") {
		return false
	}
	if strings.Contains(raw, "://") || filepath.IsAbs(raw) {
		return true
	}
	if colon := strings.IndexByte(raw, ':'); colon > 0 && !strings.Contains(raw[:colon], "/") {
		return true
	}
	return false
}

func validateManifestCloneFlags(cmd *cobra.Command) error {
	for _, flag := range []string{"ref", "fork", cloneFlagPath, "branch", "upstream", "register", "desc", "tag", "dry-run"} {
		if f := cmd.Flags().Lookup(flag); f != nil && f.Changed {
			return errors.New("--" + flag + " is only supported when cloning a remote repository URL (omit it when cloning manifest paths/@groups)")
		}
	}
	return nil
}

func executeCloneCommand(ctx context.Context, l i18n.Language, cmd *cobra.Command, root string, args []string, f cloneFlags, dryRun, includeLazy, recursive, noRecursive, asJSON bool) error {
	if len(args) != 1 {
		return errors.New("clone expects exactly one repository URL")
	}
	mode := ops.CloneModeRef
	if f.fork {
		mode = ops.CloneModeFork
	}
	rep, err := ops.RunClone(ctx, root, ops.CloneOptions{
		URL:         args[0],
		Mode:        mode,
		Path:        f.path,
		Branch:      f.branch,
		Upstream:    f.upstream,
		Register:    f.register,
		Desc:        f.desc,
		Tags:        f.tags,
		Recursive:   recursive,
		NoRecursive: noRecursive,
		IncludeLazy: includeLazy,
		DryRun:      dryRun,
	})
	if err != nil {
		return err
	}
	return ops.RenderCloneReport(l, cmd.OutOrStdout(), rep, asJSON)
}
