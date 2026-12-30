package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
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
	"github.com/mudssky/agent-repos/internal/ops"
	"github.com/mudssky/agent-repos/internal/ui"
	"github.com/mudssky/agent-repos/internal/workspace"
)

const (
	appName         = "agent-repos"
	catalogAction   = "catalog"
	logsAction      = "logs"
	planAction      = "plan"
	statusAction    = "status"
	pullAction      = "pull"
	syncAction      = "sync"
	commitAction    = "commit"
	pushAction      = "push"
	autoAction      = "auto"
	configAction    = "config"
	rootAction      = "root"
	execAction      = "exec"
	hooksAction     = "hooks"
	skillAction     = "skill"
	skillsAction    = "skills"
	contextAction   = "context"
	relocateAction  = "relocate"
	mvAction        = "mv"
	adoptAction     = "adopt"
	addAction       = "add"
	cloneAction     = "clone"
	getAction       = "get"
	workspaceAction = "workspace"
	promptAction    = "prompt"
)

type cliErrorPayload struct {
	Error string `json:"error"`
}

func reportCLIError(cli *cobra.Command, err error) int {
	var child *viewExitError
	if errors.As(err, &child) && child.ExitCode() > 0 {
		return child.ExitCode()
	}
	if asJSON, _ := cli.PersistentFlags().GetBool("json"); asJSON {
		if !workspace.IsReportedError(err) {
			if encErr := json.NewEncoder(os.Stderr).Encode(cliErrorPayload{Error: err.Error()}); encErr != nil {
				fmt.Fprintln(os.Stderr, err)
			}
		}
		return 1
	}
	fmt.Fprintln(os.Stderr, ui.CommandLanguage(cli).Diagnostic(err))
	return 1
}

// Execute initializes version info and runs the root Cobra CLI, returning an exit code.
func Execute(version string) int {
	ops.SetVersion(version)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	cli := NewCommand()
	err := cobrax.ExecuteContext(ctx, cli, cobrax.Options{
		App:           appName,
		AppVersion:    ops.Version,
		ConfigDir:     config.GlobalTelemetryDir(),
		ConfigEnabled: config.GlobalTelemetryEnabled(),
		TUICmds:       []string{tuiAction, menuAction},
		ErrorExitCode: func(err error) int {
			var child *viewExitError
			if errors.As(err, &child) && child.ExitCode() > 0 {
				return child.ExitCode()
			}
			return 1
		},
	})
	if err != nil {
		return reportCLIError(cli, err)
	}
	return 0
}

type cliState struct {
	rootCmd                    *cobra.Command
	dir                        string
	d                          workspace.Delivery
	agent                      bool
	expectState                []string
	concurrency                int
	scanTimeout                time.Duration
	execTimeout                time.Duration
	failFast                   bool
	stream                     bool
	runRecursive               bool
	runList                    bool
	runDryRun                  bool
	configGlobal               bool
	listAbs                    bool
	relocateFrom               []string
	includeLazy                bool
	showAll                    bool
	mvDrop                     bool
	relocateApply              bool
	relocateWithWorktrees      bool
	relocateLeaveSymlink       bool
	initTemplate               string
	initGitInit                bool
	initScan                   bool
	addBranch                  string
	addRemote                  string
	addDesc                    string
	addTags                    []string
	addLazy                    bool
	cloneRecursive             bool
	cloneNoRecursive           bool
	cloneOpts                  cloneFlags
	catalogWrite               string
	catalogCompact             bool
	listSort                   string
	catalogSort                string
	repoLimit                  int
	maxTokensFlag              int
	contextFull                bool
	contextMaxInstructionChars int
	contextMaxSkills           int
	contextMaxSkillDescChars   int
	contextRepoLimit           int
	noPolicy                   bool
	execAllowExit              []string
	searchFilesOnly            bool
	searchIgnoreCase           bool
	topWorkspace               bool
	workspaceRootOnly          bool
	skillGlobal                bool
	skillForce                 bool
	skillDir                   string
	debugLog                   bool
	logFile                    string
	resumeRef                  string
	retryFailedRef             string
	noVerifyDirty              bool
	noProgress                 bool
	noRecord                   bool
	progressModeFlag           string
	logsFailed                 bool
	logsAll                    bool
	logsLimit                  int
	logsKeep                   int
	logsMaxAge                 string
	hooksWrite                 bool
	sortOrder                  string
	diagCleanup                func()
	rf                         workspace.Filter
	verbose                    bool
	asJSON                     bool
	locked                     bool
	initMissing                bool
	behindOnly                 bool
	skipBlocked                bool
	strictSync                 bool
	syncNoPush                 bool
	fetch                      bool
	noFetch                    bool
	showFiles                  bool
	freshScan                  bool
}

