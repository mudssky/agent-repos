package ops

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/mudssky/agent-repos/internal/gitx"
	"github.com/mudssky/agent-repos/internal/i18n"
	"github.com/mudssky/agent-repos/internal/manifest"
	"github.com/mudssky/agent-repos/internal/workspace"
)

const (
	managedHookMarker = "# managed by agent-repos hooks"

	hookProviderGithooks = "githooks"
	hookStatusInstalled  = "installed"
	hookStatusSucceeded  = "succeeded"
	hookStatusSkipped    = "skipped"
	hookStatusFailed     = "failed"
	hookStatusUnchanged  = "unchanged"
	hookReasonMissing    = "missing checkout"
	hookProviderMissing  = "missing"
)

// RepoHookStatus summarizes Git hook configuration and activation state for one repository.
type RepoHookStatus struct {
	Path         string   `json:"path"`
	Provider     string   `json:"provider"` // githooks, lefthook-policy, lefthook, agent-repos, husky, custom, none, missing
	Active       bool     `json:"active"`
	NeedsInstall bool     `json:"needsInstall,omitempty"`
	HooksPath    string   `json:"hooksPath,omitempty"`
	Stages       []string `json:"stages,omitempty"`
	Policies     []string `json:"policies,omitempty"`
	ConfigFile   string   `json:"configFile,omitempty"`
}

// HooksStatusReport aggregates hook status across selected repositories.
type HooksStatusReport struct {
	Repositories []RepoHookStatus `json:"repositories"`
}

// HooksInstallOptions configures `agent-repos hooks install`.
type HooksInstallOptions struct {
	Force    bool
	DryRun   bool
	Observer workspace.BatchObserver
}

// RepoHookInstallResult records the install outcome for one repository.
type RepoHookInstallResult struct {
	Path       string   `json:"path"`
	Provider   string   `json:"provider"`
	Status     string   `json:"status"` // installed, unchanged, skipped, failed
	Stages     []string `json:"stages,omitempty"`
	Policies   []string `json:"policies,omitempty"`
	ConfigFile string   `json:"configFile,omitempty"`
	Reason     string   `json:"reason,omitempty"`
}

// HooksInstallReport aggregates per-repository hook install results.
type HooksInstallReport struct {
	DryRun  bool                    `json:"dryRun"`
	Results []RepoHookInstallResult `json:"results"`
}

// HookRunOptions configures `agent-repos hooks run <stage>`.
type HookRunOptions struct {
	DryRun  bool
	Timeout time.Duration
}

// HookStepResult records execution outcome of one declarative hook step.
type HookStepResult struct {
	Name       string   `json:"name"`
	Status     string   `json:"status"` // succeeded, skipped, failed, planned
	Files      int      `json:"files,omitempty"`
	Command    []string `json:"command,omitempty"`
	ExitCode   int      `json:"exitCode"`
	DurationMs int64    `json:"durationMs"`
	Stdout     string   `json:"stdout,omitempty"`
	Stderr     string   `json:"stderr,omitempty"`
	Error      string   `json:"error,omitempty"`
}

// HookRunReport aggregates step outcomes for one hook stage run.
type HookRunReport struct {
	Stage   string           `json:"stage"`
	Dir     string           `json:"dir"`
	DryRun  bool             `json:"dryRun,omitempty"`
	Success bool             `json:"success"`
	Steps   []HookStepResult `json:"steps"`
}

func commonGitHooksDir(ctx context.Context, dir string) (string, error) {
	common, err := gitx.GitContext(ctx, dir, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return "", err
	}
	return filepath.Join(strings.TrimSpace(common), "hooks"), nil
}

func sortedHookStages(hooks map[string][]manifest.HookStep) []string {
	stages := make([]string, 0, len(hooks))
	for stage, steps := range hooks {
		if len(steps) > 0 {
			stages = append(stages, stage)
		}
	}
	sort.Strings(stages)
	return stages
}

func isManagedHookShim(file string) bool {
	data, err := os.ReadFile(file)
	if err != nil {
		return false
	}
	return bytes.Contains(data, []byte(managedHookMarker))
}

