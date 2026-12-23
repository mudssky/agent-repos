package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strings"

	"github.com/mudssky/cli-telemetry/telemetry"
	"github.com/spf13/cobra"

	"github.com/mudssky/agent-repos/internal/config"
	"github.com/mudssky/agent-repos/internal/gitx"
	"github.com/mudssky/agent-repos/internal/i18n"
	"github.com/mudssky/agent-repos/internal/manifest"
	"github.com/mudssky/agent-repos/internal/ops"
	"github.com/mudssky/agent-repos/internal/ui"
	"github.com/mudssky/agent-repos/internal/workspace"
)

func cmdContext(cmd *cobra.Command) context.Context {
	if cmd != nil && cmd.Context() != nil {
		return cmd.Context()
	}
	return context.Background()
}

func (s *cliState) dispatchEarlyAction(cmd *cobra.Command, l i18n.Language, root, action string, args []string) (bool, error) {
	switch action {
	case viewAction:
		return true, viewCommand(cmd, root, args, s.rf, s.runDryRun, s.asJSON)
	case linksAction:
		return true, runLinksCLI(cmd, root, args, s.runDryRun, s.showAll, s.asJSON)
	case logsAction:
		return true, runLogsCLI(l, cmd, root, args, s.maxTokensFlag, s.asJSON, logsCLIConfig{
			dir: root, dirSet: true, asJSON: s.asJSON, failedOnly: s.logsFailed, all: s.logsAll,
			dryRun: s.runDryRun, limit: s.logsLimit, keep: s.logsKeep, keepSet: cmd.Flags().Changed("keep"),
			maxAge: s.logsMaxAge, maxAgeSet: cmd.Flags().Changed("max-age"),
		})
	case hooksAction:
		return true, s.runHooksAction(cmd, l, root, args)
	case skillAction:
		return true, s.runSkillAction(cmd, l, root, args)
	case rootAction:
		if s.asJSON {
			enc := json.NewEncoder(cmd.OutOrStdout())
			enc.SetIndent("", "  ")
			return true, enc.Encode(map[string]any{"root": root, "top": s.topWorkspace})
		}
		fmt.Fprintln(cmd.OutOrStdout(), root)
		return true, nil
	case configAction:
		return true, configure(cmd, l, root, args, s.asJSON)
	case relocateAction:
		return true, s.runRelocateAction(cmd, l, root)
	case mvAction:
		rep, err := ops.RunMoveRepo(root, args[0], args[1], ops.MoveOptions{DryRun: s.runDryRun, Drop: s.mvDrop})
		if err != nil {
			return true, err
		}
		return true, ops.RenderMoveReport(l, cmd.OutOrStdout(), rep, s.asJSON)
	case adoptAction:
		rep, err := ops.RunAdopt(root, ops.AdoptOptions{DryRun: s.runDryRun, Selectors: args})
		if err != nil {
			return true, err
		}
		return true, ops.RenderAdoptReport(l, cmd.OutOrStdout(), rep, s.asJSON)
	case addAction:
		return true, s.runAddAction(cmd, l, root, args)
	case cloneAction:
		if len(args) == 1 && looksLikeCloneURL(args[0]) {
			return true, executeCloneCommand(cmdContext(cmd), l, cmd, root, args, s.cloneOpts, s.runDryRun, s.includeLazy, s.cloneRecursive, s.cloneNoRecursive, s.asJSON)
		}
		if err := validateManifestCloneFlags(cmd); err != nil {
			return true, err
		}
		return false, nil
	case doctorAction:
		return true, s.runDoctorAction(cmd, l, root)
	default:
		return false, nil
	}
}

