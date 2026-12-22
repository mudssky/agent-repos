package ui

import (
	"encoding/json"
	"fmt"
	"io"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/mudssky/agent-repos/internal/config"
	"github.com/mudssky/agent-repos/internal/i18n"
	"github.com/mudssky/agent-repos/internal/workspace"
)

// DisplayOptions controls column layout, icon mode, sorting, theme, terminal width, and visibility of missing/clean/lazy repos.
type DisplayOptions struct {
	Columns       string
	Icons         string
	Theme         string
	Sort          string // "priority" (default) or "path"
	ShowMissing   string // "summary" (default), "all", or "hide"
	ShowClean     string // "all" (default), "summary", or "hide"
	Plain         bool
	ShowAll       bool
	ShowHint      bool
	ExplicitScope bool
	ForceColor    bool
	Width         int
}

const (
	showModeSummary = workspace.ShowModeSummary
	showModeAll     = workspace.ShowModeAll
	showModeHide    = workspace.ShowModeHide
)

func resolveShowMode(raw, fallback string) string {
	return workspace.ResolveShowMode(raw, fallback)
}

// SummaryRow holds one formatted repository row for overview and dashboard views.
type SummaryRow struct {
	Name   string
	Branch string
	State  string
	Repo   workspace.Repository
}

// Summary aggregates counts, noteworthy rows, clean count, snapshot differences, missing, lazy, deferred, and cached metadata.
type Summary struct {
	Title, Counts  string
	Rows           []SummaryRow
	CleanCount     int
	Missing        []string
	Pins           []string
	Lazy           []string
	Deferred       []string
	CachedCount    int
	OldestCacheAge time.Duration
}

// Summarize condenses workspace state for overview and TUI dashboard rendering,
// sorting noteworthy repositories by operational priority.
func Summarize(l i18n.Language, w *workspace.Workspace, filenames, upstreams bool) Summary {
	return SummarizeWithSort(l, w, filenames, upstreams, SortPriority)
}

const (
	colPath   = "path"
	colRemote = "remote"
	colSource = "source"
	colBranch = "branch"
	colStatus = "status"
	colDesc   = "desc"
)

type repoSummaryCounts struct {
	conflicts int
	staged    int
	changed   int
	ahead     int
	behind    int
}

func formatInspectProblemLabel(r workspace.Repository) string {
	if r.IsTimedOut() {
		if r.InspectStep != "" && r.InspectDurationMs > 0 {
			return fmt.Sprintf("scan timed out (%s, %s)", r.InspectStep, formatScanDuration(time.Duration(r.InspectDurationMs)*time.Millisecond))
		}
		if r.InspectError != "" {
			return r.InspectError
		}
		return "scan timed out"
	}
	if r.InspectError != "" {
		return "scan error (" + r.InspectError + ")"
	}
	return "scan incomplete"
}