// NewCommand constructs the root Cobra command tree for agent-repos.
func NewCommand() *cobra.Command {
	s := &cliState{}
	cli := &cobra.Command{
		Use:          appName,
		Version:      ops.Version,
		Short:        "Inspect and safely deliver changes across a multi-repo Git workspace",
		SilenceUsage: true, SilenceErrors: true,
		Args: cobra.NoArgs,
	}
	s.rootCmd = cli
	cli.Flags().Bool("version", false, "print version")
	cli.Flags().BoolVar(&s.showAll, "all", false, "include lazy and deferred explicit-scan repositories")
	cli.Flags().BoolVar(&s.showFiles, "files", false, "include unstaged and untracked file paths")
	cli.Flags().StringVar(&s.sortOrder, "sort", ui.SortPriority, "sort repositories: priority (conflicts/dirty/ahead first), path, or recent (latest local activity)")
	cli.AddCommand(updateCommand())
	cli.AddCommand(statsCommand())

	s.bindPersistentFlags(cli)
	cli.PersistentPreRunE = s.persistentPreRunE
	cli.PersistentPostRun = s.persistentPostRun
	installHelp(cli)
	cli.Example = "  agent-repos\n  agent-repos plan --json\n  agent-repos status --json\n  agent-repos menu\n  agent-repos config set ui.language zh-CN"
	cli.RunE = s.runCommand

	s.registerSubcommands(cli)
	cli.InitDefaultCompletionCmd()
	return cli
}

func (s *cliState) bindPersistentFlags(cli *cobra.Command) {
	flags := cli.PersistentFlags()
	flags.Bool("no-telemetry", false, "disable local CLI operation telemetry for this invocation")
	flags.IntVar(&s.maxTokensFlag, "max-tokens", -1, "output token budget guardrail (default 2000 in --json/non-TTY; 0 disables)")
	flags.Bool("plain", false, "disable the interactive menu and automatic checks")
	flags.String("lang", "", "interface language: auto, zh-CN, en")
	flags.IntVarP(&s.concurrency, "concurrency", "j", 0, "override worker concurrency limit (1-32; 0 uses safe tiered defaults)")
	flags.DurationVar(&s.scanTimeout, "scan-timeout", config.DefaultScanTimeout, "per-repository Git scan timeout (e.g. 15s, 30s; 0 disables timeout)")
	flags.BoolVar(&s.freshScan, "fresh", false, "bypass read-only scan cache and inspect live Git state")
	flags.StringVar(&s.progressModeFlag, "progress", "", "progress display mode: stream (default), bar, log, or off")
	flags.BoolVar(&s.noProgress, "no-progress", false, "disable stderr progress output (equivalent to --progress off)")
	flags.BoolVar(&s.debugLog, "debug", false, "enable structured CLI diagnostic logs on stderr (or --log-file)")
	flags.StringVar(&s.logFile, "log-file", "", "write structured CLI diagnostic logs to file (0600)")
	flags.StringVarP(&s.dir, "directory", "C", ".", "workspace root")
	flags.Bool("no-parent", false, "stop at the nearest Git root or view boundary")
	flags.BoolVar(&s.topWorkspace, "top", false, "resolve the outermost enclosing workspace root instead of the nearest workspace")
	flags.BoolVar(&s.asJSON, "json", false, "print machine-readable status")
	flags.BoolVarP(&s.verbose, "verbose", "v", false, "show upstream and skipped repositories")
}