func (s *cliState) runHooksAction(cmd *cobra.Command, l i18n.Language, root string, args []string) error {
	localLimit, err := gitx.ResolveConcurrency(s.concurrency, cmd.Flags().Changed("concurrency"), gitx.DefaultLocalConcurrency())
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
	effProgress := resolveEffectiveProgressMode(s.progressModeFlag, cmd.Flags().Changed("progress"), s.noProgress, resolvedCfg)
	return executeHooksCommand(l, cmd, args, hooksCLIConfig{
		dir: root, dirSet: true, force: s.skillForce, dryRun: s.runDryRun, writeFile: s.hooksWrite,
		asJSON: s.asJSON, progressMode: effProgress, plainMode: plainMode, debugLog: s.debugLog,
		timeout: s.execTimeout, localLimit: localLimit, rf: s.rf,
		listOpts: workspace.ListRenderOptions{Verbose: s.verbose, ShowAll: s.showAll, ShowMissing: showMissingPref},
	})
}

func (s *cliState) runSkillAction(cmd *cobra.Command, l i18n.Language, root string, args []string) error {
	sub := statusAction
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
	case statusAction:
		if !gitx.Exists(filepath.Join(root, ".git")) {
			root = ""
		}
		rep := ops.RunSkillStatus(root, l)
		return ops.RenderSkillStatusReport(l, cmd.OutOrStdout(), rep, s.asJSON)
	case "install":
		if s.skillGlobal || strings.TrimSpace(s.skillDir) != "" {
			root = ""
		}
		rep, err := ops.RunSkillInstall(ops.SkillInstallOptions{
			Root: root, Global: s.skillGlobal, Dir: s.skillDir, Lang: l, Force: s.skillForce, DryRun: s.runDryRun,
		})
		if err != nil {
			return err
		}
		return ops.RenderSkillInstallReport(l, cmd.OutOrStdout(), rep, s.asJSON)
	default:
		return fmt.Errorf("unknown skill action %q (expected: status, install, print)", sub)
	}
}

func (s *cliState) runRelocateAction(cmd *cobra.Command, l i18n.Language, root string) error {
	rep, err := ops.RunRelocateWithOptions(root, ops.RelocateOptions{
		From: s.relocateFrom, Apply: s.relocateApply, WithWorktrees: s.relocateWithWorktrees, LeaveSymlink: s.relocateLeaveSymlink,
	})
	if rep.Root != "" {
		if renderErr := ops.RenderRelocateReport(l, cmd.OutOrStdout(), rep, s.asJSON); renderErr != nil {
			return renderErr
		}
	}
	return err
}

func (s *cliState) runAddAction(cmd *cobra.Command, l i18n.Language, root string, args []string) error {
	targetPath := ""
	if len(args) > 1 {
		targetPath = args[1]
	}
	rep, err := ops.RunAddRepoContext(cmdContext(cmd), root, ops.AddRepoOptions{
		Target: args[0], Path: targetPath, Branch: s.addBranch, Remote: s.addRemote,
		Desc: s.addDesc, Tags: s.addTags, Lazy: s.addLazy,
		Recursive: s.cloneRecursive, NoRecursive: s.cloneNoRecursive, DryRun: s.runDryRun,
	})
	if err != nil {
		return err
	}
	return ops.RenderAddReport(l, cmd.OutOrStdout(), rep, s.asJSON)
}

func (s *cliState) runDoctorAction(cmd *cobra.Command, l i18n.Language, root string) error {
	scanSettings, err := resolveEffectiveScanSettings(root, s.scanTimeout, cmd.Flags().Changed("scan-timeout"), s.concurrency, cmd.Flags().Changed("concurrency"))
	if err != nil {
		return err
	}
	rep := ops.RunDoctor(cmdContext(cmd), root, scanSettings.concurrency)
	showMissingPref := ""
	if scanSettings.resolved != nil {
		showMissingPref = scanSettings.resolved.Value("ui.showMissing")
	}
	doctorListOpts := workspace.ListRenderOptions{Verbose: s.verbose, ShowAll: s.showAll, ShowMissing: showMissingPref}
	if err := ops.RenderDoctorReportWithOptions(l, cmd.OutOrStdout(), rep, s.asJSON, doctorListOpts); err != nil {
		return err
	}
	if !rep.OK {
		err := fmt.Errorf("doctor found %d error(s)", rep.Errors)
		if s.asJSON {
			return workspace.ReportedError{Err: err}
		}
		return err
	}
	return nil
}