func allManagedShimsInstalled(ctx context.Context, dir string, stages []string) bool {
	if len(stages) == 0 {
		return false
	}
	hooksDir, err := commonGitHooksDir(ctx, dir)
	if err != nil {
		return false
	}
	for _, stage := range stages {
		if !isManagedHookShim(filepath.Join(hooksDir, stage)) {
			return false
		}
	}
	return true
}

// InspectRepoHooks inspects the Git hook provider and activation status of r.
func InspectRepoHooks(r workspace.Repository) RepoHookStatus {
	return InspectRepoHooksContext(context.Background(), r)
}

// InspectRepoHooksContext inspects the Git hook provider and activation status of r honoring ctx.
func InspectRepoHooksContext(ctx context.Context, r workspace.Repository) RepoHookStatus {
	return InspectRepoHooksWithPoliciesContext(ctx, r, HookPolicyContext{})
}

// InspectRepoHooksWithPoliciesContext inspects r's Git hook provider and activation status,
// including workspace-level hookPolicies when provided in policyCtx.
func InspectRepoHooksWithPoliciesContext(ctx context.Context, r workspace.Repository, policyCtx HookPolicyContext) RepoHookStatus {
	st := RepoHookStatus{Path: r.Path, Provider: "none"}
	if r.IsDirLink() {
		return st
	}
	if r.Missing {
		st.Provider = hookProviderMissing
		return st
	}

	hooksPath, _ := gitx.GitContext(ctx, r.Dir, "config", "--local", "--get", "core.hooksPath")
	hooksPath = strings.TrimSpace(hooksPath)
	st.HooksPath = hooksPath

	hasGithooks := gitx.Exists(filepath.Join(r.Dir, ".githooks"))
	hasHusky := gitx.Exists(filepath.Join(r.Dir, ".husky"))
	localLefthook := findRepoLefthookConfig(r.Dir)
	matchedPolicies := MatchHookPolicies(policyCtx, r)

	m, merr := manifest.Load(r.Dir)
	var declStages []string
	if merr == nil {
		declStages = sortedHookStages(m.Hooks)
	}

	switch {
	case hooksPath == ".githooks" && hasGithooks:
		st.Provider = hookProviderGithooks
		st.Active = true
	case hooksPath != "" && strings.Contains(hooksPath, ".husky"):
		st.Provider = "husky"
		st.Active = true
	case hooksPath != "":
		st.Provider = "custom"
		st.Active = true
	case hasHusky:
		st.Provider = "husky"
		st.Active = true
	case hasGithooks:
		st.Provider = hookProviderGithooks
		st.Active = false
		st.NeedsInstall = true
	case len(matchedPolicies) > 0:
		inspectLefthookPolicyStatus(ctx, r, policyCtx, matchedPolicies, &st)
	case localLefthook != "":
		inspectStandaloneLefthookStatus(ctx, r.Dir, localLefthook, &st)
	case len(declStages) > 0:
		st.Provider = "agent-repos"
		st.Stages = declStages
		st.Active = allManagedShimsInstalled(ctx, r.Dir, declStages)
		st.NeedsInstall = !st.Active
	}
	return st
}

func inspectLefthookPolicyStatus(ctx context.Context, r workspace.Repository, policyCtx HookPolicyContext, matched []manifest.HookPolicy, st *RepoHookStatus) {
	names, files := policyConfigFiles(policyCtx, matched, r.Dir)
	st.Provider = hookProviderLefthookPolicy
	st.Policies = names
	stages, err := extractLefthookStages(files)
	if err == nil {
		st.Stages = stages
	}
	cfgPath, cerr := SynthesizedLefthookPath(policyCtx.Root, r.Path)
	if cerr == nil {
		st.ConfigFile = cfgPath
	}
	if len(st.Stages) == 0 {
		st.Active = false
		st.NeedsInstall = true
		return
	}
	st.Active = cerr == nil && isLefthookPolicyShimActive(ctx, r.Dir, st.Stages, cfgPath)
	st.NeedsInstall = !st.Active
}

func inspectStandaloneLefthookStatus(ctx context.Context, dir, localLefthook string, st *RepoHookStatus) {
	st.Provider = hookProviderLefthook
	st.ConfigFile = localLefthook
	stages, err := extractLefthookStages([]string{localLefthook})
	if err == nil {
		st.Stages = stages
	}
	if len(st.Stages) == 0 {
		st.Active = true
		return
	}
	st.Active = isStandaloneLefthookActive(ctx, dir, st.Stages)
	st.NeedsInstall = !st.Active
}

