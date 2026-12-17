package ui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/spinner"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/mattn/go-isatty"
	"github.com/spf13/cobra"

	"github.com/mudssky/agent-repos/internal/config"
	"github.com/mudssky/agent-repos/internal/gitx"
	"github.com/mudssky/agent-repos/internal/i18n"
	"github.com/mudssky/agent-repos/internal/manifest"
	"github.com/mudssky/agent-repos/internal/ops"
	"github.com/mudssky/agent-repos/internal/workspace"
)

// Dashboard implements the Bubble Tea interactive menu model.
type Dashboard struct {
	Cmd                           *cobra.Command
	Setting, Option               int
	NoFetch                       bool
	cancel                        context.CancelFunc
	spin                          spinner.Model
	scanTracker                   *ScanProgressTracker
	ScanConcurrency               int
	ScanTimeout                   time.Duration
	Notice, Problem               string
	Root                          string
	W                             *workspace.Workspace
	L                             i18n.Language
	Prefs                         map[string]string
	Verbose                       bool
	Choices                       []workspace.Choice
	Width, Height, Cursor, Scroll int
	RepoCursor, RepoScroll        int
	RepoQuery                     string
	RepoDirtyOnly                 bool
	RepoExpanded                  bool
	repoFilter                    textinput.Model
	filtering                     bool
	Page, Action                  string
	field                         textinput.Model
	Delivery                      workspace.Delivery
	Err                           error
}

type scanTickMsg time.Time

type scanResultMsg struct {
	w   *workspace.Workspace
	err error
}

func scanProgressTick() tea.Cmd {
	return tea.Tick(defaultScanRefreshInterval, func(t time.Time) tea.Msg {
		return scanTickMsg(t)
	})
}

const (
	pageScan = "scan"
	keyEsc   = "esc"
)

// StartScan starts a cancellable background workspace discovery with live progress tracking.
func (m *Dashboard) StartScan() tea.Cmd {
	m.Page = pageScan
	m.scanTracker = NewScanProgressTracker()
	m.spin = spinner.New()
	parentCtx := context.Background()
	if m.Cmd != nil && m.Cmd.Context() != nil {
		parentCtx = m.Cmd.Context()
	}
	ctx, cancel := context.WithCancel(parentCtx)
	m.cancel = cancel
	root := m.Root
	tracker := m.scanTracker
	cfg := workspace.DiscoverConfig{
		Concurrency: m.ScanConcurrency,
		Timeout:     m.ScanTimeout,
		Observer:    tracker.Observe,
	}
	return tea.Batch(m.spin.Tick, scanProgressTick(), func() tea.Msg {
		defer cancel()
		w, err := workspace.DiscoverWithConfig(ctx, root, cfg)
		return scanResultMsg{w: w, err: err}
	})
}

// Init starts asynchronous workspace scanning when opened in scan mode, or remote refresh when enabled.
func (m *Dashboard) Init() tea.Cmd {
	if m.Page == pageScan {
		return m.StartScan()
	}
	if !m.NoFetch && m.Prefs["sync.fetchOnStart"] == "true" && (m.W == nil || len(m.W.IncompleteRepos()) == 0) {
		return m.StartRefresh()
	}
	return nil
}

func (m *Dashboard) appearance(name string) string {
	if m.Cmd != nil {
		if v, _ := m.Cmd.Flags().GetString(name); v != "" {
			return v
		}
	}
	return m.Prefs["ui."+name]
}

type refreshResult struct {
	w                 *workspace.Workspace
	fetchErr, scanErr error
}
type updateTag string

// StartRefresh starts a cancellable background fetch across refreshable repositories,
// or re-runs a local workspace scan when the current view has incomplete/timed-out entries.
func (m *Dashboard) StartRefresh() tea.Cmd {
	if m.W == nil || len(m.W.IncompleteRepos()) > 0 {
		return m.StartScan()
	}
	if !slices.ContainsFunc(m.W.Repos, workspace.CanRefresh) {
		return nil
	}
	m.Page = "refresh"
	ctx, cancel := context.WithCancel(context.Background())
	m.cancel = cancel
	m.spin = spinner.New()
	repos, root := m.W.Repos, m.Root
	concurrency, timeout := m.ScanConcurrency, m.ScanTimeout
	return tea.Batch(m.spin.Tick, func() tea.Msg {
		defer cancel()
		err := workspace.RefreshContext(ctx, repos)
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		// A failed or cancelled batch can still have updated some tracking refs.
		next, scanErr := workspace.DiscoverWithConfig(context.WithoutCancel(ctx), root, workspace.DiscoverConfig{
			Concurrency: concurrency,
			Timeout:     timeout,
		})
		if scanErr == nil && next != nil {
			next.Repos = workspace.FilterOperationalRepos(next.Repos)
		}
		return refreshResult{next, err, scanErr}
	})
}

func (m *Dashboard) resetChoices() tea.Cmd {
	m.Cursor, m.Scroll, m.Page = 0, 0, ""
	m.Choices, m.Err = workspace.Recommend(m.L, m.Root, m.W, true)
	if m.Err != nil {
		return tea.Quit
	}
	return nil
}

func (m *Dashboard) edit(page string) tea.Cmd {
	m.Page = page
	m.field = textinput.New()
	m.field.Width = max(1, m.Width-5)
	return m.field.Focus()
}

