package ui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/charmbracelet/bubbles/spinner"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/mattn/go-isatty"
	"github.com/mudssky/agent-repos/internal/config"
	"github.com/mudssky/agent-repos/internal/i18n"
	"github.com/mudssky/agent-repos/internal/manifest"
	"github.com/mudssky/agent-repos/internal/ops"
	"github.com/mudssky/agent-repos/internal/workspace"
	"github.com/spf13/cobra"
)

// Dashboard implements the Bubble Tea interactive menu model.
type Dashboard struct {
	Cmd                           *cobra.Command
	Setting, Option               int
	NoFetch                       bool
	cancel                        context.CancelFunc
	spin                          spinner.Model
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
	repoFilter                    textinput.Model
	filtering                     bool
	Page, Action                  string
	field                         textinput.Model
	Delivery                      workspace.Delivery
	Err                           error
}

// Init kicks off an asynchronous remote refresh when sync.fetchOnStart is enabled.
func (m *Dashboard) Init() tea.Cmd {
	if !m.NoFetch && m.Prefs["sync.fetchOnStart"] == "true" {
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

// StartRefresh starts a cancellable background fetch across refreshable repositories.
func (m *Dashboard) StartRefresh() tea.Cmd {
	if !slices.ContainsFunc(m.W.Repos, workspace.CanRefresh) {
		return nil
	}
	m.Page = "refresh"
	ctx, cancel := context.WithCancel(context.Background())
	m.cancel = cancel
	m.spin = spinner.New()
	repos, root := m.W.Repos, m.Root
	return tea.Batch(m.spin.Tick, func() tea.Msg {
		defer cancel()
		err := workspace.RefreshContext(ctx, repos)
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		// A failed or cancelled batch can still have updated some tracking refs.
		next, scanErr := workspace.Discover(root, false)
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
		if m.Page == "refresh" {
			var cmd tea.Cmd
			m.spin, cmd = m.spin.Update(v)
			return m, cmd
		}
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
			if v.fetchErr == context.Canceled {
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
			return m, tea.Quit
		}
		if m.Page == "refresh" {
			if key == "esc" {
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

func (m *Dashboard) accent(s string) string {
	theme := m.appearance("theme")
	if theme == "mono" || os.Getenv("NO_COLOR") != "" {
		return s
	}
	color := "6"
	switch theme {
	case "dark":
		color = "80"
	case "light":
		color = "25"
	}
	return lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color(color)).Render(s)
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
	title := filepath.Base(m.Root) + "  /  " + s.Title
	var rows []string
	if !compact || m.Verbose {
		paths, remotes, branches := 0, 0, 0
		remoteCells := make([]string, len(s.Rows))
		for i, row := range s.Rows {
			paths = max(paths, lipgloss.Width(row.Name))
			branches = max(branches, lipgloss.Width(row.Branch))
			if showRemote {
				cell := FormatRemoteCell(row.Repo, iconMode)
				remoteCells[i] = cell
				remotes = max(remotes, lipgloss.Width(cell))
			}
		}
		column := func(value string, size int) string {
			value = ansi.Truncate(value, size, "…")
			return value + strings.Repeat(" ", max(0, size-lipgloss.Width(value)))
		}
		for i, row := range s.Rows {
			line := "  " + column(row.Name, min(paths, width*2/5))
			if showRemote && width >= 40 {
				line += "  " + column(remoteCells[i], min(remotes, 8))
			}
			if showBranch && width >= 48 {
				line += "  " + column(row.Branch, min(branches, width/5))
			}
			if showStatus {
				line += "  " + row.State
			}
			if showDesc {
				if desc := SingleLineDesc(row.Repo.Desc); desc != "" {
					if avail := width - lipgloss.Width(line) - 2; avail >= 12 {
						line += "  " + TruncateDisplay(desc, avail)
					}
				}
			}
			rows = append(rows, line)
		}
	}
	if len(s.Pins) > 0 {
		row := l.Tf("dashboard.snapshots_differ", len(s.Pins))
		if !compact || m.Verbose {
			row += "   " + strings.Join(s.Pins, " · ")
		}
		rows = append(rows, row)
	}
	if len(s.Lazy) > 0 {
		row := l.Tf("dashboard.lazy_uncloned", len(s.Lazy))
		if m.Verbose {
			row += "   " + strings.Join(s.Lazy, " · ")
		}
		rows = append(rows, row)
	}
	if len(m.W.Skipped) > 0 {
		row := l.Tf("dashboard.skipped_update_none", len(m.W.Skipped))
		if m.Verbose {
			row += "   " + strings.Join(m.W.Skipped, " · ")
		}
		rows = append(rows, row)
	}
	top := []string{m.accent(fit(title)), ansi.Wrap(s.Counts, width, "")}
	footer := l.T("dashboard.footer")
	if m.Notice != "" {
		footer = m.Notice + " → agent-repos update  ·  " + footer
	}
	count := len(m.Choices)
	heading := l.Tf("dashboard.actions_heading", m.Cursor+1, count)
	if m.Cursor == 0 {
		heading += l.T("dashboard.recommended_badge")
	}
	selected := wrap("› " + current.Label)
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
		if i == m.Cursor {
			top = append(top, m.accent(selected))
		} else {
			top = append(top, fit("  "+m.Choices[i].Label))
		}
	}
	return strings.Join(append(top, fit(footer)), "\n")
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

// FilteredRepos returns workspace repositories matching the active browser search query
// across path, description, tags, remote alias, branch, and kind.
func (m *Dashboard) FilteredRepos() []workspace.Repository {
	if m.W == nil {
		return nil
	}
	q := strings.ToLower(strings.TrimSpace(m.RepoQuery))
	if q == "" {
		return m.W.Repos
	}
	var out []workspace.Repository
	for _, r := range m.W.Repos {
		if strings.Contains(strings.ToLower(r.Path), q) ||
			strings.Contains(strings.ToLower(r.Desc), q) ||
			strings.Contains(strings.ToLower(r.Remote), q) ||
			strings.Contains(strings.ToLower(r.Branch), q) ||
			strings.Contains(strings.ToLower(r.Kind), q) {
			out = append(out, r)
			continue
		}
		for _, tag := range r.Tags {
			if strings.Contains(strings.ToLower(tag), q) {
				out = append(out, r)
				break
			}
		}
	}
	return out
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
		m.Page = ""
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

// ReposView renders the full repository browser with instant search and an unwrapped
// bottom detail panel showing the selected repository's complete description and metadata.
func (m *Dashboard) ReposView() string {
	l := m.L
	width := max(20, m.Width-1)
	height := max(10, m.Height)
	fit := func(s string) string { return ansi.Truncate(s, width, "…") }
	wrap := func(s string) string { return ansi.Hardwrap(s, width, false) }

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
	lines := []string{m.accent(fit(header))}
	if m.filtering {
		lines = append(lines, fit(l.T("dashboard.repos.filter_prefix")+m.repoFilter.View()))
	} else if m.RepoQuery != "" {
		lines = append(lines, fit(l.T("dashboard.repos.filter_prefix")+m.RepoQuery))
	}

	// Build bottom detail panel for the highlighted repository with full wrapped description.
	var detailLines []string
	detailLines = append(detailLines, strings.Repeat("─", min(width, 76)))
	if len(repos) == 0 {
		detailLines = append(detailLines, fit(l.T("display.no_matches")))
	} else {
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
			for _, dl := range strings.Split(wrap(desc), "\n") {
				detailLines = append(detailLines, dl)
			}
		} else {
			detailLines = append(detailLines, fit(l.T("dashboard.repos.no_desc")))
		}
	}

	footer := fit(l.T("dashboard.repos.footer"))
	listSpace := max(1, height-len(lines)-len(detailLines)-1)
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

		paths, remotes, branches, states := 0, 0, 0, 0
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
		for i, r := range visibleSlice {
			idx := m.RepoScroll + i
			prefix := "  "
			if idx == m.RepoCursor {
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
			row += "  " + column(stateCells[i], stW)
			if showDesc {
				if desc := SingleLineDesc(r.Desc); desc != "" {
					if avail := width - lipgloss.Width(row) - 2; avail >= 12 {
						row += "  " + TruncateDisplay(desc, avail)
					}
				}
			}
			row = fit(row)
			if idx == m.RepoCursor {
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
		return Preview(l, out, w, choices, verbose, false)
	}
	if _, err = tea.NewProgram(m, tea.WithAltScreen()).Run(); err != nil {
		return err
	}
	if m.Err != nil {
		return m.Err
	}
	action := m.Action
	w, l = m.W, m.L
	switch action {
	case "plain":
		return Preview(l, out, w, m.Choices, verbose, false)
	case "", "quit":
		return nil
	case "details":
		return OverviewWithOptions(l, out, w, true, DisplayOptions{
			Columns: m.Prefs["ui.columns"],
			Icons:   m.Prefs["ui.icons"],
		})
	case "prompt":
		return Handoff(l, out, root, w.Repos, m.Delivery.Note)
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
