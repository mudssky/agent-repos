package ops

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"runtime"
	"sort"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/mudssky/agent-repos/internal/gitx"
	"github.com/mudssky/agent-repos/internal/i18n"
	"github.com/mudssky/agent-repos/internal/manifest"
	"github.com/mudssky/agent-repos/internal/runstate"
	"github.com/mudssky/agent-repos/internal/workspace"
)

// ScriptEntry describes a single named script discovered in a repository's manifest or ecosystem config.
type ScriptEntry struct {
	Name        string   `json:"name"`
	Repo        string   `json:"repo"`
	Mode        string   `json:"mode"` // shell or argv
	Command     []string `json:"command,omitempty"`
	Shell       string   `json:"shell,omitempty"`
	Desc        string   `json:"desc,omitempty"`
	Scope       []string `json:"scope,omitempty"`
	Timeout     string   `json:"timeout,omitempty"`
	FailFast    bool     `json:"failFast,omitempty"`
	Concurrency int      `json:"concurrency,omitempty"`
}

// RunDryRunTarget describes one target repository in `run --dry-run`.
type RunDryRunTarget struct {
	Path       string   `json:"path"`
	Status     string   `json:"status"` // planned or skipped
	Mode       string   `json:"mode,omitempty"`
	Command    []string `json:"command,omitempty"`
	Shell      string   `json:"shell,omitempty"`
	SkipReason string   `json:"skipReason,omitempty"`
}

// RunDryRunPlan is the JSON output for `agent-repos run --dry-run --json`.
type RunDryRunPlan struct {
	Script      string            `json:"script"`
	Recursive   bool              `json:"recursive"`
	Concurrency int               `json:"concurrency"`
	Timeout     string            `json:"timeout"`
	FailFast    bool              `json:"failFast"`
	Targets     []RunDryRunTarget `json:"targets"`
}

func scriptMode(s manifest.ScriptSpec) string {
	if len(s.Args) > 0 {
		return "argv"
	}
	return "shell"
}

func resolveScriptCommand(s manifest.ScriptSpec, extraArgs []string) []string {
	if len(s.Args) > 0 {
		out := append([]string(nil), s.Args...)
		return append(out, extraArgs...)
	}
	if runtime.GOOS == "windows" {
		cmdLine := s.Shell
		if len(extraArgs) > 0 {
			cmdLine += " " + workspace.FormatCLI(extraArgs)
		}
		return []string{"cmd", "/c", cmdLine}
	}
	if len(extraArgs) == 0 {
		return []string{"sh", "-c", s.Shell}
	}
	// Pass extra args safely as positional parameters without shell interpolation.
	args := []string{"sh", "-c", s.Shell + ` "$@"`, "--"}
	return append(args, extraArgs...)
}

// ListScriptsInRepos reads effective scripts (agent-repos.yaml/.agent-repos.yaml and package.json)
// concurrently across repos and collects declared scripts.
func ListScriptsInRepos(ctx context.Context, repos []workspace.Repository, localLimit int) ([]ScriptEntry, error) {
	scriptMaps, errs := gitx.RunBounded(ctx, len(repos), localLimit, func(_ context.Context, idx int) (map[string]manifest.ScriptSpec, error) {
		if repos[idx].Missing {
			return nil, nil
		}
		return manifest.EffectiveScripts(repos[idx].Dir)
	})
	for _, err := range errs {
		if err != nil {
			return nil, err
		}
	}
	entries := []ScriptEntry{}
	for i, r := range repos {
		scripts := scriptMaps[i]
		if len(scripts) == 0 {
			continue
		}
		names := make([]string, 0, len(scripts))
		for name := range scripts {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			s := scripts[name]
			e := ScriptEntry{
				Name:        name,
				Repo:        r.Path,
				Mode:        scriptMode(s),
				Command:     append([]string(nil), s.Args...),
				Shell:       s.Shell,
				Desc:        s.Desc,
				Scope:       append([]string(nil), s.Scope...),
				FailFast:    s.FailFast,
				Concurrency: s.Concurrency,
			}
			if s.Timeout > 0 {
				e.Timeout = s.Timeout.String()
			}
			entries = append(entries, e)
		}
	}
	return entries, nil
}