// RunHooksStatus inspects hook status across repos.
func RunHooksStatus(ctx context.Context, repos []workspace.Repository) HooksStatusReport {
	return RunHooksStatusWithPolicies(ctx, repos, HookPolicyContext{})
}

// RunHooksStatusWithPolicies inspects hook status across repos using workspace hookPolicies.
func RunHooksStatusWithPolicies(ctx context.Context, repos []workspace.Repository, policyCtx HookPolicyContext) HooksStatusReport {
	out := make([]RepoHookStatus, 0, len(repos))
	for _, r := range repos {
		out = append(out, InspectRepoHooksWithPoliciesContext(ctx, r, policyCtx))
	}
	return HooksStatusReport{Repositories: out}
}

func renderManagedHookShim(stage string) []byte {
	var b strings.Builder
	b.WriteString("#!/usr/bin/env sh\n")
	b.WriteString(managedHookMarker + "\n")
	b.WriteString("set -eu\n")
	b.WriteString("if command -v agent-repos >/dev/null 2>&1; then\n")
	fmt.Fprintf(&b, "  exec agent-repos hooks run %q -- \"$@\"\n", stage)
	b.WriteString("elif command -v repos >/dev/null 2>&1; then\n")
	fmt.Fprintf(&b, "  exec repos hooks run %q -- \"$@\"\n", stage)
	b.WriteString("else\n")
	fmt.Fprintf(&b, "  echo \"agent-repos (or repos) is required on PATH to run hook %s\" >&2\n", stage)
	b.WriteString("  exit 1\n")
	b.WriteString("fi\n")
	return []byte(b.String())
}

func installManagedHookShims(ctx context.Context, dir string, stages []string, opts HooksInstallOptions) (string, string, error) {
	return installCustomHookShims(ctx, dir, stages, opts, renderManagedHookShim)
}

func removeStaleManagedShims(hooksDir string, wantStages map[string]bool, dryRun bool) bool {
	entries, err := os.ReadDir(hooksDir)
	if err != nil {
		return false
	}
	removed := false
	for _, e := range entries {
		if e.IsDir() || wantStages[e.Name()] {
			continue
		}
		target := filepath.Join(hooksDir, e.Name())
		if !isManagedHookShim(target) {
			continue
		}
		removed = true
		if !dryRun {
			_ = os.Remove(target)
		}
	}
	return removed
}

func installCustomHookShims(ctx context.Context, dir string, stages []string, opts HooksInstallOptions, render func(stage string) []byte) (string, string, error) {
	hooksDir, err := commonGitHooksDir(ctx, dir)
	if err != nil {
		return hookStatusFailed, "", err
	}
	wantStages := make(map[string]bool, len(stages))
	for _, s := range stages {
		wantStages[s] = true
	}
	changed := false
	for _, stage := range stages {
		target := filepath.Join(hooksDir, stage)
		shim := render(stage)
		if existing, rerr := os.ReadFile(target); rerr == nil {
			if !bytes.Contains(existing, []byte(managedHookMarker)) && !opts.Force {
				return hookStatusSkipped, fmt.Sprintf("existing unmanaged hook %q (pass --force to overwrite)", stage), nil
			}
			if bytes.Equal(existing, shim) {
				continue
			}
		}
		changed = true
		if opts.DryRun {
			continue
		}
		if err := os.MkdirAll(hooksDir, 0o750); err != nil {
			return hookStatusFailed, "", err
		}
		if err := gitx.AtomicWriteFile(target, shim, 0o750); err != nil {
			return hookStatusFailed, "", err
		}
	}
	if removeStaleManagedShims(hooksDir, wantStages, opts.DryRun) {
		changed = true
	}
	if !changed {
		return hookStatusUnchanged, "", nil
	}
	return hookStatusInstalled, "", nil
}

