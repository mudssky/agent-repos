package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"
)

var version = "dev"

func main() {
	cli := command()
	if err := cli.Execute(); err != nil {
		if asJSON, _ := cli.PersistentFlags().GetBool("json"); asJSON {
			if !isReportedError(err) {
				_ = json.NewEncoder(os.Stderr).Encode(map[string]string{"error": err.Error()})
			}
		} else {
			fmt.Fprintln(os.Stderr, commandLanguage(cli).diagnostic(err))
		}
		os.Exit(1)
	}
}

func command() *cobra.Command {
	var dir string
	var d delivery
	var agent bool
	var expectState []string
	var concurrency int
	var execTimeout time.Duration
	var failFast, stream, runRecursive, runDryRun, configGlobal, listAbs bool
	var includeLazy, showAll, mvDrop bool
	var initTemplate string
	var initGitInit, initScan bool
	var addBranch, addRemote string
	var addLazy bool
	var rf repoFilter
	var verbose, asJSON, locked, initMissing, behindOnly, fetch, noFetch, showFiles bool
	cli := &cobra.Command{Use: "agent-repos", Version: version, Short: "Inspect and safely deliver changes across a multi-repo Git workspace", SilenceUsage: true, SilenceErrors: true, Args: cobra.NoArgs}
	cli.Flags().Bool("version", false, "print version")
	cli.Flags().BoolVar(&showFiles, "files", false, "include unstaged and untracked file paths")
	cli.AddCommand(updateCommand())
	flags := cli.PersistentFlags()
	flags.Bool("plain", false, "disable the interactive menu and automatic checks")
	flags.String("lang", "", "interface language: auto, zh-CN, en")
	flags.IntVarP(&concurrency, "concurrency", "j", 0, "override worker concurrency limit (1-32; 0 uses safe tiered defaults)")
	cli.PersistentPreRunE = func(cmd *cobra.Command, _ []string) error {
		v, _ := cmd.Flags().GetString("lang")
		if err := validatePref("ui.language", v); err != nil {
			return fmt.Errorf("--lang: %w", err)
		}
		if _, err := resolveConcurrency(concurrency, cmd.Flags().Changed("concurrency"), defaultLocalConcurrency()); err != nil {
			return err
		}
		return nil
	}
	installHelp(cli)
	cli.Example = "  agent-repos\n  agent-repos plan --json\n  agent-repos status --json\n  agent-repos menu\n  agent-repos config set ui.language zh-CN"
	flags.StringVarP(&dir, "directory", "C", ".", "workspace root")
	flags.BoolVar(&asJSON, "json", false, "print machine-readable status")
	flags.BoolVarP(&verbose, "verbose", "v", false, "show upstream and skipped repositories")
	run := func(cmd *cobra.Command, args []string) error {
		l := commandLanguage(cmd)
		action := cmd.Name()
		if action == "config" && configGlobal {
			return l.configure(cmd.OutOrStdout(), "", args, asJSON, true)
		}
		dirExplicit := cmd.Root().PersistentFlags().Changed("directory")
		root, err := resolveWorkspaceRoot(dir, dirExplicit)
		if err != nil {
			return err
		}
		if action == "config" {
			return l.configure(cmd.OutOrStdout(), root, args, asJSON, false)
		}
		if action == "mv" {
			rep, err := runMoveRepo(root, args[0], args[1], mvOptions{DryRun: runDryRun, Drop: mvDrop})
			if err != nil {
				return err
			}
			return l.renderMoveReport(cmd.OutOrStdout(), rep, asJSON)
		}
		if action == "adopt" {
			rep, err := runAdopt(root, adoptOptions{DryRun: runDryRun, Selectors: args})
			if err != nil {
				return err
			}
			return l.renderAdoptReport(cmd.OutOrStdout(), rep, asJSON)
		}
		if action == "add" {
			targetPath := ""
			if len(args) > 1 {
				targetPath = args[1]
			}
			rep, err := runAddRepo(root, addRepoOptions{
				Target: args[0],
				Path:   targetPath,
				Branch: addBranch,
				Remote: addRemote,
				Lazy:   addLazy,
				DryRun: runDryRun,
			})
			if err != nil {
				return err
			}
			return l.renderAddReport(cmd.OutOrStdout(), rep, asJSON)
		}
		if action == "doctor" {
			concurrencyChanged := cmd.Flags().Changed("concurrency")
			localLimit, err := resolveConcurrency(concurrency, concurrencyChanged, defaultLocalConcurrency())
			if err != nil {
				return err
			}
			ctx := cmd.Context()
			if ctx == nil {
				ctx = context.Background()
			}
			rep := runDoctor(ctx, root, localLimit)
			if err := l.renderDoctorReport(cmd.OutOrStdout(), rep, asJSON); err != nil {
				return err
			}
			if !rep.OK {
				err := fmt.Errorf("doctor found %d error(s)", rep.Errors)
				if asJSON {
					return reportedError{err: err}
				}
				return err
			}
			return nil
		}
		selectors := args
		var execCmdArgs []string
		var runScriptName string
		if action == "exec" {
			dash := cmd.ArgsLenAtDash()
			if dash < 0 || dash >= len(args) {
				return fmt.Errorf("expected command after '--', e.g. agent-repos exec [selectors...] -- <command> [args...]")
			}
			selectors = args[:dash]
			execCmdArgs = args[dash:]
		}
		if action == "run" {
			dash := cmd.ArgsLenAtDash()
			head := args
			if dash >= 0 {
				head = args[:dash]
				execCmdArgs = args[dash:]
			}
			if len(head) > 0 {
				runScriptName = head[0]
				selectors = head[1:]
			} else {
				selectors = nil
			}
		}
		if action == "init" {
			if _, err := scaffoldWorkspace(root, initTemplate, cmd.Flags().Changed("template"), initGitInit); err != nil {
				return err
			}
			if initScan {
				rep, err := runAdopt(root, adoptOptions{DryRun: runDryRun, Selectors: selectors})
				if err != nil {
					return err
				}
				return l.renderAdoptReport(cmd.OutOrStdout(), rep, asJSON)
			}
		}
		if initMissing && (len(selectors) > 0 || rf.Exact || rf.hasDynamic()) {
			return fmt.Errorf("sync --init requires the whole workspace")
		}
		if locked && !runDryRun {
			if len(selectors) > 0 || rf.Exact || rf.hasDynamic() {
				return fmt.Errorf("sync --locked operates on all submodules; omit the selector")
			}
			if err := restorePins(root, 0); err != nil {
				return err
			}
		} else if locked && (len(selectors) > 0 || rf.Exact || rf.hasDynamic()) {
			return fmt.Errorf("sync --locked operates on all submodules; omit the selector")
		}
		concurrencyChanged := cmd.Flags().Changed("concurrency")
		localLimit, err := resolveConcurrency(concurrency, concurrencyChanged, defaultLocalConcurrency())
		if err != nil {
			return err
		}
		netLimit, err := resolveConcurrency(concurrency, concurrencyChanged, defaultNetworkConcurrency())
		if err != nil {
			return err
		}
		ctx := cmd.Context()
		if ctx == nil {
			ctx = context.Background()
		}
		var w *workspace
		doInit := (action == "init" || initMissing) && !runDryRun
		if doInit {
			initOpts := initOptions{includeLazy: includeLazy}
			if action == "init" && len(selectors) > 0 {
				pre, err := discoverWithConcurrency(ctx, root, false, localLimit)
				if err != nil {
					return err
				}
				picked, err := pre.selectReposWithExcludes(selectors, false)
				if err != nil {
					return err
				}
				targets := map[string]bool{}
				for _, r := range picked {
					targets[r.Path] = true
				}
				initOpts.targets = targets
			}
			w, err = discoverWithOptions(ctx, root, true, initOpts, localLimit)
		} else {
			w, err = discoverWithConcurrency(ctx, root, false, localLimit)
		}
		if err != nil {
			return err
		}
		out := cmd.OutOrStdout()
		if action == "run" {
			execLimit, err := resolveConcurrency(concurrency, concurrencyChanged, defaultExecConcurrency())
			if err != nil {
				return err
			}
			return l.executeRunCommand(ctx, out, cmd.ErrOrStderr(), runRequest{
				Root:        root,
				Workspace:   w,
				ScriptName:  runScriptName,
				Selectors:   selectors,
				ExtraArgs:   execCmdArgs,
				Filter:      rf,
				Recursive:   runRecursive,
				DryRun:      runDryRun,
				Stream:      stream,
				AsJSON:      asJSON,
				LocalLimit:  localLimit,
				ExecLimit:   execLimit,
				Timeout:     execTimeout,
				TimeoutSet:  cmd.Flags().Changed("timeout"),
				FailFast:    failFast,
				FailFastSet: cmd.Flags().Changed("fail-fast"),
			})
		}
		repos, err := w.selectAndFilter(ctx, selectors, rf, localLimit)
		if err != nil {
			return err
		}
		if repos == nil {
			repos = []repository{}
		}
		if runDryRun && (action == "sync" || action == "commit" || action == "push") {
			whole := isWholeWorkspace(selectors, rf)
			scope := &workspace{repos: repos}
			if whole {
				scope.skipped = w.skipped
			}
			ps := planScope{
				Selectors:      append([]string(nil), selectors...),
				Exact:          rf.Exact,
				Since:          rf.Since,
				Dirty:          rf.Dirty,
				Clean:          rf.Clean,
				Staged:         rf.Staged,
				Behind:         rf.Behind,
				Ahead:          rf.Ahead,
				Branch:         rf.Branch,
				Kind:           rf.Kind,
				Remote:         rf.Remote,
				WholeWorkspace: whole,
			}
			actionID := action
			switch action {
			case "sync":
				switch {
				case initMissing:
					actionID = "init-sync"
				case locked:
					actionID = "locked"
				case behindOnly:
					actionID = "behind"
				}
			case "commit":
				switch {
				case d.snapshot && d.push:
					actionID = "snapshot-push"
				case d.snapshot:
					actionID = "snapshot"
				case d.syncFirst && d.push:
					actionID = "sync-commit-push"
				case d.syncFirst:
					actionID = "sync-commit"
				case d.push:
					actionID = "commit-push"
				}
			case "push":
				if d.syncFirst {
					actionID = "sync-push"
				}
			}
			return l.renderDryRun(out, scope, actionID, ps, verbose, asJSON)
		}
		if action == "list" {
			paths := make([]string, 0, len(repos))
			for _, r := range repos {
				if listAbs {
					paths = append(paths, r.dir)
				} else {
					paths = append(paths, r.Path)
				}
			}
			if asJSON {
				enc := json.NewEncoder(out)
				enc.SetIndent("", "  ")
				return enc.Encode(paths)
			}
			for _, p := range paths {
				fmt.Fprintln(out, p)
			}
			return nil
		}
		if action == "exec" {
			if stream && asJSON {
				return fmt.Errorf("--stream and --json cannot be combined")
			}
			execLimit, err := resolveConcurrency(concurrency, concurrencyChanged, defaultExecConcurrency())
			if err != nil {
				return err
			}
			rep, execErr := runExecInRepos(ctx, repos, execOptions{
				Command:     execCmdArgs,
				Concurrency: execLimit,
				Timeout:     execTimeout,
				FailFast:    failFast,
				Stream:      stream,
				StreamOut:   out,
				StreamErr:   cmd.ErrOrStderr(),
			})
			if renderErr := l.renderExecReport(out, rep, asJSON, stream); renderErr != nil {
				return renderErr
			}
			if execErr != nil {
				if asJSON {
					return reportedError{err: execErr}
				}
				return execErr
			}
			return nil
		}
		if len(expectState) > 0 && (action == "auto" || action == "commit" || action == "push" || action == "sync") {
			drifts, driftErr := verifyExpectedState(repos, expectState)
			if driftErr != nil {
				rep := executionReport{
					Action:       action,
					Success:      false,
					Error:        driftErr.Error(),
					Drift:        drifts,
					Results:      []repoResult{},
					Repositories: repos,
				}
				drifted := map[string]string{}
				for _, dr := range drifts {
					drifted[dr.Path] = dr.Reason
				}
				for _, r := range repos {
					if reason, ok := drifted[r.Path]; ok {
						rep.Results = append(rep.Results, repoResult{
							Path: r.Path, Operation: action, Status: "failed", BeforeHead: r.Head, Error: reason,
						})
					} else {
						rep.Results = append(rep.Results, repoResult{
							Path: r.Path, Operation: action, Status: "not_run", BeforeHead: r.Head,
						})
					}
				}
				_ = l.renderExecutionReport(out, rep, asJSON)
				if asJSON {
					return reportedError{err: driftErr}
				}
				return driftErr
			}
		}
		if fetch || d.syncFirst {
			if err := refreshWithConcurrency(ctx, repos, netLimit); err != nil {
				return err
			}
			w, err = discoverWithConcurrency(ctx, root, false, localLimit)
			if err != nil {
				return err
			}
			w.refreshed = true
			repos, err = w.selectAndFilter(ctx, selectors, rf, localLimit)
			if err != nil {
				return err
			}
			if repos == nil {
				repos = []repository{}
			}
		}
		resolve := action == "auto" && slices.ContainsFunc(repos, func(r repository) bool { return r.Conflicts > 0 })
		if agent || (action == "auto" && !resolve) {
			a, err := loadAgent(root, "commit")
			if err != nil {
				return err
			}
			if len(a.args) == 0 {
				return fmt.Errorf("no commitCommand configured; use commit -m or configure commitCommand in repos.local.yaml")
			}
			d.agent = &a
		}
		var execReport *executionReport
		if action == "auto" || action == "commit" || action == "push" || (action == "sync" && !locked) {
			if resolve {
				err = resolveConflicts(root, repos, d.note)
			} else if action == "sync" {
				var rep executionReport
				if behindOnly {
					rep, err = syncBehindWithOptions(ctx, repos, netLimit)
				} else {
					rep, err = syncReposWithOptions(ctx, repos, netLimit)
				}
				execReport = &rep
			} else {
				d.pushOnly = action == "push"
				d.push = d.push || d.pushOnly
				d.netConcurrency = netLimit
				var rep executionReport
				rep, err = d.executeWithReport(repos)
				execReport = &rep
			}
			if err != nil {
				if execReport != nil {
					if afterW, scanErr := discoverWithConcurrency(ctx, root, false, localLimit); scanErr == nil {
						if afterRepos, selErr := afterW.selectAndFilter(ctx, selectors, rf, localLimit); selErr == nil {
							if showFiles {
								afterRepos = withFiles(afterRepos)
							}
							execReport.Repositories = afterRepos
						}
					}
					execReport.Success = false
					if execReport.Error == "" {
						execReport.Error = err.Error()
					}
					_ = l.renderExecutionReport(out, *execReport, asJSON)
					wrapped := fmt.Errorf("%w; inspect status before retrying", err)
					if asJSON {
						return reportedError{err: wrapped}
					}
					return wrapped
				}
				return fmt.Errorf("%w; inspect status before retrying", err)
			}
			w, err = discoverWithConcurrency(ctx, root, false, localLimit)
			if err != nil {
				return err
			}
			repos, err = w.selectAndFilter(ctx, selectors, rf, localLimit)
			if err != nil {
				return err
			}
			if repos == nil {
				repos = []repository{}
			}
		}
		if showFiles {
			repos = withFiles(repos)
			w.repos = withFiles(w.repos)
		}
		if execReport != nil {
			execReport.Repositories = repos
			if asJSON {
				return l.renderExecutionReport(out, *execReport, true)
			}
			if err := l.renderExecutionReport(out, *execReport, false); err != nil {
				return err
			}
		}
		plainMode, _ := cmd.Flags().GetBool("plain")
		dispOpts := displayOptions{
			Plain:         plainMode,
			ShowAll:       showAll,
			ExplicitScope: len(selectors) > 0 || rf.hasDynamic(),
		}
		if cfg, cfgErr := settings(root); cfgErr == nil {
			dispOpts.Columns = cfg["ui.columns"]
			dispOpts.Icons = cfg["ui.icons"]
		}
		if action == cli.Name() && !asJSON {
			return l.overviewWithOptions(out, w, verbose, dispOpts)
		}
		if action == "menu" && !asJSON {
			return menu(cmd, root, w, verbose, noFetch)
		}
		if action == "plan" {
			whole := isWholeWorkspace(selectors, rf)
			scope := &workspace{repos: repos}
			if whole {
				scope.skipped = w.skipped
			}
			choices, err := l.recommend(root, scope, false)
			if err != nil {
				return err
			}
			if !whole {
				// Initialization is workspace-wide, even if only one checkout is missing.
				choices = slices.DeleteFunc(choices, func(c choice) bool { return c.action == "init" || c.action == "init-sync" })
			}
			ps := planScope{
				Selectors:      append([]string(nil), selectors...),
				Exact:          rf.Exact,
				Since:          rf.Since,
				Dirty:          rf.Dirty,
				Clean:          rf.Clean,
				Staged:         rf.Staged,
				Behind:         rf.Behind,
				Ahead:          rf.Ahead,
				Branch:         rf.Branch,
				Kind:           rf.Kind,
				Remote:         rf.Remote,
				WholeWorkspace: whole,
			}
			return l.renderPlan(out, scope, choices, ps, verbose, asJSON)
		}
		if verbose && !asJSON {
			for _, skip := range w.skipped {
				fmt.Fprintf(cmd.ErrOrStderr(), l.t("display.skip_update_none"), skip)
			}
		}
		encoder := json.NewEncoder(out)
		encoder.SetIndent("", "  ")
		if action == "workspace" {
			folders := []map[string]string{{"path": ".", "name": "root"}}
			for _, r := range repos {
				if r.Path != "." && !r.Missing {
					folderPath := r.Path
					if r.Kind == "linked" {
						folderPath = r.dir
					}
					folders = append(folders, map[string]string{"path": folderPath, "name": r.Path})
				}
			}
			return encoder.Encode(map[string]any{"folders": folders, "settings": map[string]bool{"git.autoRepositoryDetection": false, "git.detectSubmodules": false}})
		}
		if asJSON {
			return encoder.Encode(repos)
		}
		if resolve {
			fmt.Fprintln(out, l.t("display.resolutions_staged"))
		}
		if action == "prompt" {
			return l.handoff(out, root, repos, d.note)
		}
		return l.displayWithOptions(out, repos, action == "tree", verbose, dispOpts)
	}
	cli.RunE = run
	aliases := map[string][]string{
		"status": {"st"},
		"plan":   {"p"},
		"exec":   {"x"},
		"run":    {"r"},
		"commit": {"ci"},
		"list":   {"ls"},
	}
	for _, item := range []struct{ name, desc string }{
		{"status", "Show local Git status without fetching"},
		{"list", "Print matching repository paths, one per line"},
		{"plan", "Preview recommended actions and sync blockers without fetching"},
		{"menu", "Open the interactive quick-action menu for sync, commit, push, and conflicts"},
		{"tree", "Show nested repository paths and branches"},
		{"init", "Clone missing repositories and initialize submodules from trusted manifests"},
		{"adopt", "Scan unmanaged local Git repositories and add them to repos.yaml and .gitignore"},
		{"add", "Clone or adopt a single repository and record it in repos.yaml and .gitignore"},
		{"mv", "Move or archive a manifest-declared repository and update repos.yaml and .gitignore"},
		{"sync", "Fetch and fast-forward clean tracking branches"},
		{"config", "Inspect or edit workspace-local settings and optional agent CLI commands"},
		{"doctor", "Run read-only diagnostics on Git, manifests, ignore rules, branches, and configuration"},
		{"auto", "Run configured agent CLI to resolve text conflicts or commit staged changes"},
		{"commit", "Commit staged files, optionally update snapshots and push"},
		{"push", "Push existing ahead commits, children first"},
		{"exec", "Run a command concurrently across selected repositories with a safe worker limit"},
		{"run", "List or run named scripts declared in repos.yaml (root by default, -r across repositories)"},
		{"workspace", "Print a VS Code workspace file for the workspace root"},
		{"prompt", "Print a read-only handoff for a coding agent"},
	} {
		sub := &cobra.Command{Use: item.name + " [path|@group ...]", Aliases: aliases[item.name], Short: item.desc, Args: cobra.ArbitraryArgs, RunE: run}
		if item.name == "list" {
			sub.Flags().BoolVar(&listAbs, "abs", false, "print absolute repository paths")
		}
		if item.name == "exec" {
			sub.Use = "exec [path|@group ...] -- <command> [args...]"
			sub.Example = "  agent-repos exec -- git status -s\n  agent-repos exec --since 30d '!@docs' -- go test ./...\n  agent-repos exec --stream @product -- make test"
			sub.Flags().DurationVar(&execTimeout, "timeout", defaultExecTimeout, "per-repository command timeout (0 disables timeout)")
			sub.Flags().BoolVar(&failFast, "fail-fast", false, "cancel remaining repositories after the first failure")
			sub.Flags().BoolVar(&stream, "stream", false, "stream output line-by-line with [repo] prefixes instead of buffering")
		}
		if item.name == "run" {
			sub.Use = "run [script] [path|@group ...] [-- args...]"
			sub.Example = "  agent-repos run\n  agent-repos run check\n  agent-repos run -r test --since 30d --stream\n  agent-repos run -r test --dry-run --json"
			sub.Flags().BoolVarP(&runRecursive, "recursive", "r", false, "run script concurrently across selected repositories (like pnpm -r)")
			sub.Flags().BoolVar(&runDryRun, "dry-run", false, "preview target repositories and commands without executing")
			sub.Flags().DurationVar(&execTimeout, "timeout", defaultExecTimeout, "per-repository command timeout (0 disables timeout)")
			sub.Flags().BoolVar(&failFast, "fail-fast", false, "cancel remaining repositories after the first failure")
			sub.Flags().BoolVar(&stream, "stream", false, "stream output line-by-line with [repo] prefixes instead of buffering")
		}
		if item.name == "config" {
			sub.Use = "config [init | set KEY VALUE | unset KEY]"
			sub.Example = "  agent-repos config init\n  agent-repos config --global set ui.language zh-CN\n  agent-repos config set commitCommand '[\"claude\",\"-p\"]'"
			sub.Args = cobra.MaximumNArgs(3)
			sub.Flags().BoolVar(&configGlobal, "global", false, "inspect or edit user-level global defaults (~/.config/agent-repos/config.yaml)")
		}
		if item.name == "adopt" {
			sub.Use = "adopt [path ...]"
			sub.Example = "  agent-repos adopt --dry-run\n  agent-repos adopt\n  agent-repos adopt apps tools --json"
			sub.Args = cobra.ArbitraryArgs
			sub.Flags().BoolVar(&runDryRun, "dry-run", false, "preview repositories, remotes, groups, and .gitignore rules without writing")
		}
		if item.name == "add" {
			sub.Use = "add <url|repo> [path]"
			sub.Example = "  agent-repos add https://github.com/org/tool.git tools/tool\n  agent-repos add api apps/api --remote team --branch main\n  agent-repos add old archive/old --lazy --dry-run"
			sub.Args = cobra.RangeArgs(1, 2)
			sub.Flags().StringVar(&addBranch, "branch", "", "expected branch name for the added repository")
			sub.Flags().StringVar(&addRemote, "remote", "", "remote alias from repos.yaml when passing a short repository name")
			sub.Flags().BoolVar(&addLazy, "lazy", false, "mark the added repository as lazy (do not clone now)")
			sub.Flags().BoolVar(&runDryRun, "dry-run", false, "preview manifest and clone changes without modifying files")
		}
		if item.name == "mv" {
			sub.Use = "mv <src> <dst>"
			sub.Example = "  agent-repos mv apps/old archive/old\n  agent-repos mv apps/old archive/old --dry-run --json\n  agent-repos mv apps/old archive/old --drop"
			sub.Args = cobra.ExactArgs(2)
			sub.ValidArgsFunction = completeMoveArgs
			sub.Flags().BoolVar(&runDryRun, "dry-run", false, "preview directory, manifest, and .gitignore changes without modifying files")
			sub.Flags().BoolVar(&mvDrop, "drop", false, "remove the local checkout after verifying it is clean and pushed")
		}
		if item.name == "init" {
			sub.Use = "init [path|@group ...]"
			sub.Args = cobra.ArbitraryArgs
			sub.ValidArgsFunction = completeSelectors
			sub.Flags().BoolVar(&includeLazy, "include-lazy", false, "also clone lazy/archive repositories when no selector is given")
			sub.Flags().StringVar(&initTemplate, "template", "", "scaffold template for a new repos.yaml: minimal, workspace, hybrid-submodules, monorepo-hub")
			sub.Flags().BoolVar(&initGitInit, "git-init", false, "initialize a Git repository if the workspace root is not yet one")
			sub.Flags().BoolVar(&initScan, "scan", false, "scan and adopt unmanaged local Git repositories into repos.yaml (same as adopt)")
			sub.Flags().BoolVar(&runDryRun, "dry-run", false, "preview scan/adopt changes without writing (used with --scan)")
		}
		if item.name == "menu" || item.name == "doctor" {
			sub.Use = item.name
			sub.Args = cobra.NoArgs
		}
		if item.name != "config" && item.name != "init" && item.name != "adopt" && item.name != "add" && item.name != "mv" && item.name != "menu" && item.name != "doctor" {
			if item.name == "run" {
				sub.ValidArgsFunction = completeRunArgs
			} else {
				sub.ValidArgsFunction = completeSelectors
			}
			sub.Flags().BoolVar(&rf.Exact, "exact", false, "match exact repository paths without descending into children")
			sub.Flags().StringVar(&rf.Since, "since", "", "include only repositories with commits since duration/date (e.g. 30d, 2w, 2026-11-16)")
			sub.Flags().BoolVar(&rf.Dirty, "dirty", false, "include only repositories with unstaged, untracked, staged, or conflicted changes")
			sub.Flags().BoolVar(&rf.Clean, "clean", false, "include only clean repositories")
			sub.Flags().BoolVar(&rf.Staged, "staged", false, "include only repositories with staged changes")
			sub.Flags().BoolVar(&rf.Ahead, "ahead", false, "include only repositories ahead of upstream")
			sub.Flags().StringVar(&rf.Branch, "branch", "", "include only repositories whose branch matches pattern (exact or glob)")
			sub.Flags().StringVar(&rf.Kind, "kind", "", "include only repositories of kind: root, clone, submodule, linked")
			sub.Flags().StringVar(&rf.Remote, "remote", "", "include only repositories matching remote alias or platform (e.g. github, gitea)")
			if item.name != "sync" {
				sub.Flags().BoolVar(&rf.Behind, "behind", false, "include only repositories behind upstream")
			}
		}
		if item.name == "sync" || item.name == "commit" || item.name == "push" {
			sub.Flags().BoolVar(&runDryRun, "dry-run", false, "preview target repositories, order, and blockers without modifying repositories")
		}
		if item.name == "sync" || item.name == "commit" || item.name == "push" || item.name == "auto" {
			sub.Flags().StringSliceVar(&expectState, "expect-state", nil, "require state fingerprint(s) from plan --json before executing (fp1:<hash> or <path>=rfp1:<hash>)")
		}
		if item.name == "status" || item.name == "plan" || item.name == "tree" {
			sub.Flags().BoolVar(&showFiles, "files", false, "include unstaged and untracked file paths")
		}
		if item.name == "menu" {
			sub.Flags().String("style", "", "menu style: dashboard, compact, plain")
			sub.Flags().String("theme", "", "color theme: auto, light, dark, mono")
			sub.Flags().BoolVar(&noFetch, "no-fetch", false, "skip automatic remote and version checks in the menu")
		}
		if item.name == "auto" || item.name == "prompt" || item.name == "commit" {
			sub.Flags().StringVar(&d.note, "note", "", "additional agent instructions")
		}
		if item.name == "commit" {
			sub.Flags().BoolVar(&agent, "agent", false, "generate a title for each staged diff using configured commitCommand")
			sub.Flags().StringVarP(&d.message, "message", "m", "", "commit message")
			sub.MarkFlagsMutuallyExclusive("message", "agent")
			sub.Flags().BoolVar(&d.push, "push", false, "push new and existing ahead commits")
			sub.Flags().BoolVar(&d.snapshot, "snapshot", false, "record changed submodule pointers in selected parents")
			sub.Flags().BoolVar(&d.syncFirst, "sync-first", false, "fast-forward other clean behind checkouts first")
		}
		if item.name == "push" {
			sub.Flags().BoolVar(&d.syncFirst, "sync-first", false, "fast-forward other clean behind checkouts first")
		}
		if item.name == "status" {
			sub.Flags().BoolVar(&fetch, "fetch", false, "refresh origin tracking branches before reporting status")
			sub.Flags().BoolVar(&showAll, "all", false, "include lazy uncloned repositories in table output")
		}
		if item.name == "tree" {
			sub.Flags().BoolVar(&showAll, "all", false, "include lazy uncloned repositories in table output")
		}
		if item.name == "sync" {
			sub.Flags().BoolVar(&initMissing, "init", false, "initialize missing checkouts before syncing")
			sub.Flags().BoolVar(&includeLazy, "include-lazy", false, "also clone lazy/archive repositories when used with --init")
			sub.Flags().BoolVar(&locked, "locked", false, "restore submodules to indexed commits, without pulling branches")
			sub.Flags().BoolVar(&behindOnly, "behind", false, "fast-forward only clean tracking branches that are already behind")
			sub.MarkFlagsMutuallyExclusive("init", "locked", "behind")
		}
		cli.AddCommand(sub)
	}
	cli.InitDefaultCompletionCmd()
	return cli
}