func (m *Dashboard) choose() tea.Cmd {
	action := m.Choices[m.Cursor].Action
	switch m.Page {
	case "note":
		m.Delivery.Note = strings.TrimSpace(m.field.Value())
	case "title":
		m.Delivery.Message = strings.TrimSpace(m.field.Value())
		if m.Delivery.Message == "" {
			if m.Delivery.Agent == nil {
				return nil
			}
			return m.edit("note")
		}
		m.Delivery.Agent = nil
	case "":
		if action == "refresh" {
			return m.StartRefresh()
		}
		m.Delivery = workspace.Delivery{
			PushOnly:  action == "push" || action == "sync-push",
			Push:      strings.HasSuffix(action, "push"),
			Snapshot:  action == "snapshot",
			SyncFirst: strings.HasPrefix(action, "sync-"),
		}
		switch {
		case action == "prompt" || action == "resolve":
			return m.edit("note")
		case m.Delivery.PushOnly:
			m.Page = "confirm"
			return nil
		case strings.Contains(action, "commit") || m.Delivery.Snapshot:
			a, err := config.LoadAgent(m.Root, "commit")
			if err != nil {
				m.Err = err
				return tea.Quit
			}
			if len(a.Args) > 0 {
				m.Delivery.Agent = &a
			}
			return m.edit("title")
		}
	}
	// Only a confirmed selection is dispatched after terminal restoration.
	m.Action = action
	return tea.Quit
}

// Update handles Bubble Tea messages for navigation, refresh, settings, and input forms.
func (m *Dashboard) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch v := msg.(type) {
	case updateTag:
		m.Notice = string(v)
	case spinner.TickMsg:
		if m.Page == "refresh" || m.Page == pageScan {
			var cmd tea.Cmd
			m.spin, cmd = m.spin.Update(v)
			return m, cmd
		}
	case scanTickMsg:
		if m.Page == pageScan {
			return m, scanProgressTick()
		}
	case scanResultMsg:
		m.cancel = nil
		if v.err != nil {
			m.Err = v.err
			return m, tea.Quit
		}
		opW := *v.w
		opW.Repos = workspace.FilterOperationalRepos(v.w.Repos)
		m.W = &opW
		if cmd := m.resetChoices(); cmd != nil {
			return m, cmd
		}
		if !m.NoFetch && m.Prefs["sync.fetchOnStart"] == "true" && len(m.W.IncompleteRepos()) == 0 {
			cmd := m.StartRefresh()
			return m, cmd
		}
		return m, nil
	case refreshResult:
		m.cancel = nil
		if v.scanErr != nil {
			m.Err = v.scanErr
			return m, tea.Quit
		}
		m.W = v.w
		m.W.Refreshed = v.fetchErr == nil
		if cmd := m.resetChoices(); cmd != nil {
			return m, cmd
		}
		if v.fetchErr != nil {
			m.Page = "problem"
			m.Problem = m.L.T("dashboard.refresh_failed") + "\n" + v.fetchErr.Error()
			if errors.Is(v.fetchErr, context.Canceled) {
				m.Problem = m.L.T("dashboard.refresh_cancelled")
			}
		} else if !m.NoFetch {
			return m, func() tea.Msg { return updateTag(ops.UpdateNotice()) }
		}
	case tea.WindowSizeMsg:
		m.Width, m.Height = v.Width, v.Height
		m.field.Width = max(1, m.Width-5)
		m.repoFilter.Width = max(1, m.Width-12)
	case tea.KeyMsg:
		key := v.String()
		if key == "ctrl+c" {
			if m.cancel != nil {
				m.cancel()
			}
			if m.Page == pageScan {
				m.Err = context.Canceled
			}
			return m, tea.Quit
		}
		if m.Page == pageScan {
			if key == keyEsc || key == "q" {
				if m.cancel != nil {
					m.cancel()
				}
				m.Err = context.Canceled
				return m, tea.Quit
			}
			return m, nil
		}
		if m.Page == "refresh" {
			if key == keyEsc {
				m.cancel()
			}
			return m, nil
		}
		if m.Page == "repos" {
			return m, m.repoBrowserKey(msg, key)
		}
		if key == "esc" {
			if m.Page != "" {
				m.Page = ""
				return m, nil
			}
			return m, tea.Quit
		}
		switch m.Page {
		case "help", "problem":
			if key == "enter" || key == "?" || key == "q" {
				m.Page = ""
			}
			return m, nil
		case "settings":
			return m, m.settingKey(key)
		}
		if key == "enter" {
			return m, m.choose()
		}
		if m.Page == "" {
			switch key {
			case "?":
				m.Page = "help"
			case "s":
				m.Page = "settings"
				m.SelectSetting(0)
			case "tab", "b":
				m.openRepoBrowser()
				return m, nil
			case "r":
				return m, m.StartRefresh()
			case "q":
				return m, tea.Quit
			case "down", "j":
				m.Cursor = (m.Cursor + 1) % len(m.Choices)
			case "up", "k":
				m.Cursor = (m.Cursor + len(m.Choices) - 1) % len(m.Choices)
			case "pgdown":
				m.Scroll++
			case "pgup":
				m.Scroll = max(0, m.Scroll-1)
			case "d":
				m.Action = "details"
				return m, tea.Quit
			case "1", "2", "3", "4", "5", "6", "7", "8", "9":
				idx := int(key[0] - '1')
				if idx < len(m.Choices) {
					m.Cursor = idx
					cmd := m.choose()
					return m, cmd
				}
			}
		}
	}
	if m.Page == "title" || m.Page == "note" {
		var cmd tea.Cmd
		m.field, cmd = m.field.Update(msg)
		return m, cmd
	}
	return m, nil
}