func summarizeRepoParts(l i18n.Language, r workspace.Repository, filenames, upstreams bool, counts *repoSummaryCounts) []string {
	var state []string
	if r.HasInspectProblem() {
		return []string{formatInspectProblemLabel(r)}
	}
	if r.HasLinkProblem() {
		label := "link " + r.LinkStatus
		if r.LinkError != "" {
			label += " (" + r.LinkError + ")"
		}
		return []string{label}
	}
	if r.IsDirLink() {
		if r.Missing {
			return []string{l.T("common.missing")}
		}
		return nil
	}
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

// SummarizeWithSort condenses workspace state using the requested sort order ("priority" or "path"),
// collapsing non-lazy uncloned repositories into Summary.Missing by default.
func SummarizeWithSort(l i18n.Language, w *workspace.Workspace, filenames, upstreams bool, sortMode string) Summary {
	return SummarizeWithOptions(l, w, filenames, upstreams, sortMode, showModeSummary)
}

func recordSummaryCacheAge(r workspace.Repository, now time.Time, cachedCount *int, oldestCacheAge *time.Duration) {
	if !r.ScanCached {
		return
	}
	*cachedCount++
	if !r.ScanCachedAt.IsZero() {
		if age := max(0, now.Sub(r.ScanCachedAt)); age > *oldestCacheAge {
			*oldestCacheAge = age
		}
	}
}

// SummarizeWithOptions condenses workspace state while applying the requested missing-repo display mode
// ("summary", "all", or "hide").
func SummarizeWithOptions(l i18n.Language, w *workspace.Workspace, filenames, upstreams bool, sortMode, showMissing string) Summary {
	mode := resolveShowMode(showMissing, showModeSummary)
	var pins, missing, lazy, deferred []string
	var lines []SummaryRow
	var counts repoSummaryCounts
	cleanCount := 0
	cachedCount := 0
	var oldestCacheAge time.Duration
	now := time.Now()
	for _, r := range w.Repos {
		switch {
		case r.IsLazyUncloned():
			lazy = append(lazy, r.Path)
			continue
		case r.IsScanDeferred():
			deferred = append(deferred, r.Path)
			continue
		case r.Missing && mode != showModeAll:
			if mode == showModeSummary {
				missing = append(missing, r.Path)
			}
			continue
		}
		recordSummaryCacheAge(r, now, &cachedCount, &oldestCacheAge)
		state := summarizeRepoParts(l, r, filenames, upstreams, &counts)
		if r.PointerChanged {
			pins = append(pins, r.Path)
		}
		if len(state) == 0 {
			cleanCount++
			continue
		}
		if r.ScanCached {
			state = append(state, formatCachedAgeLabel(l, r.ScanCachedAt, now))
		}
		name := r.Path
		if name == "." {
			name = l.T("common.root")
		}
		lines = append(lines, SummaryRow{Name: name, Branch: r.Branch, State: strings.Join(state, " · "), Repo: r})
	}
	if sortMode == SortRecent {
		slices.SortStableFunc(lines, func(a, b SummaryRow) int {
			ta := workspace.RepoRecentActivity(a.Repo)
			tb := workspace.RepoRecentActivity(b.Repo)
			if !ta.Equal(tb) {
				if ta.After(tb) {
					return -1
				}
				return 1
			}
			return strings.Compare(a.Name, b.Name)
		})
	} else if sortMode != SortPath {
		SortSummaryRows(lines)
	}
	source := l.T("menu.source.local")
	if w.Refreshed {
		source = l.T("menu.source.refreshed")
	}
	return Summary{
		Title:          l.Tf("menu.summary.title", len(w.Repos), source),
		Counts:         l.Tf("menu.summary.counts", counts.conflicts, counts.staged, counts.changed, counts.ahead, counts.behind),
		Rows:           lines,
		CleanCount:     cleanCount,
		Missing:        missing,
		Pins:           pins,
		Lazy:           lazy,
		Deferred:       deferred,
		CachedCount:    cachedCount,
		OldestCacheAge: oldestCacheAge,
	}
}

func formatCachedAgeLabel(l i18n.Language, cachedAt, now time.Time) string {
	if cachedAt.IsZero() {
		return l.T("common.cached")
	}
	age := max(0, now.Sub(cachedAt)).Truncate(time.Second)
	if age < time.Second {
		return l.Tf("common.cached_age", "<1s")
	}
	return l.Tf("common.cached_age", age.String())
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
	if special, ok := formatSpecialRepoStatus(l, r); ok {
		return special
	}
	states := collectRepoStatusStates(l, r)
	if len(states) == 0 {
		states = append(states, l.T("common.clean"))
	}
	if r.ScanCached {
		states = append(states, formatCachedAgeLabel(l, r.ScanCachedAt, time.Now()))
	}
	if verbose && r.Upstream != "" {
		states = append(states, r.Upstream)
	}
	return strings.Join(states, ", ")
}

func formatSpecialRepoStatus(l i18n.Language, r workspace.Repository) (string, bool) {
	switch {
	case r.IsScanDeferred():
		return l.T("common.deferred"), true
	case r.HasInspectProblem():
		return formatInspectProblemLabel(r), true
	case r.HasLinkProblem():
		label := "link " + r.LinkStatus
		if r.LinkError != "" {
			label += ": " + r.LinkError
		}
		return label, true
	case r.IsDirLink():
		if r.Missing {
			return l.T("common.missing"), true
		}
		return l.T("common.dir"), true
	default:
		return "", false
	}
}

func collectRepoStatusStates(l i18n.Language, r workspace.Repository) []string {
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
	return states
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
		case colRemote:
			cells[i] = FormatRemoteCell(r, iconMode)
		case colSource:
			if r.IsDirLink() {
				cells[i] = "linked:dir"
			} else {
				cells[i] = r.Kind
			}
		case colBranch:
			cells[i] = r.Branch
		case colStatus:
			cells[i] = statusText
		case colDesc:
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

func tableTotalWidth(colWidths []int) int {
	if len(colWidths) == 0 {
		return 0
	}
	total := (len(colWidths) - 1) * 2
	for _, w := range colWidths {
		total += w
	}
	return total
}

func deleteTableColumn(cols []string, colWidths []int, rows []displayTableRow, colIdx int) ([]string, []int) {
	cols = slices.Delete(cols, colIdx, colIdx+1)
	colWidths = slices.Delete(colWidths, colIdx, colIdx+1)
	for i := range rows {
		if len(rows[i].cells) > colIdx {
			rows[i].cells = slices.Delete(rows[i].cells, colIdx, colIdx+1)
		}
	}
	return cols, colWidths
}

func columnMinWidth(col string, naturalWidth int) int {
	switch col {
	case colPath:
		return min(naturalWidth, 14)
	case colStatus:
		return min(naturalWidth, 12)
	case colBranch:
		return min(naturalWidth, 8)
	case colSource:
		return min(naturalWidth, 9)
	case colRemote:
		return min(naturalWidth, 6)
	case colDesc:
		return min(naturalWidth, 12)
	default:
		return min(naturalWidth, 10)
	}
}

func columnWeight(col string) int {
	switch col {
	case colPath:
		return 42
	case colStatus:
		return 38
	case colDesc:
		return 24
	case colBranch:
		return 16
	case colRemote:
		return 12
	case colSource:
		return 10
	default:
		return 10
	}
}

func minTableReadableWidth(cols []string, colWidths []int) int {
	if len(cols) == 0 {
		return 0
	}
	total := (len(cols) - 1) * 2
	for i, col := range cols {
		total += columnMinWidth(col, colWidths[i])
	}
	return total
}

func truncateTableColumn(cols []string, colWidths []int, rows []displayTableRow, colIdx, limit int) []int {
	if colIdx < 0 || colIdx >= len(cols) || limit <= 0 {
		return colWidths
	}
	col := cols[colIdx]
	newMax := 0
	for i := range rows {
		if len(rows[i].cells) <= colIdx {
			continue
		}
		if !rows[i].header && col == colPath {
			rows[i].cells[colIdx] = TruncatePathDisplay(rows[i].cells[colIdx], limit)
		} else {
			rows[i].cells[colIdx] = TruncateDisplay(rows[i].cells[colIdx], limit)
		}
		if w := lipgloss.Width(rows[i].cells[colIdx]); w > newMax {
			newMax = w
		}
	}
	colWidths[colIdx] = newMax
	return colWidths
}

func fitDescColumn(cols []string, colWidths []int, rows []displayTableRow, maxWidth int, autoDrop bool) ([]string, []int) {
	colIdx := slices.Index(cols, colDesc)
	if colIdx < 0 {
		return cols, colWidths
	}
	const minDescWidth = 12
	otherWidth := tableTotalWidth(colWidths) - colWidths[colIdx]
	avail := maxWidth - otherWidth
	if avail < minDescWidth && autoDrop {
		return deleteTableColumn(cols, colWidths, rows, colIdx)
	}
	if avail >= minDescWidth && colWidths[colIdx] > avail {
		colWidths = truncateTableColumn(cols, colWidths, rows, colIdx, avail)
	}
	return cols, colWidths
}

func dropSecondaryColumnsIfNarrow(cols []string, colWidths []int, rows []displayTableRow, maxWidth int) ([]string, []int) {
	dropOrder := []string{colDesc, colSource, colRemote, colBranch}
	for _, name := range dropOrder {
		if minTableReadableWidth(cols, colWidths) <= maxWidth {
			break
		}
		if idx := slices.Index(cols, name); idx >= 0 && len(cols) > 2 {
			cols, colWidths = deleteTableColumn(cols, colWidths, rows, idx)
		}
	}
	return cols, colWidths
}

func distributeRemainingBudget(cols []string, colWidths, targets []int, locked []bool, rem, weightSum int) {
	used := 0
	var active []int
	for i := range cols {
		if locked[i] {
			continue
		}
		active = append(active, i)
		alloc := min(colWidths[i], max(1, rem*columnWeight(cols[i])/weightSum))
		targets[i] = alloc
		used += alloc
	}
	slices.SortStableFunc(active, func(a, b int) int {
		return columnWeight(cols[b]) - columnWeight(cols[a])
	})
	for leftover := rem - used; leftover > 0; {
		progressed := false
		for _, idx := range active {
			if leftover == 0 {
				break
			}
			if targets[idx] < colWidths[idx] {
				targets[idx]++
				leftover--
				progressed = true
			}
		}
		if !progressed {
			break
		}
	}
	for overflow := used - rem; overflow > 0; {
		progressed := false
		for i := len(active) - 1; i >= 0 && overflow > 0; i-- {
			idx := active[i]
			if targets[idx] > 1 {
				targets[idx]--
				overflow--
				progressed = true
			}
		}
		if !progressed {
			break
		}
	}
}

func allocateColumnBudgets(cols []string, colWidths []int, maxWidth int) []int {
	n := len(cols)
	targets := make([]int, n)
	if n == 0 {
		return targets
	}
	budget := maxWidth - (n-1)*2
	if budget <= n {
		for i := range targets {
			targets[i] = 1
		}
		return targets
	}

	locked := make([]bool, n)
	rem := budget
	// Keep compact remote column intact when budget permits so header "REMOTE" is not awkwardly clipped.
	if remIdx := slices.Index(cols, colRemote); remIdx >= 0 && colWidths[remIdx] <= 6 && rem-colWidths[remIdx] >= (n-1)*4 {
		targets[remIdx] = colWidths[remIdx]
		locked[remIdx] = true
		rem -= colWidths[remIdx]
	}

	for {
		weightSum := 0
		for i, col := range cols {
			if !locked[i] {
				weightSum += columnWeight(col)
			}
		}
		if weightSum == 0 || rem <= 0 {
			break
		}
		lockedAny := false
		for i, col := range cols {
			if locked[i] {
				continue
			}
			share := max(1, rem*columnWeight(col)/weightSum)
			if colWidths[i] <= share {
				targets[i] = colWidths[i]
				locked[i] = true
				rem -= colWidths[i]
				lockedAny = true
			}
		}
		if !lockedAny {
			distributeRemainingBudget(cols, colWidths, targets, locked, rem, weightSum)
			break
		}
	}
	return targets
}

// fitTableToWidth adapts a rendered table to fit within maxWidth terminal cells.
// When autoCols is true, secondary columns are dropped progressively (desc -> source -> remote -> branch)
// before proportionally budgeting remaining columns so rows never wrap mid-cell on narrow terminals.
func fitTableToWidth(cols []string, colWidths []int, rows []displayTableRow, maxWidth int, autoCols bool) ([]string, []int) {
	if maxWidth <= 0 || len(cols) == 0 {
		return cols, colWidths
	}
	cols, colWidths = fitDescColumn(cols, colWidths, rows, maxWidth, autoCols)
	if tableTotalWidth(colWidths) <= maxWidth {
		return cols, colWidths
	}
	if autoCols {
		cols, colWidths = dropSecondaryColumnsIfNarrow(cols, colWidths, rows, maxWidth)
		if tableTotalWidth(colWidths) <= maxWidth {
			return cols, colWidths
		}
	}
	targets := allocateColumnBudgets(cols, colWidths, maxWidth)
	for i := range cols {
		if colWidths[i] > targets[i] {
			colWidths = truncateTableColumn(cols, colWidths, rows, i, targets[i])
		}
	}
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
	case colStatus:
		return pal.styleStatus(*row.repo, cell)
	default:
		if RepoPriority(*row.repo) >= priorityClean {
			return pal.dim.Render(cell)
		}
		return cell
	}
}

func clampOutputLine(line string, maxWidth int) string {
	if maxWidth > 0 && lipgloss.Width(line) > maxWidth {
		return ansi.Truncate(line, maxWidth, "…")
	}
	return line
}

func formatWrappedIndented(text string, maxWidth int, indent string, style func(string) string) string {
	if maxWidth <= 0 || lipgloss.Width(indent)+lipgloss.Width(text) <= maxWidth {
		return indent + style(text)
	}
	avail := max(1, maxWidth-lipgloss.Width(indent))
	wrapped := ansi.Wrap(text, avail, "")
	lines := strings.Split(wrapped, "\n")
	for i, ln := range lines {
		ln = strings.TrimSpace(ln)
		if lipgloss.Width(ln) > avail {
			ln = TruncateDisplay(ln, avail)
		}
		lines[i] = indent + style(ln)
	}
	return strings.Join(lines, "\n")
}

func writeStyledTable(out io.Writer, cols []string, colWidths []int, rows []displayTableRow, pal uiPalette, indent string, showHeaderRule bool, maxWidth int) error {
	totalWidth := tableTotalWidth(colWidths)
	ruleWidth := totalWidth
	if maxWidth > 0 {
		if avail := maxWidth - lipgloss.Width(indent); avail > 0 && ruleWidth > avail {
			ruleWidth = avail
		}
	}
	for _, row := range rows {
		if row.divider != "" {
			divLine := clampOutputLine(indent+pal.render(pal.dim, row.divider), maxWidth)
			if _, err := fmt.Fprintln(out, divLine); err != nil {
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
		if _, err := fmt.Fprintln(out, clampOutputLine(line.String(), maxWidth)); err != nil {
			return err
		}
		if row.header && showHeaderRule && ruleWidth > 0 {
			rule := indent + pal.render(pal.dim, strings.Repeat("─", ruleWidth))
			if _, err := fmt.Fprintln(out, clampOutputLine(rule, maxWidth)); err != nil {
				return err
			}
		}
	}
	return nil
}

type displayHiddenCounts struct {
	clean    int
	missing  int
	lazy     int
	deferred int
}

func shouldHideDisplayRepo(r workspace.Repository, showMissing, showClean string, hidden *displayHiddenCounts) bool {
	switch {
	case r.IsLazyUncloned():
		hidden.lazy++
		return true
	case r.IsScanDeferred():
		hidden.deferred++
		return true
	case r.Missing && showMissing != showModeAll:
		if showMissing == showModeSummary {
			hidden.missing++
		}
		return true
	case showClean != showModeAll && RepoPriority(r) == priorityClean:
		if showClean == showModeSummary {
			hidden.clean++
		}
		return true
	default:
		return false
	}
}

func filterDisplayRepos(repos []workspace.Repository, verbose bool, opts DisplayOptions) ([]workspace.Repository, displayHiddenCounts) {
	visible := make([]workspace.Repository, 0, len(repos))
	var hidden displayHiddenCounts
	expandAll := verbose || opts.ShowAll || opts.ExplicitScope
	showMissing := resolveShowMode(opts.ShowMissing, showModeSummary)
	showClean := resolveShowMode(opts.ShowClean, showModeAll)

	for _, r := range repos {
		if !expandAll && shouldHideDisplayRepo(r, showMissing, showClean, &hidden) {
			continue
		}
		visible = append(visible, r)
	}
	return visible, hidden
}

func sortVisibleDisplayRepos(visible []workspace.Repository, tree bool, sortMode string) ([]workspace.Repository, bool) {
	if tree {
		return visible, false
	}
	if sortMode == SortRecent {
		return workspace.SortReposByRecent(visible), false
	}
	if sortMode == SortPath {
		return visible, false
	}
	return SortReposByPriority(visible), true
}

// DisplayWithOptions renders the customizable repository status or tree table.
func DisplayWithOptions(l i18n.Language, out io.Writer, repos []workspace.Repository, tree, verbose bool, opts DisplayOptions) error {
	visible, hidden := filterDisplayRepos(repos, verbose, opts)
	if len(visible) == 0 && hidden.clean == 0 && hidden.missing == 0 && hidden.lazy == 0 && hidden.deferred == 0 {
		fmt.Fprintln(out, l.T("display.no_matches"))
		return nil
	}
	if len(visible) > 0 {
		visible, priorityMode := sortVisibleDisplayRepos(visible, tree, opts.Sort)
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
		if termW > 0 {
			cols, colWidths = fitTableToWidth(cols, colWidths, allRows, termW, autoCols)
		} else if descIdx := slices.Index(cols, colDesc); descIdx >= 0 && colWidths[descIdx] > 60 {
			colWidths = truncateTableColumn(cols, colWidths, allRows, descIdx, 60)
		}
		if err := writeStyledTable(out, cols, colWidths, allRows, pal, "", pal.enabled, termW); err != nil {
			return err
		}
	}
	if hidden.clean > 0 {
		fmt.Fprintf(out, l.T("display.hidden_clean"), hidden.clean)
	}
	if hidden.missing > 0 {
		fmt.Fprintf(out, l.T("display.hidden_missing"), hidden.missing)
	}
	if hidden.lazy > 0 {
		fmt.Fprintf(out, l.T("display.hidden_lazy"), hidden.lazy)
	}
	if hidden.deferred > 0 {
		fmt.Fprintf(out, l.T("display.hidden_deferred"), hidden.deferred)
	}
	return nil
}

// Overview prints the concise read-only workspace summary using default display options.
func Overview(l i18n.Language, out io.Writer, w *workspace.Workspace, verbose bool) error {
	return OverviewWithOptions(l, out, w, verbose, DisplayOptions{})
}

func renderOverviewTable(l i18n.Language, out io.Writer, rows []SummaryRow, showRemote, autoCols bool, iconMode string, pal uiPalette, termW int) error {
	cols := []string{colPath}
	if showRemote {
		cols = append(cols, colRemote)
	}
	cols = append(cols, colBranch, colStatus)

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
	if termW > 0 {
		effectiveW := max(1, termW-2)
		cols, colWidths = fitTableToWidth(cols, colWidths, tableRows, effectiveW, autoCols)
	}
	return writeStyledTable(out, cols, colWidths, tableRows, pal, "  ", true, termW)
}

func writeOverviewFooterNotes(l i18n.Language, out io.Writer, s Summary, skipped []string, verbose bool, pal uiPalette, termW int) {
	if len(s.Pins) > 0 {
		fmt.Fprintf(out, l.T("menu.overview.snapshots"), len(s.Pins))
		for _, pin := range s.Pins {
			if termW > 4 {
				pin = TruncatePathDisplay(pin, termW-4)
			}
			fmt.Fprintln(out, "    "+pin)
		}
	}
	writeOverviewCountLine(out, pal, l.Tf("menu.overview.missing", len(s.Missing)), s.Missing, verbose)
	writeOverviewCountLine(out, pal, l.Tf("menu.overview.lazy", len(s.Lazy)), s.Lazy, verbose)
	writeOverviewCountLine(out, pal, l.Tf("menu.overview.deferred", len(s.Deferred)), s.Deferred, verbose)
	if s.CachedCount > 0 {
		ageText := "<1s"
		if age := s.OldestCacheAge.Truncate(time.Second); age >= time.Second {
			ageText = age.String()
		}
		fmt.Fprintln(out, pal.render(pal.dim, l.Tf("menu.overview.cached", s.CachedCount, ageText)))
	}
	writeOverviewCountLine(out, pal, l.Tf("menu.overview.skipped", len(skipped)), skipped, verbose)
}

func writeOverviewCountLine(out io.Writer, pal uiPalette, label string, names []string, verbose bool) {
	if len(names) == 0 {
		return
	}
	fmt.Fprintf(out, "%s", pal.render(pal.dim, label))
	if verbose {
		fmt.Fprint(out, "  ", workspace.Names(names))
	}
	fmt.Fprintln(out)
}

// OverviewWithOptions prints the concise read-only workspace summary honoring column, sort, theme, and icon preferences.
func OverviewWithOptions(l i18n.Language, out io.Writer, w *workspace.Workspace, verbose bool, opts DisplayOptions) error {
	sortMode := opts.Sort
	if sortMode == "" {
		sortMode = SortPriority
	}
	showMissing := resolveShowMode(opts.ShowMissing, showModeSummary)
	if opts.ShowAll || opts.ExplicitScope {
		showMissing = showModeAll
	}
	s := SummarizeWithOptions(l, w, true, false, sortMode, showMissing)
	cols := ResolveColumns(opts.Columns, w.Repos)
	autoCols := strings.TrimSpace(opts.Columns) == "" || strings.TrimSpace(opts.Columns) == "auto"
	showRemote := hasColumn(cols, colRemote)
	iconMode := ResolveIconMode(opts.Icons, out, opts.Plain)
	pal := resolvePalette(out, opts.Theme, opts.Plain, opts.ForceColor)
	termW := opts.Width
	if termW <= 0 {
		termW = TerminalWidth(out)
	}

	titleLine := formatWrappedIndented(s.Title, termW, "", func(v string) string { return pal.render(pal.title, v) })
	countsLine := formatWrappedIndented(s.Counts, termW, "  ", func(v string) string { return pal.render(pal.dim, v) })
	fmt.Fprintf(out, "\n%s\n%s\n", titleLine, countsLine)
	if len(s.Rows) == 0 {
		if s.CleanCount > 0 {
			cleanLine := formatWrappedIndented(l.Tf("display.all_clean", s.CleanCount), termW, "  ", func(v string) string { return pal.render(pal.ok, v) })
			fmt.Fprintf(out, "\n%s\n", cleanLine)
		}
	} else {
		fmt.Fprintln(out)
		if err := renderOverviewTable(l, out, s.Rows, showRemote, autoCols, iconMode, pal, termW); err != nil {
			return err
		}
		if s.CleanCount > 0 {
			cleanLine := formatWrappedIndented(l.Tf("menu.overview.clean_count", s.CleanCount), termW, "  ", func(v string) string { return pal.render(pal.dim, v) })
			fmt.Fprintln(out, cleanLine)
		}
	}
	writeOverviewFooterNotes(l, out, s, w.Skipped, verbose, pal, termW)
	if opts.ShowHint && !opts.Plain {
		hintLine := formatWrappedIndented(l.T("menu.overview.hint"), termW, "", func(v string) string { return pal.render(pal.dim, v) })
		fmt.Fprintf(out, "\n%s\n", hintLine)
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

const actionInit = "init"

func renderActionPlanItem(l i18n.Language, out io.Writer, p workspace.ActionPlan, label string, listOpts workspace.ListRenderOptions) {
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
		if p.Action == actionInit && !listOpts.ShouldExpandMissing() {
			var initPaths []string
			for _, t := range p.Targets {
				initPaths = append(initPaths, t.Path)
			}
			workspace.RenderFoldedMissing(l, out, initPaths, listOpts)
		} else {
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
	var missingSkipped []string
	for _, sk := range p.Skipped {
		if sk.Reason == "missing checkout" {
			missingSkipped = append(missingSkipped, sk.Path)
		}
	}
	if len(missingSkipped) > 0 {
		workspace.RenderFoldedMissing(l, out, missingSkipped, listOpts)
	}
}

// RenderDryRun renders a read-only dry-run preview for sync, commit, or push using default display options.
func RenderDryRun(l i18n.Language, out io.Writer, w *workspace.Workspace, actionID string, scope workspace.PlanScope, verbose, asJSON bool) error {
	return RenderDryRunWithOptions(l, out, w, actionID, scope, verbose, asJSON, DisplayOptions{})
}

// RenderDryRunWithOptions renders a read-only dry-run preview for sync, commit, or push honoring dispOpts.
func RenderDryRunWithOptions(l i18n.Language, out io.Writer, w *workspace.Workspace, actionID string, scope workspace.PlanScope, verbose, asJSON bool, dispOpts DisplayOptions) error {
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
	if err := OverviewWithOptions(l, out, w, verbose, dispOpts); err != nil {
		return err
	}
	fmt.Fprintln(out, l.T("plan.dry_run_header"))
	listOpts := workspace.ListRenderOptions{
		Verbose:     verbose,
		ShowAll:     dispOpts.ShowAll,
		ShowMissing: dispOpts.ShowMissing,
	}
	renderActionPlanItem(l, out, ap, "", listOpts)
	return nil
}

// RenderPlan renders a read-only plan preview as JSON or human-readable text using default display options.
func RenderPlan(l i18n.Language, out io.Writer, w *workspace.Workspace, choices []workspace.Choice, scope workspace.PlanScope, verbose, asJSON bool) error {
	return RenderPlanWithOptions(l, out, w, choices, scope, verbose, asJSON, DisplayOptions{})
}

// RenderPlanWithOptions renders a read-only plan preview as JSON or human-readable text honoring dispOpts.
func RenderPlanWithOptions(l i18n.Language, out io.Writer, w *workspace.Workspace, choices []workspace.Choice, scope workspace.PlanScope, verbose, asJSON bool, dispOpts DisplayOptions) error {
	doc := workspace.BuildPlanDocument(w, choices, scope)
	if asJSON {
		return json.NewEncoder(out).Encode(doc)
	}
	if err := OverviewWithOptions(l, out, w, verbose, dispOpts); err != nil {
		return err
	}
	fmt.Fprintln(out, l.T("plan.header"))
	labelByAction := map[string]string{}
	for _, c := range choices {
		labelByAction[c.Action] = c.Label
	}
	listOpts := workspace.ListRenderOptions{
		Verbose:     verbose,
		ShowAll:     dispOpts.ShowAll,
		ShowMissing: dispOpts.ShowMissing,
	}
	for _, p := range doc.Plans {
		renderActionPlanItem(l, out, p, labelByAction[p.Action], listOpts)
	}
	return nil
}

// Preview renders a whole-workspace read-only preview.
func Preview(l i18n.Language, out io.Writer, w *workspace.Workspace, choices []workspace.Choice, verbose, asJSON bool) error {
	return RenderPlan(l, out, w, choices, workspace.PlanScope{WholeWorkspace: true}, verbose, asJSON)
}