func installRepoHooks(ctx context.Context, r workspace.Repository, policyCtx HookPolicyContext, opts HooksInstallOptions) (RepoHookInstallResult, error) {
	if r.IsDirLink() {
		return RepoHookInstallResult{Path: r.Path, Provider: "none", Status: hookStatusSkipped, Reason: "directory link (non-Git)"}, nil
	}
	st := InspectRepoHooksWithPoliciesContext(ctx, r, policyCtx)
	if r.Missing {
		return RepoHookInstallResult{Path: r.Path, Provider: hookProviderMissing, Status: hookStatusSkipped, Reason: hookReasonMissing}, nil
	}
	if (st.Provider == "husky" || st.Provider == "custom") && !opts.Force {
		return RepoHookInstallResult{
			Path:     r.Path,
			Provider: st.Provider,
			Status:   hookStatusSkipped,
			Reason:   fmt.Sprintf("external hook manager (%s)", st.Provider),
		}, nil
	}

	hasGithooks := gitx.Exists(filepath.Join(r.Dir, ".githooks"))
	matchedPolicies := MatchHookPolicies(policyCtx, r)
	if hasGithooks && (!opts.Force || len(matchedPolicies) == 0) {
		if st.HooksPath == ".githooks" {
			return RepoHookInstallResult{Path: r.Path, Provider: hookProviderGithooks, Status: hookStatusUnchanged}, nil
		}
		if !opts.DryRun {
			if _, err := gitx.GitContext(ctx, r.Dir, "config", "core.hooksPath", ".githooks"); err != nil {
				return RepoHookInstallResult{Path: r.Path, Provider: hookProviderGithooks, Status: hookStatusFailed, Reason: err.Error()}, err
			}
		}
		return RepoHookInstallResult{Path: r.Path, Provider: hookProviderGithooks, Status: hookStatusInstalled}, nil
	}

	if len(matchedPolicies) > 0 {
		if opts.Force && st.HooksPath != "" && !opts.DryRun {
			_, _ = gitx.GitContext(ctx, r.Dir, "config", "--local", "--unset", "core.hooksPath")
		}
		return installLefthookPolicy(ctx, policyCtx, r, matchedPolicies, opts)
	}

	if hasLefthookConfig(r.Dir) {
		if opts.Force && st.HooksPath != "" && !opts.DryRun {
			_, _ = gitx.GitContext(ctx, r.Dir, "config", "--local", "--unset", "core.hooksPath")
		}
		return installStandaloneLefthook(ctx, r, st, opts)
	}

	if len(st.Stages) > 0 {
		if opts.Force && st.HooksPath != "" && !opts.DryRun {
			_, _ = gitx.GitContext(ctx, r.Dir, "config", "--local", "--unset", "core.hooksPath")
		}
		status, reason, err := installManagedHookShims(ctx, r.Dir, st.Stages, opts)
		return RepoHookInstallResult{
			Path:     r.Path,
			Provider: "agent-repos",
			Status:   status,
			Stages:   st.Stages,
			Reason:   reason,
		}, err
	}

	return RepoHookInstallResult{Path: r.Path, Provider: "none", Status: hookStatusSkipped, Reason: "no .githooks, lefthook, or manifest hooks"}, nil
}

// RunHooksInstall activates `.githooks/`, standalone `lefthook.yml`, or declarative manifest `hooks:` across repos.
func RunHooksInstall(ctx context.Context, repos []workspace.Repository, opts HooksInstallOptions) (HooksInstallReport, error) {
	return RunHooksInstallWithPolicies(ctx, repos, HookPolicyContext{}, opts)
}