type displayOptions struct {
	Columns       string
	Icons         string
	Plain         bool
	ShowAll       bool
	ExplicitScope bool
}

func (l language) display(out io.Writer, repos []repository, tree, verbose bool) error {
	return l.displayWithOptions(out, repos, tree, verbose, displayOptions{})
}

func (l language) displayWithOptions(out io.Writer, repos []repository, tree, verbose bool, opts displayOptions) error {
	visible := make([]repository, 0, len(repos))
	hiddenLazy := 0
	for _, r := range repos {
		if r.isLazyUncloned() && !verbose && !opts.ShowAll && !opts.ExplicitScope {
			hiddenLazy++
			continue
		}
		visible = append(visible, r)
	}
	if len(visible) == 0 && hiddenLazy == 0 {
		fmt.Fprintln(out, l.t("display.no_matches"))
		return nil
	}
	if len(visible) > 0 {
		cols := resolveColumns(opts.Columns, visible)
		iconMode := resolveIconMode(opts.Icons, out, opts.Plain)
		table := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
		headers := make([]string, len(cols))
		for i, col := range cols {
			headers[i] = l.columnHeader(col)
		}
		fmt.Fprintln(table, strings.Join(headers, "\t"))
		printed := map[string]bool{}
		for _, r := range visible {
			name := r.Path
			if tree && name != "." {
				var parts []string
				for _, component := range strings.Split(path.Dir(name), "/") {
					if component == "." {
						continue
					}
					parts = append(parts, component)
					parent := strings.Join(parts, "/")
					if !printed[parent] {
						fmt.Fprintf(table, "%s%s/%s\n", strings.Repeat("  ", len(parts)), component, strings.Repeat("\t", len(cols)-1))
						printed[parent] = true
					}
				}
				printed[name] = true
				name = strings.Repeat("  ", len(parts)+1) + path.Base(name)
			}
			states := []string{}
			if r.Operation != "" {
				states = append(states, r.Operation)
			}
			if r.isLazyUncloned() {
				states = append(states, l.t("common.lazy"))
			} else if r.Missing {
				states = append(states, l.t("common.missing"))
			}
			if r.Conflicts > 0 {
				states = append(states, l.tf("common.conflicts_count", r.Conflicts))
			}
			if r.Changes == 1 {
				states = append(states, l.t("common.one_change"))
			} else if r.Changes > 0 {
				states = append(states, l.tf("common.many_changes", r.Changes))
			}
			if r.Staged {
				states = append(states, l.t("common.staged"))
			}
			if len(r.UnstagedFiles) > 0 {
				states = append(states, l.t("common.prefix_unstaged")+names(r.UnstagedFiles))
			}
			if len(r.UntrackedFiles) > 0 {
				states = append(states, l.t("common.prefix_untracked")+names(r.UntrackedFiles))
			}
			if r.Ahead > 0 {
				states = append(states, fmt.Sprintf("↑%d", r.Ahead))
			}
			if r.Behind > 0 {
				states = append(states, fmt.Sprintf("↓%d", r.Behind))
			}
			if r.PointerChanged {
				states = append(states, l.t("common.snapshot_differs"))
			}
			if r.Kind == "submodule" && r.Target == "" {
				states = append(states, l.t("common.pinned"))
			} else if !r.Missing && r.Upstream == "" {
				states = append(states, l.t("common.no_upstream"))
			}
			if r.Target == "." {
				states = append(states, l.t("common.parent_branch_required"))
			} else if !r.Missing && r.Target != "" && r.Branch != r.Target {
				states = append(states, l.t("common.prefix_target")+r.Target)
			}
			if len(states) == 0 {
				states = append(states, l.t("common.clean"))
			}
			if verbose && r.Upstream != "" {
				states = append(states, r.Upstream)
			}
			statusText := strings.Join(states, ", ")
			cells := make([]string, len(cols))
			for i, col := range cols {
				switch col {
				case "path":
					cells[i] = name
				case "remote":
					cells[i] = formatRemoteCell(r, iconMode)
				case "source":
					cells[i] = r.Kind
				case "branch":
					cells[i] = r.Branch
				case "status":
					cells[i] = statusText
				}
			}
			fmt.Fprintln(table, strings.Join(cells, "\t"))
		}
		if err := table.Flush(); err != nil {
			return err
		}
	}
	if hiddenLazy > 0 {
		fmt.Fprintf(out, l.t("display.hidden_lazy"), hiddenLazy)
	}
	return nil
}