type parsedActionArgs struct {
	selectors     []string
	execCmdArgs   []string
	runScriptName string
	handled       bool
}

func (s *cliState) parseExecActionArgs(cmd *cobra.Command, args []string) (parsedActionArgs, error) {
	dash := cmd.ArgsLenAtDash()
	if dash < 0 || dash >= len(args) {
		return parsedActionArgs{}, errors.New("expected command after '--', e.g. agent-repos exec [selectors...] -- <command> [args...]")
	}
	parsed := parsedActionArgs{selectors: args[:dash], execCmdArgs: args[dash:]}
	if s.workspaceRootOnly {
		if len(parsed.selectors) > 0 || s.rf.HasDynamic() {
			return parsed, errors.New("--workspace-root (-w) cannot be combined with selectors or dynamic filters")
		}
		parsed.selectors = []string{"."}
		s.rf.Exact = true
	}
	return parsed, nil
}

func parseSearchActionArgs(cmd *cobra.Command, args []string) (parsedActionArgs, error) {
	dash := cmd.ArgsLenAtDash()
	switch {
	case dash >= 0:
		if dash >= len(args) {
			return parsedActionArgs{}, errors.New("expected search pattern after '--', e.g. agent-repos search [selectors...] -- <pattern>")
		}
		return parsedActionArgs{selectors: args[:dash], execCmdArgs: args[dash:]}, nil
	case len(args) == 1:
		return parsedActionArgs{execCmdArgs: args}, nil
	default:
		return parsedActionArgs{}, errors.New("expected '<pattern>' or '[selectors...] -- <rg args...>', e.g. agent-repos search @apps -- ResolveColumns")
	}
}

func (s *cliState) parseRunActionArgs(cmd *cobra.Command, args []string) (parsedActionArgs, error) {
	dash := cmd.ArgsLenAtDash()
	head := args
	var parsed parsedActionArgs
	if dash >= 0 {
		head = args[:dash]
		parsed.execCmdArgs = args[dash:]
	}
	switch {
	case s.runList:
		parsed.selectors = head
	case len(head) > 0:
		parsed.runScriptName = head[0]
		parsed.selectors = head[1:]
	}
	if s.workspaceRootOnly && (s.runRecursive || len(parsed.selectors) > 0 || s.rf.HasDynamic()) {
		return parsed, errors.New("--workspace-root (-w) cannot be combined with --recursive, selectors, or dynamic filters")
	}
	return parsed, nil
}

func (s *cliState) parseAndValidateActionArgs(cmd *cobra.Command, l i18n.Language, root, action string, args []string) (parsedActionArgs, error) {
	parsed := parsedActionArgs{selectors: args}
	var err error
	switch action {
	case execAction:
		parsed, err = s.parseExecActionArgs(cmd, args)
	case searchAction:
		parsed, err = parseSearchActionArgs(cmd, args)
	case hooksActionRun:
		parsed, err = s.parseRunActionArgs(cmd, args)
	case initAction:
		if _, serr := manifest.ScaffoldWorkspace(root, s.initTemplate, cmd.Flags().Changed("template"), s.initGitInit); serr != nil {
			return parsed, serr
		}
		if s.initScan {
			rep, aerr := ops.RunAdopt(root, ops.AdoptOptions{DryRun: s.runDryRun, Selectors: parsed.selectors})
			if aerr != nil {
				return parsed, aerr
			}
			parsed.handled = true
			return parsed, ops.RenderAdoptReport(l, cmd.OutOrStdout(), rep, s.asJSON)
		}
	}
	if err != nil {
		return parsed, err
	}
	hasNarrowScope := len(parsed.selectors) > 0 || s.rf.Exact || s.rf.HasDynamic()
	if s.initMissing && hasNarrowScope {
		return parsed, errors.New("sync --init requires the whole workspace")
	}
	if s.locked {
		if hasNarrowScope {
			return parsed, errors.New("sync --locked operates on all submodules; omit the selector")
		}
		if !s.runDryRun {
			if err := workspace.RestorePins(root, 0); err != nil {
				return parsed, err
			}
		}
	}
	return parsed, nil
}