func (s *cliState) persistentPreRunE(cmd *cobra.Command, _ []string) error {
	cleanup, err := diag.Configure(diag.Options{
		Debug:    s.debugLog,
		EnvLevel: os.Getenv("AGENT_REPOS_LOG"),
		LogFile:  s.logFile,
		Stderr:   cmd.ErrOrStderr(),
	})
	if err != nil {
		return err
	}
	s.diagCleanup = cleanup
	v, _ := cmd.Flags().GetString("lang")
	if err := config.ValidatePref("ui.language", v); err != nil {
		return fmt.Errorf("--lang: %w", err)
	}
	if _, err := gitx.ResolveConcurrency(s.concurrency, cmd.Flags().Changed("concurrency"), gitx.DefaultLocalConcurrency()); err != nil {
		return err
	}
	if cmd.Flags().Changed("progress") {
		if _, err := ui.ValidateProgressMode(s.progressModeFlag); err != nil {
			return err
		}
	}
	if cmd.Flags().Changed("scan-timeout") && s.scanTimeout < 0 {
		return fmt.Errorf("--scan-timeout: invalid duration %s (must be >= 0)", s.scanTimeout)
	}
	diag.Logger().Debug("cli_start",
		slog.String("command", cmd.Name()),
		slog.String("dir", s.dir),
		slog.Bool("json", s.asJSON),
	)
	return nil
}

func (s *cliState) persistentPostRun(_ *cobra.Command, _ []string) {
	if s.diagCleanup != nil {
		s.diagCleanup()
		s.diagCleanup = nil
	}
}

func (s *cliState) runCommand(cmd *cobra.Command, args []string) (retErr error) {
	l := ui.CommandLanguage(cmd)
	action := cmd.Name()
	if action == configAction && s.configGlobal {
		return configure(cmd, l, "", args, s.asJSON)
	}
	dirExplicit := cmd.Root().PersistentFlags().Changed("directory")
	noParent, _ := cmd.Flags().GetBool("no-parent")
	root, err := workspace.ResolveBoundedRoot(s.dir, dirExplicit, s.topWorkspace, noParent)
	if err != nil {
		return err
	}
	telemetry.SetWorkspace(cmd.Context(), root)
	if err := guardView(root, action, s.locked || s.initMissing || s.catalogWrite != "" || s.workspaceRootOnly || s.resumeRef != "" || s.retryFailedRef != ""); err != nil {
		return err
	}
	if handled, err := s.dispatchEarlyAction(cmd, l, root, action, args); handled {
		return err
	}
	parsed, err := s.parseAndValidateActionArgs(cmd, l, root, action, args)
	if err != nil || parsed.handled {
		return err
	}
	return s.runDiscoveredAction(cmd, l, root, action, dirExplicit, parsed)
}

func (s *cliState) runDiscoveredAction(cmd *cobra.Command, l i18n.Language, root, action string, dirExplicit bool, parsed parsedActionArgs) (retErr error) {
	concurrencyChanged := cmd.Flags().Changed("concurrency")
	scanSettings, err := resolveEffectiveScanSettings(root, s.scanTimeout, cmd.Flags().Changed("scan-timeout"), s.concurrency, concurrencyChanged)
	if err != nil {
		return err
	}
	localLimit := scanSettings.concurrency
	resolvedSettings := scanSettings.resolved
	netLimit, err := gitx.ResolveConcurrency(s.concurrency, concurrencyChanged, gitx.DefaultNetworkConcurrency())
	if err != nil {
		return err
	}
	ctx := cmdContext(cmd)
	plainMode, _ := cmd.Flags().GetBool("plain")
	var wakePaths map[string]bool
	if !dirExplicit {
		wakePaths = resolveWakePathsFromDir(root, s.dir)
	}
	if action == menuAction && !s.asJSON {
		return ui.MenuAsync(cmd, root, s.verbose, s.noFetch, workspace.DiscoverConfig{
			Concurrency: localLimit, Timeout: scanSettings.timeout, IncludeDeferred: s.showAll, WakePaths: wakePaths,
		})
	}
	if action == tuiAction && !s.asJSON {
		return ui.TUIAsync(cmd, root, s.verbose, s.noFetch, workspace.DiscoverConfig{
			Concurrency: localLimit, Timeout: scanSettings.timeout, IncludeDeferred: s.showAll, WakePaths: wakePaths,
		})
	}
	effProgressMode := resolveEffectiveProgressMode(s.progressModeFlag, cmd.Flags().Changed("progress"), s.noProgress, resolvedSettings)
	progressEnabled := !plainMode && !s.asJSON && !s.debugLog && effProgressMode != ui.ProgressModeOff
	doInit := (action == initAction || action == getAction || action == cloneAction || s.initMissing) && !s.runDryRun

	w, readOnlyCacheTTL, err := s.discoverWorkspaceForAction(ctx, cmd, l, root, action, parsed.selectors, doInit, localLimit, scanSettings, wakePaths, progressEnabled, effProgressMode)
	if err != nil {
		return err
	}
	if readOnlyCacheTTL > 0 {
		cached := slices.ContainsFunc(w.Repos, func(r workspace.Repository) bool { return r.ScanCached })
		telemetry.RecordExtra(cmd.Context(), "cache_hit", cached)
	}

	realOut := cmd.OutOrStdout()
	out := realOut
	var budget outputBudgetMeta
	budgetBuf, budgetLimit, err := startOutputBudget(cmd, action, s.runList, s.stream, s.catalogWrite, s.maxTokensFlag, resolvedSettings, s.asJSON, realOut)
	if err != nil {
		return err
	}
	if budgetBuf != nil {
		out = budgetBuf
		defer func() {
			if err := flushOutputBudget(cmd.Context(), realOut, budgetBuf, action, s.asJSON, budgetLimit, budget.totalItems, budget.breakdown, retErr); err != nil && retErr == nil {
				retErr = err
			}
		}()
	}
	if handled, derr := s.dispatchManifestQueryAction(ctx, cmd, l, out, root, action, w, parsed.selectors, localLimit, resolvedSettings, &budget); handled {
		return derr
	}
	outcome, err := s.executePostDiscoverAction(ctx, cmd, l, out, root, action, dirExplicit, parsed, w, localLimit, netLimit, concurrencyChanged, plainMode, progressEnabled, effProgressMode, scanSettings, wakePaths, &budget)
	if err != nil || outcome.done {
		return err
	}
	return s.renderFinalOutput(cmd, l, out, root, action, outcome.w, outcome.repos, parsed.selectors, plainMode, outcome.resolve, resolvedSettings, &budget)
}

