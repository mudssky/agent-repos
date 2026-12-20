package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/mudssky/cli-telemetry/cobrax"
	"github.com/mudssky/cli-telemetry/telemetry"
	"github.com/spf13/cobra"

	"github.com/mudssky/agent-repos/internal/config"
	"github.com/mudssky/agent-repos/internal/diag"
	"github.com/mudssky/agent-repos/internal/gitx"
	"github.com/mudssky/agent-repos/internal/i18n"
	"github.com/mudssky/agent-repos/internal/manifest"
	"github.com/mudssky/agent-repos/internal/ops"
	"github.com/mudssky/agent-repos/internal/ui"
	"github.com/mudssky/agent-repos/internal/workspace"
)

const (
	pullAction   = "pull"
	syncAction   = "sync"
	commitAction = "commit"
	pushAction   = "push"
	autoAction   = "auto"
)

// Execute initializes version info and runs the root Cobra CLI, returning an exit code.
func Execute(version string) int {
	ops.SetVersion(version)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	cli := NewCommand()
	err := cobrax.ExecuteContext(ctx, cli, cobrax.Options{
		App:           "agent-repos",
		AppVersion:    ops.Version,
		ConfigDir:     config.GlobalTelemetryDir(),
		ConfigEnabled: config.GlobalTelemetryEnabled(),
		TUICmds:       []string{"tui", "menu"},
		ErrorExitCode: func(err error) int {
			var child *viewExitError
			if errors.As(err, &child) && child.ExitCode() > 0 {
				return child.ExitCode()
			}
			return 1
		},
	})
	if err != nil {
		var child *viewExitError
		if errors.As(err, &child) && child.ExitCode() > 0 {
			return child.ExitCode()
		}
		if asJSON, _ := cli.PersistentFlags().GetBool("json"); asJSON {
			if !workspace.IsReportedError(err) {
				_ = json.NewEncoder(os.Stderr).Encode(map[string]string{"error": err.Error()})
			}
		} else {
			fmt.Fprintln(os.Stderr, ui.CommandLanguage(cli).Diagnostic(err))
		}
		return 1
	}
	return 0
}