func renderScriptList(l i18n.Language, out io.Writer, entries []ScriptEntry, asJSON bool) error {
	if asJSON {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(entries)
	}
	if len(entries) == 0 {
		fmt.Fprintln(out, l.T("run.no_scripts"))
		return nil
	}
	table := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(table, l.T("run.table_header"))
	for _, e := range entries {
		scope := l.T("run.scope_root")
		if len(e.Scope) > 0 {
			scope = strings.Join(e.Scope, " ")
		} else if e.Repo != "." {
			scope = e.Repo
		}
		cmd := e.Shell
		if e.Mode == "argv" {
			cmd = workspace.FormatCLI(e.Command)
		}
		fmt.Fprintf(table, "%s\t%s\t%s\t%s\t%s\n", e.Name, e.Repo, scope, cmd, e.Desc)
	}
	return table.Flush()
}

// RunRequest bundles arguments for `agent-repos run`.
type RunRequest struct {
	Root              string
	CurrentRepoPath   string // Optional workspace-relative path of the child repo enclosing CWD (for pnpm-style local run)
	WorkspaceRootOnly bool   // When true (-w), always target workspace root instead of CurrentRepoPath
	ListOnly          bool   // When true (-l/--list), list matching scripts without executing
	Workspace         *workspace.Workspace
	ScriptName        string
	Selectors         []string
	ExtraArgs         []string
	Filter            workspace.Filter
	Recursive         bool
	DryRun            bool
	Stream            bool
	AsJSON            bool
	LocalLimit        int
	ExecLimit         int
	ConcurrencySet    bool
	Timeout           time.Duration
	TimeoutSet        bool
	FailFast          bool
	FailFastSet       bool
	Record            bool
	ResumeRef         string
	RetryFailedRef    string
	NoVerifyDirty     bool
	Progress          bool
	Retention         runstate.RetentionPolicy
	ListOpts          workspace.ListRenderOptions
}

func findRepoByPath(w *workspace.Workspace, p string) (workspace.Repository, bool) {
	if w == nil || p == "" {
		return workspace.Repository{}, false
	}
	for _, r := range w.Repos {
		if r.Path == p {
			return r, true
		}
	}
	return workspace.Repository{}, false
}

