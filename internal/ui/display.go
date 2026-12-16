package ui

import (
	"encoding/json"
	"fmt"
	"io"
	"path"
	"slices"
	"strings"
	"text/tabwriter"

	"github.com/charmbracelet/lipgloss"

	"github.com/mudssky/agent-repos/internal/config"
	"github.com/mudssky/agent-repos/internal/i18n"
	"github.com/mudssky/agent-repos/internal/workspace"
)

// DisplayOptions controls column layout, icon mode, terminal width, and lazy-repo visibility.
type DisplayOptions struct {
	Columns       string
	Icons         string
	Plain         bool
	ShowAll       bool
	ExplicitScope bool
	Width         int
}

// SummaryRow holds one formatted repository row for overview and dashboard views.
type SummaryRow struct {
	Name   string
	Branch string
	State  string
	Repo   workspace.Repository
}

// Summary aggregates counts, noteworthy rows, snapshot differences, and lazy repositories.
type Summary struct {
	Title, Counts string
	Rows          []SummaryRow
	Pins          []string
	Lazy          []string
}

// Summarize condenses workspace state for overview and TUI dashboard rendering.
func Summarize(l i18n.Language, w *workspace.Workspace, filenames, upstreams bool) Summary {
	var pins, lazy []string
	var lines []SummaryRow
	var conflicts, staged, changed, behind, ahead int
	for _, r := range w.Repos {
		if r.IsLazyUncloned() {
			lazy = append(lazy, r.Path)
			continue
		}
		var state []string
		if r.Missing {
			state = append(state, l.T("common.missing"))
		}
		if r.Conflicts > 0 {
			conflicts += r.Conflicts
			if filenames {
				state = append(state, l.T("common.prefix_conflict")+workspace.Names(r.ConflictFiles))
			} else {
				state = append(state, l.Tf("common.conflicts_count", r.Conflicts))
			}
		}
		if r.Operation != "" {
			state = append(state, l.T("common.prefix_in_progress")+r.Operation)
		}
		if r.Staged {
			staged += len(r.StagedFiles)
			if filenames {
				state = append(state, l.T("common.prefix_staged")+workspace.Names(r.StagedFiles))
			} else {
				state = append(state, l.Tf("common.staged_count", len(r.StagedFiles)))
			}
		}
		if r.Changes > 0 {
			changed++
			state = append(state, l.Tf("common.changed_count", r.Changes))
		}
		if filenames && len(r.UnstagedFiles) > 0 {
			state = append(state, l.T("common.prefix_unstaged")+workspace.Names(r.UnstagedFiles))
		}
		if filenames && len(r.UntrackedFiles) > 0 {
			state = append(state, l.T("common.prefix_untracked")+workspace.Names(r.UntrackedFiles))
		}
		if r.Ahead > 0 && r.Behind > 0 {
			state = append(state, l.T("common.diverged"))
		}
		if r.Ahead > 0 {
			ahead++
			state = append(state, fmt.Sprintf("↑%d", r.Ahead))
		}
		if r.Behind > 0 {
			behind++
			state = append(state, fmt.Sprintf("↓%d", r.Behind))
		}
		if r.Operation == "" && !r.Missing && !r.Staged && r.Changes == 0 && r.Conflicts == 0 {
			if reason := r.Blocker(); reason != "" && reason != "diverged history" {
				state = append(state, l.Reason(reason))
			}
		}
		if r.PointerChanged {
			pins = append(pins, r.Path)
		}
		if upstreams && r.Upstream != "" {
			state = append(state, r.Upstream)
		}
		if len(state) > 0 {
			name := r.Path
			if name == "." {
				name = l.T("common.root")
			}
			lines = append(lines, SummaryRow{Name: name, Branch: r.Branch, State: strings.Join(state, " · "), Repo: r})
		}
	}
	source := l.T("menu.source.local")
	if w.Refreshed {
		source = l.T("menu.source.refreshed")
	}
	return Summary{
		Title:  l.Tf("menu.summary.title", len(w.Repos), source),
		Counts: l.Tf("menu.summary.counts", conflicts, staged, changed, ahead, behind),
		Rows:   lines, Pins: pins, Lazy: lazy,
	}
}