func (m *Dashboard) palette() uiPalette {
	return resolvePalette(os.Stdout, m.appearance("theme"), false, false)
}

func (m *Dashboard) accent(s string) string {
	return m.palette().render(m.palette().title, s)
}

// View renders the current TUI screen.
func (m *Dashboard) View() string {
	l := m.L
	width := max(1, m.Width-1)
	fit := func(s string) string { return ansi.Truncate(s, width, "…") }
	wrap := func(s string) string { return ansi.Hardwrap(s, width, false) }
	switch m.Page {
	case "help":
		return wrap(l.T("dashboard.help"))
	case "settings":
		return wrap(m.SettingsView())
	case "repos":
		return m.ReposView()
	case pageScan:
		line := l.T("dashboard.refreshing")
		if m.scanTracker != nil {
			line = FormatScanProgressLine(m.scanTracker.Snapshot(time.Now()))
		}
		return m.spin.View() + " " + fit(line) + "\n\n" + m.palette().render(m.palette().dim, fit(l.T("dashboard.scanning_hint")))
	case "refresh":
		return m.spin.View() + " " + wrap(l.T("dashboard.refreshing"))
	case "problem":
		return wrap(m.Problem + "\n\n" + l.T("dashboard.esc_return"))
	}
	current := m.Choices[m.Cursor]
	if m.Page != "" {
		prompt := l.T("dashboard.confirm_push")
		switch m.Page {
		case "title":
			prompt = l.T("dashboard.commit_required")
			if m.Delivery.Agent != nil {
				prompt = l.Tf("dashboard.commit_optional", m.Delivery.Agent.Label)
			}
		case "note":
			prompt = l.T("dashboard.note_prompt")
		}
		view := m.accent(wrap(current.Label)) + "\n\n" + wrap(prompt)
		if m.Page != "confirm" {
			view += "\n" + m.field.View() + "\n" + fit(l.T("dashboard.enter_confirm_esc"))
		}
		return view
	}
	s := Summarize(l, m.W, m.Verbose, m.Verbose)
	compact := m.appearance("style") == "compact"
	cols := ResolveColumns(m.Prefs["ui.columns"], m.W.Repos)
	showRemote := hasColumn(cols, "remote")
	showBranch := hasColumn(cols, "branch")
	showStatus := hasColumn(cols, "status")
	showDesc := hasColumn(cols, "desc")
	iconMode := ResolveIconMode(m.Prefs["ui.icons"], os.Stdout, false)
	pal := m.palette()
	title := filepath.Base(m.Root) + "  /  " + s.Title
	rows := renderDashboardRepoRows(l, s, m.W.Skipped, width, compact, m.Verbose, showRemote, showBranch, showStatus, showDesc, iconMode, pal)
	top := []string{m.accent(fit(title)), pal.render(pal.dim, ansi.Wrap(s.Counts, width, ""))}
	if incomplete := m.W.IncompleteRepos(); len(incomplete) > 0 {
		top = append(top, pal.render(pal.danger, fit(l.Tf("dashboard.partial_scan_banner", len(incomplete)))))
	}
	footer := l.T("dashboard.footer")
	if m.Notice != "" {
		footer = m.Notice + " → agent-repos update  ·  " + footer
	}
	count := len(m.Choices)
	heading := l.Tf("dashboard.actions_heading", m.Cursor+1, count)
	if m.Cursor == 0 {
		heading += l.T("dashboard.recommended_badge")
	}
	selected := wrap("› " + formatChoiceLabel(m.Cursor, current.Label))
	space := m.Height - lipgloss.Height(top[1]) - lipgloss.Height(selected) - 4
	limit := max(0, min(len(rows), space-min(count-1, 4)))
	if limit > 0 {
		start := min(m.Scroll, len(rows)-limit)
		for _, row := range rows[start : start+limit] {
			top = append(top, fit(row))
		}
		if limit < len(rows) {
			heading += fmt.Sprintf("   Pg↑↓ %d/%d", start+limit, len(rows))
		}
	}
	if !compact && space > limit+count {
		top = append(top, "")
		space--
	}
	if !compact {
		heading += "  " + strings.Repeat("─", max(0, min(74, width)-lipgloss.Width(heading)-2))
	}
	top = append(top, m.accent(fit(heading)))
	size := max(1, min(count, space-limit+1))
	first := min(max(0, m.Cursor-size/2), count-size)
	for i := first; i < first+size; i++ {
		label := formatChoiceLabel(i, m.Choices[i].Label)
		if i == m.Cursor {
			top = append(top, m.accent(selected))
		} else {
			top = append(top, fit("  "+label))
		}
	}
	return strings.Join(append(top, pal.render(pal.dim, fit(footer))), "\n")
}

func formatChoiceLabel(idx int, label string) string {
	if idx >= 0 && idx < 9 {
		return fmt.Sprintf("%d. %s", idx+1, label)
	}
	return label
}