func (s *cliState) dispatchManifestQueryAction(
	ctx context.Context,
	cmd *cobra.Command,
	l i18n.Language,
	out io.Writer,
	root, action string,
	w *workspace.Workspace,
	selectors []string,
	localLimit int,
	resolvedSettings *config.Resolved,
	budget *outputBudgetMeta,
) (bool, error) {
	switch action {
	case catalogAction:
		total, bd, err := runCatalogCLI(ctx, l, out, root, w, selectors, s.rf, localLimit, s.catalogSort, s.repoLimit, s.catalogWrite, s.asJSON, s.catalogCompact)
		budget.totalItems, budget.breakdown = total, bd
		return true, err
	case skillsAction:
		total, bd, err := runSkillsCLI(ctx, l, out, root, w, selectors, s.rf, localLimit, s.repoLimit, s.asJSON, s.catalogCompact, s.noPolicy)
		budget.totalItems, budget.breakdown = total, bd
		return true, err
	case contextAction:
		return true, s.runContextCLI(ctx, cmd, l, out, root, w, selectors, localLimit, resolvedSettings)
	default:
		return false, nil
	}
}

func (s *cliState) discoverWorkspaceForAction(
	ctx context.Context,
	cmd *cobra.Command,
	l i18n.Language,
	root, action string,
	selectors []string,
	doInit bool,
	localLimit int,
	scanSettings effectiveScanSettings,
	wakePaths map[string]bool,
	progressEnabled bool,
	effProgressMode string,
) (*workspace.Workspace, time.Duration, error) {
	scanProg := ui.NewScanProgress(ui.ScanProgressOptions{Enabled: progressEnabled && !doInit, Writer: cmd.ErrOrStderr()})
	defer scanProg.Finish()
	initProg := ui.NewBatchProgress(ui.BatchProgressOptions{Enabled: progressEnabled && doInit, Mode: effProgressMode, Language: l, Writer: cmd.ErrOrStderr()})
	defer initProg.Finish()

	s.rf.IncludeExplicit = action == s.rootCmd.Name() || action == viewList || action == statusAction || action == treeAction
	s.rf.ExcludeSyncExplicit = (action == syncAction || action == pullAction) &&
		!s.showAll && !workspace.HasExplicitTargetSelector(selectors, s.rf.Exact)
	var readOnlyCacheTTL time.Duration
	if !s.fetch && (action == s.rootCmd.Name() || action == statusAction || action == treeAction) {
		readOnlyCacheTTL = scanSettings.cacheTTL
	}
	w, err := discoverForCLI(ctx, root, cliDiscoverRequest{
		action: action, rootAction: s.rootCmd.Name(), selectors: selectors, rf: s.rf, doInit: doInit,
		includeLazy: s.includeLazy, cloneRecursive: s.cloneRecursive, cloneNoRecursive: s.cloneNoRecursive,
		includeDeferred: s.showAll, wakePaths: wakePaths,
		cacheTTL: readOnlyCacheTTL, fresh: s.freshScan, locked: s.locked, localLimit: localLimit,
		scanTimeout: scanSettings.timeout, observer: scanProg.Observer(), initObserver: initProg.Observer(),
	})
	scanProg.Finish()
	initProg.Finish()
	return w, readOnlyCacheTTL, err
}

