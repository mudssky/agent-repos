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
	hookStatusSucceeded  = "succeeded"
	hookStatusSkipped    = "skipped"
	hookStatusFailed     = "failed"
	hookStatusUnchanged  = "unchanged"
	hookReasonMissing    = "missing checkout"
)

// RepoHookStatus summarizes Git hook configuration and activation state for one repository.
type RepoHookStatus struct {
	Path         string   `json:"path"`
	Provider     string   `json:"provider"` // githooks, agent-repos, husky, lefthook, custom, none, missing
	Active       bool     `json:"active"`
	NeedsInstall bool     `json:"needsInstall,omitempty"`
	HooksPath    string   `json:"hooksPath,omitempty"`
	Stages       []string `json:"stages,omitempty"`
}

// HooksStatusReport aggregates hook status across selected repositories.
type HooksStatusReport struct {
	Repositories []RepoHookStatus `json:"repositories"`
}

// HooksInstallOptions configures `agent-repos hooks install`.
type HooksInstallOptions struct {
	Force  bool
	DryRun bool
}

// RepoHookInstallResult records the install outcome for one repository.
type RepoHookInstallResult struct {
	Path     string   `json:"path"`
	Provider string   `json:"provider"`
	Status   string   `json:"status"` // installed, unchanged, skipped, failed
	Stages   []string `json:"stages,omitempty"`
	Reason   string   `json:"reason,omitempty"`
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

func hasLefthookConfig(dir string) bool {
	for _, name := range []string{"lefthook.yml", ".lefthook.yml", "lefthook.yaml", ".lefthook.yaml"} {
		if gitx.Exists(filepath.Join(dir, name)) {
			return true
		}
	}
	return false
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
	st := RepoHookStatus{Path: r.Path, Provider: "none"}
	if r.Missing {
		st.Provider = "missing"
		return st
	}

	hooksPath, _ := gitx.GitContext(ctx, r.Dir, "config", "--local", "--get", "core.hooksPath")
	hooksPath = strings.TrimSpace(hooksPath)
	st.HooksPath = hooksPath

	hasGithooks := gitx.Exists(filepath.Join(r.Dir, ".githooks"))
	hasHusky := gitx.Exists(filepath.Join(r.Dir, ".husky"))
	hasLefthook := hasLefthookConfig(r.Dir)

	m, merr := manifest.Load(r.Dir)
	var stages []string
	if merr == nil {
		stages = sortedHookStages(m.Hooks)
		st.Stages = stages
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
	case hasLefthook:
		st.Provider = "lefthook"
		st.Active = true
	case hasGithooks:
		st.Provider = hookProviderGithooks
		st.Active = false
		st.NeedsInstall = true
	case len(stages) > 0:
		st.Provider = "agent-repos"
		st.Active = allManagedShimsInstalled(ctx, r.Dir, stages)
		st.NeedsInstall = !st.Active
	}
	return st
}

// RunHooksStatus inspects hook status across repos.
func RunHooksStatus(ctx context.Context, repos []workspace.Repository) HooksStatusReport {
	out := make([]RepoHookStatus, 0, len(repos))
	for _, r := range repos {
		out = append(out, InspectRepoHooksContext(ctx, r))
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
	hooksDir, err := commonGitHooksDir(ctx, dir)
	if err != nil {
		return hookStatusFailed, "", err
	}
	changed := false
	for _, stage := range stages {
		target := filepath.Join(hooksDir, stage)
		shim := renderManagedHookShim(stage)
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
	if !changed {
		return hookStatusUnchanged, "", nil
	}
	return "installed", "", nil
}

func installRepoHooks(ctx context.Context, r workspace.Repository, opts HooksInstallOptions) (RepoHookInstallResult, error) {
	st := InspectRepoHooksContext(ctx, r)
	if r.Missing {
		return RepoHookInstallResult{Path: r.Path, Provider: "missing", Status: hookStatusSkipped, Reason: hookReasonMissing}, nil
	}
	if (st.Provider == "husky" || st.Provider == "lefthook" || st.Provider == "custom") && !opts.Force {
		return RepoHookInstallResult{
			Path:     r.Path,
			Provider: st.Provider,
			Status:   hookStatusSkipped,
			Reason:   fmt.Sprintf("external hook manager (%s)", st.Provider),
		}, nil
	}

	hasGithooks := gitx.Exists(filepath.Join(r.Dir, ".githooks"))
	if hasGithooks {
		if st.HooksPath == ".githooks" {
			return RepoHookInstallResult{Path: r.Path, Provider: hookProviderGithooks, Status: hookStatusUnchanged}, nil
		}
		if !opts.DryRun {
			if _, err := gitx.GitContext(ctx, r.Dir, "config", "core.hooksPath", ".githooks"); err != nil {
				return RepoHookInstallResult{Path: r.Path, Provider: hookProviderGithooks, Status: hookStatusFailed, Reason: err.Error()}, err
			}
		}
		return RepoHookInstallResult{Path: r.Path, Provider: hookProviderGithooks, Status: "installed"}, nil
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

	return RepoHookInstallResult{Path: r.Path, Provider: "none", Status: hookStatusSkipped, Reason: "no .githooks or manifest hooks"}, nil
}

// RunHooksInstall activates `.githooks/` (via core.hooksPath) or declarative manifest `hooks:` across repos.
func RunHooksInstall(ctx context.Context, repos []workspace.Repository, opts HooksInstallOptions) (HooksInstallReport, error) {
	rep := HooksInstallReport{DryRun: opts.DryRun, Results: make([]RepoHookInstallResult, 0, len(repos))}
	var firstErr error
	for _, r := range repos {
		res, err := installRepoHooks(ctx, r, opts)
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

// RunHookStage executes all declarative manifest `hooks.<stage>` steps inside repoDir.
func RunHookStage(ctx context.Context, repoDir, stage string, hookArgs []string, opts HookRunOptions) (HookRunReport, error) {
	m, err := manifest.Load(repoDir)
	if err != nil {
		return HookRunReport{}, err
	}
	steps := m.Hooks[stage]
	rep := HookRunReport{
		Stage:   stage,
		Dir:     repoDir,
		DryRun:  opts.DryRun,
		Success: true,
		Steps:   make([]HookStepResult, 0, len(steps)),
	}
	if len(steps) == 0 {
		return rep, nil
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

// RenderHooksStatusReport prints HooksStatusReport in JSON or human-readable form.
func RenderHooksStatusReport(l i18n.Language, out io.Writer, rep HooksStatusReport, asJSON bool) error {
	if asJSON {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(rep)
	}
	for _, r := range rep.Repositories {
		state := l.T("hooks.state.none")
		switch {
		case r.Provider == "missing":
			state = l.T("common.missing")
		case r.NeedsInstall:
			state = fmt.Sprintf("%s (%s)", r.Provider, l.T("hooks.state.inactive"))
		case r.Active:
			state = fmt.Sprintf("%s (%s)", r.Provider, l.T("hooks.state.active"))
		}
		extra := ""
		if len(r.Stages) > 0 {
			extra = " [" + strings.Join(r.Stages, ", ") + "]"
		}
		fmt.Fprintf(out, "  %-32s %-28s%s\n", r.Path, state, extra)
	}
	return nil
}

// RenderHooksInstallReport prints HooksInstallReport in JSON or human-readable form.
func RenderHooksInstallReport(l i18n.Language, out io.Writer, rep HooksInstallReport, asJSON bool) error {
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
	for _, r := range rep.Results {
		if r.Status == hookStatusSkipped && r.Provider == "none" {
			continue
		}
		line := fmt.Sprintf("  %-32s %-12s %s", r.Path, r.Provider, r.Status)
		if len(r.Stages) > 0 {
			line += " [" + strings.Join(r.Stages, ", ") + "]"
		}
		if r.Reason != "" {
			line += " (" + r.Reason + ")"
		}
		fmt.Fprintln(out, line)
	}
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