func renderDashboardSummaryTable(
	l i18n.Language,
	summaryRows []SummaryRow,
	width int,
	showRemote, showBranch, showStatus, showDesc bool,
	iconMode string,
	pal uiPalette,
) []string {
	hPath, hRem, hBr, hSt, hDesc := ColumnHeader(l, colPath), ColumnHeader(l, "remote"), ColumnHeader(l, "branch"), ColumnHeader(l, "status"), ColumnHeader(l, "desc")
	paths, remotes, branches := lipgloss.Width(hPath), lipgloss.Width(hRem), lipgloss.Width(hBr)
	remoteCells := make([]string, len(summaryRows))
	for i, row := range summaryRows {
		paths = max(paths, lipgloss.Width(row.Name))
		branches = max(branches, lipgloss.Width(row.Branch))
		if showRemote {
			cell := FormatRemoteCell(row.Repo, iconMode)
			remoteCells[i] = cell
			remotes = max(remotes, lipgloss.Width(cell))
		}
	}
	pathW := min(paths, width*2/5)
	remW := min(remotes, 8)
	brW := min(branches, width/5)
	column := func(value string, size int) string {
		value = ansi.Truncate(value, size, "…")
		return value + strings.Repeat(" ", max(0, size-lipgloss.Width(value)))
	}

	headerLine := "  " + column(hPath, pathW)
	if showRemote && width >= 40 {
		headerLine += "  " + column(hRem, remW)
	}
	if showBranch && width >= 48 {
		headerLine += "  " + column(hBr, brW)
	}
	if showStatus {
		headerLine += "  " + hSt
	}
	if showDesc && width >= 72 {
		headerLine += "  " + hDesc
	}
	rows := make([]string, 0, len(summaryRows)+1)
	rows = append(rows, pal.render(pal.header, headerLine))
	for i, row := range summaryRows {
		line := "  " + pal.stylePath(row.Repo, column(row.Name, pathW))
		if showRemote && width >= 40 {
			line += "  " + column(remoteCells[i], remW)
		}
		if showBranch && width >= 48 {
			line += "  " + column(row.Branch, brW)
		}
		if showStatus {
			line += "  " + pal.styleStatus(row.Repo, row.State)
		}
		line = appendDashboardDesc(line, row.Repo.Desc, width, showDesc, pal)
		rows = append(rows, line)
	}
	return rows
}

func appendDashboardDesc(line, rawDesc string, width int, showDesc bool, pal uiPalette) string {
	if !showDesc {
		return line
	}
	desc := SingleLineDesc(rawDesc)
	if desc == "" {
		return line
	}
	avail := width - lipgloss.Width(line) - 2
	if avail < 12 {
		return line
	}
	return line + "  " + pal.render(pal.dim, TruncateDisplay(desc, avail))
}

func renderDashboardRepoRows(
	l i18n.Language,
	s Summary,
	skipped []string,
	width int,
	compact, verbose, showRemote, showBranch, showStatus, showDesc bool,
	iconMode string,
	pal uiPalette,
) []string {
	var rows []string
	if !compact || verbose {
		switch {
		case len(s.Rows) > 0:
			rows = append(rows, renderDashboardSummaryTable(l, s.Rows, width, showRemote, showBranch, showStatus, showDesc, iconMode, pal)...)
		case s.CleanCount > 0:
			rows = append(rows, "  "+pal.render(pal.ok, l.Tf("display.all_clean", s.CleanCount)))
		}
	}
	if len(s.Pins) > 0 {
		row := l.Tf("dashboard.snapshots_differ", len(s.Pins))
		if !compact || verbose {
			row += "   " + strings.Join(s.Pins, " · ")
		}
		rows = append(rows, row)
	}
	if len(s.Lazy) > 0 {
		row := l.Tf("dashboard.lazy_uncloned", len(s.Lazy))
		if verbose {
			row += "   " + strings.Join(s.Lazy, " · ")
		}
		rows = append(rows, pal.render(pal.dim, row))
	}
	if len(skipped) > 0 {
		row := l.Tf("dashboard.skipped_update_none", len(skipped))
		if verbose {
			row += "   " + strings.Join(skipped, " · ")
		}
		rows = append(rows, pal.render(pal.dim, row))
	}
	return rows
}

func (m *Dashboard) openRepoBrowser() {
	m.Page = "repos"
	m.filtering = false
	if m.repoFilter.Width <= 0 {
		m.repoFilter = textinput.New()
		m.repoFilter.Width = max(1, m.Width-12)
	}
	repos := m.FilteredRepos()
	if m.RepoCursor >= len(repos) {
		m.RepoCursor = max(0, len(repos)-1)
	}
}

// FilteredRepos returns workspace repositories ordered by priority and matching the
// active browser dirty-only toggle and search query across path, description, tags, remote, branch, and kind.
func (m *Dashboard) FilteredRepos() []workspace.Repository {
	if m.W == nil {
		return nil
	}
	ordered := SortReposByPriority(m.W.Repos)
	q := strings.ToLower(strings.TrimSpace(m.RepoQuery))
	var out []workspace.Repository
	for _, r := range ordered {
		if m.RepoDirtyOnly && !IsNoteworthyRepo(r) {
			continue
		}
		if q != "" && !repoMatchesBrowserQuery(r, q) {
			continue
		}
		out = append(out, r)
	}
	return out
}

func repoMatchesBrowserQuery(r workspace.Repository, q string) bool {
	if strings.Contains(strings.ToLower(r.Path), q) ||
		strings.Contains(strings.ToLower(r.Desc), q) ||
		strings.Contains(strings.ToLower(r.Remote), q) ||
		strings.Contains(strings.ToLower(r.Branch), q) ||
		strings.Contains(strings.ToLower(r.Kind), q) {
		return true
	}
	for _, tag := range r.Tags {
		if strings.Contains(strings.ToLower(tag), q) {
			return true
		}
	}
	return false
}

