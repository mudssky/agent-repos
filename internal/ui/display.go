package ui

import (
	"encoding/json"
	"fmt"
	"io"
	"path"
	"slices"
	"strings"

	"github.com/charmbracelet/lipgloss"

	"github.com/mudssky/agent-repos/internal/config"
	"github.com/mudssky/agent-repos/internal/i18n"
	"github.com/mudssky/agent-repos/internal/workspace"
)

// DisplayOptions controls column layout, icon mode, sorting, theme, terminal width, and lazy-repo visibility.
type DisplayOptions struct {
	Columns       string
	Icons         string
	Theme         string
	Sort          string // "priority" (default) or "path"
	Plain         bool
	ShowAll       bool
	ShowHint      bool
	ExplicitScope bool
	ForceColor    bool
	Width         int
}

// SummaryRow holds one formatted repository row for overview and dashboard views.
type SummaryRow struct {
	Name   string
	Branch string
	State  string
	Repo   workspace.Repository
}

// Summary aggregates counts, noteworthy rows, clean count, snapshot differences, and lazy repositories.
type Summary struct {
	Title, Counts string
	Rows          []SummaryRow
	CleanCount    int
	Pins          []string
	Lazy          []string
}

// Summarize condenses workspace state for overview and TUI dashboard rendering,
// sorting noteworthy repositories by operational priority.
func Summarize(l i18n.Language, w *workspace.Workspace, filenames, upstreams bool) Summary {
	return SummarizeWithSort(l, w, filenames, upstreams, SortPriority)
}

const colPath = "path"

type repoSummaryCounts struct {
	conflicts int
	staged    int
	changed   int
	ahead     int
	behind    int
}

func summarizeRepoParts(l i18n.Language, r workspace.Repository, filenames, upstreams bool, counts *repoSummaryCounts) []string {
	var state []string
	if r.Missing {
		state = append(state, l.T("common.missing"))
	}
	if r.Conflicts > 0 {
		counts.conflicts += r.Conflicts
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
		counts.staged += len(r.StagedFiles)
		if filenames {
			state = append(state, l.T("common.prefix_staged")+workspace.Names(r.StagedFiles))
		} else {
			state = append(state, l.Tf("common.staged_count", len(r.StagedFiles)))
		}
	}
	if r.Changes > 0 {
		counts.changed++
		state = append(state, l.Tf("common.changed_count", r.Changes))
	}
	if filenames && len(r.UnstagedFiles) > 0 {
		state = append(state, l.T("common.prefix_unstaged")+workspace.Names(r.UnstagedFiles))
	}
	if filenames && len(r.UntrackedFiles) > 0 {
		state = append(state, l.T("common.prefix_untracked")+workspace.Names(r.UntrackedFiles))
	}
	state = appendSyncSummaryParts(l, r, upstreams, counts, state)
	return state
}

func appendSyncSummaryParts(l i18n.Language, r workspace.Repository, upstreams bool, counts *repoSummaryCounts, state []string) []string {
	if r.Ahead > 0 && r.Behind > 0 {
		state = append(state, l.T("common.diverged"))
	}
	if r.Ahead > 0 {
		counts.ahead++
		state = append(state, fmt.Sprintf("↑%d", r.Ahead))
	}
	if r.Behind > 0 {
		counts.behind++
		state = append(state, fmt.Sprintf("↓%d", r.Behind))
	}
	if r.Operation == "" && !r.Missing && !r.Staged && r.Changes == 0 && r.Conflicts == 0 {
		if reason := r.Blocker(); reason != "" && reason != "diverged history" {
			state = append(state, l.Reason(reason))
		}
	}
	if upstreams && r.Upstream != "" {
		state = append(state, r.Upstream)
	}
	return state
}

