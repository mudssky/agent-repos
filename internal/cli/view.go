package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/mudssky/agent-repos/internal/config"
	"github.com/mudssky/agent-repos/internal/gitx"
	"github.com/mudssky/agent-repos/internal/view"
	"github.com/mudssky/agent-repos/internal/workspace"
)

const (
	viewAction = "view"
	viewList   = "list"
	viewCreate = "create"
	runAction  = "run"
)

type viewExitError struct{ *exec.ExitError }

func guardView(root, action string, unsafe bool) error {
	boundary, err := view.Boundary(root)
	if err != nil || boundary == "" {
		return err
	}
	// Commands with alternate discovery paths must opt in after a boundary review.
	allowed := strings.Fields("agent-repos status root catalog list search tree plan commit push pull sync exec workspace prompt")
	if !unsafe && slices.Contains(allowed, action) {
		return nil
	}
	return fmt.Errorf("%s is not supported in a bounded view", action)
}

func bindView(cmd *cobra.Command, dry *bool) {
	cmd.Use = "view create NAME [selectors...] | list | path NAME | run NAME -- COMMAND... | rm NAME"
	cmd.Example = "  repos view create site-ui apps/sitehub libs/ui-kit --dry-run\n  repos view run site-ui -- git --version\n  repos view rm site-ui --dry-run"
	cmd.Args = cobra.MinimumNArgs(1)
	cmd.Flags().String("base-dir", "", "absolute base directory for new views")
	cmd.Flags().String("parent-mode", "", "view parent: directory or worktree")
	cmd.Flags().String("source-branch", "", "filter source branches (use --branch for the new branch)")
	cmd.Flags().BoolVar(dry, "dry-run", false, "preview view creation or removal without writing")
}

func viewCommand(cmd *cobra.Command, root string, args []string, rf workspace.Filter, dry, asJSON bool) error {
	source, err := filepath.EvalSymlinks(root)
	if err != nil {
		return err
	}
	if err := gitx.Checkout(source); err != nil {
		return err
	}
	if err := validateViewArgs(cmd, args, rf, dry); err != nil {
		return err
	}
	action := args[0]
	if action == viewList {
		views, err := view.List(source)
		if err != nil {
			return err
		}
		if asJSON {
			return json.NewEncoder(cmd.OutOrStdout()).Encode(views)
		}
		for _, v := range views {
			fmt.Fprintf(cmd.OutOrStdout(), "%s\t%s\t%s\n", v.Name, v.Status, v.Root)
		}
		return nil

	}
	name := args[1]
	if !dry && action != "path" {
		release, err := view.Lock(source, name)
		if err != nil {
			return err
		}
		defer release()
	}
	if action == viewCreate {
		v, err := planView(cmd, source, name, args[2:], rf)
		if err != nil {
			return err
		}
		if !dry {
			if err := v.Create(); err != nil {
				return err
			}
		}
		return printView(cmd, v, action, dry, asJSON)
	}
	v, err := view.Lookup(source, name)
	if err != nil {
		return err
	}
	if action == "rm" {
		if err := v.Remove(dry); err != nil {
			return err
		}
		return printView(cmd, v, action, dry, asJSON)
	}
	if _, err := view.Open(v.Root); err != nil {
		return err
	}
	if action == runAction {
		return runInView(cmd, v, args[2:])
	}
	if asJSON {
		return json.NewEncoder(cmd.OutOrStdout()).Encode(v.Root)
	}
	fmt.Fprintln(cmd.OutOrStdout(), v.Root)
	return nil
}

func planView(cmd *cobra.Command, source, name string, selectors []string, rf workspace.Filter) (*view.View, error) {
	overrides := map[string]string{}
	for flag, key := range map[string]string{"base-dir": "view.baseDir", "parent-mode": "view.parentMode"} {
		if cmd.Flags().Changed(flag) {
			overrides[key], _ = cmd.Flags().GetString(flag)
		}
	}
	cfg, err := config.Resolve(source, overrides)
	if err != nil {
		return nil, err
	}
	branch := rf.Branch
	rf.Branch, _ = cmd.Flags().GetString("source-branch")
	members, err := workspace.ViewMembers(cmd.Context(), source, selectors, rf)
	if err != nil {
		return nil, err
	}
	return view.Plan(source, name, branch, cfg.View, members)
}

func printView(cmd *cobra.Command, v *view.View, action string, dry, asJSON bool) error {
	if dry && action == viewCreate {
		v.Status = "planned"
	}
	if asJSON {
		return json.NewEncoder(cmd.OutOrStdout()).Encode(struct {
			*view.View
			Action string `json:"action"`
			DryRun bool   `json:"dryRun"`
		}{v, action, dry})
	}
	if dry {
		action = "dry-run " + action
	}
	out := cmd.OutOrStdout()
	fmt.Fprintf(out, "%s %s (%s) %s\n", action, v.Name, v.ParentMode, v.Root)
	for _, m := range v.Members {
		fmt.Fprintf(out, "  %s  %s  %s\n", m.Path, m.Head, v.Branch)
	}
	return nil
}

func runInView(cmd *cobra.Command, v *view.View, argv []string) error {
	child := exec.CommandContext(cmd.Context(), argv[0], argv[1:]...) //nolint:gosec // explicitly requested argv, no shell evaluation
	child.Dir = v.Root
	if runtime.GOOS != "windows" {
		child.Cancel = func() error { return child.Process.Signal(os.Interrupt) }
		child.WaitDelay = 3 * time.Second
	}
	child.Stdin, child.Stdout, child.Stderr = cmd.InOrStdin(), cmd.OutOrStdout(), cmd.ErrOrStderr()
	for _, item := range gitx.CleanGitEnv() {
		if !strings.HasPrefix(item, "PWD=") {
			child.Env = append(child.Env, item)
		}
	}
	child.Env = append(child.Env, "PWD="+v.Root, "AGENT_REPOS_VIEW_ROOT="+v.Root, "AGENT_REPOS_NO_UPWARD=1")
	err := child.Run()
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return &viewExitError{exit}
	}
	return err
}

func validateViewArgs(cmd *cobra.Command, args []string, rf workspace.Filter, dry bool) error {
	action := args[0]
	dash := cmd.ArgsLenAtDash()
	if action != viewCreate && (rf.HasDynamic() || rf.Exact || cmd.Flags().Changed("parent-mode") || cmd.Flags().Changed("base-dir") || cmd.Flags().Changed("source-branch")) {
		return errors.New("creation options require view create")
	}
	if dry && action != viewCreate && action != "rm" {
		return errors.New("--dry-run requires view create or rm")
	}
	switch action {
	case viewList:
		if len(args) != 1 {
			return errors.New("usage: view list")
		}
		return nil
	case viewCreate:
		if len(args) < 2 || dash >= 0 {
			return errors.New("usage: view create NAME [selectors...]")
		}
	case runAction:
		if dash != 2 || len(args) <= 2 {
			return errors.New("usage: view run NAME -- COMMAND [args...]")
		}
	case "path", "rm":
		if len(args) != 2 {
			return fmt.Errorf("usage: view %s NAME", action)
		}
	default:
		return fmt.Errorf("unknown view action %q", action)
	}
	return nil
}