// ExecuteRunCommand lists or executes named scripts declared in agent-repos.yaml/.agent-repos.yaml or package.json.
func ExecuteRunCommand(l i18n.Language, ctx context.Context, out, errOut io.Writer, req RunRequest) error {
	if req.Stream && req.AsJSON {
		return errors.New("--stream and --json cannot be combined")
	}
	if req.ListOnly || req.ScriptName == "" {
		var repos []workspace.Repository
		var err error
		if req.Recursive || len(req.Selectors) > 0 || req.Filter.Exact || req.Filter.HasDynamic() {
			repos, err = req.Workspace.SelectAndFilter(ctx, req.Selectors, req.Filter, req.LocalLimit)
			if err != nil {
				return err
			}
		} else if !req.WorkspaceRootOnly && req.CurrentRepoPath != "" && req.CurrentRepoPath != "." {
			if curRepo, ok := findRepoByPath(req.Workspace, req.CurrentRepoPath); ok {
				curEntries, err := ListScriptsInRepos(ctx, []workspace.Repository{curRepo}, req.LocalLimit)
				if err != nil {
					return err
				}
				if len(curEntries) > 0 {
					return renderScriptList(l, out, curEntries, req.AsJSON)
				}
			}
			repos = req.Workspace.Repos[:1]
		} else {
			repos = req.Workspace.Repos[:1]
		}
		entries, err := ListScriptsInRepos(ctx, repos, req.LocalLimit)
		if err != nil {
			return err
		}
		return renderScriptList(l, out, entries, req.AsJSON)
	}

	rootScripts, err := manifest.EffectiveScripts(req.Root)
	if err != nil {
		return err
	}
	rootSpec, hasRootSpec := rootScripts[req.ScriptName]

	// pnpm-style local script lookup: when invoked inside a child repo without -w/-r/selectors,
	// prefer the current repository's own script before falling back to the workspace root script.
	var localRepo workspace.Repository
	var localSpec manifest.ScriptSpec
	hasLocalSpec := false
	if !req.WorkspaceRootOnly && !req.Recursive && len(req.Selectors) == 0 && !req.Filter.Exact && !req.Filter.HasDynamic() &&
		req.CurrentRepoPath != "" && req.CurrentRepoPath != "." {
		if r, ok := findRepoByPath(req.Workspace, req.CurrentRepoPath); ok && !r.Missing {
			if ls, lerr := manifest.EffectiveScripts(r.Dir); lerr == nil {
				if spec, found := ls[req.ScriptName]; found {
					localRepo, localSpec, hasLocalSpec = r, spec, true
				}
			}
		}
	}

	isMulti := !hasLocalSpec && (req.Recursive || len(req.Selectors) > 0 || req.Filter.Exact || req.Filter.HasDynamic() || (hasRootSpec && len(rootSpec.Scope) > 0))

	timeout := req.Timeout
	failFast := req.FailFast
	activeSpec := rootSpec
	hasActiveSpec := hasRootSpec
	if hasLocalSpec {
		activeSpec = localSpec
		hasActiveSpec = true
	}
	if hasActiveSpec {
		if !req.TimeoutSet && activeSpec.Timeout > 0 {
			timeout = activeSpec.Timeout
		}
		if !req.FailFastSet && activeSpec.FailFast {
			failFast = true
		}
	}

	var tasks []RepoExecTask
	var dryTargets []RunDryRunTarget
	definedCount := 0
	effectiveConcurrency := req.ExecLimit
	applyScriptConcurrency := func(limit int) {
		if req.ConcurrencySet || limit <= 0 {
			return
		}
		if effectiveConcurrency <= 0 || limit < effectiveConcurrency {
			effectiveConcurrency = limit
		}
	}

	if !isMulti {
		targetRepo := req.Workspace.Repos[0]
		spec := rootSpec
		if hasLocalSpec {
			targetRepo = localRepo
			spec = localSpec
		} else if !hasRootSpec {
			return fmt.Errorf("script %q not found in %s, package.json, or pyproject.toml; run 'agent-repos run -l' to list scripts or use '-r' for child repositories", req.ScriptName, manifest.ManifestName)
		}
		applyScriptConcurrency(spec.Concurrency)
		resolved := resolveScriptCommand(spec, req.ExtraArgs)
		tasks = []RepoExecTask{{Repo: targetRepo, Command: resolved}}
		dryTargets = []RunDryRunTarget{{
			Path:    targetRepo.Path,
			Status:  "planned",
			Mode:    scriptMode(spec),
			Command: resolved,
			Shell:   spec.Shell,
		}}
		definedCount = 1
	} else {
		effectiveSelectors := req.Selectors
		if len(effectiveSelectors) == 0 && !req.Recursive && hasRootSpec && len(rootSpec.Scope) > 0 {
			effectiveSelectors = rootSpec.Scope
		}
		repos, err := req.Workspace.SelectAndFilter(ctx, effectiveSelectors, req.Filter, req.LocalLimit)
		if err != nil {
			return err
		}
		if err := workspace.CheckOperationalScanHealth(repos); err != nil {
			return err
		}
		if err := workspace.CheckOperationalLinkHealth(repos); err != nil {
			return err
		}
		scriptMaps, errs := gitx.RunBounded(ctx, len(repos), req.LocalLimit, func(_ context.Context, idx int) (map[string]manifest.ScriptSpec, error) {
			if repos[idx].Missing {
				return nil, nil
			}
			return manifest.EffectiveScripts(repos[idx].Dir)
		})
		for _, merr := range errs {
			if merr != nil {
				return merr
			}
		}
		for i, r := range repos {
			if r.Missing {
				reason := "missing checkout"
				if r.IsLazyUncloned() {
					reason = "lazy (not cloned)"
				}
				tasks = append(tasks, RepoExecTask{Repo: r, SkipReason: reason})
				dryTargets = append(dryTargets, RunDryRunTarget{Path: r.Path, Status: "skipped", SkipReason: reason})
				continue
			}
			spec, ok := scriptMaps[i][req.ScriptName]
			// Allow a root-defined scoped script to apply across its matched repositories when child has no override.
			if !ok && hasRootSpec && len(rootSpec.Scope) > 0 {
				spec, ok = rootSpec, true
			}
			if !ok {
				tasks = append(tasks, RepoExecTask{Repo: r, SkipReason: "script not defined"})
				dryTargets = append(dryTargets, RunDryRunTarget{Path: r.Path, Status: "skipped", SkipReason: "script not defined"})
				continue
			}
			definedCount++
			applyScriptConcurrency(spec.Concurrency)
			resolved := resolveScriptCommand(spec, req.ExtraArgs)
			tasks = append(tasks, RepoExecTask{Repo: r, Command: resolved})
			dryTargets = append(dryTargets, RunDryRunTarget{
				Path:    r.Path,
				Status:  "planned",
				Mode:    scriptMode(spec),
				Command: resolved,
				Shell:   spec.Shell,
			})
		}
		if len(repos) > 0 && definedCount == 0 {
			return fmt.Errorf("script %q is not defined in any selected repository", req.ScriptName)
		}
	}

	if dryTargets == nil {
		dryTargets = []RunDryRunTarget{}
	}
	if req.DryRun {
		plan := RunDryRunPlan{
			Script:      req.ScriptName,
			Recursive:   isMulti,
			Concurrency: effectiveConcurrency,
			Timeout:     timeout.String(),
			FailFast:    failFast,
			Targets:     dryTargets,
		}
		if req.AsJSON {
			enc := json.NewEncoder(out)
			enc.SetIndent("", "  ")
			return enc.Encode(plan)
		}
		fmt.Fprintf(out, l.T("run.dry_run_header"), plan.Script, plan.Concurrency, plan.Timeout)
		var missingSkipped []string
		otherSkipped := map[string][]string{}
		var otherSkipOrder []string
		for _, t := range plan.Targets {
			if t.Status == "skipped" {
				if t.SkipReason == hookReasonMissing {
					missingSkipped = append(missingSkipped, t.Path)
					continue
				}
				reason := t.SkipReason
				if reason == "" {
					reason = l.T("common.skipped")
				}
				if _, exists := otherSkipped[reason]; !exists {
					otherSkipOrder = append(otherSkipOrder, reason)
				}
				otherSkipped[reason] = append(otherSkipped[reason], t.Path)
				continue
			}
			displayCmd := workspace.FormatCLI(t.Command)
			if t.Mode == "shell" && t.Shell != "" {
				displayCmd = t.Shell
			}
			fmt.Fprintf(out, "  • %-20s [%s] %s\n", t.Path, t.Mode, displayCmd)
		}
		for _, reason := range otherSkipOrder {
			workspace.RenderFoldedSkipped(l, out, reason, otherSkipped[reason], req.ListOpts)
		}
		workspace.RenderFoldedMissing(l, out, missingSkipped, req.ListOpts)
		return nil
	}

	rep, execErr := RunExecTasks(ctx, tasks, ExecOptions{
		Command:        req.ExtraArgs,
		WorkspaceRoot:  req.Root,
		Kind:           "run",
		Script:         req.ScriptName,
		Concurrency:    effectiveConcurrency,
		Timeout:        timeout,
		FailFast:       failFast,
		Stream:         req.Stream,
		StreamOut:      out,
		StreamErr:      errOut,
		Record:         req.Record,
		ResumeRef:      req.ResumeRef,
		RetryFailedRef: req.RetryFailedRef,
		NoVerifyDirty:  req.NoVerifyDirty,
		Progress:       req.Progress && !req.AsJSON && !req.Stream,
		ProgressOut:    errOut,
		Retention:      req.Retention,
	})
	rep.Script = req.ScriptName
	if renderErr := RenderExecReportWithOptions(l, out, rep, req.AsJSON, req.Stream, req.ListOpts); renderErr != nil {
		return renderErr
	}
	if execErr != nil {
		if req.AsJSON {
			return workspace.ReportedError{Err: execErr}
		}
		return execErr
	}
	return nil
}