func (s *cliState) runExecSubcommandAction(
	ctx context.Context,
	cmd *cobra.Command,
	l i18n.Language,
	out io.Writer,
	root string,
	repos []workspace.Repository,
	execCmdArgs []string,
	concurrencyChanged, progressEnabled bool,
	listOpts workspace.ListRenderOptions,
) error {
	if err := workspace.CheckOperationalScanHealth(repos); err != nil {
		return err
	}
	if err := workspace.CheckOperationalLinkHealth(repos); err != nil {
		return err
	}
	if s.stream && s.asJSON {
		return errors.New("--stream and --json cannot be combined")
	}
	allowCodes, err := ops.ParseAllowExit(s.execAllowExit)
	if err != nil {
		return err
	}
	settings, err := config.ResolveContext(ctx, root, nil)
	if err != nil {
		return err
	}
	execLimit, err := gitx.ResolveConcurrency(s.concurrency, concurrencyChanged, settings.Concurrency)
	if err != nil {
		return err
	}
	rep, execErr := ops.RunExecInRepos(ctx, repos, ops.ExecOptions{
		Command: execCmdArgs, WorkspaceRoot: root, Kind: execAction, Concurrency: execLimit,
		Timeout: s.execTimeout, FailFast: s.failFast, Stream: s.stream, StreamOut: out, StreamErr: cmd.ErrOrStderr(),
		AllowExit: allowCodes, Record: !s.noRecord, ResumeRef: s.resumeRef, RetryFailedRef: s.retryFailedRef,
		NoVerifyDirty: s.noVerifyDirty, Progress: progressEnabled && !s.stream, ProgressOut: cmd.ErrOrStderr(),
		Retention: settings.Retention,
	})
	if renderErr := ops.RenderExecReportWithOptions(l, out, rep, s.asJSON, s.stream, listOpts); renderErr != nil {
		return renderErr
	}
	if execErr != nil {
		if s.asJSON {
			return workspace.ReportedError{Err: execErr}
		}
		return execErr
	}
	return nil
}

func (s *cliState) runSearchSubcommandAction(
	ctx context.Context,
	l i18n.Language,
	out io.Writer,
	w *workspace.Workspace,
	repos []workspace.Repository,
	execCmdArgs []string,
	localLimit int,
) error {
	telemetry.RecordExtra(ctx, "item_count", len(repos))
	if err := workspace.CheckOperationalScanHealth(repos); err != nil {
		return err
	}
	if err := workspace.CheckOperationalLinkHealth(repos); err != nil {
		return err
	}
	rep, searchErr := ops.RunSearchInRepos(ctx, repos, ops.SearchOptions{
		Args: execCmdArgs, AllRepos: w.Repos, Concurrency: localLimit, Timeout: s.execTimeout,
		FilesOnly: s.searchFilesOnly, IgnoreCase: s.searchIgnoreCase,
	})
	if renderErr := ops.RenderSearchReport(l, out, rep, s.asJSON, s.verbose); renderErr != nil {
		return renderErr
	}
	if searchErr != nil {
		if s.asJSON {
			return workspace.ReportedError{Err: searchErr}
		}
		return searchErr
	}
	return nil
}