func (m *Dashboard) repoBrowserKey(msg tea.Msg, key string) tea.Cmd {
	if m.filtering {
		switch key {
		case "enter":
			m.filtering = false
			m.repoFilter.Blur()
			return nil
		case "esc":
			m.filtering = false
			m.RepoQuery = ""
			m.repoFilter.SetValue("")
			m.repoFilter.Blur()
			m.RepoCursor, m.RepoScroll = 0, 0
			return nil
		default:
			var cmd tea.Cmd
			m.repoFilter, cmd = m.repoFilter.Update(msg)
			m.RepoQuery = strings.TrimSpace(m.repoFilter.Value())
			m.RepoCursor, m.RepoScroll = 0, 0
			return cmd
		}
	}
	repos := m.FilteredRepos()
	switch key {
	case "tab", "b":
		m.Page = ""
		return nil
	case "esc":
		if m.RepoQuery != "" {
			m.RepoQuery = ""
			m.repoFilter.SetValue("")
			m.RepoCursor, m.RepoScroll = 0, 0
			return nil
		}
		if m.RepoDirtyOnly {
			m.RepoDirtyOnly = false
			m.RepoCursor, m.RepoScroll = 0, 0
			return nil
		}
		m.Page = ""
		return nil
	case "d":
		m.RepoDirtyOnly = !m.RepoDirtyOnly
		m.RepoCursor, m.RepoScroll = 0, 0
		return nil
	case "enter":
		if len(repos) > 0 {
			m.RepoExpanded = !m.RepoExpanded
		}
		return nil
	case "/":
		m.filtering = true
		m.repoFilter.Width = max(1, m.Width-12)
		m.repoFilter.SetValue(m.RepoQuery)
		return m.repoFilter.Focus()
	case "r":
		return m.StartRefresh()
	case "q":
		return tea.Quit
	case "down", "j":
		if len(repos) > 0 {
			m.RepoCursor = (m.RepoCursor + 1) % len(repos)
		}
	case "up", "k":
		if len(repos) > 0 {
			m.RepoCursor = (m.RepoCursor + len(repos) - 1) % len(repos)
		}
	case "pgdown":
		if len(repos) > 0 {
			m.RepoCursor = min(len(repos)-1, m.RepoCursor+5)
		}
	case "pgup":
		if len(repos) > 0 {
			m.RepoCursor = max(0, m.RepoCursor-5)
		}
	}
	return nil
}

func repoBriefState(l i18n.Language, r workspace.Repository) string {
	var parts []string
	if r.IsLazyUncloned() {
		parts = append(parts, l.T("common.lazy"))
	} else if r.Missing {
		parts = append(parts, l.T("common.missing"))
	}
	if r.Conflicts > 0 {
		parts = append(parts, l.Tf("common.conflicts_count", r.Conflicts))
	}
	if r.Operation != "" {
		parts = append(parts, r.Operation)
	}
	if r.Staged {
		parts = append(parts, l.T("common.staged"))
	}
	if r.Changes == 1 {
		parts = append(parts, l.T("common.one_change"))
	} else if r.Changes > 0 {
		parts = append(parts, l.Tf("common.many_changes", r.Changes))
	}
	if r.Ahead > 0 {
		parts = append(parts, fmt.Sprintf("↑%d", r.Ahead))
	}
	if r.Behind > 0 {
		parts = append(parts, fmt.Sprintf("↓%d", r.Behind))
	}
	if len(parts) == 0 {
		return l.T("common.clean")
	}
	return strings.Join(parts, ", ")
}

func liveRepoFileLists(dir string, dst *workspace.Repository) {
	raw, err := gitx.Git(dir, "status", "--porcelain=v1", "-z")
	if err != nil || raw == "" {
		return
	}
	entries := strings.Split(raw, "\x00")
	for i := 0; i < len(entries); i++ {
		e := entries[i]
		if len(e) < 4 {
			continue
		}
		x, y, file := e[0], e[1], e[3:]
		if x == 'R' || x == 'C' || y == 'R' || y == 'C' {
			i++
		}
		switch {
		case x == 'U' || y == 'U' || (x == 'A' && y == 'A') || (x == 'D' && y == 'D'):
			dst.ConflictFiles = append(dst.ConflictFiles, file)
		case x == '?' && y == '?':
			dst.UntrackedFiles = append(dst.UntrackedFiles, file)
		default:
			if x != ' ' && x != '?' {
				dst.StagedFiles = append(dst.StagedFiles, file)
			}
			if y != ' ' && y != '?' {
				dst.UnstagedFiles = append(dst.UnstagedFiles, file)
			}
		}
	}
}