// SummarizeWithSort condenses workspace state using the requested sort order ("priority" or "path").
func SummarizeWithSort(l i18n.Language, w *workspace.Workspace, filenames, upstreams bool, sortMode string) Summary {
	var pins, lazy []string
	var lines []SummaryRow
	var counts repoSummaryCounts
	cleanCount := 0
	for _, r := range w.Repos {
		if r.IsLazyUncloned() {
			lazy = append(lazy, r.Path)
			continue
		}
		state := summarizeRepoParts(l, r, filenames, upstreams, &counts)
		if r.PointerChanged {
			pins = append(pins, r.Path)
		}
		if len(state) > 0 {
			name := r.Path
			if name == "." {
				name = l.T("common.root")
			}
			lines = append(lines, SummaryRow{Name: name, Branch: r.Branch, State: strings.Join(state, " · "), Repo: r})
		} else {
			cleanCount++
		}
	}
	if sortMode != SortPath {
		SortSummaryRows(lines)
	}
	source := l.T("menu.source.local")
	if w.Refreshed {
		source = l.T("menu.source.refreshed")
	}
	return Summary{
		Title:      l.Tf("menu.summary.title", len(w.Repos), source),
		Counts:     l.Tf("menu.summary.counts", counts.conflicts, counts.staged, counts.changed, counts.ahead, counts.behind),
		Rows:       lines,
		CleanCount: cleanCount,
		Pins:       pins,
		Lazy:       lazy,
	}
}

// Display renders the repository table using default display options.
func Display(l i18n.Language, out io.Writer, repos []workspace.Repository, tree, verbose bool) error {
	return DisplayWithOptions(l, out, repos, tree, verbose, DisplayOptions{})
}

type displayTableRow struct {
	cells   []string
	repo    *workspace.Repository
	divider string
	header  bool
}

func formatRepoStatusText(l i18n.Language, r workspace.Repository, verbose bool) string {
	var states []string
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
	return strings.Join(states, ", ")
}

func findCleanDivider(visible []workspace.Repository) (int, int) {
	dividerIdx := -1
	cleanCount := 0
	hasNoteworthy := false
	for i, r := range visible {
		p := RepoPriority(r)
		if p < priorityClean {
			hasNoteworthy = true
			continue
		}
		if p == priorityClean {
			if hasNoteworthy && dividerIdx < 0 {
				dividerIdx = i
			}
			cleanCount++
		}
	}
	return dividerIdx, cleanCount
}

func appendTreeDirRows(allRows []displayTableRow, rel string, colsLen int, printed map[string]bool) ([]displayTableRow, string) {
	var parts []string
	for component := range strings.SplitSeq(path.Dir(rel), "/") {
		if component == "." {
			continue
		}
		parts = append(parts, component)
		parent := strings.Join(parts, "/")
		if !printed[parent] {
			dirCells := make([]string, colsLen)
			dirCells[0] = strings.Repeat("  ", len(parts)) + component + "/"
			allRows = append(allRows, displayTableRow{cells: dirCells})
			printed[parent] = true
		}
	}
	printed[rel] = true
	return allRows, strings.Repeat("  ", len(parts)+1) + path.Base(rel)
}