type outputBudgetMeta struct {
	totalItems int
	breakdown  map[string]int
}

type postDiscoverOutcome struct {
	w       *workspace.Workspace
	repos   []workspace.Repository
	resolve bool
	done    bool
}

type syncPolicyFlags struct {
	showMissingPref   string
	listOpts          workspace.ListRenderOptions
	failOnMissingSync bool
	bestEffortSync    bool
	syncPushEnabled   bool
	isPullOrSync      bool
}

func (s *cliState) resolveSyncPolicy(action string, resolvedSettings *config.Resolved) syncPolicyFlags {
	showMissingPref := ""
	if resolvedSettings != nil {
		showMissingPref = resolvedSettings.Value("ui.showMissing")
	}
	effectiveStrictSync := s.strictSync || (!s.skipBlocked && resolvedSettings != nil && resolvedSettings.Value("sync.mode") == "strict")
	return syncPolicyFlags{
		showMissingPref:   showMissingPref,
		listOpts:          workspace.ListRenderOptions{Verbose: s.verbose, ShowAll: s.showAll, ShowMissing: showMissingPref},
		failOnMissingSync: resolvedSettings != nil && resolvedSettings.Value("sync.missing") == "fail",
		bestEffortSync:    !effectiveStrictSync && !s.initMissing && !s.locked,
		syncPushEnabled:   action == syncAction && !s.syncNoPush && !s.locked && !s.behindOnly && (resolvedSettings == nil || resolvedSettings.Value("sync.push") != "false"),
		isPullOrSync:      action == syncAction || action == pullAction,
	}
}

func (s *cliState) maybeLoadCommitAgent(ctx context.Context, root, action string, resolve bool) error {
	if !s.agent && (action != autoAction || resolve) {
		return nil
	}
	a, err := config.LoadAgentContext(ctx, root, commitAction)
	if err != nil {
		return err
	}
	if len(a.Args) == 0 {
		return fmt.Errorf("no commitCommand configured; use commit -m or configure commitCommand in %s", config.LocalName)
	}
	s.d.Agent = &a
	return nil
}

func (s *cliState) renderPostWriteReport(l i18n.Language, out io.Writer, action string, execReport *workspace.ExecutionReport, repos []workspace.Repository, pol syncPolicyFlags) (bool, error) {
	if execReport == nil {
		return false, nil
	}
	execReport.Repositories = repos
	if s.asJSON {
		return true, workspace.RenderExecutionReportWithOptions(l, out, *execReport, true, pol.listOpts)
	}
	if err := workspace.RenderExecutionReportWithOptions(l, out, *execReport, false, pol.listOpts); err != nil {
		return true, err
	}
	ops.RenderSkippedNestedHints(l, out, execReport.SkippedNested, "! ")
	return (pol.isPullOrSync || action == pushAction) && pol.bestEffortSync, nil
}

func (s *cliState) dispatchSpecialReadAction(
	ctx context.Context,
	cmd *cobra.Command,
	l i18n.Language,
	out io.Writer,
	root, action string,
	parsed parsedActionArgs,
	w *workspace.Workspace,
	repos []workspace.Repository,
	localLimit int,
	concurrencyChanged, progressEnabled bool,
	listOpts workspace.ListRenderOptions,
	budget *outputBudgetMeta,
) (bool, error) {
	switch action {
	case viewList:
		total, bd, lerr := runListCLI(ctx, out, cmd.ErrOrStderr(), repos, s.listSort, s.repoLimit, s.listAbs, s.asJSON)
		budget.totalItems, budget.breakdown = total, bd
		return true, lerr
	case execAction:
		return true, s.runExecSubcommandAction(ctx, cmd, l, out, root, repos, parsed.execCmdArgs, concurrencyChanged, progressEnabled, listOpts)
	case searchAction:
		budget.totalItems = len(repos)
		budget.breakdown = workspace.TopLevelBreakdown(repos)
		return true, s.runSearchSubcommandAction(ctx, l, out, w, repos, parsed.execCmdArgs, localLimit)
	default:
		return false, nil
	}
}