func (s *cliState) runPlanSubcommandAction(
	l i18n.Language,
	out io.Writer,
	root string,
	w *workspace.Workspace,
	repos []workspace.Repository,
	selectors []string,
	dispOpts ui.DisplayOptions,
) error {
	if err := workspace.CheckOperationalScanHealth(repos); err != nil {
		return err
	}
	whole := workspace.IsWholeWorkspace(selectors, s.rf)
	scope := &workspace.Workspace{Repos: repos}
	if whole {
		scope.Skipped = w.Skipped
	}
	choices, err := workspace.Recommend(l, root, scope, false)
	if err != nil {
		return err
	}
	if !whole {
		choices = slices.DeleteFunc(choices, func(c workspace.Choice) bool { return c.Action == initAction || c.Action == "init-sync" })
	}
	ps := workspace.PlanScope{
		Selectors: append([]string(nil), selectors...), Exact: s.rf.Exact, Since: s.rf.Since,
		Dirty: s.rf.Dirty, Clean: s.rf.Clean, Staged: s.rf.Staged, Behind: s.rf.Behind, Ahead: s.rf.Ahead,
		Branch: s.rf.Branch, Kind: s.rf.Kind, Remote: s.rf.Remote, Tag: s.rf.Tag, WholeWorkspace: whole,
	}
	return ui.RenderPlanWithOptions(l, out, scope, choices, ps, s.verbose, s.asJSON, dispOpts)
}

func (s *cliState) refreshBeforeAction(
	ctx context.Context,
	cmd *cobra.Command,
	l i18n.Language,
	root string,
	repos []workspace.Repository,
	selectors []string,
	localLimit, netLimit int,
	scanSettings effectiveScanSettings,
	wakePaths map[string]bool,
	progressEnabled bool,
	effProgressMode string,
) (*workspace.Workspace, []workspace.Repository, error) {
	refreshTargets := repos
	if !s.showAll && !workspace.HasExplicitTargetSelector(selectors, s.rf.Exact) {
		refreshTargets = make([]workspace.Repository, 0, len(repos))
		for _, r := range repos {
			if r.IsSyncExplicit() {
				continue
			}
			refreshTargets = append(refreshTargets, r)
		}
	}
	refreshProg := ui.NewBatchProgress(ui.BatchProgressOptions{
		Enabled: progressEnabled, Mode: effProgressMode, Language: l, Writer: cmd.ErrOrStderr(),
	})
	refreshErr := workspace.RefreshWithObserver(ctx, refreshTargets, netLimit, refreshProg.Observer())
	refreshProg.Finish()
	if refreshErr != nil {
		return nil, nil, refreshErr
	}
	postScanProg := ui.NewScanProgress(ui.ScanProgressOptions{
		Enabled: progressEnabled, Writer: cmd.ErrOrStderr(),
	})
	w, err := workspace.DiscoverWithConfig(ctx, root, workspace.DiscoverConfig{
		Concurrency: localLimit, Timeout: scanSettings.timeout, IncludeDeferred: s.showAll,
		WakePaths: wakePaths, Observer: postScanProg.Observer(),
	})
	postScanProg.Finish()
	if err != nil {
		return nil, nil, err
	}
	w.Refreshed = true
	repos, err = w.SelectAndFilter(ctx, selectors, s.rf, localLimit)
	if err != nil {
		return nil, nil, err
	}
	if repos == nil {
		repos = []workspace.Repository{}
	}
	return w, repos, nil
}

func (s *cliState) buildDisplayOptions(action, normSort string, selectors []string, plainMode bool, resolvedSettings *config.Resolved) ui.DisplayOptions {
	dispOpts := ui.DisplayOptions{
		Sort: normSort, Plain: plainMode, ShowAll: s.showAll,
		ShowHint: action == s.rootCmd.Name(), ExplicitScope: len(selectors) > 0 || s.rf.HasDynamic(),
	}
	if resolvedSettings != nil {
		dispOpts.Columns = resolvedSettings.Value("ui.columns")
		dispOpts.Icons = resolvedSettings.Value("ui.icons")
		dispOpts.Theme = resolvedSettings.Value("ui.theme")
		dispOpts.ShowMissing = resolvedSettings.Value("ui.showMissing")
		dispOpts.ShowClean = resolvedSettings.Value("ui.showClean")
	}
	return dispOpts
}