func buildRepoCells(r workspace.Repository, name, statusText string, cols []string, iconMode string) []string {
	cells := make([]string, len(cols))
	for i, col := range cols {
		switch col {
		case colPath:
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
	return cells
}

func buildDisplayTableRows(l i18n.Language, visible []workspace.Repository, cols []string, iconMode string, tree, verbose, showCleanDivider bool) []displayTableRow {
	headers := make([]string, len(cols))
	for i, col := range cols {
		headers[i] = ColumnHeader(l, col)
	}
	allRows := make([]displayTableRow, 0, len(visible)+2)
	allRows = append(allRows, displayTableRow{cells: headers, header: true})

	cleanDividerIdx, cleanCount := -1, 0
	if showCleanDivider {
		cleanDividerIdx, cleanCount = findCleanDivider(visible)
	}

	printed := map[string]bool{}
	for idx, r := range visible {
		if idx == cleanDividerIdx && cleanCount > 0 {
			allRows = append(allRows, displayTableRow{divider: l.Tf("display.clean_divider", cleanCount)})
		}
		name := r.Path
		if tree && name != "." {
			allRows, name = appendTreeDirRows(allRows, name, len(cols), printed)
		}
		repoCopy := r
		statusText := formatRepoStatusText(l, r, verbose)
		allRows = append(allRows, displayTableRow{
			cells: buildRepoCells(r, name, statusText, cols, iconMode),
			repo:  &repoCopy,
		})
	}
	return allRows
}

func fitFlexibleColumn(cols []string, colWidths []int, allRows []displayTableRow, colName string, termW int, autoDrop bool, defaultPipeWidth int) ([]string, []int) {
	colIdx := slices.Index(cols, colName)
	if colIdx < 0 {
		return cols, colWidths
	}
	const minColWidth = 12
	limit := defaultPipeWidth
	dropCol := false
	if termW > 0 {
		otherWidth := 0
		otherCols := 0
		for i, w := range colWidths {
			if i == colIdx {
				continue
			}
			otherWidth += w
			otherCols++
		}
		if otherCols > 0 {
			otherWidth += otherCols * 2
		}
		avail := termW - otherWidth
		if avail < minColWidth && autoDrop {
			dropCol = true
		} else {
			limit = max(minColWidth, avail)
		}
	}
	if dropCol {
		cols = slices.Delete(cols, colIdx, colIdx+1)
		colWidths = slices.Delete(colWidths, colIdx, colIdx+1)
		for i := range allRows {
			if len(allRows[i].cells) > colIdx {
				allRows[i].cells = slices.Delete(allRows[i].cells, colIdx, colIdx+1)
			}
		}
		return cols, colWidths
	}
	newMax := 0
	for i := range allRows {
		if len(allRows[i].cells) <= colIdx {
			continue
		}
		allRows[i].cells[colIdx] = TruncateDisplay(allRows[i].cells[colIdx], limit)
		if w := lipgloss.Width(allRows[i].cells[colIdx]); w > newMax {
			newMax = w
		}
	}
	colWidths[colIdx] = newMax
	return cols, colWidths
}

func computeColWidths(cols []string, rows []displayTableRow) []int {
	colWidths := make([]int, len(cols))
	for _, row := range rows {
		for i, cell := range row.cells {
			if w := lipgloss.Width(cell); w > colWidths[i] {
				colWidths[i] = w
			}
		}
	}
	return colWidths
}

func styleTableCell(pal uiPalette, row displayTableRow, col, cell string) string {
	if !pal.enabled {
		return cell
	}
	if row.header {
		return pal.header.Render(cell)
	}
	if row.repo == nil {
		return pal.dim.Render(cell)
	}
	switch col {
	case colPath:
		return pal.stylePath(*row.repo, cell)
	case "status":
		return pal.styleStatus(*row.repo, cell)
	default:
		if RepoPriority(*row.repo) >= priorityClean {
			return pal.dim.Render(cell)
		}
		return cell
	}
}

func writeStyledTable(out io.Writer, cols []string, colWidths []int, rows []displayTableRow, pal uiPalette, indent string, showHeaderRule bool) error {
	totalWidth := 0
	for i, w := range colWidths {
		totalWidth += w
		if i > 0 {
			totalWidth += 2
		}
	}
	for _, row := range rows {
		if row.divider != "" {
			if _, err := fmt.Fprintln(out, indent+pal.render(pal.dim, row.divider)); err != nil {
				return err
			}
			continue
		}
		var line strings.Builder
		line.WriteString(indent)
		lastNonEmpty := len(cols) - 1
		for lastNonEmpty > 0 && row.cells[lastNonEmpty] == "" {
			lastNonEmpty--
		}
		for i := 0; i <= lastNonEmpty; i++ {
			cell := row.cells[i]
			line.WriteString(styleTableCell(pal, row, cols[i], cell))
			if i < lastNonEmpty {
				pad := max(0, colWidths[i]-lipgloss.Width(cell)) + 2
				line.WriteString(strings.Repeat(" ", pad))
			}
		}
		if _, err := fmt.Fprintln(out, line.String()); err != nil {
			return err
		}
		if row.header && showHeaderRule && totalWidth > 0 {
			rule := indent + pal.render(pal.dim, strings.Repeat("─", totalWidth))
			if _, err := fmt.Fprintln(out, rule); err != nil {
				return err
			}
		}
	}
	return nil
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
		priorityMode := !tree && opts.Sort != SortPath
		if priorityMode {
			visible = SortReposByPriority(visible)
		}
		cols := ResolveColumns(opts.Columns, visible)
		iconMode := ResolveIconMode(opts.Icons, out, opts.Plain)
		autoCols := strings.TrimSpace(opts.Columns) == "" || strings.TrimSpace(opts.Columns) == "auto"
		pal := resolvePalette(out, opts.Theme, opts.Plain, opts.ForceColor)

		allRows := buildDisplayTableRows(l, visible, cols, iconMode, tree, verbose, priorityMode)
		colWidths := computeColWidths(cols, allRows)
		termW := opts.Width
		if termW <= 0 {
			termW = TerminalWidth(out)
		}
		cols, colWidths = fitFlexibleColumn(cols, colWidths, allRows, "desc", termW, autoCols, 60)
		if err := writeStyledTable(out, cols, colWidths, allRows, pal, "", pal.enabled); err != nil {
			return err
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

func renderOverviewTable(l i18n.Language, out io.Writer, rows []SummaryRow, showRemote bool, iconMode string, pal uiPalette, termW int) error {
	cols := []string{colPath}
	if showRemote {
		cols = append(cols, "remote")
	}
	cols = append(cols, "branch", "status")

	headers := make([]string, len(cols))
	for i, col := range cols {
		headers[i] = ColumnHeader(l, col)
	}
	tableRows := make([]displayTableRow, 0, len(rows)+1)
	tableRows = append(tableRows, displayTableRow{cells: headers, header: true})
	for _, row := range rows {
		repoCopy := row.Repo
		cells := make([]string, 0, len(cols))
		cells = append(cells, row.Name)
		if showRemote {
			cells = append(cells, FormatRemoteCell(row.Repo, iconMode))
		}
		cells = append(cells, row.Branch, row.State)
		tableRows = append(tableRows, displayTableRow{cells: cells, repo: &repoCopy})
	}
	colWidths := computeColWidths(cols, tableRows)
	effectiveW := termW
	if effectiveW > 2 {
		effectiveW -= 2
	}
	if effectiveW > 0 {
		cols, colWidths = fitFlexibleColumn(cols, colWidths, tableRows, "status", effectiveW, false, 120)
	}
	return writeStyledTable(out, cols, colWidths, tableRows, pal, "  ", true)
}

// OverviewWithOptions prints the concise read-only workspace summary honoring column, sort, theme, and icon preferences.
func OverviewWithOptions(l i18n.Language, out io.Writer, w *workspace.Workspace, verbose bool, opts DisplayOptions) error {
	sortMode := opts.Sort
	if sortMode == "" {
		sortMode = SortPriority
	}
	s := SummarizeWithSort(l, w, true, false, sortMode)
	cols := ResolveColumns(opts.Columns, w.Repos)
	showRemote := hasColumn(cols, "remote")
	iconMode := ResolveIconMode(opts.Icons, out, opts.Plain)
	pal := resolvePalette(out, opts.Theme, opts.Plain, opts.ForceColor)
	termW := opts.Width
	if termW <= 0 {
		termW = TerminalWidth(out)
	}

	fmt.Fprintf(out, "\n%s\n  %s\n", pal.render(pal.title, s.Title), pal.render(pal.dim, s.Counts))
	if len(s.Rows) == 0 {
		if s.CleanCount > 0 {
			fmt.Fprintf(out, "\n  %s\n", pal.render(pal.ok, l.Tf("display.all_clean", s.CleanCount)))
		}
	} else {
		fmt.Fprintln(out)
		if err := renderOverviewTable(l, out, s.Rows, showRemote, iconMode, pal, termW); err != nil {
			return err
		}
		if s.CleanCount > 0 {
			fmt.Fprintf(out, "  %s\n", pal.render(pal.dim, l.Tf("menu.overview.clean_count", s.CleanCount)))
		}
	}
	pins := s.Pins
	if len(pins) > 0 {
		fmt.Fprintf(out, l.T("menu.overview.snapshots"), len(pins))
		for _, pin := range pins {
			fmt.Fprintln(out, "    "+pin)
		}
	}
	if len(s.Lazy) > 0 {
		fmt.Fprintf(out, "%s", pal.render(pal.dim, l.Tf("menu.overview.lazy", len(s.Lazy))))
		if verbose {
			fmt.Fprint(out, "  ", workspace.Names(s.Lazy))
		}
		fmt.Fprintln(out)
	}
	if len(w.Skipped) > 0 {
		fmt.Fprintf(out, "%s", pal.render(pal.dim, l.Tf("menu.overview.skipped", len(w.Skipped))))
		if verbose {
			fmt.Fprint(out, "  ", workspace.Names(w.Skipped))
		}
		fmt.Fprintln(out)
	}
	if opts.ShowHint && !opts.Plain {
		fmt.Fprintf(out, "\n%s\n", pal.render(pal.dim, l.T("menu.overview.hint")))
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