func (s *cliState) executePostDiscoverAction(
	ctx context.Context,
	cmd *cobra.Command,
	l i18n.Language,
	out io.Writer,
	root, action string,
	dirExplicit bool,
	parsed parsedActionArgs,
	w *workspace.Workspace,
	localLimit, netLimit int,
	concurrencyChanged, plainMode, progressEnabled bool,
	effProgressMode string,
	scanSettings effectiveScanSettings,
	wakePaths map[string]bool,
	budget *outputBudgetMeta,
) (postDiscoverOutcome, error) {
	resolvedSettings := scanSettings.resolved
	pol := s.resolveSyncPolicy(action, resolvedSettings)

	if action == hooksActionRun {
		return postDiscoverOutcome{done: true}, s.runScriptSubcommand(ctx, cmd, l, out, root, dirExplicit, parsed, w, localLimit, concurrencyChanged, progressEnabled, pol.listOpts)
	}
	repos, err := w.SelectAndFilter(ctx, parsed.selectors, s.rf, localLimit)
	if err != nil {
		return postDiscoverOutcome{}, err
	}
	if repos == nil {
		repos = []workspace.Repository{}
	}
	if s.runDryRun && (pol.isPullOrSync || action == commitAction || action == pushAction) {
		return postDiscoverOutcome{done: true}, runWriteDryRunCLI(ctx, l, out, writeDryRunRequest{
			action: action, w: w, repos: repos, selectors: parsed.selectors, rf: s.rf, delivery: s.d,
			netLimit: netLimit, bestEffortSync: pol.bestEffortSync, behindOnly: s.behindOnly, initMissing: s.initMissing,
			locked: s.locked, failOnMissing: pol.failOnMissingSync, syncPushEnabled: pol.syncPushEnabled, showFiles: s.showFiles,
			verbose: s.verbose, asJSON: s.asJSON, plainMode: plainMode, showAll: s.showAll,
			showMissingPref: pol.showMissingPref, resolved: resolvedSettings, listOpts: pol.listOpts,
		})
	}
	if handled, err := s.dispatchSpecialReadAction(ctx, cmd, l, out, root, action, parsed, w, repos, localLimit, concurrencyChanged, progressEnabled, pol.listOpts, budget); handled {
		return postDiscoverOutcome{done: true}, err
	}
	if len(s.expectState) > 0 && (action == autoAction || action == commitAction || action == pushAction || pol.isPullOrSync) {
		if err := verifyExpectStateGuard(l, out, action, repos, s.expectState, s.asJSON); err != nil {
			return postDiscoverOutcome{}, err
		}
	}
	if s.fetch || s.d.SyncFirst {
		w, repos, err = s.refreshBeforeAction(ctx, cmd, l, root, repos, parsed.selectors, localLimit, netLimit, scanSettings, wakePaths, progressEnabled, effProgressMode)
		if err != nil {
			return postDiscoverOutcome{}, err
		}
	}
	resolve := action == autoAction && slices.ContainsFunc(repos, func(r workspace.Repository) bool { return r.Conflicts > 0 })
	if err := s.maybeLoadCommitAgent(ctx, root, action, resolve); err != nil {
		return postDiscoverOutcome{}, err
	}
	var execReport *workspace.ExecutionReport
	if action == autoAction || action == commitAction || action == pushAction || (pol.isPullOrSync && !s.locked) {
		var runErr error
		execReport, w, repos, runErr = s.runPostDiscoverWriteStep(ctx, cmd, l, out, root, action, parsed, w, repos, resolve, localLimit, netLimit, scanSettings, wakePaths, progressEnabled, effProgressMode, &pol)
		if runErr != nil {
			return postDiscoverOutcome{}, runErr
		}
	}
	if s.showFiles {
		repos = workspace.WithFiles(repos)
		w.Repos = workspace.WithFiles(w.Repos)
	}
	done, err := s.renderPostWriteReport(l, out, action, execReport, repos, pol)
	if err != nil || done {
		return postDiscoverOutcome{done: true}, err
	}
	return postDiscoverOutcome{w: w, repos: repos, resolve: resolve}, nil
}