func buildExpandedRepoDetails(l i18n.Language, sel workspace.Repository, fit func(string) string) []string {
	var extra []string
	if sel.Dir == "" || sel.Missing {
		return extra
	}
	enriched := workspace.WithFiles([]workspace.Repository{sel})[0]
	hasAnyList := len(enriched.ConflictFiles) > 0 || len(enriched.StagedFiles) > 0 ||
		len(enriched.UnstagedFiles) > 0 || len(enriched.UntrackedFiles) > 0
	if !hasAnyList && (sel.Changes > 0 || sel.Staged || sel.Conflicts > 0) {
		liveRepoFileLists(sel.Dir, &enriched)
	}
	if len(enriched.ConflictFiles) > 0 {
		extra = append(extra, fit(l.T("common.prefix_conflict")+workspace.Names(enriched.ConflictFiles)))
	}
	if len(enriched.StagedFiles) > 0 {
		extra = append(extra, fit(l.T("common.prefix_staged")+workspace.Names(enriched.StagedFiles)))
	}
	if len(enriched.UnstagedFiles) > 0 {
		extra = append(extra, fit(l.T("common.prefix_unstaged")+workspace.Names(enriched.UnstagedFiles)))
	}
	if len(enriched.UntrackedFiles) > 0 {
		extra = append(extra, fit(l.T("common.prefix_untracked")+workspace.Names(enriched.UntrackedFiles)))
	}
	if scripts, err := manifest.EffectiveScripts(sel.Dir); err == nil && len(scripts) > 0 {
		names := make([]string, 0, len(scripts))
		for k := range scripts {
			names = append(names, k)
		}
		sort.Strings(names)
		extra = append(extra, fit("scripts: "+strings.Join(names, ", ")))
	}
	return extra
}

func (m *Dashboard) buildRepoDetailPanel(l i18n.Language, repos []workspace.Repository, width int, fit, wrap func(string) string, pal uiPalette) []string {
	detailLines := []string{pal.render(pal.dim, strings.Repeat("─", min(width, 76)))}
	if len(repos) == 0 {
		return append(detailLines, fit(l.T("display.no_matches")))
	}
	sel := repos[m.RepoCursor]
	name := sel.Path
	if name == "." {
		name = l.T("common.root")
	}
	meta := fmt.Sprintf("%s  [%s]", name, sel.Kind)
	if sel.Branch != "" {
		meta += "  " + sel.Branch
		if sel.Upstream != "" {
			meta += " → " + sel.Upstream
		}
	} else if sel.Target != "" {
		meta += "  " + sel.Target
	}
	meta += "  ·  " + repoBriefState(l, sel)
	detailLines = append(detailLines, m.accent(fit(meta)))
	if urlStr := sel.EffectiveURL(); urlStr != "" || sel.Remote != "" {
		rem := sel.Remote
		if urlStr != "" {
			if rem != "" {
				rem += " (" + urlStr + ")"
			} else {
				rem = urlStr
			}
		}
		detailLines = append(detailLines, fit("remote: "+rem))
	}
	if len(sel.Tags) > 0 {
		detailLines = append(detailLines, fit("tags: "+strings.Join(sel.Tags, ", ")))
	}
	if desc := strings.TrimSpace(sel.Desc); desc != "" {
		detailLines = append(detailLines, strings.Split(wrap(desc), "\n")...)
	} else {
		detailLines = append(detailLines, pal.render(pal.dim, fit(l.T("dashboard.repos.no_desc"))))
	}
	if m.RepoExpanded {
		detailLines = append(detailLines, buildExpandedRepoDetails(l, sel, fit)...)
	}
	return detailLines
}