// RunHooksInstallWithPolicies activates workspace hookPolicies (LEFTHOOK_CONFIG zero-pollution mode),
// `.githooks/`, standalone `lefthook.yml`, or declarative manifest `hooks:` across repos.
func RunHooksInstallWithPolicies(ctx context.Context, repos []workspace.Repository, policyCtx HookPolicyContext, opts HooksInstallOptions) (HooksInstallReport, error) {
	rep := HooksInstallReport{DryRun: opts.DryRun, Results: make([]RepoHookInstallResult, 0, len(repos))}
	if len(repos) > 0 {
		workspace.EmitBatchEvent(opts.Observer, workspace.BatchEvent{Kind: workspace.BatchEventPhase, Phase: workspace.PhaseHooks, Total: len(repos)})
	}
	var firstErr error
	for _, r := range repos {
		started := time.Now()
		workspace.EmitBatchEvent(opts.Observer, workspace.BatchEvent{
			Kind: workspace.BatchEventItemStart, Phase: workspace.PhaseHooks, Total: len(repos),
			RepoPath: r.Path, Operation: workspace.PhaseHooks,
		})
		res, err := installRepoHooks(ctx, r, policyCtx, opts)
		ev := workspace.BatchEvent{
			Kind: workspace.BatchEventItemDone, Phase: workspace.PhaseHooks, Total: len(repos),
			RepoPath: r.Path, Operation: workspace.PhaseHooks, Status: hookStatusSkipped,
			Duration: time.Since(started),
		}
		switch res.Status {
		case hookStatusFailed:
			ev.Status = hookStatusFailed
			ev.Detail = res.Reason
			ev.Highlight = true
		case hookStatusInstalled:
			ev.Status = "succeeded"
			ev.Detail = res.Provider
			ev.Highlight = true
		}
		workspace.EmitBatchEvent(opts.Observer, ev)
		rep.Results = append(rep.Results, res)
		if err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return rep, firstErr
}

func stagedFilesInRepo(ctx context.Context, dir string) ([]string, error) {
	raw, err := gitx.GitContext(ctx, dir, "diff", "--cached", "--name-only", "--diff-filter=ACMR", "-z")
	if err != nil {
		return nil, err
	}
	if raw == "" {
		return nil, nil
	}
	parts := strings.Split(strings.TrimSuffix(raw, "\x00"), "\x00")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p != "" {
			out = append(out, p)
		}
	}
	return out, nil
}

func matchHookGlobs(files, globs []string) []string {
	if len(globs) == 0 {
		return append([]string(nil), files...)
	}
	var matched []string
	for _, f := range files {
		slash := filepath.ToSlash(f)
		base := path.Base(slash)
		for _, g := range globs {
			okFull, _ := path.Match(g, slash)
			okBase, _ := path.Match(g, base)
			if okFull || okBase {
				matched = append(matched, f)
				break
			}
		}
	}
	return matched
}

func buildHookCommand(step manifest.HookStep, extraArgs []string) []string {
	if len(step.Args) > 0 {
		out := append([]string(nil), step.Args...)
		return append(out, extraArgs...)
	}
	if runtime.GOOS == "windows" {
		line := step.Shell
		if len(extraArgs) > 0 {
			line += " " + workspace.FormatCLI(extraArgs)
		}
		return []string{"cmd", "/c", line}
	}
	if len(extraArgs) == 0 {
		return []string{"sh", "-c", step.Shell}
	}
	args := []string{"sh", "-c", step.Shell + ` "$@"`, "--"}
	return append(args, extraArgs...)
}

func executeHookStep(ctx context.Context, dir string, step manifest.HookStep, label string, extraArgs []string, matchedCount int, opts HookRunOptions) HookStepResult {
	argv := buildHookCommand(step, extraArgs)
	if opts.DryRun {
		return HookStepResult{
			Name:    label,
			Status:  "planned",
			Files:   matchedCount,
			Command: argv,
		}
	}

	timeout := opts.Timeout
	if step.Timeout > 0 {
		timeout = step.Timeout
	}
	stepCtx := ctx
	var cancel context.CancelFunc
	if timeout > 0 {
		stepCtx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}

	started := time.Now()
	cmd := exec.CommandContext(stepCtx, argv[0], argv[1:]...) //nolint:gosec // executes user-declared hook command in trusted repository
	cmd.Dir = dir
	cmd.Env = gitx.CleanGitEnv()
	cmd.WaitDelay = time.Second
	stdout := &limitedBuffer{limit: MaxExecOutputBytes}
	stderr := &limitedBuffer{limit: MaxExecOutputBytes}
	cmd.Stdout = stdout
	cmd.Stderr = stderr

	err := cmd.Run()
	res := HookStepResult{
		Name:       label,
		Files:      matchedCount,
		Command:    argv,
		DurationMs: time.Since(started).Milliseconds(),
		Stdout:     stdout.buf.String(),
		Stderr:     stderr.buf.String(),
	}
	if err == nil {
		res.Status = hookStatusSucceeded
		return res
	}
	res.Status = hookStatusFailed
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		res.ExitCode = exitErr.ExitCode()
	} else {
		res.ExitCode = -1
	}
	res.Error = err.Error()
	return res
}

