package main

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
)

type scriptEntry struct {
	Name     string   `json:"name"`
	Repo     string   `json:"repo"`
	Mode     string   `json:"mode"` // shell or argv
	Command  []string `json:"command,omitempty"`
	Shell    string   `json:"shell,omitempty"`
	Desc     string   `json:"desc,omitempty"`
	Scope    []string `json:"scope,omitempty"`
	Timeout  string   `json:"timeout,omitempty"`
	FailFast bool     `json:"failFast,omitempty"`
}

type runDryRunTarget struct {
	Path       string   `json:"path"`
	Status     string   `json:"status"` // planned or skipped
	Mode       string   `json:"mode,omitempty"`
	Command    []string `json:"command,omitempty"`
	Shell      string   `json:"shell,omitempty"`
	SkipReason string   `json:"skipReason,omitempty"`
}

type runDryRunPlan struct {
	Script      string            `json:"script"`
	Recursive   bool              `json:"recursive"`
	Concurrency int               `json:"concurrency"`
	Timeout     string            `json:"timeout"`
	FailFast    bool              `json:"failFast"`
	Targets     []runDryRunTarget `json:"targets"`
}

func (s scriptSpec) mode() string {
	if len(s.Args) > 0 {
		return "argv"
	}
	return "shell"
}

func (s scriptSpec) commandPreview() string {
	if len(s.Args) > 0 {
		return formatCLI(s.Args)
	}
	return s.Shell
}