func (s *cliState) runPostDiscoverWriteStep(
	ctx context.Context,
	cmd *cobra.Command,
	l i18n.Language,
	out io.Writer,
	root, action string,
	parsed parsedActionArgs,
	w *workspace.Workspace,
	repos []workspace.Repository,
	resolve bool,
	localLimit, netLimit int,
	scanSettings effectiveScanSettings,
	wakePaths map[string]bool,
	progressEnabled bool,
	effProgressMode string,
	pol *syncPolicyFlags,
) (*workspace.ExecutionReport, *workspace.Workspace, []workspace.Repository, error) {
	initSkippedNested := w.SkippedNested
	execReport, nextW, nextRepos, streamed, runErr := runWriteActionCLI(ctx, l, out, cmd.ErrOrStderr(), writeActionRequest{
		root: root, action: action, w: w, repos: repos, selectors: parsed.selectors, rf: s.rf, delivery: s.d,
		resolve: resolve, localLimit: localLimit, netLimit: netLimit, scanTimeout: scanSettings.timeout,
		includeDeferred: s.showAll, wakePaths: wakePaths, bestEffortSync: pol.bestEffortSync, behindOnly: s.behindOnly,
		failOnMissing: pol.failOnMissingSync, syncPushEnabled: pol.syncPushEnabled, showFiles: s.showFiles, asJSON: s.asJSON,
		progressEnabled: progressEnabled, progressMode: effProgressMode, listOpts: pol.listOpts,
	})
	if streamed {
		pol.listOpts.StreamedResults = true
	}
	if execReport != nil && len(initSkippedNested) > 0 {
		execReport.SkippedNested = initSkippedNested
	}
	if nextW != nil && len(nextW.SkippedNested) == 0 && len(initSkippedNested) > 0 {
		nextW.SkippedNested = initSkippedNested
	}
	return execReport, nextW, nextRepos, runErr
}

func (s *cliState) runScriptSubcommand(
	ctx context.Context,
	cmd *cobra.Command,
	l i18n.Language,
	out io.Writer,
	root string,
	dirExplicit bool,
	parsed parsedActionArgs,
	w *workspace.Workspace,
	localLimit int,
	concurrencyChanged, progressEnabled bool,
	listOpts workspace.ListRenderOptions,
) error {
	settings, err := config.ResolveContext(ctx, root, nil)
	if err != nil {
		return err
	}
	execLimit, err := gitx.ResolveConcurrency(s.concurrency, concurrencyChanged, settings.Concurrency)
	if err != nil {
		return err
	}
	currentRepoPath := resolveCurrentRepoPath(s.dir, dirExplicit, w.Repos)
	return ops.ExecuteRunCommand(l, ctx, out, cmd.ErrOrStderr(), ops.RunRequest{
		Root: root, CurrentRepoPath: currentRepoPath, WorkspaceRootOnly: s.workspaceRootOnly, ListOnly: s.runList,
		Workspace: w, ScriptName: parsed.runScriptName, Selectors: parsed.selectors, ExtraArgs: parsed.execCmdArgs,
		Filter: s.rf, Recursive: s.runRecursive, DryRun: s.runDryRun, Stream: s.stream, AsJSON: s.asJSON,
		LocalLimit: localLimit, ExecLimit: execLimit, ConcurrencySet: concurrencyChanged, Timeout: s.execTimeout,
		TimeoutSet: cmd.Flags().Changed("timeout"), FailFast: s.failFast, FailFastSet: cmd.Flags().Changed("fail-fast"),
		Record: !s.noRecord, ResumeRef: s.resumeRef, RetryFailedRef: s.retryFailedRef, NoVerifyDirty: s.noVerifyDirty,
		Progress: progressEnabled, Retention: settings.Retention, ListOpts: listOpts,
	})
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
	if req.action == pushAction && req.bestEffortSync {
		if err := workspace.CheckOperationalLinkHealth(req.repos); err != nil {
			return err
		}
		rep, err := workspace.PushReposWithOptions(ctx, req.repos, workspace.PushOptions{
			NetLimit:  req.netLimit,
			SyncFirst: req.delivery.SyncFirst,
			DryRun:    true,
			AllRepos:  req.w.Repos,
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
	case req.action == pushAction:
		rep, pushErr := workspace.PushReposWithOptions(ctx, req.repos, workspace.PushOptions{
			NetLimit:  req.netLimit,
			SyncFirst: req.delivery.SyncFirst,
			Strict:    !req.bestEffortSync,
			AllRepos:  req.w.Repos,
			Observer:  batchProg.Observer(),
		})
		execReport, err = &rep, pushErr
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