// RunHookStage executes lefthook (policy or standalone) or declarative manifest `hooks.<stage>` steps inside repoDir.
func RunHookStage(ctx context.Context, repoDir, stage string, hookArgs []string, opts HookRunOptions) (HookRunReport, error) {
	if strings.TrimSpace(os.Getenv("LEFTHOOK")) == "0" {
		return HookRunReport{
			Stage:   stage,
			Dir:     repoDir,
			DryRun:  opts.DryRun,
			Success: true,
			Steps:   []HookStepResult{{Name: stage, Status: hookStatusSkipped, Error: "skipped via LEFTHOOK=0"}},
		}, nil
	}
	m, err := manifest.Load(repoDir)
	if err != nil {
		return HookRunReport{}, err
	}
	steps := m.Hooks[stage]
	if len(steps) == 0 {
		if cfgPath := resolveLefthookConfigForRepoRun(ctx, repoDir); cfgPath != "" {
			return runLefthookStage(ctx, repoDir, stage, cfgPath, hookArgs, opts)
		}
		return HookRunReport{
			Stage:   stage,
			Dir:     repoDir,
			DryRun:  opts.DryRun,
			Success: true,
			Steps:   []HookStepResult{},
		}, nil
	}
	if stage == "pre-commit" && isMergeOrRebaseInProgress(ctx, repoDir) {
		return HookRunReport{
			Stage:   stage,
			Dir:     repoDir,
			DryRun:  opts.DryRun,
			Success: true,
			Steps:   []HookStepResult{{Name: stage, Status: hookStatusSkipped, Error: "merge/rebase in progress"}},
		}, nil
	}
	rep := HookRunReport{
		Stage:   stage,
		Dir:     repoDir,
		DryRun:  opts.DryRun,
		Success: true,
		Steps:   make([]HookStepResult, 0, len(steps)),
	}

	needsStaged := slices.ContainsFunc(steps, func(s manifest.HookStep) bool {
		return s.Staged || len(s.Globs) > 0
	})
	var staged []string
	if needsStaged {
		staged, err = stagedFilesInRepo(ctx, repoDir)
		if err != nil {
			return rep, err
		}
	}

	for i, step := range steps {
		label := step.Name
		if label == "" {
			label = fmt.Sprintf("step-%d", i+1)
		}
		var matched []string
		if step.Staged || len(step.Globs) > 0 {
			matched = matchHookGlobs(staged, step.Globs)
			if len(matched) == 0 {
				rep.Steps = append(rep.Steps, HookStepResult{
					Name:   label,
					Status: hookStatusSkipped,
					Error:  "no matching staged files",
				})
				continue
			}
		}
		extra := hookArgs
		if step.Staged {
			extra = matched
		}
		res := executeHookStep(ctx, repoDir, step, label, extra, len(matched), opts)
		rep.Steps = append(rep.Steps, res)
		if res.Status == hookStatusFailed {
			rep.Success = false
			return rep, fmt.Errorf("hook %s step %q failed (exit %d)", stage, label, res.ExitCode)
		}
	}
	return rep, nil
}

// RenderHooksStatusReport prints HooksStatusReport in JSON or human-readable form using default folding options.
func RenderHooksStatusReport(l i18n.Language, out io.Writer, rep HooksStatusReport, asJSON bool) error {
	return RenderHooksStatusReportWithOptions(l, out, rep, asJSON, workspace.ListRenderOptions{})
}

func hookStatusPriority(r RepoHookStatus) int {
	switch {
	case r.NeedsInstall:
		return 0
	case r.Active:
		return 1
	default:
		return 2
	}
}