func (s scriptSpec) resolveCommand(extraArgs []string) []string {
	if len(s.Args) > 0 {
		out := append([]string(nil), s.Args...)
		return append(out, extraArgs...)
	}
	if runtime.GOOS == "windows" {
		cmdLine := s.Shell
		if len(extraArgs) > 0 {
			cmdLine += " " + formatCLI(extraArgs)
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

func listScriptsInRepos(ctx context.Context, repos []repository, localLimit int) ([]scriptEntry, error) {
	manifests, errs := runBounded(ctx, len(repos), localLimit, func(_ context.Context, idx int) (manifest, error) {
		if repos[idx].Missing {
			return manifest{}, nil
		}
		return loadManifest(repos[idx].dir)
	})
	for _, err := range errs {
		if err != nil {
			return nil, err
		}
	}
	entries := []scriptEntry{}
	for i, r := range repos {
		m := manifests[i]
		if len(m.Scripts) == 0 {
			continue
		}
		names := make([]string, 0, len(m.Scripts))
		for name := range m.Scripts {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			s := m.Scripts[name]
			e := scriptEntry{
				Name:     name,
				Repo:     r.Path,
				Mode:     s.mode(),
				Command:  append([]string(nil), s.Args...),
				Shell:    s.Shell,
				Desc:     s.Desc,
				Scope:    append([]string(nil), s.Scope...),
				FailFast: s.FailFast,
			}
			if s.Timeout > 0 {
				e.Timeout = s.Timeout.String()
			}
			entries = append(entries, e)
		}
	}
	return entries, nil
}

func (l language) renderScriptList(out io.Writer, entries []scriptEntry, asJSON bool) error {
	if asJSON {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(entries)
	}
	if len(entries) == 0 {
		fmt.Fprintln(out, l.text("No scripts defined in repos.yaml.", "repos.yaml 中未定义脚本。"))
		return nil
	}
	table := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(table, l.text("SCRIPT\tREPO\tSCOPE\tCOMMAND\tDESCRIPTION", "脚本\t仓库\t默认范围\t命令\t说明"))
	for _, e := range entries {
		scope := l.text("(root)", "(根仓)")
		if len(e.Scope) > 0 {
			scope = strings.Join(e.Scope, " ")
		} else if e.Repo != "." {
			scope = e.Repo
		}
		cmd := e.Shell
		if e.Mode == "argv" {
			cmd = formatCLI(e.Command)
		}
		fmt.Fprintf(table, "%s\t%s\t%s\t%s\t%s\n", e.Name, e.Repo, scope, cmd, e.Desc)
	}
	return table.Flush()
}

type runRequest struct {
	Root        string
	Workspace   *workspace
	ScriptName  string
	Selectors   []string
	ExtraArgs   []string
	Filter      repoFilter
	Recursive   bool
	DryRun      bool
	Stream      bool
	AsJSON      bool
	LocalLimit  int
	ExecLimit   int
	Timeout     time.Duration
	TimeoutSet  bool
	FailFast    bool
	FailFastSet bool
}

func (l language) executeRunCommand(ctx context.Context, out, errOut io.Writer, req runRequest) error {
	if req.Stream && req.AsJSON {
		return errors.New("--stream and --json cannot be combined")
	}
	if req.ScriptName == "" {
		var repos []repository
		var err error
		if req.Recursive || len(req.Selectors) > 0 || req.Filter.Exact || req.Filter.hasDynamic() {
			repos, err = req.Workspace.selectAndFilter(ctx, req.Selectors, req.Filter, req.LocalLimit)
			if err != nil {
				return err
			}
		} else {
			repos = req.Workspace.repos[:1]
		}
		entries, err := listScriptsInRepos(ctx, repos, req.LocalLimit)
		if err != nil {
			return err
		}
		return l.renderScriptList(out, entries, req.AsJSON)
	}

	rootManifest, err := loadManifest(req.Root)
	if err != nil {
		return err
	}
	rootSpec, hasRootSpec := rootManifest.Scripts[req.ScriptName]

	isMulti := req.Recursive || len(req.Selectors) > 0 || req.Filter.Exact || req.Filter.hasDynamic() || (hasRootSpec && len(rootSpec.Scope) > 0)

	timeout := req.Timeout
	failFast := req.FailFast
	if hasRootSpec {
		if !req.TimeoutSet && rootSpec.Timeout > 0 {
			timeout = rootSpec.Timeout
		}
		if !req.FailFastSet && rootSpec.FailFast {
			failFast = true
		}
	}

	var tasks []repoExecTask
	var dryTargets []runDryRunTarget
	definedCount := 0

	if !isMulti {
		if !hasRootSpec {
			return fmt.Errorf("script %q not found in root repos.yaml; run 'agent-repos run' to list scripts or use '-r' for child repositories", req.ScriptName)
		}
		rootRepo := req.Workspace.repos[0]
		resolved := rootSpec.resolveCommand(req.ExtraArgs)
		tasks = []repoExecTask{{Repo: rootRepo, Command: resolved}}
		dryTargets = []runDryRunTarget{{
			Path:    rootRepo.Path,
			Status:  "planned",
			Mode:    rootSpec.mode(),
			Command: resolved,
			Shell:   rootSpec.Shell,
		}}
		definedCount = 1
	} else {
		effectiveSelectors := req.Selectors
		if len(effectiveSelectors) == 0 && !req.Recursive && hasRootSpec && len(rootSpec.Scope) > 0 {
			effectiveSelectors = rootSpec.Scope
		}
		repos, err := req.Workspace.selectAndFilter(ctx, effectiveSelectors, req.Filter, req.LocalLimit)
		if err != nil {
			return err
		}
		manifests, errs := runBounded(ctx, len(repos), req.LocalLimit, func(_ context.Context, idx int) (manifest, error) {
			if repos[idx].Missing {
				return manifest{}, nil
			}
			return loadManifest(repos[idx].dir)
		})
		for _, merr := range errs {
			if merr != nil {
				return merr
			}
		}
		for i, r := range repos {
			if r.Missing {
				tasks = append(tasks, repoExecTask{Repo: r, SkipReason: "missing checkout"})
				dryTargets = append(dryTargets, runDryRunTarget{Path: r.Path, Status: "skipped", SkipReason: "missing checkout"})
				continue
			}
			spec, ok := manifests[i].Scripts[req.ScriptName]
			// Allow a root-defined scoped script to apply across its matched repositories when child has no override.
			if !ok && hasRootSpec && len(rootSpec.Scope) > 0 {
				spec, ok = rootSpec, true
			}
			if !ok {
				tasks = append(tasks, repoExecTask{Repo: r, SkipReason: "script not defined"})
				dryTargets = append(dryTargets, runDryRunTarget{Path: r.Path, Status: "skipped", SkipReason: "script not defined"})
				continue
			}
			definedCount++
			resolved := spec.resolveCommand(req.ExtraArgs)
			tasks = append(tasks, repoExecTask{Repo: r, Command: resolved})
			dryTargets = append(dryTargets, runDryRunTarget{
				Path:    r.Path,
				Status:  "planned",
				Mode:    spec.mode(),
				Command: resolved,
				Shell:   spec.Shell,
			})
		}
		if len(repos) > 0 && definedCount == 0 {
			return fmt.Errorf("script %q is not defined in any selected repository", req.ScriptName)
		}
	}

	if dryTargets == nil {
		dryTargets = []runDryRunTarget{}
	}
	if req.DryRun {
		plan := runDryRunPlan{
			Script:      req.ScriptName,
			Recursive:   isMulti,
			Concurrency: req.ExecLimit,
			Timeout:     timeout.String(),
			FailFast:    failFast,
			Targets:     dryTargets,
		}
		if req.AsJSON {
			enc := json.NewEncoder(out)
			enc.SetIndent("", "  ")
			return enc.Encode(plan)
		}
		fmt.Fprintf(out, l.text("Dry run · script %q (concurrency=%d, timeout=%s)\n", "预演 · 脚本 %q（并发=%d，超时=%s）\n"), plan.Script, plan.Concurrency, plan.Timeout)
		for _, t := range plan.Targets {
			if t.Status == "skipped" {
				fmt.Fprintf(out, "  - %-20s %s (%s)\n", t.Path, l.text("skipped", "跳过"), t.SkipReason)
				continue
			}
			displayCmd := formatCLI(t.Command)
			if t.Mode == "shell" && t.Shell != "" {
				displayCmd = t.Shell
			}
			fmt.Fprintf(out, "  • %-20s [%s] %s\n", t.Path, t.Mode, displayCmd)
		}
		return nil
	}

	rep, execErr := runExecTasks(ctx, tasks, execOptions{
		Concurrency: req.ExecLimit,
		Timeout:     timeout,
		FailFast:    failFast,
		Stream:      req.Stream,
		StreamOut:   out,
		StreamErr:   errOut,
	})
	rep.Script = req.ScriptName
	if renderErr := l.renderExecReport(out, rep, req.AsJSON, req.Stream); renderErr != nil {
		return renderErr
	}
	if execErr != nil {
		if req.AsJSON {
			return reportedError{err: execErr}
		}
		return execErr
	}
	return nil
}