// ReposView renders the full repository browser with instant search, dirty-only toggle,
// frozen table header, and an unwrapped bottom detail panel.
func (m *Dashboard) ReposView() string {
	l := m.L
	width := max(20, m.Width-1)
	height := max(10, m.Height)
	fit := func(s string) string { return ansi.Truncate(s, width, "…") }
	wrap := func(s string) string { return ansi.Hardwrap(s, width, false) }
	pal := m.palette()

	repos := m.FilteredRepos()
	if m.RepoCursor >= len(repos) {
		m.RepoCursor = max(0, len(repos)-1)
	}
	cols := ResolveColumns(m.Prefs["ui.columns"], m.W.Repos)
	showRemote := hasColumn(cols, "remote")
	showBranch := hasColumn(cols, "branch")
	showDesc := hasColumn(cols, "desc")
	iconMode := ResolveIconMode(m.Prefs["ui.icons"], os.Stdout, false)

	header := fmt.Sprintf("%s  /  %s (%d/%d)", filepath.Base(m.Root), l.T("dashboard.repos.title"), len(repos), len(m.W.Repos))
	if m.RepoDirtyOnly {
		header += "  " + l.T("dashboard.repos.dirty_badge")
	}
	lines := []string{m.accent(fit(header))}
	if m.filtering {
		lines = append(lines, fit(l.T("dashboard.repos.filter_prefix")+m.repoFilter.View()))
	} else if m.RepoQuery != "" {
		lines = append(lines, fit(l.T("dashboard.repos.filter_prefix")+m.RepoQuery))
	}

	detailLines := m.buildRepoDetailPanel(l, repos, width, fit, wrap, pal)
	footer := pal.render(pal.dim, fit(l.T("dashboard.repos.footer")))
	// Reserve 1 line for the frozen table header when repositories are present.
	headerReserve := 0
	if len(repos) > 0 {
		headerReserve = 1
	}
	listSpace := max(1, height-len(lines)-len(detailLines)-1-headerReserve)
	if len(repos) > 0 {
		if m.RepoCursor < m.RepoScroll {
			m.RepoScroll = m.RepoCursor
		}
		if m.RepoCursor >= m.RepoScroll+listSpace {
			m.RepoScroll = m.RepoCursor - listSpace + 1
		}
		maxScroll := max(0, len(repos)-listSpace)
		if m.RepoScroll > maxScroll {
			m.RepoScroll = maxScroll
		}
		end := min(len(repos), m.RepoScroll+listSpace)
		visibleSlice := repos[m.RepoScroll:end]

		hPath, hRem, hBr, hSt, hDesc := ColumnHeader(l, colPath), ColumnHeader(l, "remote"), ColumnHeader(l, "branch"), ColumnHeader(l, "status"), ColumnHeader(l, "desc")
		paths, remotes, branches, states := lipgloss.Width(hPath), lipgloss.Width(hRem), lipgloss.Width(hBr), lipgloss.Width(hSt)
		remoteCells := make([]string, len(visibleSlice))
		stateCells := make([]string, len(visibleSlice))
		for i, r := range visibleSlice {
			name := r.Path
			if name == "." {
				name = l.T("common.root")
			}
			paths = max(paths, lipgloss.Width(name))
			br := r.Branch
			if br == "" {
				br = r.Target
			}
			branches = max(branches, lipgloss.Width(br))
			st := repoBriefState(l, r)
			stateCells[i] = st
			states = max(states, lipgloss.Width(st))
			if showRemote {
				rc := FormatRemoteCell(r, iconMode)
				remoteCells[i] = rc
				remotes = max(remotes, lipgloss.Width(rc))
			}
		}
		column := func(value string, size int) string {
			value = ansi.Truncate(value, size, "…")
			return value + strings.Repeat(" ", max(0, size-lipgloss.Width(value)))
		}
		pathW := min(paths, width*2/5)
		remW := min(remotes, 8)
		brW := min(branches, max(6, width/6))
		stW := min(states, max(8, width/5))

		headerRow := "  " + column(hPath, pathW)
		if showRemote && width >= 44 {
			headerRow += "  " + column(hRem, remW)
		}
		if showBranch && width >= 54 {
			headerRow += "  " + column(hBr, brW)
		}
		headerRow += "  " + column(hSt, stW)
		if showDesc && width >= 68 {
			headerRow += "  " + hDesc
		}
		lines = append(lines, pal.render(pal.header, fit(headerRow)))

		for i, r := range visibleSlice {
			idx := m.RepoScroll + i
			selected := idx == m.RepoCursor
			prefix := "  "
			if selected {
				prefix = "› "
			}
			name := r.Path
			if name == "." {
				name = l.T("common.root")
			}
			br := r.Branch
			if br == "" {
				br = r.Target
			}
			row := prefix + column(name, pathW)
			if showRemote && width >= 44 {
				row += "  " + column(remoteCells[i], remW)
			}
			if showBranch && width >= 54 {
				row += "  " + column(br, brW)
			}
			stCell := column(stateCells[i], stW)
			if selected {
				row += "  " + stCell
			} else {
				row += "  " + pal.styleStatus(r, stCell)
			}
			if showDesc {
				if desc := SingleLineDesc(r.Desc); desc != "" {
					if avail := width - lipgloss.Width(row) - 2; avail >= 12 {
						descText := TruncateDisplay(desc, avail)
						if !selected {
							descText = pal.render(pal.dim, descText)
						}
						row += "  " + descText
					}
				}
			}
			row = fit(row)
			if selected {
				row = m.accent(row)
			}
			lines = append(lines, row)
		}
	}
	for len(lines)+len(detailLines)+1 < height {
		lines = append(lines, "")
	}
	lines = append(lines, detailLines...)
	lines = append(lines, footer)
	return strings.Join(lines, "\n")
}

var menuSettings = []string{"ui.language", "ui.style", "ui.theme", "ui.icons", "ui.columns", "sync.fetchOnStart"}

func settingValues(key string) []string {
	if key == "ui.columns" {
		return manifest.ColumnPresets
	}
	return config.Preferences[key]
}

// SelectSetting moves the settings cursor to index and syncs the option selector.
func (m *Dashboard) SelectSetting(index int) {
	m.Setting = index
	key := menuSettings[index]
	m.Option = max(0, slices.Index(settingValues(key), m.Prefs[key]))
}

func (m *Dashboard) settingKey(key string) tea.Cmd {
	name := menuSettings[m.Setting]
	values := settingValues(name)
	switch key {
	case "up", "k":
		m.SelectSetting((m.Setting + len(menuSettings) - 1) % len(menuSettings))
	case "down", "j":
		m.SelectSetting((m.Setting + 1) % len(menuSettings))
	case "left", "h":
		m.Option = (m.Option + len(values) - 1) % len(values)
	case "right", "l":
		m.Option = (m.Option + 1) % len(values)
	case "enter":
		if err := config.EditConfig(m.Root, []string{"set", name, values[m.Option]}); err != nil {
			m.Err = err
			return tea.Quit
		}
		m.Prefs[name] = values[m.Option]
		m.L = CommandLanguage(m.Cmd)
		if cmd := m.resetChoices(); cmd != nil {
			return cmd
		}
		if m.appearance("style") == "plain" {
			m.Action = "plain"
			return tea.Quit
		}
	}
	return nil
}

// SettingsView renders the interactive workspace settings overlay.
func (m *Dashboard) SettingsView() string {
	l := m.L
	labels := []string{
		l.T("dashboard.setting.language"),
		l.T("dashboard.setting.layout"),
		l.T("dashboard.setting.theme"),
		l.T("dashboard.setting.icons"),
		l.T("dashboard.setting.columns"),
		l.T("dashboard.setting.fetch_on_start"),
	}
	rows := []string{l.T("dashboard.settings_title") + "  ·  " + config.LocalName, ""}
	for i, name := range menuSettings {
		values := settingValues(name)
		prefix, value := "  ", m.Prefs[name]
		if value == "" {
			value = values[0]
		}
		if i == m.Setting {
			prefix = "› "
			value = "‹ " + values[m.Option] + " ›"
		}
		rows = append(rows, prefix+labels[i]+"   "+value)
	}
	return strings.Join(rows, "\n") + l.T("dashboard.settings_footer")
}