// RenderHooksStatusReportWithOptions prints HooksStatusReport in JSON or prioritized human-readable form,
// placing inactive hooks first and folding uncloned/missing repositories at the bottom according to opts.
func RenderHooksStatusReportWithOptions(l i18n.Language, out io.Writer, rep HooksStatusReport, asJSON bool, opts workspace.ListRenderOptions) error {
	if asJSON {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(rep)
	}
	var active []RepoHookStatus
	var missingPaths []string
	for _, r := range rep.Repositories {
		if r.Provider == hookProviderMissing {
			missingPaths = append(missingPaths, r.Path)
			continue
		}
		active = append(active, r)
	}
	slices.SortStableFunc(active, func(a, b RepoHookStatus) int {
		return hookStatusPriority(a) - hookStatusPriority(b)
	})
	for _, r := range active {
		state := l.T("hooks.state.none")
		switch {
		case r.NeedsInstall:
			state = fmt.Sprintf("%s (%s)", r.Provider, l.T("hooks.state.inactive"))
		case r.Active:
			state = fmt.Sprintf("%s (%s)", r.Provider, l.T("hooks.state.active"))
		}
		extra := ""
		if len(r.Policies) > 0 {
			extra += " policies:" + strings.Join(r.Policies, ",")
		}
		if len(r.Stages) > 0 {
			extra += " [" + strings.Join(r.Stages, ", ") + "]"
		}
		fmt.Fprintf(out, "  %-32s %-28s%s\n", r.Path, state, extra)
	}
	workspace.RenderFoldedMissing(l, out, missingPaths, opts)
	return nil
}

// RenderHooksInstallReport prints HooksInstallReport in JSON or human-readable form using default folding options.
func RenderHooksInstallReport(l i18n.Language, out io.Writer, rep HooksInstallReport, asJSON bool) error {
	return RenderHooksInstallReportWithOptions(l, out, rep, asJSON, workspace.ListRenderOptions{})
}

func hookInstallPriority(status string) int {
	switch status {
	case hookStatusFailed:
		return 0
	case hookStatusSkipped:
		return 2
	default:
		return 1
	}
}

// RenderHooksInstallReportWithOptions prints HooksInstallReport in JSON or prioritized human-readable form,
// placing failures first and folding uncloned/missing repositories at the bottom according to opts.
func RenderHooksInstallReportWithOptions(l i18n.Language, out io.Writer, rep HooksInstallReport, asJSON bool, opts workspace.ListRenderOptions) error {
	if asJSON {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(rep)
	}
	header := l.T("hooks.install_header")
	if rep.DryRun {
		header = l.T("hooks.install_dry_run_header")
	}
	fmt.Fprintln(out, header)
	var rows []RepoHookInstallResult
	var missingPaths []string
	for _, r := range rep.Results {
		if r.Status == hookStatusSkipped && r.Provider == "none" {
			continue
		}
		if r.Status == hookStatusSkipped && r.Provider == hookProviderMissing {
			missingPaths = append(missingPaths, r.Path)
			continue
		}
		rows = append(rows, r)
	}
	slices.SortStableFunc(rows, func(a, b RepoHookInstallResult) int {
		return hookInstallPriority(a.Status) - hookInstallPriority(b.Status)
	})
	for _, r := range rows {
		line := fmt.Sprintf("  %-32s %-16s %s", r.Path, r.Provider, r.Status)
		if len(r.Policies) > 0 {
			line += " policies:" + strings.Join(r.Policies, ",")
		}
		if len(r.Stages) > 0 {
			line += " [" + strings.Join(r.Stages, ", ") + "]"
		}
		if r.Reason != "" {
			line += " (" + r.Reason + ")"
		}
		fmt.Fprintln(out, line)
	}
	workspace.RenderFoldedMissing(l, out, missingPaths, opts)
	return nil
}

// RenderHookRunReport prints HookRunReport in JSON or human-readable form.
func RenderHookRunReport(l i18n.Language, out io.Writer, rep HookRunReport, asJSON bool) error {
	if asJSON {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(rep)
	}
	for _, s := range rep.Steps {
		fmt.Fprintf(out, "  • [%s] %s (%s, %dms)\n", rep.Stage, s.Name, s.Status, s.DurationMs)
		if s.Stdout != "" {
			fmt.Fprint(out, s.Stdout)
			if !strings.HasSuffix(s.Stdout, "\n") {
				fmt.Fprintln(out)
			}
		}
		if s.Stderr != "" {
			fmt.Fprint(out, s.Stderr)
			if !strings.HasSuffix(s.Stderr, "\n") {
				fmt.Fprintln(out)
			}
		}
	}
	if !rep.Success {
		fmt.Fprintf(out, l.T("hooks.run_failed"), rep.Stage)
	}
	return nil
}