func (s *cliState) renderFinalOutput(
	cmd *cobra.Command,
	l i18n.Language,
	out io.Writer,
	root, action string,
	w *workspace.Workspace,
	repos []workspace.Repository,
	selectors []string,
	plainMode, resolve bool,
	resolvedSettings *config.Resolved,
	budget *outputBudgetMeta,
) error {
	normSort, sortErr := ui.ValidateSort(s.sortOrder)
	if sortErr != nil {
		return sortErr
	}
	if s.repoLimit < 0 {
		return fmt.Errorf("--limit must be >= 0 (got %d)", s.repoLimit)
	}
	totalStatusRepos := len(repos)
	budget.totalItems = totalStatusRepos
	budget.breakdown = workspace.TopLevelBreakdown(repos)
	if action == statusAction || action == s.rootCmd.Name() {
		telemetry.RecordExtra(cmd.Context(), "sort", normSort)
		telemetry.RecordExtra(cmd.Context(), "item_count", totalStatusRepos)
	}
	statusTruncated := false
	if action == statusAction && s.repoLimit > 0 && len(repos) > s.repoLimit {
		repos = sortReposForCLI(repos, normSort)[:s.repoLimit]
		statusTruncated = true
		telemetry.RecordExtra(cmd.Context(), "shown_count", len(repos))
	}
	dispOpts := s.buildDisplayOptions(action, normSort, selectors, plainMode, resolvedSettings)
	switch {
	case action == s.rootCmd.Name() && !s.asJSON:
		if err := ui.OverviewWithOptions(l, out, w, s.verbose, dispOpts); err != nil {
			return err
		}
		return workspace.CheckReadOnlyScanHealth(w.Repos)
	case action == menuAction && !s.asJSON:
		opW := *w
		opW.Repos = workspace.FilterOperationalRepos(w.Repos)
		return ui.Menu(cmd, root, &opW, s.verbose, s.noFetch)
	case action == planAction:
		return s.runPlanSubcommandAction(l, out, root, w, repos, selectors, dispOpts)
	}
	if s.verbose && !s.asJSON {
		for _, skip := range w.Skipped {
			fmt.Fprintf(cmd.ErrOrStderr(), l.T("display.skip_update_none"), skip)
		}
	}
	encoder := json.NewEncoder(out)
	encoder.SetIndent("", "  ")
	if action == workspaceAction {
		return encodeVSCodeWorkspace(encoder, repos)
	}
	if s.asJSON {
		if err := encoder.Encode(repos); err != nil {
			return err
		}
		return wrapReadOnlyScanError(repos, true)
	}
	return s.renderHumanOutput(l, out, root, action, w, repos, resolve, statusTruncated, totalStatusRepos, dispOpts)
}

func (s *cliState) renderHumanOutput(
	l i18n.Language,
	out io.Writer,
	root, action string,
	w *workspace.Workspace,
	repos []workspace.Repository,
	resolve, statusTruncated bool,
	totalStatusRepos int,
	dispOpts ui.DisplayOptions,
) error {
	if resolve {
		fmt.Fprintln(out, l.T("display.resolutions_staged"))
	}
	if action == promptAction {
		if err := workspace.CheckOperationalScanHealth(repos); err != nil {
			return err
		}
		return ui.Handoff(l, out, root, repos, s.d.Note)
	}
	if err := ui.DisplayWithOptions(l, out, repos, action == treeAction, s.verbose, dispOpts); err != nil {
		return err
	}
	ops.RenderSkippedNestedHints(l, out, w.SkippedNested, "! ")
	if statusTruncated {
		fmt.Fprintf(out, "... showing %d of %d repos (use --limit 0, @group, or --tag to see more)\n", len(repos), totalStatusRepos)
	}
	return wrapReadOnlyScanError(repos, false)
}

func encodeVSCodeWorkspace(encoder *json.Encoder, repos []workspace.Repository) error {
	folders := []map[string]string{{"path": ".", "name": rootAction}}
	for _, r := range repos {
		if r.Path == "." || r.Missing {
			continue
		}
		folderPath := r.Path
		if r.Kind == "linked" {
			folderPath = r.Dir
		}
		folders = append(folders, map[string]string{"path": folderPath, "name": r.Path})
	}
	return encoder.Encode(map[string]any{
		"folders":  folders,
		"settings": map[string]bool{"git.autoRepositoryDetection": false, "git.detectSubmodules": false},
	})
}