// NewCommand constructs the root Cobra command tree for agent-repos.
func NewCommand() *cobra.Command {
	var dir string
	var d workspace.Delivery
	var agent bool
	var expectState []string
	var concurrency int
	var scanTimeout time.Duration
	var execTimeout time.Duration
	var failFast, stream, runRecursive, runList, runDryRun, configGlobal, listAbs bool
	var relocateFrom []string
	var includeLazy, showAll, mvDrop, relocateApply, relocateWithWorktrees, relocateLeaveSymlink bool
	var initTemplate string
	var initGitInit, initScan bool
	var addBranch, addRemote, addDesc string
	var addTags []string
	var addLazy bool
	var cloneOpts cloneFlags
	var catalogWrite string
	var catalogCompact bool
	var listSort, catalogSort string
	var repoLimit int
	var maxTokensFlag int
	var execAllowExit []string
	var searchFilesOnly, searchIgnoreCase bool
	var topWorkspace, workspaceRootOnly bool
	var skillGlobal, skillForce bool
	var skillDir string
	var debugLog bool
	var logFile string
	var resumeRef, retryFailedRef string
	var noVerifyDirty, noProgress, noRecord bool
	var progressModeFlag string
	var logsFailed, logsAll bool
	var logsLimit, logsKeep int
	var logsMaxAge string
	var hooksWrite bool
	var sortOrder string
	var diagCleanup func()
	var rf workspace.Filter
	var verbose, asJSON, locked, initMissing, behindOnly, skipBlocked, strictSync, syncNoPush, fetch, noFetch, showFiles, freshScan bool

	cli := &cobra.Command{Use: "agent-repos", Version: ops.Version, Short: "Inspect and safely deliver changes across a multi-repo Git workspace", SilenceUsage: true, SilenceErrors: true, Args: cobra.NoArgs}
	cli.Flags().Bool("version", false, "print version")
	cli.Flags().BoolVar(&showAll, "all", false, "include lazy and deferred explicit-scan repositories")
	cli.Flags().BoolVar(&showFiles, "files", false, "include unstaged and untracked file paths")
	cli.Flags().StringVar(&sortOrder, "sort", ui.SortPriority, "sort repositories: priority (conflicts/dirty/ahead first), path, or recent (latest local activity)")
	cli.AddCommand(updateCommand())
	cli.AddCommand(statsCommand())
	flags := cli.PersistentFlags()
	flags.Bool("no-telemetry", false, "disable local CLI operation telemetry for this invocation")
	flags.IntVar(&maxTokensFlag, "max-tokens", -1, "output token budget guardrail (default 2000 in --json/non-TTY; 0 disables)")
	flags.Bool("plain", false, "disable the interactive menu and automatic checks")
	flags.String("lang", "", "interface language: auto, zh-CN, en")
	flags.IntVarP(&concurrency, "concurrency", "j", 0, "override worker concurrency limit (1-32; 0 uses safe tiered defaults)")
	flags.DurationVar(&scanTimeout, "scan-timeout", config.DefaultScanTimeout, "per-repository Git scan timeout (e.g. 15s, 30s; 0 disables timeout)")
	flags.BoolVar(&freshScan, "fresh", false, "bypass read-only scan cache and inspect live Git state")
	flags.StringVar(&progressModeFlag, "progress", "", "progress display mode: stream (default), bar, log, or off")
	flags.BoolVar(&noProgress, "no-progress", false, "disable stderr progress output (equivalent to --progress off)")
	flags.BoolVar(&debugLog, "debug", false, "enable structured CLI diagnostic logs on stderr (or --log-file)")
	flags.StringVar(&logFile, "log-file", "", "write structured CLI diagnostic logs to file (0600)")
	cli.PersistentPreRunE = func(cmd *cobra.Command, _ []string) error {
		cleanup, err := diag.Configure(diag.Options{
			Debug:    debugLog,
			EnvLevel: os.Getenv("AGENT_REPOS_LOG"),
			LogFile:  logFile,
			Stderr:   cmd.ErrOrStderr(),
		})
		if err != nil {
			return err
		}
		diagCleanup = cleanup
		v, _ := cmd.Flags().GetString("lang")
		if err := config.ValidatePref("ui.language", v); err != nil {
			return fmt.Errorf("--lang: %w", err)
		}
		if _, err := gitx.ResolveConcurrency(concurrency, cmd.Flags().Changed("concurrency"), gitx.DefaultLocalConcurrency()); err != nil {
			return err
		}
		if cmd.Flags().Changed("progress") {
			if _, err := ui.ValidateProgressMode(progressModeFlag); err != nil {
				return err
			}
		}
		if cmd.Flags().Changed("scan-timeout") && scanTimeout < 0 {
			return fmt.Errorf("--scan-timeout: invalid duration %s (must be >= 0)", scanTimeout)
		}
		diag.Logger().Debug("cli_start",
			slog.String("command", cmd.Name()),
			slog.String("dir", dir),
			slog.Bool("json", asJSON),
		)
		return nil
	}
	cli.PersistentPostRun = func(_ *cobra.Command, _ []string) {
		if diagCleanup != nil {
			diagCleanup()
			diagCleanup = nil
		}
	}
	installHelp(cli)
	cli.Example = "  agent-repos\n  agent-repos plan --json\n  agent-repos status --json\n  agent-repos menu\n  agent-repos config set ui.language zh-CN"
	flags.StringVarP(&dir, "directory", "C", ".", "workspace root")
	flags.Bool("no-parent", false, "stop at the nearest Git root or view boundary")
	flags.BoolVar(&topWorkspace, "top", false, "resolve the outermost enclosing workspace root instead of the nearest workspace")
	flags.BoolVar(&asJSON, "json", false, "print machine-readable status")
	flags.BoolVarP(&verbose, "verbose", "v", false, "show upstream and skipped repositories")

	run := func(cmd *cobra.Command, args []string) (retErr error) {
		l := ui.CommandLanguage(cmd)
		action := cmd.Name()
		if action == "config" && configGlobal {
			return configure(cmd, l, "", args, asJSON)
		}
		dirExplicit := cmd.Root().PersistentFlags().Changed("directory")
		noParent, _ := cmd.Flags().GetBool("no-parent")
		root, err := workspace.ResolveBoundedRoot(dir, dirExplicit, topWorkspace, noParent)
		if err != nil {
			return err
		}
		telemetry.SetWorkspace(cmd.Context(), root)
		if err := guardView(root, action, locked || initMissing || catalogWrite != "" || workspaceRootOnly || resumeRef != "" || retryFailedRef != ""); err != nil {
			return err
		}
		if action == viewAction {
			return viewCommand(cmd, root, args, rf, runDryRun, asJSON)
		}
		if action == linksAction {
			return runLinksCLI(cmd, root, args, runDryRun, showAll, asJSON)
		}
		if action == "logs" {
			var resolvedCfg *config.Resolved
			if cfg, rerr := config.Resolve(root, nil); rerr == nil {
				resolvedCfg = &cfg
			}
			realOut := cmd.OutOrStdout()
			// `logs <run-id> <repo>` explicitly requests one repo's full untruncated log;
			// only apply budget when listing runs/summaries or when --max-tokens is explicitly set.
			guardLogs := len(args) < 2 || cmd.Flags().Changed("max-tokens")
			var budget int
			if guardLogs {
				var berr error
				budget, berr = resolveOutputBudget(cmd, maxTokensFlag, resolvedCfg, asJSON, realOut)
				if berr != nil {
					return berr
				}
			}
			if budget > 0 {
				var logBuf bytes.Buffer
				cmd.SetOut(&logBuf)
				defer cmd.SetOut(realOut)
				err := executeLogsCommand(l, cmd, args, logsCLIConfig{
					dir:        root,
					dirSet:     true,
					asJSON:     asJSON,
					failedOnly: logsFailed,
					all:        logsAll,
					dryRun:     runDryRun,
					limit:      logsLimit,
					keep:       logsKeep,
					keepSet:    cmd.Flags().Changed("keep"),
					maxAge:     logsMaxAge,
					maxAgeSet:  cmd.Flags().Changed("max-age"),
				})
				if err != nil {
					_, _ = realOut.Write(logBuf.Bytes())
					return err
				}
				return applyOutputBudget(cmd.Context(), realOut, &logBuf, "logs", asJSON, budget, 0, nil)
			}
			return executeLogsCommand(l, cmd, args, logsCLIConfig{
				dir:        root,
				dirSet:     true,
				asJSON:     asJSON,
				failedOnly: logsFailed,
				all:        logsAll,
				dryRun:     runDryRun,
				limit:      logsLimit,
				keep:       logsKeep,
				keepSet:    cmd.Flags().Changed("keep"),
				maxAge:     logsMaxAge,
				maxAgeSet:  cmd.Flags().Changed("max-age"),
			})
		}
		if action == "hooks" {
			localLimit, err := gitx.ResolveConcurrency(concurrency, cmd.Flags().Changed("concurrency"), gitx.DefaultLocalConcurrency())
			if err != nil {
				return err
			}
			plainMode, _ := cmd.Flags().GetBool("plain")
			showMissingPref := ""
			var resolvedCfg *config.Resolved
			if cfg, rerr := config.Resolve(root, nil); rerr == nil {
				showMissingPref = cfg.Value("ui.showMissing")
				resolvedCfg = &cfg
			}
			effProgress := resolveEffectiveProgressMode(progressModeFlag, cmd.Flags().Changed("progress"), noProgress, resolvedCfg)
			return executeHooksCommand(l, cmd, args, hooksCLIConfig{
				dir:          root,
				dirSet:       true,
				force:        skillForce,
				dryRun:       runDryRun,
				writeFile:    hooksWrite,
				asJSON:       asJSON,
				progressMode: effProgress,
				plainMode:    plainMode,
				debugLog:     debugLog,
				timeout:      execTimeout,
				localLimit:   localLimit,
				rf:           rf,
				listOpts: workspace.ListRenderOptions{
					Verbose:     verbose,
					ShowAll:     showAll,
					ShowMissing: showMissingPref,
				},
			})
		}
		if action == "skill" {
			sub := "status"
			if len(args) > 0 {
				sub = args[0]
			}
			switch sub {
			case "print":
				_, content, err := ops.SkillContent(l)
				if err != nil {
					return err
				}
				_, err = cmd.OutOrStdout().Write(content)
				return err
			case "status":
				if !gitx.Exists(filepath.Join(root, ".git")) {
					root = ""
				}
				rep := ops.RunSkillStatus(root, l)
				return ops.RenderSkillStatusReport(l, cmd.OutOrStdout(), rep, asJSON)
			case "install":
				if skillGlobal || strings.TrimSpace(skillDir) != "" {
					root = ""
				}
				rep, err := ops.RunSkillInstall(ops.SkillInstallOptions{
					Root:   root,
					Global: skillGlobal,
					Dir:    skillDir,
					Lang:   l,
					Force:  skillForce,
					DryRun: runDryRun,
				})
				if err != nil {
					return err
				}
				return ops.RenderSkillInstallReport(l, cmd.OutOrStdout(), rep, asJSON)
			default:
				return fmt.Errorf("unknown skill action %q (expected: status, install, print)", sub)
			}
		}
		if action == "root" {
			if asJSON {
				enc := json.NewEncoder(cmd.OutOrStdout())
				enc.SetIndent("", "  ")
				return enc.Encode(map[string]any{"root": root, "top": topWorkspace})
			}
			fmt.Fprintln(cmd.OutOrStdout(), root)
			return nil
		}
		if action == "config" {
			return configure(cmd, l, root, args, asJSON)
		}
		if action == "relocate" {
			rep, err := ops.RunRelocateWithOptions(root, ops.RelocateOptions{
				From:          relocateFrom,
				Apply:         relocateApply,
				WithWorktrees: relocateWithWorktrees,
				LeaveSymlink:  relocateLeaveSymlink,
			})
			if rep.Root != "" {
				if renderErr := ops.RenderRelocateReport(l, cmd.OutOrStdout(), rep, asJSON); renderErr != nil {
					return renderErr
				}
			}
			return err
		}
		if action == "mv" {
			rep, err := ops.RunMoveRepo(root, args[0], args[1], ops.MoveOptions{DryRun: runDryRun, Drop: mvDrop})
			if err != nil {
				return err
			}
			return ops.RenderMoveReport(l, cmd.OutOrStdout(), rep, asJSON)
		}
		if action == "adopt" {
			rep, err := ops.RunAdopt(root, ops.AdoptOptions{DryRun: runDryRun, Selectors: args})
			if err != nil {
				return err
			}
			return ops.RenderAdoptReport(l, cmd.OutOrStdout(), rep, asJSON)
		}
		if action == "add" {
			targetPath := ""
			if len(args) > 1 {
				targetPath = args[1]
			}
			rep, err := ops.RunAddRepo(root, ops.AddRepoOptions{
				Target: args[0],
				Path:   targetPath,
				Branch: addBranch,
				Remote: addRemote,
				Desc:   addDesc,
				Tags:   addTags,
				Lazy:   addLazy,
				DryRun: runDryRun,
			})
			if err != nil {
				return err
			}
			return ops.RenderAddReport(l, cmd.OutOrStdout(), rep, asJSON)
		}
		if action == "clone" {
			ctx := cmd.Context()
			if ctx == nil {
				ctx = context.Background()
			}
			return executeCloneCommand(ctx, l, cmd, root, args, cloneOpts, runDryRun, asJSON)
		}
		if action == "doctor" {
			concurrencyChanged := cmd.Flags().Changed("concurrency")
			scanSettings, err := resolveEffectiveScanSettings(root, scanTimeout, cmd.Flags().Changed("scan-timeout"), concurrency, concurrencyChanged)
			if err != nil {
				return err
			}
			ctx := cmd.Context()
			if ctx == nil {
				ctx = context.Background()
			}
			rep := ops.RunDoctor(ctx, root, scanSettings.concurrency)
			showMissingPref := ""
			if scanSettings.resolved != nil {
				showMissingPref = scanSettings.resolved.Value("ui.showMissing")
			}
			doctorListOpts := workspace.ListRenderOptions{
				Verbose:     verbose,
				ShowAll:     showAll,
				ShowMissing: showMissingPref,
			}
			if err := ops.RenderDoctorReportWithOptions(l, cmd.OutOrStdout(), rep, asJSON, doctorListOpts); err != nil {
				return err
			}
			if !rep.OK {
				err := fmt.Errorf("doctor found %d error(s)", rep.Errors)
				if asJSON {
					return workspace.ReportedError{Err: err}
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
				return errors.New("expected command after '--', e.g. agent-repos exec [selectors...] -- <command> [args...]")
			}
			selectors = args[:dash]
			execCmdArgs = args[dash:]
			if workspaceRootOnly {
				if len(selectors) > 0 || rf.HasDynamic() {
					return errors.New("--workspace-root (-w) cannot be combined with selectors or dynamic filters")
				}
				selectors = []string{"."}
				rf.Exact = true
			}
		}
		if action == "search" {
			dash := cmd.ArgsLenAtDash()
			if dash >= 0 {
				if dash >= len(args) {
					return errors.New("expected search pattern after '--', e.g. agent-repos search [selectors...] -- <pattern>")
				}
				selectors = args[:dash]
				execCmdArgs = args[dash:]
			} else if len(args) == 1 {
				selectors = nil
				execCmdArgs = args
			} else {
				return errors.New("expected '<pattern>' or '[selectors...] -- <rg args...>', e.g. agent-repos search @apps -- ResolveColumns")
			}
		}
		if action == "run" {
			dash := cmd.ArgsLenAtDash()
			head := args
			if dash >= 0 {
				head = args[:dash]
				execCmdArgs = args[dash:]
			}
			if runList {
				runScriptName = ""
				selectors = head
			} else if len(head) > 0 {
				runScriptName = head[0]
				selectors = head[1:]
			} else {
				selectors = nil
			}
			if workspaceRootOnly {
				if runRecursive || len(selectors) > 0 || rf.HasDynamic() {
					return errors.New("--workspace-root (-w) cannot be combined with --recursive, selectors, or dynamic filters")
				}
			}
		}
		if action == "init" {
			if _, err := manifest.ScaffoldWorkspace(root, initTemplate, cmd.Flags().Changed("template"), initGitInit); err != nil {
				return err
			}
			if initScan {
				rep, err := ops.RunAdopt(root, ops.AdoptOptions{DryRun: runDryRun, Selectors: selectors})
				if err != nil {
					return err
				}
				return ops.RenderAdoptReport(l, cmd.OutOrStdout(), rep, asJSON)
			}
		}
		if initMissing && (len(selectors) > 0 || rf.Exact || rf.HasDynamic()) {
			return errors.New("sync --init requires the whole workspace")
		}
		if locked && !runDryRun {
			if len(selectors) > 0 || rf.Exact || rf.HasDynamic() {
				return errors.New("sync --locked operates on all submodules; omit the selector")
			}
			if err := workspace.RestorePins(root, 0); err != nil {
				return err
			}
		} else if locked && (len(selectors) > 0 || rf.Exact || rf.HasDynamic()) {
			return errors.New("sync --locked operates on all submodules; omit the selector")
		}
		concurrencyChanged := cmd.Flags().Changed("concurrency")
		scanSettings, err := resolveEffectiveScanSettings(root, scanTimeout, cmd.Flags().Changed("scan-timeout"), concurrency, concurrencyChanged)
		if err != nil {
			return err
		}
		localLimit := scanSettings.concurrency
		effectiveScanTimeout := scanSettings.timeout
		resolvedSettings := scanSettings.resolved
		netLimit, err := gitx.ResolveConcurrency(concurrency, concurrencyChanged, gitx.DefaultNetworkConcurrency())
		if err != nil {
			return err
		}
		ctx := cmd.Context()
		if ctx == nil {
			ctx = context.Background()
		}
		plainMode, _ := cmd.Flags().GetBool("plain")
		var wakePaths map[string]bool
		if !dirExplicit {
			wakePaths = resolveWakePathsFromDir(root, dir)
		}
		if action == menuAction && !asJSON {
			return ui.MenuAsync(cmd, root, verbose, noFetch, workspace.DiscoverConfig{
				Concurrency:     localLimit,
				Timeout:         effectiveScanTimeout,
				IncludeDeferred: showAll,
				WakePaths:       wakePaths,
			})
		}
		if action == tuiAction && !asJSON {
			return ui.TUIAsync(cmd, root, verbose, noFetch, workspace.DiscoverConfig{
				Concurrency:     localLimit,
				Timeout:         effectiveScanTimeout,
				IncludeDeferred: showAll,
				WakePaths:       wakePaths,
			})
		}
		effProgressMode := resolveEffectiveProgressMode(progressModeFlag, cmd.Flags().Changed("progress"), noProgress, resolvedSettings)
		progressEnabled := !plainMode && !asJSON && !debugLog && effProgressMode != ui.ProgressModeOff
		doInit := (action == "init" || initMissing) && !runDryRun
		scanProg := ui.NewScanProgress(ui.ScanProgressOptions{
			Enabled: progressEnabled && !doInit,
			Writer:  cmd.ErrOrStderr(),
		})
		defer scanProg.Finish()
		initProg := ui.NewBatchProgress(ui.BatchProgressOptions{
			Enabled:  progressEnabled && doInit,
			Mode:     effProgressMode,
			Language: l,
			Writer:   cmd.ErrOrStderr(),
		})
		defer initProg.Finish()

		rf.IncludeExplicit = action == cli.Name() || action == viewList || action == "status" || action == treeAction
		// Only pure read-only display commands (without --fetch) may read the optional scan TTL cache.
		// Write, planning, sync, execution, and hook commands always inspect live Git state.
		var readOnlyCacheTTL time.Duration
		if !fetch && (action == cli.Name() || action == "status" || action == treeAction) {
			readOnlyCacheTTL = scanSettings.cacheTTL
		}
		w, err := discoverForCLI(ctx, root, cliDiscoverRequest{
			action:          action,
			rootAction:      cli.Name(),
			selectors:       selectors,
			rf:              rf,
			doInit:          doInit,
			includeLazy:     includeLazy,
			includeDeferred: showAll,
			wakePaths:       wakePaths,
			cacheTTL:        readOnlyCacheTTL,
			fresh:           freshScan,
			locked:          locked,
			localLimit:      localLimit,
			scanTimeout:     effectiveScanTimeout,
			observer:        scanProg.Observer(),
			initObserver:    initProg.Observer(),
		})
		scanProg.Finish()
		initProg.Finish()
		if err != nil {
			return err
		}
		if readOnlyCacheTTL > 0 {
			cached := slices.ContainsFunc(w.Repos, func(r workspace.Repository) bool { return r.ScanCached })
			telemetry.RecordExtra(cmd.Context(), "cache_hit", cached)
		}
		realOut := cmd.OutOrStdout()
		out := realOut
		var budgetBuf bytes.Buffer
		var budgetActive bool
		var budgetLimit int
		var budgetTotalItems int
		var budgetBreakdown map[string]int
		if isBudgetGuarded(action, runList, stream, catalogWrite) {
			b, berr := resolveOutputBudget(cmd, maxTokensFlag, resolvedSettings, asJSON, realOut)
			if berr != nil {
				return berr
			}
			if b > 0 {
				budgetActive = true
				budgetLimit = b
				out = &budgetBuf
				defer func() {
					if !budgetActive || budgetBuf.Len() == 0 {
						return
					}
					if retErr != nil && !workspace.IsReportedError(retErr) {
						_, _ = realOut.Write(budgetBuf.Bytes())
						return
					}
					if err := applyOutputBudget(cmd.Context(), realOut, &budgetBuf, action, asJSON, budgetLimit, budgetTotalItems, budgetBreakdown); err != nil && retErr == nil {
						retErr = err
					}
				}()
			}
		}
		if action == "catalog" {
			if repoLimit < 0 {
				return fmt.Errorf("--limit must be >= 0 (got %d)", repoLimit)
			}
			normSort, sortErr := ui.ValidateSortWithDefault(catalogSort, ui.SortPath)
			if sortErr != nil {
				return sortErr
			}
			repos, err := w.SelectAndFilter(ctx, selectors, rf, localLimit)
			if err != nil {
				return err
			}
			repos = sortReposForCLI(repos, normSort)
			nonRootCount := 0
			for _, r := range repos {
				if r.Path != "." {
					nonRootCount++
				}
			}
			telemetry.RecordExtra(cmd.Context(), "sort", normSort)
			telemetry.RecordExtra(cmd.Context(), "item_count", nonRootCount)
			budgetTotalItems = nonRootCount
			budgetBreakdown = workspace.TopLevelBreakdown(repos)

			truncated := false
			shownCount := nonRootCount
			if catalogWrite == "" && repoLimit > 0 && nonRootCount > repoLimit {
				limited := make([]workspace.Repository, 0, repoLimit+1)
				kept := 0
				for _, r := range repos {
					if r.Path == "." {
						limited = append(limited, r)
						continue
					}
					if kept < repoLimit {
						limited = append(limited, r)
						kept++
					}
				}
				repos = limited
				truncated = true
				shownCount = kept
				telemetry.RecordExtra(cmd.Context(), "shown_count", shownCount)
			}
			doc := ops.BuildCatalog(root, w, repos)
			if truncated {
				doc.Total = nonRootCount
				doc.Shown = shownCount
				doc.Truncated = true
				doc.Hint = fmt.Sprintf("... showing %d of %d repos (use --limit 0, @group, or --tag to see more)", shownCount, nonRootCount)
			}
			return ops.RenderCatalogOutputWithOptions(l, out, doc, ops.CatalogRenderOptions{
				WriteFile: catalogWrite,
				AsJSON:    asJSON,
				Compact:   catalogCompact,
			})
		}
		showMissingPref := ""
		if resolvedSettings != nil {
			showMissingPref = resolvedSettings.Value("ui.showMissing")
		}
		listOpts := workspace.ListRenderOptions{
			Verbose:     verbose,
			ShowAll:     showAll,
			ShowMissing: showMissingPref,
		}
		effectiveStrictSync := strictSync || (!skipBlocked && resolvedSettings != nil && resolvedSettings.Value("sync.mode") == "strict")
		failOnMissingSync := resolvedSettings != nil && resolvedSettings.Value("sync.missing") == "fail"
		bestEffortSync := !effectiveStrictSync && !initMissing && !locked
		syncPushEnabled := action == syncAction && !syncNoPush && !locked && !behindOnly && (resolvedSettings == nil || resolvedSettings.Value("sync.push") != "false")
		isPullOrSync := action == syncAction || action == pullAction
		if action == "run" {
			settings, err := config.Resolve(root, nil)
			if err != nil {
				return err
			}
			execLimit, err := gitx.ResolveConcurrency(concurrency, concurrencyChanged, settings.Concurrency)
			if err != nil {
				return err
			}
			currentRepoPath := ""
			if !dirExplicit {
				if absDir, aerr := filepath.Abs(dir); aerr == nil {
					bestLen := 0
					for _, r := range w.Repos {
						if r.Dir == "" {
							continue
						}
						if absDir == r.Dir || strings.HasPrefix(absDir, r.Dir+string(filepath.Separator)) {
							if len(r.Dir) > bestLen {
								bestLen = len(r.Dir)
								currentRepoPath = r.Path
							}
						}
					}
				}
			}
			return ops.ExecuteRunCommand(l, ctx, out, cmd.ErrOrStderr(), ops.RunRequest{
				Root:              root,
				CurrentRepoPath:   currentRepoPath,
				WorkspaceRootOnly: workspaceRootOnly,
				ListOnly:          runList,
				Workspace:         w,
				ScriptName:        runScriptName,
				Selectors:         selectors,
				ExtraArgs:         execCmdArgs,
				Filter:            rf,
				Recursive:         runRecursive,
				DryRun:            runDryRun,
				Stream:            stream,
				AsJSON:            asJSON,
				LocalLimit:        localLimit,
				ExecLimit:         execLimit,
				ConcurrencySet:    concurrencyChanged,
				Timeout:           execTimeout,
				TimeoutSet:        cmd.Flags().Changed("timeout"),
				FailFast:          failFast,
				FailFastSet:       cmd.Flags().Changed("fail-fast"),
				Record:            !noRecord,
				ResumeRef:         resumeRef,
				RetryFailedRef:    retryFailedRef,
				NoVerifyDirty:     noVerifyDirty,
				Progress:          progressEnabled,
				Retention:         settings.Retention,
				ListOpts:          listOpts,
			})
		}
		repos, err := w.SelectAndFilter(ctx, selectors, rf, localLimit)
		if err != nil {
			return err
		}
		if repos == nil {
			repos = []workspace.Repository{}
		}
		if runDryRun && (isPullOrSync || action == commitAction || action == pushAction) {
			return runWriteDryRunCLI(ctx, l, out, writeDryRunRequest{
				action:          action,
				w:               w,
				repos:           repos,
				selectors:       selectors,
				rf:              rf,
				delivery:        d,
				netLimit:        netLimit,
				bestEffortSync:  bestEffortSync,
				behindOnly:      behindOnly,
				initMissing:     initMissing,
				locked:          locked,
				failOnMissing:   failOnMissingSync,
				syncPushEnabled: syncPushEnabled,
				showFiles:       showFiles,
				verbose:         verbose,
				asJSON:          asJSON,
				plainMode:       plainMode,
				showAll:         showAll,
				showMissingPref: showMissingPref,
				resolved:        resolvedSettings,
				listOpts:        listOpts,
			})
		}
		if action == "list" {
			if repoLimit < 0 {
				return fmt.Errorf("--limit must be >= 0 (got %d)", repoLimit)
			}
			normSort, sortErr := ui.ValidateSortWithDefault(listSort, ui.SortPath)
			if sortErr != nil {
				return sortErr
			}
			totalRepos := len(repos)
			repos = sortReposForCLI(repos, normSort)
			telemetry.RecordExtra(cmd.Context(), "sort", normSort)
			telemetry.RecordExtra(cmd.Context(), "item_count", totalRepos)
			budgetTotalItems = totalRepos
			budgetBreakdown = workspace.TopLevelBreakdown(repos)

			truncated := false
			if repoLimit > 0 && len(repos) > repoLimit {
				repos = repos[:repoLimit]
				truncated = true
				telemetry.RecordExtra(cmd.Context(), "shown_count", len(repos))
			}
			paths := make([]string, 0, len(repos))
			for _, r := range repos {
				if listAbs {
					paths = append(paths, r.Dir)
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
			if truncated {
				fmt.Fprintf(cmd.ErrOrStderr(), "... showing %d of %d repos (use --limit 0, @group, or --tag to see more)\n", len(paths), totalRepos)
			}
			return nil
		}
		if action == "exec" {
			if err := workspace.CheckOperationalScanHealth(repos); err != nil {
				return err
			}
			if err := workspace.CheckOperationalLinkHealth(repos); err != nil {
				return err
			}
			if stream && asJSON {
				return errors.New("--stream and --json cannot be combined")
			}
			allowCodes, err := ops.ParseAllowExit(execAllowExit)
			if err != nil {
				return err
			}
			settings, err := config.Resolve(root, nil)
			if err != nil {
				return err
			}
			execLimit, err := gitx.ResolveConcurrency(concurrency, concurrencyChanged, settings.Concurrency)
			if err != nil {
				return err
			}
			rep, execErr := ops.RunExecInRepos(ctx, repos, ops.ExecOptions{
				Command:        execCmdArgs,
				WorkspaceRoot:  root,
				Kind:           "exec",
				Concurrency:    execLimit,
				Timeout:        execTimeout,
				FailFast:       failFast,
				Stream:         stream,
				StreamOut:      out,
				StreamErr:      cmd.ErrOrStderr(),
				AllowExit:      allowCodes,
				Record:         !noRecord,
				ResumeRef:      resumeRef,
				RetryFailedRef: retryFailedRef,
				NoVerifyDirty:  noVerifyDirty,
				Progress:       progressEnabled && !stream,
				ProgressOut:    cmd.ErrOrStderr(),
				Retention:      settings.Retention,
			})
			if renderErr := ops.RenderExecReportWithOptions(l, out, rep, asJSON, stream, listOpts); renderErr != nil {
				return renderErr
			}
			if execErr != nil {
				if asJSON {
					return workspace.ReportedError{Err: execErr}
				}
				return execErr
			}
			return nil
		}
		if action == "search" {
			budgetTotalItems = len(repos)
			budgetBreakdown = workspace.TopLevelBreakdown(repos)
			telemetry.RecordExtra(cmd.Context(), "item_count", len(repos))
			if err := workspace.CheckOperationalScanHealth(repos); err != nil {
				return err
			}
			if err := workspace.CheckOperationalLinkHealth(repos); err != nil {
				return err
			}
			rep, searchErr := ops.RunSearchInRepos(ctx, repos, ops.SearchOptions{
				Args:        execCmdArgs,
				AllRepos:    w.Repos,
				Concurrency: localLimit,
				Timeout:     execTimeout,
				FilesOnly:   searchFilesOnly,
				IgnoreCase:  searchIgnoreCase,
			})
			if renderErr := ops.RenderSearchReport(l, out, rep, asJSON, verbose); renderErr != nil {
				return renderErr
			}
			if searchErr != nil {
				if asJSON {
					return workspace.ReportedError{Err: searchErr}
				}
				return searchErr
			}
			return nil
		}
		if len(expectState) > 0 && (action == autoAction || action == commitAction || action == pushAction || isPullOrSync) {
			if err := verifyExpectStateGuard(l, out, action, repos, expectState, asJSON); err != nil {
				return err
			}
		}
		if fetch || d.SyncFirst {
			refreshProg := ui.NewBatchProgress(ui.BatchProgressOptions{
				Enabled:  progressEnabled,
				Mode:     effProgressMode,
				Language: l,
				Writer:   cmd.ErrOrStderr(),
			})
			refreshErr := workspace.RefreshWithObserver(ctx, repos, netLimit, refreshProg.Observer())
			refreshProg.Finish()
			if refreshErr != nil {
				return refreshErr
			}
			postScanProg := ui.NewScanProgress(ui.ScanProgressOptions{
				Enabled: progressEnabled,
				Writer:  cmd.ErrOrStderr(),
			})
			w, err = workspace.DiscoverWithConfig(ctx, root, workspace.DiscoverConfig{
				Concurrency:     localLimit,
				Timeout:         effectiveScanTimeout,
				IncludeDeferred: showAll,
				WakePaths:       wakePaths,
				Observer:        postScanProg.Observer(),
			})
			postScanProg.Finish()
			if err != nil {
				return err
			}
			w.Refreshed = true
			repos, err = w.SelectAndFilter(ctx, selectors, rf, localLimit)
			if err != nil {
				return err
			}
			if repos == nil {
				repos = []workspace.Repository{}
			}
		}
		resolve := action == "auto" && slices.ContainsFunc(repos, func(r workspace.Repository) bool { return r.Conflicts > 0 })
		if agent || (action == "auto" && !resolve) {
			a, err := config.LoadAgent(root, "commit")
			if err != nil {
				return err
			}
			if len(a.Args) == 0 {
				return fmt.Errorf("no commitCommand configured; use commit -m or configure commitCommand in %s", config.LocalName)
			}
			d.Agent = &a
		}
		var execReport *workspace.ExecutionReport
		if action == autoAction || action == commitAction || action == pushAction || (isPullOrSync && !locked) {
			var runErr error
			var streamed bool
			execReport, w, repos, streamed, runErr = runWriteActionCLI(ctx, l, out, cmd.ErrOrStderr(), writeActionRequest{
				root:            root,
				action:          action,
				w:               w,
				repos:           repos,
				selectors:       selectors,
				rf:              rf,
				delivery:        d,
				resolve:         resolve,
				localLimit:      localLimit,
				netLimit:        netLimit,
				scanTimeout:     effectiveScanTimeout,
				includeDeferred: showAll,
				wakePaths:       wakePaths,
				bestEffortSync:  bestEffortSync,
				behindOnly:      behindOnly,
				failOnMissing:   failOnMissingSync,
				syncPushEnabled: syncPushEnabled,
				showFiles:       showFiles,
				asJSON:          asJSON,
				progressEnabled: progressEnabled,
				progressMode:    effProgressMode,
				listOpts:        listOpts,
			})
			if streamed {
				listOpts.StreamedResults = true
			}
			if runErr != nil {
				return runErr
			}
		}
		if showFiles {
			repos = workspace.WithFiles(repos)
			w.Repos = workspace.WithFiles(w.Repos)
		}
		if execReport != nil {
			execReport.Repositories = repos
			if asJSON {
				return workspace.RenderExecutionReportWithOptions(l, out, *execReport, true, listOpts)
			}
			if err := workspace.RenderExecutionReportWithOptions(l, out, *execReport, false, listOpts); err != nil {
				return err
			}
			if isPullOrSync && bestEffortSync {
				return nil
			}
		}
		normSort, sortErr := ui.ValidateSort(sortOrder)
		if sortErr != nil {
			return sortErr
		}
		if repoLimit < 0 {
			return fmt.Errorf("--limit must be >= 0 (got %d)", repoLimit)
		}
		totalStatusRepos := len(repos)
		budgetTotalItems = totalStatusRepos
		budgetBreakdown = workspace.TopLevelBreakdown(repos)
		if action == "status" || action == cli.Name() {
			telemetry.RecordExtra(cmd.Context(), "sort", normSort)
			telemetry.RecordExtra(cmd.Context(), "item_count", totalStatusRepos)
		}
		statusTruncated := false
		if action == "status" && repoLimit > 0 && len(repos) > repoLimit {
			repos = sortReposForCLI(repos, normSort)[:repoLimit]
			statusTruncated = true
			telemetry.RecordExtra(cmd.Context(), "shown_count", len(repos))
		}
		dispOpts := ui.DisplayOptions{
			Sort:          normSort,
			Plain:         plainMode,
			ShowAll:       showAll,
			ShowHint:      action == cli.Name(),
			ExplicitScope: len(selectors) > 0 || rf.HasDynamic(),
		}
		if resolvedSettings != nil {
			dispOpts.Columns = resolvedSettings.Value("ui.columns")
			dispOpts.Icons = resolvedSettings.Value("ui.icons")
			dispOpts.Theme = resolvedSettings.Value("ui.theme")
			dispOpts.ShowMissing = resolvedSettings.Value("ui.showMissing")
			dispOpts.ShowClean = resolvedSettings.Value("ui.showClean")
		}
		if action == cli.Name() && !asJSON {
			if err := ui.OverviewWithOptions(l, out, w, verbose, dispOpts); err != nil {
				return err
			}
			return workspace.CheckReadOnlyScanHealth(w.Repos)
		}
		if action == "menu" && !asJSON {
			opW := *w
			opW.Repos = workspace.FilterOperationalRepos(w.Repos)
			return ui.Menu(cmd, root, &opW, verbose, noFetch)
		}
		if action == "plan" {
			if err := workspace.CheckOperationalScanHealth(repos); err != nil {
				return err
			}
			whole := workspace.IsWholeWorkspace(selectors, rf)
			scope := &workspace.Workspace{Repos: repos}
			if whole {
				scope.Skipped = w.Skipped
			}
			choices, err := workspace.Recommend(l, root, scope, false)
			if err != nil {
				return err
			}
			if !whole {
				// Initialization is workspace-wide, even if only one checkout is missing.
				choices = slices.DeleteFunc(choices, func(c workspace.Choice) bool { return c.Action == "init" || c.Action == "init-sync" })
			}
			ps := workspace.PlanScope{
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
				Tag:            rf.Tag,
				WholeWorkspace: whole,
			}
			return ui.RenderPlanWithOptions(l, out, scope, choices, ps, verbose, asJSON, dispOpts)
		}
		if verbose && !asJSON {
			for _, skip := range w.Skipped {
				fmt.Fprintf(cmd.ErrOrStderr(), l.T("display.skip_update_none"), skip)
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
						folderPath = r.Dir
					}
					folders = append(folders, map[string]string{"path": folderPath, "name": r.Path})
				}
			}
			return encoder.Encode(map[string]any{"folders": folders, "settings": map[string]bool{"git.autoRepositoryDetection": false, "git.detectSubmodules": false}})
		}
		if asJSON {
			if err := encoder.Encode(repos); err != nil {
				return err
			}
			return wrapReadOnlyScanError(repos, true)
		}
		if resolve {
			fmt.Fprintln(out, l.T("display.resolutions_staged"))
		}
		if action == "prompt" {
			if err := workspace.CheckOperationalScanHealth(repos); err != nil {
				return err
			}
			return ui.Handoff(l, out, root, repos, d.Note)
		}
		if err := ui.DisplayWithOptions(l, out, repos, action == "tree", verbose, dispOpts); err != nil {
			return err
		}
		if statusTruncated {
			fmt.Fprintf(out, "... showing %d of %d repos (use --limit 0, @group, or --tag to see more)\n", len(repos), totalStatusRepos)
		}
		return wrapReadOnlyScanError(repos, false)
	}
	cli.RunE = run
	aliases := map[string][]string{
		"status": {"st"},
		"plan":   {"p"},
		"exec":   {"x"},
		"search": {"grep"},
		"run":    {"r"},
		"commit": {"ci"},
		"list":   {"ls"},
	}
	for _, item := range []struct{ name, desc string }{
		{viewAction, "Manage isolated multi-repository Git worktrees"},
		{linksAction, "Manage cross-platform runtime repository links, overrides, and local mounts"},
		{"status", "Show local Git status without fetching"},
		{"list", "Print matching repository paths, one per line"},
		{"plan", "Preview recommended actions and sync blockers without fetching"},
		{"tui", "Open the Neovim-style interactive two-pane control tower TUI"},
		{"menu", "Open the interactive quick-action menu for sync, commit, push, and conflicts"},
		{"tree", "Show nested repository paths and branches"},
		{"init", "Clone missing repositories and initialize submodules from trusted manifests"},
		{"relocate", "Preview or move external checkouts into declared manifest paths"},
		{"adopt", "Scan unmanaged local Git repositories and add them to agent-repos.yaml and .gitignore"},
		{"add", "Clone or adopt a single repository and record it in agent-repos.yaml and .gitignore"},
		{"clone", "Clone a multi-platform repository into reference/<platform>/<owner>/<repo> or forks/<repo>"},
		{"mv", "Move or archive a manifest-declared repository and update agent-repos.yaml and .gitignore"},
		{"catalog", "Generate a Markdown or JSON workspace repository catalog from manifests"},
		{pullAction, "Fetch and fast-forward clean tracking branches (pull only, never pushes)"},
		{syncAction, "Bidirectional sync: fast-forward behind branches and push ahead commits"},
		{"config", "Inspect or edit workspace-local settings and optional agent CLI commands"},
		{"doctor", "Run read-only diagnostics on Git, manifests, ignore rules, branches, and configuration"},
		{"auto", "Run configured agent CLI to resolve text conflicts or commit staged changes"},
		{"commit", "Commit staged files, optionally update snapshots and push"},
		{"push", "Push existing ahead commits, children first"},
		{"exec", "Run a command concurrently across selected repositories with a safe worker limit"},
		{"search", "Search code across selected repositories concurrently using ripgrep (rg)"},
		{"run", "List or run named scripts declared in agent-repos.yaml (root by default, -r across repositories)"},
		{"logs", "Inspect or prune persisted exec/run checkpoints and per-repository job logs"},
		{"workspace", "Print a VS Code workspace file for the workspace root"},
		{"root", "Print the resolved enclosing workspace root directory (use --top for outermost)"},
		{"skill", "Inspect, print, or install the bundled agent-repos skill (en / zh-CN)"},
		{"hooks", "Inspect, install, or run worktree-safe Git hooks (.githooks/ or manifest hooks:)"},
		{"prompt", "Print a read-only handoff for a coding agent"},
	} {
		sub := &cobra.Command{Use: item.name + " [path|@group ...]", Aliases: aliases[item.name], Short: item.desc, Args: cobra.ArbitraryArgs, RunE: run}
		if item.name == viewAction {
			bindView(sub, &runDryRun)
		}
		if item.name == linksAction {
			bindLinks(sub, &runDryRun, &showAll)
		}
		if item.name == "list" {
			sub.Flags().BoolVar(&listAbs, "abs", false, "print absolute repository paths")
			sub.Flags().StringVar(&listSort, "sort", ui.SortPath, "sort repositories: path, recent (latest local activity), or priority")
			sub.Flags().IntVar(&repoLimit, "limit", 0, "maximum number of repositories to display (0 shows all)")
		}
		if item.name == "exec" {
			sub.Use = "exec [path|@group ...] -- <command> [args...]"
			sub.Example = "  agent-repos exec -- git status -s\n  agent-repos exec -w -- pnpm test\n  agent-repos exec --since 30d '!@docs' -- go test ./...\n  agent-repos exec --allow-exit 1 @apps -- rg -l TODO\n  agent-repos exec --resume @apps -- go test ./...\n  agent-repos exec --stream @product -- make test"
			sub.Flags().BoolVarP(&workspaceRootOnly, "workspace-root", "w", false, "run command in the resolved workspace root only (like pnpm -w exec)")
			sub.Flags().DurationVar(&execTimeout, "timeout", ops.DefaultExecTimeout, "per-repository command timeout (0 disables timeout)")
			sub.Flags().BoolVar(&failFast, "fail-fast", false, "cancel remaining repositories after the first failure")
			sub.Flags().BoolVar(&stream, "stream", false, "stream output line-by-line with [repo] prefixes instead of buffering")
			sub.Flags().StringSliceVar(&execAllowExit, "allow-exit", nil, "non-zero exit codes treated as succeeded (e.g. 1 or 0,1 for grep/diff)")
			bindExecRunStateFlags(sub, &resumeRef, &retryFailedRef, &noVerifyDirty, &noRecord)
		}
		if item.name == "search" {
			sub.Use = "search [path|@group ...] -- <rg-args...>"
			sub.Example = "  agent-repos search \"ResolveColumns\"\n  agent-repos search --tag go \"ResolveColumns\"\n  agent-repos search @apps -- -i \"sitehub\"\n  agent-repos search -l @hubs -- \"agent-repos\""
			sub.Flags().BoolVarP(&searchFilesOnly, "files-with-matches", "l", false, "print only matching file paths per repository")
			sub.Flags().BoolVarP(&searchIgnoreCase, "ignore-case", "i", false, "case-insensitive search")
			sub.Flags().DurationVar(&execTimeout, "timeout", ops.DefaultExecTimeout, "per-repository search timeout (0 disables timeout)")
		}
		if item.name == "run" {
			sub.Use = "run [script] [path|@group ...] [-- args...]"
			sub.Example = "  agent-repos run\n  agent-repos run -l @tools\n  agent-repos run -l --tag go --json\n  agent-repos run check\n  agent-repos run -w catalog\n  agent-repos run -r test --since 30d --stream\n  agent-repos run -r qa --resume\n  agent-repos run -r test --dry-run --json"
			sub.Flags().BoolVarP(&runList, "list", "l", false, "list available scripts across selected repositories (supports path/@group/--tag filters)")
			sub.Flags().BoolVarP(&workspaceRootOnly, "workspace-root", "w", false, "run or list scripts in the resolved workspace root only (mirrors pnpm -w)")
			sub.Flags().BoolVarP(&runRecursive, "recursive", "r", false, "run script concurrently across selected repositories (like pnpm -r)")
			sub.Flags().BoolVar(&runDryRun, "dry-run", false, "preview target repositories and commands without executing")
			sub.Flags().DurationVar(&execTimeout, "timeout", ops.DefaultExecTimeout, "per-repository command timeout (0 disables timeout)")
			sub.Flags().BoolVar(&failFast, "fail-fast", false, "cancel remaining repositories after the first failure")
			sub.Flags().BoolVar(&stream, "stream", false, "stream output line-by-line with [repo] prefixes instead of buffering")
			bindExecRunStateFlags(sub, &resumeRef, &retryFailedRef, &noVerifyDirty, &noRecord)
		}
		if item.name == "logs" {
			sub.Use = "logs [run-id|last [repo] | prune]"
			sub.Example = "  agent-repos logs\n  agent-repos logs last\n  agent-repos logs last --failed\n  agent-repos logs last apps/sitehub\n  agent-repos logs prune --keep 20 --max-age 14d"
			sub.Args = cobra.MaximumNArgs(2)
			sub.Flags().BoolVar(&logsFailed, "failed", false, "show failed, timed out, or interrupted repositories and their full logs")
			sub.Flags().BoolVar(&logsAll, "all", false, "include runs across all workspaces instead of only the current workspace")
			sub.Flags().IntVar(&logsLimit, "limit", 20, "maximum number of runs to list (0 shows all)")
			sub.Flags().IntVar(&logsKeep, "keep", 0, "override retained run count for logs prune")
			sub.Flags().StringVar(&logsMaxAge, "max-age", "", "override max retention age for logs prune (e.g. 14d, 24h, 0)")
			sub.Flags().BoolVar(&runDryRun, "dry-run", false, "preview runs to remove in logs prune without deleting")
		}
		if item.name == "config" {
			sub.Use = "config [list | get KEY | explain KEY | init | set KEY VALUE | unset KEY]"
			sub.Example = "  agent-repos config init\n  agent-repos config --global set ui.language zh-CN\n  agent-repos config set commitCommand '[\"claude\",\"-p\"]'"
			sub.Args = cobra.MaximumNArgs(3)
			sub.Flags().BoolVar(&configGlobal, "global", false, "inspect or edit user-level global defaults (~/.config/agent-repos/config.yaml)")
		}
		if item.name == "skill" {
			sub.Use = "skill [status | install | print]"
			sub.Example = "  agent-repos skill\n  agent-repos skill install --global --lang zh-CN\n  agent-repos skill install --lang en\n  agent-repos skill print --lang zh-CN"
			sub.Args = cobra.MaximumNArgs(1)
			sub.Flags().BoolVar(&skillGlobal, "global", false, "install to user-global skills directory (~/.agents/skills/agent-repos)")
			sub.Flags().StringVar(&skillDir, "dir", "", "install into a custom skills base directory instead of workspace or global")
			sub.Flags().BoolVar(&skillForce, "force", false, "replace an existing symlinked skill directory with an installed copy")
			sub.Flags().BoolVar(&runDryRun, "dry-run", false, "preview skill installation without writing files")
		}
		if item.name == "hooks" {
			sub.Use = "hooks [status | install | run <stage> | export [repo]] [path|@group ...]"
			sub.Example = "  agent-repos hooks\n  agent-repos hooks install\n  agent-repos hooks install @tools --dry-run\n  agent-repos hooks run pre-commit\n  agent-repos hooks export apps/web --write"
			sub.Flags().BoolVar(&skillForce, "force", false, "overwrite existing unmanaged hooks, external managers, or exported lefthook.yml")
			sub.Flags().BoolVar(&runDryRun, "dry-run", false, "preview hook installation, export, or step execution without writing/running")
			sub.Flags().BoolVar(&hooksWrite, "write", false, "write exported standalone lefthook.yml into the repository root")
			sub.Flags().DurationVar(&execTimeout, "timeout", ops.DefaultExecTimeout, "per-step hook timeout (0 disables timeout)")
		}
		if item.name == "adopt" {
			sub.Use = "adopt [path ...]"
			sub.Example = "  agent-repos adopt --dry-run\n  agent-repos adopt\n  agent-repos adopt apps tools --json"
			sub.Args = cobra.ArbitraryArgs
			sub.Flags().BoolVar(&runDryRun, "dry-run", false, "preview repositories, remotes, groups, and .gitignore rules without writing")
		}
		if item.name == "add" {
			sub.Use = "add <url|repo> [path]"
			sub.Example = "  agent-repos add https://github.com/org/tool.git tools/tool --desc \"CLI helper\" --tag go,cli\n  agent-repos add api apps/api --remote team --branch main\n  agent-repos add old archive/old --lazy --dry-run"
			sub.Args = cobra.RangeArgs(1, 2)
			sub.Flags().StringVar(&addBranch, "branch", "", "expected branch name for the added repository")
			sub.Flags().StringVar(&addRemote, "remote", "", "remote alias from agent-repos.yaml when passing a short repository name")
			sub.Flags().StringVar(&addDesc, "desc", "", "short repository description recorded in agent-repos.yaml")
			sub.Flags().StringSliceVar(&addTags, "tag", nil, "tags attached to the repository in agent-repos.yaml (repeatable or comma-separated)")
			sub.Flags().BoolVar(&addLazy, "lazy", false, "mark the added repository as lazy (do not clone now)")
			sub.Flags().BoolVar(&runDryRun, "dry-run", false, "preview manifest and clone changes without modifying files")
		}
		if item.name == "clone" {
			bindCloneFlags(sub, &cloneOpts, &runDryRun)
		}
		if item.name == "catalog" {
			sub.Example = "  agent-repos catalog\n  agent-repos catalog --write README.md\n  agent-repos catalog --json --compact\n  agent-repos catalog --sort recent --limit 20 --json\n  agent-repos catalog --tag go --json"
			sub.Flags().StringVar(&catalogWrite, "write", "", "update or append the generated catalog block in a Markdown file (e.g. README.md)")
			sub.Flags().BoolVar(&catalogCompact, "compact", false, "emit compact token-efficient JSON output (path, desc, tags, lazy)")
			sub.Flags().StringVar(&catalogSort, "sort", ui.SortPath, "sort repositories: path, recent (latest local activity), or priority")
			sub.Flags().IntVar(&repoLimit, "limit", 0, "maximum number of repositories to display (0 shows all; ignored with --write)")
		}
		if item.name == "relocate" {
			sub.Use = "relocate --from <dir> [--from <dir> ...] [--with-worktrees] [--leave-symlink] [--apply]"
			sub.Args = cobra.NoArgs
			sub.Example = "  agent-repos relocate --from ../forgejo --json\n  agent-repos relocate --from ../forgejo --with-worktrees --leave-symlink --apply"
			sub.Flags().StringArrayVar(&relocateFrom, "from", nil, "external directory or checkout (repeatable; relative to current directory)")
			sub.Flags().BoolVar(&relocateApply, "apply", false, "move eligible checkouts; default is a read-only preview")
			sub.Flags().BoolVar(&relocateWithWorktrees, "with-worktrees", false, "also relocate repos with relative submodules and linked worktrees, repairing worktree links after move")
			sub.Flags().BoolVar(&relocateLeaveSymlink, "leave-symlink", false, "leave a compatibility symlink at each original source path pointing to the relocated checkout")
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
			sub.Flags().StringVar(&initTemplate, "template", "", "scaffold template for a new agent-repos.yaml: minimal, workspace, hybrid-submodules, monorepo-hub")
			sub.Flags().BoolVar(&initGitInit, "git-init", false, "initialize a Git repository if the workspace root is not yet one")
			sub.Flags().BoolVar(&initScan, "scan", false, "scan and adopt unmanaged local Git repositories into agent-repos.yaml (same as adopt)")
			sub.Flags().BoolVar(&runDryRun, "dry-run", false, "preview scan/adopt changes without writing (used with --scan)")
		}
		if item.name == tuiAction || item.name == "menu" || item.name == "doctor" || item.name == "root" {
			sub.Use = item.name
			sub.Args = cobra.NoArgs
		}
		if item.name != "config" && item.name != "init" && item.name != "adopt" && item.name != "add" && item.name != "clone" && item.name != "mv" && item.name != "relocate" && item.name != tuiAction && item.name != "menu" && item.name != "doctor" && item.name != "root" && item.name != "skill" && item.name != "logs" && item.name != linksAction {
			if item.name == "run" {
				sub.ValidArgsFunction = completeRunArgs
			} else {
				sub.ValidArgsFunction = completeSelectors
			}
			sub.Flags().BoolVar(&rf.Exact, "exact", false, "match exact repository paths without descending into children")
			sub.Flags().StringVar(&rf.Since, "since", "", "include only repositories with commits since duration/date (e.g. 30d, 2w, 2026-11-16)")
			sub.Flags().BoolVar(&rf.Dirty, "dirty", false, "include only repositories with unstaged, untracked, staged, or conflicted changes")
			sub.Flags().BoolVar(&rf.Clean, "clean", false, "include only clean repositories")
			sub.Flags().BoolVar(&rf.Missing, "missing", false, "include only uncloned/missing repositories")
			sub.Flags().BoolVar(&rf.Staged, "staged", false, "include only repositories with staged changes")
			sub.Flags().BoolVar(&rf.Ahead, "ahead", false, "include only repositories ahead of upstream")
			branchHelp := "include only repositories whose branch matches pattern (exact or glob)"
			if item.name == viewAction {
				branchHelp = "new branch name for each projected worktree"
			}
			sub.Flags().StringVar(&rf.Branch, "branch", "", branchHelp)
			sub.Flags().StringVar(&rf.Kind, "kind", "", "include only repositories of kind: root, clone, submodule, linked, discovered")
			sub.Flags().StringVar(&rf.Remote, "remote", "", "include only repositories matching remote alias or platform (e.g. github, gitea)")
			sub.Flags().StringVar(&rf.Tag, "tag", "", "include only repositories carrying a matching tag (exact or glob)")
			if item.name != syncAction && item.name != pullAction {
				sub.Flags().BoolVar(&rf.Behind, "behind", false, "include only repositories behind upstream")
			}
		}
		if item.name == syncAction || item.name == pullAction || item.name == commitAction || item.name == pushAction {
			sub.Flags().BoolVar(&runDryRun, "dry-run", false, "preview target repositories, order, and blockers without modifying repositories")
		}
		if item.name == syncAction || item.name == pullAction || item.name == commitAction || item.name == pushAction || item.name == autoAction {
			sub.Flags().StringSliceVar(&expectState, "expect-state", nil, "require state fingerprint(s) from plan --json before executing (fp1:<hash> or <path>=rfp1:<hash>)")
		}
		if item.name == "status" || item.name == "plan" || item.name == "tree" {
			sub.Flags().BoolVar(&showFiles, "files", false, "include unstaged and untracked file paths")
		}
		if item.name == "status" {
			sub.Flags().StringVar(&sortOrder, "sort", ui.SortPriority, "sort repositories: priority (conflicts/dirty/ahead first), path, or recent (latest local activity)")
			sub.Flags().IntVar(&repoLimit, "limit", 0, "maximum number of repositories to display (0 shows all)")
		}
		if item.name == tuiAction {
			sub.Flags().String("theme", "", "color theme: auto, light, dark, mono")
			sub.Flags().BoolVar(&noFetch, "no-fetch", false, "skip automatic remote and version checks in the menu")
			sub.Flags().BoolVar(&showAll, "all", false, "include lazy and deferred explicit-scan repositories")
		}
		if item.name == "menu" {
			sub.Flags().String("style", "", "menu style: dashboard, compact, plain")
			sub.Flags().String("theme", "", "color theme: auto, light, dark, mono")
			sub.Flags().BoolVar(&noFetch, "no-fetch", false, "skip automatic remote and version checks in the menu")
		}
		if item.name == "auto" || item.name == "prompt" || item.name == "commit" {
			sub.Flags().StringVar(&d.Note, "note", "", "additional agent instructions")
		}
		if item.name == "commit" {
			sub.Flags().BoolVar(&agent, "agent", false, "generate a title for each staged diff using configured commitCommand")
			sub.Flags().StringVarP(&d.Message, "message", "m", "", "commit message")
			sub.MarkFlagsMutuallyExclusive("message", "agent")
			sub.Flags().BoolVar(&d.Push, "push", false, "push new and existing ahead commits")
			sub.Flags().BoolVar(&d.Snapshot, "snapshot", false, "record changed submodule pointers in selected parents")
			sub.Flags().BoolVar(&d.SyncFirst, "sync-first", false, "fast-forward other clean behind checkouts first")
		}
		if item.name == "push" {
			sub.Flags().BoolVar(&d.SyncFirst, "sync-first", false, "fast-forward other clean behind checkouts first")
		}
		if item.name == "status" {
			sub.Flags().BoolVar(&fetch, "fetch", false, "refresh origin tracking branches before reporting status")
			sub.Flags().BoolVar(&showAll, "all", false, "include lazy uncloned repositories in table output")
		}
		if item.name == "tree" {
			sub.Flags().BoolVar(&showAll, "all", false, "include lazy uncloned repositories in table output")
		}
		if item.name == syncAction || item.name == pullAction {
			sub.Flags().BoolVar(&initMissing, "init", false, "initialize missing checkouts before syncing")
			sub.Flags().BoolVar(&includeLazy, "include-lazy", false, "also clone lazy/archive repositories when used with --init")
			sub.Flags().BoolVar(&locked, "locked", false, "restore submodules to indexed commits, without pulling branches")
			sub.Flags().BoolVar(&behindOnly, "behind", false, "fast-forward only clean tracking branches that are already behind")
			sub.Flags().BoolVar(&strictSync, "strict", false, "fail fast without mutating any repository if any checked-out repository is blocked")
			sub.Flags().BoolVar(&skipBlocked, "skip-blocked", false, "fast-forward all clean tracking repos and report blocked repos with options and recommendations (default)")
			if item.name == syncAction {
				sub.Flags().BoolVar(&syncNoPush, "no-push", false, "skip pushing ahead commits during sync (pull/fast-forward only)")
				sub.MarkFlagsMutuallyExclusive("locked", "no-push")
			}
			sub.MarkFlagsMutuallyExclusive("init", "locked", "behind")
			sub.MarkFlagsMutuallyExclusive("init", "skip-blocked")
			sub.MarkFlagsMutuallyExclusive("locked", "skip-blocked")
			sub.MarkFlagsMutuallyExclusive("init", "strict")
			sub.MarkFlagsMutuallyExclusive("locked", "strict")
			sub.MarkFlagsMutuallyExclusive("strict", "skip-blocked")
		}
		cli.AddCommand(sub)
	}
	cli.InitDefaultCompletionCmd()
	return cli
}

type writeDryRunRequest struct {
	action          string
	w               *workspace.Workspace
	repos           []workspace.Repository
	selectors       []string
	rf              workspace.Filter
	delivery        workspace.Delivery
	netLimit        int
	bestEffortSync  bool
	behindOnly      bool
	initMissing     bool
	locked          bool
	failOnMissing   bool
	syncPushEnabled bool
	showFiles       bool
	verbose         bool
	asJSON          bool
	plainMode       bool
	showAll         bool
	showMissingPref string
	resolved        *config.Resolved
	listOpts        workspace.ListRenderOptions
}

func resolveDryRunActionID(req writeDryRunRequest) string {
	switch req.action {
	case syncAction, pullAction:
		switch {
		case req.initMissing:
			return "init-sync"
		case req.locked:
			return "locked"
		case req.behindOnly:
			return "behind"
		default:
			return syncAction
		}
	case commitAction:
		switch {
		case req.delivery.Snapshot && req.delivery.Push:
			return "snapshot-push"
		case req.delivery.Snapshot:
			return "snapshot"
		case req.delivery.SyncFirst && req.delivery.Push:
			return "sync-commit-push"
		case req.delivery.SyncFirst:
			return "sync-commit"
		case req.delivery.Push:
			return "commit-push"
		}
	case pushAction:
		if req.delivery.SyncFirst {
			return "sync-push"
		}
	}
	return req.action
}

func runWriteDryRunCLI(ctx context.Context, l i18n.Language, out io.Writer, req writeDryRunRequest) error {
	if err := workspace.CheckOperationalScanHealth(req.repos); err != nil {
		return err
	}
	if (req.action == syncAction || req.action == pullAction) && req.bestEffortSync {
		if err := workspace.CheckOperationalLinkHealth(req.repos); err != nil {
			return err
		}
		rep, err := workspace.SyncSkipBlockedWithOptions(ctx, req.repos, workspace.SyncSkipBlockedOptions{
			Action:        req.action,
			NetLimit:      req.netLimit,
			BehindOnly:    req.behindOnly,
			DryRun:        true,
			FailOnMissing: req.failOnMissing,
			Push:          req.syncPushEnabled,
			AllRepos:      req.w.Repos,
		})
		if err != nil {
			return err
		}
		if req.showFiles {
			rep.Repositories = workspace.WithFiles(req.repos)
		} else {
			rep.Repositories = req.repos
		}
		return workspace.RenderExecutionReportWithOptions(l, out, rep, req.asJSON, req.listOpts)
	}
	whole := workspace.IsWholeWorkspace(req.selectors, req.rf)
	scope := &workspace.Workspace{Repos: req.repos}
	if whole {
		scope.Skipped = req.w.Skipped
	}
	ps := workspace.PlanScope{
		Selectors:      append([]string(nil), req.selectors...),
		Exact:          req.rf.Exact,
		Since:          req.rf.Since,
		Dirty:          req.rf.Dirty,
		Clean:          req.rf.Clean,
		Staged:         req.rf.Staged,
		Behind:         req.rf.Behind,
		Ahead:          req.rf.Ahead,
		Branch:         req.rf.Branch,
		Kind:           req.rf.Kind,
		Remote:         req.rf.Remote,
		Tag:            req.rf.Tag,
		WholeWorkspace: whole,
	}
	dryDispOpts := ui.DisplayOptions{
		Plain:         req.plainMode,
		ShowAll:       req.showAll,
		ExplicitScope: len(req.selectors) > 0 || req.rf.HasDynamic(),
		ShowMissing:   req.showMissingPref,
	}
	if req.resolved != nil {
		dryDispOpts.Columns = req.resolved.Value("ui.columns")
		dryDispOpts.Icons = req.resolved.Value("ui.icons")
		dryDispOpts.Theme = req.resolved.Value("ui.theme")
		dryDispOpts.ShowClean = req.resolved.Value("ui.showClean")
	}
	return ui.RenderDryRunWithOptions(l, out, scope, resolveDryRunActionID(req), ps, req.verbose, req.asJSON, dryDispOpts)
}

func verifyExpectStateGuard(l i18n.Language, out io.Writer, action string, repos []workspace.Repository, expectState []string, asJSON bool) error {
	drifts, driftErr := workspace.VerifyExpectedState(repos, expectState)
	if driftErr == nil {
		return nil
	}
	rep := workspace.ExecutionReport{
		Action:       action,
		Success:      false,
		Error:        driftErr.Error(),
		Drift:        drifts,
		Results:      []workspace.RepoResult{},
		Repositories: repos,
	}
	drifted := map[string]string{}
	for _, dr := range drifts {
		drifted[dr.Path] = dr.Reason
	}
	for _, r := range repos {
		if reason, ok := drifted[r.Path]; ok {
			rep.Results = append(rep.Results, workspace.RepoResult{
				Path: r.Path, Operation: action, Status: "failed", BeforeHead: r.Head, Error: reason,
			})
		} else {
			rep.Results = append(rep.Results, workspace.RepoResult{
				Path: r.Path, Operation: action, Status: "not_run", BeforeHead: r.Head,
			})
		}
	}
	_ = workspace.RenderExecutionReport(l, out, rep, asJSON)
	if asJSON {
		return workspace.ReportedError{Err: driftErr}
	}
	return driftErr
}

type writeActionRequest struct {
	root            string
	action          string
	w               *workspace.Workspace
	repos           []workspace.Repository
	selectors       []string
	rf              workspace.Filter
	delivery        workspace.Delivery
	resolve         bool
	localLimit      int
	netLimit        int
	scanTimeout     time.Duration
	includeDeferred bool
	wakePaths       map[string]bool
	bestEffortSync  bool
	behindOnly      bool
	failOnMissing   bool
	syncPushEnabled bool
	showFiles       bool
	asJSON          bool
	progressEnabled bool
	progressMode    string
	listOpts        workspace.ListRenderOptions
}

func resolveEffectiveProgressMode(flagVal string, flagChanged, noProgress bool, resolved *config.Resolved) string {
	if noProgress {
		return ui.ProgressModeOff
	}
	if flagChanged {
		if norm, err := ui.ValidateProgressMode(flagVal); err == nil {
			return norm
		}
	}
	if resolved != nil {
		if cfgVal := resolved.Value("ui.progress"); cfgVal != "" {
			if norm, err := ui.ValidateProgressMode(cfgVal); err == nil {
				return norm
			}
		}
	}
	return ui.ProgressModeStream
}

func runWriteActionCLI(
	ctx context.Context,
	l i18n.Language,
	out, errOut io.Writer,
	req writeActionRequest,
) (*workspace.ExecutionReport, *workspace.Workspace, []workspace.Repository, bool, error) {
	if err := workspace.CheckOperationalScanHealth(req.repos); err != nil {
		return nil, req.w, req.repos, false, err
	}
	if err := workspace.CheckOperationalLinkHealth(req.repos); err != nil {
		return nil, req.w, req.repos, false, err
	}
	batchProg := ui.NewBatchProgress(ui.BatchProgressOptions{
		Enabled:  req.progressEnabled && !req.resolve,
		Mode:     req.progressMode,
		Language: l,
		Writer:   errOut,
	})
	var execReport *workspace.ExecutionReport
	var err error
	switch {
	case req.resolve:
		err = workspace.ResolveConflicts(req.root, req.repos, req.delivery.Note) //nolint:contextcheck // ResolveConflicts does not take a context parameter.
	case req.action == syncAction || req.action == pullAction:
		rep, syncErr := runPullOrSyncAction(ctx, req.action, req.repos, req.w.Repos, req.netLimit, req.bestEffortSync, req.behindOnly, req.failOnMissing, req.syncPushEnabled, batchProg.Observer())
		execReport, err = &rep, syncErr
	default:
		d := req.delivery
		d.PushOnly = req.action == pushAction
		d.Push = d.Push || d.PushOnly
		d.NetConcurrency = req.netLimit
		d.Observer = batchProg.Observer()
		rep, delErr := d.ExecuteWithReport(req.repos) //nolint:contextcheck // Delivery.ExecuteWithReport does not take a context parameter.
		execReport, err = &rep, delErr
	}
	batchProg.Finish()
	streamed := batchProg.StreamedCount() > 0
	if streamed {
		req.listOpts.StreamedResults = true
	}
	if err != nil {
		return execReport, req.w, req.repos, streamed, renderFailedWriteReport(ctx, l, out, req, execReport, err)
	}
	postScanProg := ui.NewScanProgress(ui.ScanProgressOptions{
		Enabled: req.progressEnabled,
		Writer:  errOut,
	})
	w, err := workspace.DiscoverWithConfig(ctx, req.root, workspace.DiscoverConfig{
		Concurrency:     req.localLimit,
		Timeout:         req.scanTimeout,
		IncludeDeferred: req.includeDeferred,
		WakePaths:       req.wakePaths,
		Observer:        postScanProg.Observer(),
	})
	postScanProg.Finish()
	if err != nil {
		return execReport, req.w, req.repos, streamed, err
	}
	repos, err := w.SelectAndFilter(ctx, req.selectors, req.rf, req.localLimit)
	if err != nil {
		return execReport, w, req.repos, streamed, err
	}
	if repos == nil {
		repos = []workspace.Repository{}
	}
	return execReport, w, repos, streamed, nil
}

func renderFailedWriteReport(ctx context.Context, l i18n.Language, out io.Writer, req writeActionRequest, execReport *workspace.ExecutionReport, err error) error {
	if execReport == nil {
		return fmt.Errorf("%w; inspect status before retrying", err)
	}
	if afterW, scanErr := workspace.DiscoverWithConcurrency(ctx, req.root, false, req.localLimit); scanErr == nil {
		if afterRepos, selErr := afterW.SelectAndFilter(ctx, req.selectors, req.rf, req.localLimit); selErr == nil {
			if req.showFiles {
				afterRepos = workspace.WithFiles(afterRepos)
			}
			execReport.Repositories = afterRepos
		}
	}
	execReport.Success = false
	if execReport.Error == "" {
		execReport.Error = err.Error()
	}
	_ = workspace.RenderExecutionReportWithOptions(l, out, *execReport, req.asJSON, req.listOpts)
	wrapped := formatReportedExecError(req.action, *execReport, err, req.asJSON)
	if req.asJSON {
		return workspace.ReportedError{Err: wrapped}
	}
	return wrapped
}

func runPullOrSyncAction(
	ctx context.Context,
	action string,
	repos, allRepos []workspace.Repository,
	netLimit int,
	bestEffort, behindOnly, failOnMissing, push bool,
	obs workspace.BatchObserver,
) (workspace.ExecutionReport, error) {
	switch {
	case bestEffort:
		return workspace.SyncSkipBlockedWithOptions(ctx, repos, workspace.SyncSkipBlockedOptions{
			Action:        action,
			NetLimit:      netLimit,
			BehindOnly:    behindOnly,
			FailOnMissing: failOnMissing,
			Push:          push,
			AllRepos:      allRepos,
			Observer:      obs,
		})
	case behindOnly:
		return workspace.SyncBehindWithObserver(ctx, repos, netLimit, obs)
	default:
		return workspace.SyncReposWithConfig(ctx, repos, workspace.SyncOptions{
			Action:        action,
			NetLimit:      netLimit,
			FailOnMissing: failOnMissing,
			Push:          push,
			Observer:      obs,
		})
	}
}

// formatReportedExecError avoids echoing a multi-line list of per-repo errors to stderr
// when RenderExecutionReportWithOptions has already printed each failed repository line.
func formatReportedExecError(action string, report workspace.ExecutionReport, err error, asJSON bool) error {
	if asJSON || !strings.Contains(err.Error(), "\n") {
		return fmt.Errorf("%w; inspect status before retrying", err)
	}
	failed := 0
	for _, r := range report.Results {
		if r.Status == "failed" {
			failed++
		}
	}
	if failed <= 1 {
		return fmt.Errorf("%w; inspect status before retrying", err)
	}
	return fmt.Errorf("%s failed for %d repositories (see details above); inspect status before retrying", action, failed)
}

// configure keeps global queries usable outside a Git checkout.
func configure(cmd *cobra.Command, l i18n.Language, root string, args []string, asJSON bool) error {
	if len(args) > 0 && (args[0] == "list" || args[0] == "get" || args[0] == "explain") {
		flags := map[string]string{}
		for flag, keys := range map[string][]string{
			"lang":         {"ui.language"},
			"progress":     {"ui.progress"},
			"concurrency":  {"exec.concurrency", "scan.concurrency"},
			"scan-timeout": {"scan.timeout"},
		} {
			if f := cmd.Flags().Lookup(flag); f != nil && f.Changed {
				for _, key := range keys {
					flags[key] = f.Value.String()
				}
			}
		}
		return config.Query(cmd.OutOrStdout(), root, args, flags, asJSON)
	}
	return config.Configure(l, cmd.OutOrStdout(), root, args, asJSON, root == "")
}