// Display renders the repository table using default display options.
func Display(l i18n.Language, out io.Writer, repos []workspace.Repository, tree, verbose bool) error {
	return DisplayWithOptions(l, out, repos, tree, verbose, DisplayOptions{})
}

// DisplayWithOptions renders the customizable repository status or tree table.
func DisplayWithOptions(l i18n.Language, out io.Writer, repos []workspace.Repository, tree, verbose bool, opts DisplayOptions) error {
	visible := make([]workspace.Repository, 0, len(repos))
	hiddenLazy := 0
	for _, r := range repos {
		if r.IsLazyUncloned() && !verbose && !opts.ShowAll && !opts.ExplicitScope {
			hiddenLazy++
			continue
		}
		visible = append(visible, r)
	}
	if len(visible) == 0 && hiddenLazy == 0 {
		fmt.Fprintln(out, l.T("display.no_matches"))
		return nil
	}
	if len(visible) > 0 {
		cols := ResolveColumns(opts.Columns, visible)
		iconMode := ResolveIconMode(opts.Icons, out, opts.Plain)
		autoCols := strings.TrimSpace(opts.Columns) == "" || strings.TrimSpace(opts.Columns) == "auto"

		type tableRow struct {
			cells []string
		}
		headers := make([]string, len(cols))
		for i, col := range cols {
			headers[i] = ColumnHeader(l, col)
		}
		allRows := make([]tableRow, 0, len(visible)+1)
		allRows = append(allRows, tableRow{cells: headers})

		printed := map[string]bool{}
		for _, r := range visible {
			name := r.Path
			if tree && name != "." {
				var parts []string
				for component := range strings.SplitSeq(path.Dir(name), "/") {
					if component == "." {
						continue
					}
					parts = append(parts, component)
					parent := strings.Join(parts, "/")
					if !printed[parent] {
						dirCells := make([]string, len(cols))
						dirCells[0] = strings.Repeat("  ", len(parts)) + component + "/"
						allRows = append(allRows, tableRow{cells: dirCells})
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
			if r.IsLazyUncloned() {
				states = append(states, l.T("common.lazy"))
			} else if r.Missing {
				states = append(states, l.T("common.missing"))
			}
			if r.Conflicts > 0 {
				states = append(states, l.Tf("common.conflicts_count", r.Conflicts))
			}
			if r.Changes == 1 {
				states = append(states, l.T("common.one_change"))
			} else if r.Changes > 0 {
				states = append(states, l.Tf("common.many_changes", r.Changes))
			}
			if r.Staged {
				states = append(states, l.T("common.staged"))
			}
			if len(r.UnstagedFiles) > 0 {
				states = append(states, l.T("common.prefix_unstaged")+workspace.Names(r.UnstagedFiles))
			}
			if len(r.UntrackedFiles) > 0 {
				states = append(states, l.T("common.prefix_untracked")+workspace.Names(r.UntrackedFiles))
			}
			if r.Ahead > 0 {
				states = append(states, fmt.Sprintf("↑%d", r.Ahead))
			}
			if r.Behind > 0 {
				states = append(states, fmt.Sprintf("↓%d", r.Behind))
			}
			if r.PointerChanged {
				states = append(states, l.T("common.snapshot_differs"))
			}
			if r.Kind == "submodule" && r.Target == "" {
				states = append(states, l.T("common.pinned"))
			} else if !r.Missing && r.Upstream == "" {
				states = append(states, l.T("common.no_upstream"))
			}
			if r.Target == "." {
				states = append(states, l.T("common.parent_branch_required"))
			} else if !r.Missing && r.Target != "" && r.Branch != r.Target {
				states = append(states, l.T("common.prefix_target")+r.Target)
			}
			if len(states) == 0 {
				states = append(states, l.T("common.clean"))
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
					cells[i] = FormatRemoteCell(r, iconMode)
				case "source":
					cells[i] = r.Kind
				case "branch":
					cells[i] = r.Branch
				case "status":
					cells[i] = statusText
				case "desc":
					cells[i] = SingleLineDesc(r.Desc)
				}
			}
			allRows = append(allRows, tableRow{cells: cells})
		}

		// Compute display-width column sizes and truncate long descriptions to fit terminal width.
		descIdx := slices.Index(cols, "desc")
		colWidths := make([]int, len(cols))
		for _, row := range allRows {
			for i, cell := range row.cells {
				if w := lipgloss.Width(cell); w > colWidths[i] {
					colWidths[i] = w
				}
			}
		}
		if descIdx >= 0 {
			termW := opts.Width
			if termW <= 0 {
				termW = TerminalWidth(out)
			}
			const minDescWidth = 12
			const defaultPipeDescWidth = 60
			descLimit := defaultPipeDescWidth
			dropDesc := false
			if termW > 0 {
				otherWidth := 0
				otherCols := 0
				for i, w := range colWidths {
					if i == descIdx {
						continue
					}
					otherWidth += w
					otherCols++
				}
				if otherCols > 0 {
					otherWidth += otherCols * 2
				}
				avail := termW - otherWidth
				if avail < minDescWidth && autoCols {
					dropDesc = true
				} else {
					descLimit = max(minDescWidth, avail)
				}
			}
			if dropDesc {
				cols = slices.Delete(cols, descIdx, descIdx+1)
				colWidths = slices.Delete(colWidths, descIdx, descIdx+1)
				for i := range allRows {
					allRows[i].cells = slices.Delete(allRows[i].cells, descIdx, descIdx+1)
				}
			} else {
				newMax := 0
				for i := range allRows {
					allRows[i].cells[descIdx] = TruncateDisplay(allRows[i].cells[descIdx], descLimit)
					if w := lipgloss.Width(allRows[i].cells[descIdx]); w > newMax {
						newMax = w
					}
				}
				colWidths[descIdx] = newMax
			}
		}

		for _, row := range allRows {
			var line strings.Builder
			lastNonEmpty := len(cols) - 1
			for lastNonEmpty > 0 && row.cells[lastNonEmpty] == "" {
				lastNonEmpty--
			}
			for i := 0; i <= lastNonEmpty; i++ {
				cell := row.cells[i]
				line.WriteString(cell)
				if i < lastNonEmpty {
					pad := max(0, colWidths[i]-lipgloss.Width(cell)) + 2
					line.WriteString(strings.Repeat(" ", pad))
				}
			}
			if _, err := fmt.Fprintln(out, line.String()); err != nil {
				return err
			}
		}
	}
	if hiddenLazy > 0 {
		fmt.Fprintf(out, l.T("display.hidden_lazy"), hiddenLazy)
	}
	return nil
}

// Overview prints the concise read-only workspace summary using default display options.
func Overview(l i18n.Language, out io.Writer, w *workspace.Workspace, verbose bool) error {
	return OverviewWithOptions(l, out, w, verbose, DisplayOptions{})
}

// OverviewWithOptions prints the concise read-only workspace summary honoring column/icon preferences.
func OverviewWithOptions(l i18n.Language, out io.Writer, w *workspace.Workspace, verbose bool, opts DisplayOptions) error {
	s := Summarize(l, w, true, false)
	cols := ResolveColumns(opts.Columns, w.Repos)
	showRemote := hasColumn(cols, "remote")
	iconMode := ResolveIconMode(opts.Icons, out, opts.Plain)
	fmt.Fprintf(out, "\n%s\n  %s\n", s.Title, s.Counts)
	table := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	for _, row := range s.Rows {
		if showRemote {
			fmt.Fprintf(table, "  %s\t%s\t%s\t%s\n", row.Name, FormatRemoteCell(row.Repo, iconMode), row.Branch, row.State)
		} else {
			fmt.Fprintf(table, "  %s\t%s\t%s\n", row.Name, row.Branch, row.State)
		}
	}
	if err := table.Flush(); err != nil {
		return err
	}
	pins := s.Pins
	if len(pins) > 0 {
		fmt.Fprintf(out, l.T("menu.overview.snapshots"), len(pins))
		for _, pin := range pins {
			fmt.Fprintln(out, "    "+pin)
		}
	}
	if len(s.Lazy) > 0 {
		fmt.Fprintf(out, l.T("menu.overview.lazy"), len(s.Lazy))
		if verbose {
			fmt.Fprint(out, "  ", workspace.Names(s.Lazy))
		}
		fmt.Fprintln(out)
	}
	if len(w.Skipped) > 0 {
		fmt.Fprintf(out, l.T("menu.overview.skipped"), len(w.Skipped))
		if verbose {
			fmt.Fprint(out, "  ", workspace.Names(w.Skipped))
		}
		fmt.Fprintln(out)
	}
	fmt.Fprintln(out)
	if verbose {
		opts.ShowAll = true
		return DisplayWithOptions(l, out, w.Repos, false, true, opts)
	}
	return nil
}

// Handoff prints a read-only prompt handoff for a coding agent.
func Handoff(l i18n.Language, out io.Writer, root string, repos []workspace.Repository, note string) error {
	key, task := "commitPrompt", l.T("handoff.commit")
	switch {
	case slices.ContainsFunc(repos, func(r workspace.Repository) bool { return r.Conflicts > 0 }):
		key, task = "resolvePrompt", l.T("handoff.resolve")
	case slices.ContainsFunc(repos, func(r workspace.Repository) bool {
		return (!r.IsLazyUncloned() && r.Missing) || r.Behind > 0 || r.Operation != "" || (!r.Staged && r.Changes == 0 && r.Blocker() != "")
	}):
		key, task = "syncPrompt", l.T("handoff.sync")
	}
	values, err := config.Settings(root)
	if err != nil {
		return err
	}
	fmt.Fprintln(out, task)
	if extra := values[key]; extra != "" {
		fmt.Fprintln(out, extra)
	}
	if note != "" {
		fmt.Fprintln(out, note)
	}
	fmt.Fprintln(out, l.T("handoff.guard"))
	for _, r := range repos {
		if r.Conflicts > 0 {
			fmt.Fprintf(out, l.T("handoff.conflicts_line"), r.Path, workspace.Names(r.ConflictFiles))
		}
	}
	return Display(l, out, repos, false, false)
}

func formatEffects(l i18n.Language, se workspace.PlanSideEffects) string {
	var items []string
	if se.Network {
		items = append(items, l.T("plan.effect.network"))
	}
	if se.WritesWorktree {
		items = append(items, l.T("plan.effect.writes_worktree"))
	}
	if se.WritesRefs {
		items = append(items, l.T("plan.effect.writes_refs"))
	}
	if se.InvokesCommand {
		items = append(items, l.T("plan.effect.invokes_command"))
	}
	if se.UpdatesSnapshots {
		items = append(items, l.T("plan.effect.updates_snapshots"))
	}
	if se.Pushes {
		items = append(items, l.T("plan.effect.pushes"))
	}
	if len(items) == 0 {
		return l.T("plan.effect.read_only")
	}
	return strings.Join(items, ", ")
}

func renderActionPlanItem(l i18n.Language, out io.Writer, p workspace.ActionPlan, label string) {
	if label == "" {
		if p.Action == "sync" {
			label = l.T("menu.opt.sync")
		} else {
			label = p.Action
		}
	}
	tag := ""
	if p.Recommended {
		tag = l.T("plan.tag.recommended")
	} else if !p.Available {
		tag = l.T("plan.tag.blocked")
	}
	fmt.Fprintf(out, "  • [%s] %s%s\n", p.Action, label, tag)
	if p.CLISupported {
		fmt.Fprintf(out, "      CLI: %s\n", workspace.FormatCLI(p.CLI))
	} else if p.CLIGap != "" {
		fmt.Fprintf(out, "      CLI: %s (%s)\n", l.T("plan.cli_gap"), p.CLIGap)
	}
	fmt.Fprintf(out, "      %s: %s\n", l.T("plan.label.effects"), formatEffects(l, p.SideEffects))
	if len(p.Targets) > 0 {
		var parts []string
		for _, t := range p.Targets {
			parts = append(parts, fmt.Sprintf("%d.%s(%s)", t.Order, t.Path, t.Operation))
		}
		orderLabel := ""
		if p.Order == "children-first" {
			orderLabel = l.T("plan.label.children_first")
		}
		fmt.Fprintf(out, "      %s%s: %s\n", l.T("plan.label.targets"), orderLabel, strings.Join(parts, " -> "))
	}
	if len(p.Blocked) > 0 {
		var parts []string
		for _, b := range p.Blocked {
			parts = append(parts, fmt.Sprintf("%s (%s)", b.Path, l.Reason(b.Reason)))
		}
		fmt.Fprintf(out, "      %s: %s\n", l.T("plan.label.blocked"), strings.Join(parts, ", "))
	}
	if p.PointerDifferences != nil && len(p.PointerDifferences.Predicted) > 0 {
		fmt.Fprintf(out, "      %s: %s\n", l.T("plan.label.predicted_snapshots"), strings.Join(p.PointerDifferences.Predicted, ", "))
	}
}

// RenderDryRun renders a read-only dry-run preview for sync, commit, or push.
func RenderDryRun(l i18n.Language, out io.Writer, w *workspace.Workspace, actionID string, scope workspace.PlanScope, verbose, asJSON bool) error {
	repoFPs := workspace.RepoFingerprintMap(w.Repos)
	ap := workspace.BuildActionPlan(actionID, w, scope, false)
	for j := range ap.Targets {
		ap.Targets[j].Fingerprint = repoFPs[ap.Targets[j].Path]
	}
	doc := workspace.DryRunDocument{
		DryRun:           true,
		Source:           "local",
		SourceNote:       workspace.LocalSourceNote,
		Scope:            scope,
		StateFingerprint: workspace.WorkspaceFingerprint(w.Repos),
		RepoFingerprints: repoFPs,
		Plan:             ap,
		Repositories:     w.Repos,
		Skipped:          append([]string{}, w.Skipped...),
	}
	if asJSON {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(doc)
	}
	if err := Overview(l, out, w, verbose); err != nil {
		return err
	}
	fmt.Fprintln(out, l.T("plan.dry_run_header"))
	renderActionPlanItem(l, out, ap, "")
	return nil
}

// RenderPlan renders a read-only plan preview as JSON or human-readable text.
func RenderPlan(l i18n.Language, out io.Writer, w *workspace.Workspace, choices []workspace.Choice, scope workspace.PlanScope, verbose, asJSON bool) error {
	doc := workspace.BuildPlanDocument(w, choices, scope)
	if asJSON {
		return json.NewEncoder(out).Encode(doc)
	}
	if err := Overview(l, out, w, verbose); err != nil {
		return err
	}
	fmt.Fprintln(out, l.T("plan.header"))
	labelByAction := map[string]string{}
	for _, c := range choices {
		labelByAction[c.Action] = c.Label
	}
	for _, p := range doc.Plans {
		renderActionPlanItem(l, out, p, labelByAction[p.Action])
	}
	return nil
}

// Preview renders a whole-workspace read-only preview.
func Preview(l i18n.Language, out io.Writer, w *workspace.Workspace, choices []workspace.Choice, verbose, asJSON bool) error {
	return RenderPlan(l, out, w, choices, workspace.PlanScope{WholeWorkspace: true}, verbose, asJSON)
}