func interactive(cmd *cobra.Command) bool {
	plain, _ := cmd.Flags().GetBool("plain")
	return !plain && cmd.InOrStdin() == os.Stdin && cmd.OutOrStdout() == os.Stdout && isatty.IsTerminal(os.Stdin.Fd()) && isatty.IsTerminal(os.Stdout.Fd()) && os.Getenv("TERM") != "dumb"
}

// Menu launches the interactive Bubble Tea menu or falls back to a read-only preview.
func Menu(cmd *cobra.Command, root string, w *workspace.Workspace, verbose, noFetch bool) error {
	l := CommandLanguage(cmd)
	out := cmd.OutOrStdout()
	choices, err := workspace.Recommend(l, root, w, true)
	if err != nil {
		return err
	}
	prefs, err := config.Settings(root)
	if err != nil {
		return err
	}
	m := &Dashboard{Cmd: cmd, Root: root, L: l, W: w, Choices: choices, Verbose: verbose, NoFetch: noFetch, Prefs: prefs, Width: 80, Height: 24}
	for _, name := range []string{"style", "theme"} {
		if err := config.ValidatePref("ui."+name, m.appearance(name)); err != nil {
			return err
		}
	}
	if !interactive(cmd) || m.appearance("style") == "plain" {
		if err := Preview(l, out, w, choices, verbose, false); err != nil {
			return err
		}
		return workspace.CheckOperationalScanHealth(w.Repos)
	}
	return runMenuDashboard(m, root, verbose)
}

// MenuAsync opens the interactive Bubble Tea menu immediately in a live scan progress view,
// falling back to a synchronous scan and read-only preview for non-interactive or --plain runs.
func MenuAsync(cmd *cobra.Command, root string, verbose, noFetch bool, discoverCfg workspace.DiscoverConfig) error {
	l := CommandLanguage(cmd)
	out := cmd.OutOrStdout()
	prefs, err := config.Settings(root)
	if err != nil {
		return err
	}
	m := &Dashboard{
		Cmd:             cmd,
		Root:            root,
		L:               l,
		Verbose:         verbose,
		NoFetch:         noFetch,
		Prefs:           prefs,
		ScanConcurrency: discoverCfg.Concurrency,
		ScanTimeout:     discoverCfg.Timeout,
		Page:            pageScan,
		Width:           80,
		Height:          24,
	}
	for _, name := range []string{"style", "theme"} {
		if err := config.ValidatePref("ui."+name, m.appearance(name)); err != nil {
			return err
		}
	}
	if !interactive(cmd) || m.appearance("style") == "plain" {
		ctx := context.Background()
		if cmd != nil && cmd.Context() != nil {
			ctx = cmd.Context()
		}
		w, err := workspace.DiscoverWithConfig(ctx, root, discoverCfg)
		if err != nil {
			return err
		}
		opW := *w
		opW.Repos = workspace.FilterOperationalRepos(w.Repos)
		choices, err := workspace.Recommend(l, root, &opW, true)
		if err != nil {
			return err
		}
		if err := Preview(l, out, &opW, choices, verbose, false); err != nil {
			return err
		}
		return workspace.CheckOperationalScanHealth(opW.Repos)
	}
	return runMenuDashboard(m, root, verbose)
}

func runMenuDashboard(m *Dashboard, root string, verbose bool) error {
	out := m.Cmd.OutOrStdout()
	if _, err := tea.NewProgram(m, tea.WithAltScreen()).Run(); err != nil {
		return err
	}
	if m.Err != nil {
		return m.Err
	}
	action := m.Action
	w, l := m.W, m.L
	switch action {
	case "plain":
		if err := Preview(l, out, w, m.Choices, verbose, false); err != nil {
			return err
		}
		return workspace.CheckOperationalScanHealth(w.Repos)
	case "", "quit":
		return nil
	case "details":
		if err := OverviewWithOptions(l, out, w, true, DisplayOptions{
			Columns: m.Prefs["ui.columns"],
			Icons:   m.Prefs["ui.icons"],
		}); err != nil {
			return err
		}
		return workspace.CheckOperationalScanHealth(w.Repos)
	case "prompt":
		return Handoff(l, out, root, w.Repos, m.Delivery.Note)
	}
	if err := workspace.CheckOperationalScanHealth(w.Repos); err != nil {
		return err
	}
	var err error
	switch action {
	case "resolve":
		err = workspace.ResolveConflicts(root, w.Repos, m.Delivery.Note)
		if err == nil {
			fmt.Fprintln(out, l.T("display.resolutions_staged"))
		}
	case "behind":
		err = workspace.SyncBehind(w.Repos)
	case "init-sync":
		var ready *workspace.Workspace
		ready, err = workspace.Discover(root, true)
		if err == nil {
			err = workspace.SyncRepos(ready.Repos)
		}
	case "sync":
		err = workspace.SyncRepos(w.Repos)
	case "init":
		// discover below initializes the missing checkouts.
	default:
		err = m.Delivery.Execute(w.Repos)
	}
	after, scanErr := workspace.Discover(root, action == "init")
	if scanErr != nil {
		return errors.Join(err, scanErr)
	}
	if err != nil {
		return errors.Join(err, Overview(l, out, after, verbose))
	}
	return Overview(l, out, after, verbose)
}
