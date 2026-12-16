package main

import (
	"context"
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
	"github.com/spf13/cobra"
)

type dashboard struct {
	cmd                           *cobra.Command
	setting, option               int
	noFetch                       bool
	cancel                        context.CancelFunc
	spin                          spinner.Model
	notice, problem               string
	root                          string
	w                             *workspace
	l                             language
	prefs                         map[string]string
	verbose                       bool
	choices                       []choice
	width, height, cursor, scroll int
	page, action                  string
	field                         textinput.Model
	d                             delivery
	err                           error
}

func (m *dashboard) Init() tea.Cmd {
	if !m.noFetch && m.prefs["sync.fetchOnStart"] == "true" {
		return m.startRefresh()
	}
	return nil
}

func (m *dashboard) appearance(name string) string {
	if m.cmd != nil {
		if v, _ := m.cmd.Flags().GetString(name); v != "" {
			return v
		}
	}
	return m.prefs["ui."+name]
}

type refreshResult struct {
	w                 *workspace
	fetchErr, scanErr error
}
type updateTag string

func (m *dashboard) startRefresh() tea.Cmd {
	if !slices.ContainsFunc(m.w.repos, canRefresh) {
		return nil
	}
	m.page = "refresh"
	ctx, cancel := context.WithCancel(context.Background())
	m.cancel = cancel
	m.spin = spinner.New()
	repos, root := m.w.repos, m.root
	return tea.Batch(m.spin.Tick, func() tea.Msg {
		defer cancel()
		err := refreshContext(ctx, repos)
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		// A failed or cancelled batch can still have updated some tracking refs.
		next, scanErr := discover(root, false)
		return refreshResult{next, err, scanErr}
	})
}

func (m *dashboard) resetChoices() tea.Cmd {
	m.cursor, m.scroll, m.page = 0, 0, ""
	m.choices, m.err = m.l.recommend(m.root, m.w, true)
	if m.err != nil {
		return tea.Quit
	}
	return nil
}

func (m *dashboard) edit(page string) tea.Cmd {
	m.page = page
	m.field = textinput.New()
	m.field.Width = max(1, m.width-5)
	return m.field.Focus()
}

func (m *dashboard) choose() tea.Cmd {
	action := m.choices[m.cursor].action
	switch m.page {
	case "note":
		m.d.note = strings.TrimSpace(m.field.Value())
	case "title":
		m.d.message = strings.TrimSpace(m.field.Value())
		if m.d.message == "" {
			if m.d.agent == nil {
				return nil
			}
			return m.edit("note")
		}
		m.d.agent = nil
	case "":
		if action == "refresh" {
			return m.startRefresh()
		}
		m.d = delivery{pushOnly: action == "push" || action == "sync-push", push: strings.HasSuffix(action, "push"), snapshot: action == "snapshot", syncFirst: strings.HasPrefix(action, "sync-")}
		switch {
		case action == "prompt" || action == "resolve":
			return m.edit("note")
		case m.d.pushOnly:
			m.page = "confirm"
			return nil
		case strings.Contains(action, "commit") || m.d.snapshot:
			a, err := loadAgent(m.root, "commit")
			if err != nil {
				m.err = err
				return tea.Quit
			}
			if len(a.args) > 0 {
				m.d.agent = &a
			}
			return m.edit("title")
		}
	}
	// Only a confirmed selection is dispatched after terminal restoration.
	m.action = action
	return tea.Quit
}

func (m *dashboard) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch v := msg.(type) {
	case updateTag:
		m.notice = string(v)
	case spinner.TickMsg:
		if m.page == "refresh" {
			var cmd tea.Cmd
			m.spin, cmd = m.spin.Update(v)
			return m, cmd
		}
	case refreshResult:
		m.cancel = nil
		if v.scanErr != nil {
			m.err = v.scanErr
			return m, tea.Quit
		}
		m.w = v.w
		m.w.refreshed = v.fetchErr == nil
		if cmd := m.resetChoices(); cmd != nil {
			return m, cmd
		}
		if v.fetchErr != nil {
			m.page = "problem"
			m.problem = m.l.t("dashboard.refresh_failed") + "\n" + v.fetchErr.Error()
			if v.fetchErr == context.Canceled {
				m.problem = m.l.t("dashboard.refresh_cancelled")
			}
		} else if !m.noFetch {
			return m, func() tea.Msg { return updateTag(updateNotice()) }
		}
	case tea.WindowSizeMsg:
		m.width, m.height = v.Width, v.Height
		m.field.Width = max(1, m.width-5)
	case tea.KeyMsg:
		key := v.String()
		if key == "ctrl+c" {
			if m.cancel != nil {
				m.cancel()
			}
			return m, tea.Quit
		}
		if m.page == "refresh" {
			if key == "esc" {
				m.cancel()
			}
			return m, nil
		}
		if key == "esc" {
			if m.page != "" {
				m.page = ""
				return m, nil
			}
			return m, tea.Quit
		}
		switch m.page {
		case "help", "problem":
			if key == "enter" || key == "?" || key == "q" {
				m.page = ""
			}
			return m, nil
		case "settings":
			return m, m.settingKey(key)
		}
		if key == "enter" {
			return m, m.choose()
		}
		if m.page == "" {
			switch key {
			case "?":
				m.page = "help"
			case "s":
				m.page = "settings"
				m.selectSetting(0)
			case "r":
				return m, m.startRefresh()
			case "q":
				return m, tea.Quit
			case "down", "j":
				m.cursor = (m.cursor + 1) % len(m.choices)
			case "up", "k":
				m.cursor = (m.cursor + len(m.choices) - 1) % len(m.choices)
			case "pgdown":
				m.scroll++
			case "pgup":
				m.scroll = max(0, m.scroll-1)
			case "d":
				m.action = "details"
				return m, tea.Quit
			}
		}
	}
	if m.page == "title" || m.page == "note" {
		var cmd tea.Cmd
		m.field, cmd = m.field.Update(msg)
		return m, cmd
	}
	return m, nil
}

func (m *dashboard) accent(s string) string {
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

func (m *dashboard) View() string {
	l := m.l
	width := max(1, m.width-1)
	fit := func(s string) string { return ansi.Truncate(s, width, "…") }
	wrap := func(s string) string { return ansi.Hardwrap(s, width, false) }
	switch m.page {
	case "help":
		return wrap(l.t("dashboard.help"))
	case "settings":
		return wrap(m.settingsView())
	case "refresh":
		return m.spin.View() + " " + wrap(l.t("dashboard.refreshing"))
	case "problem":
		return wrap(m.problem + "\n\n" + l.t("dashboard.esc_return"))
	}
	current := m.choices[m.cursor]
	if m.page != "" {
		prompt := l.t("dashboard.confirm_push")
		switch m.page {
		case "title":
			prompt = l.t("dashboard.commit_required")
			if m.d.agent != nil {
				prompt = l.tf("dashboard.commit_optional", m.d.agent.label)
			}
		case "note":
			prompt = l.t("dashboard.note_prompt")
		}
		view := m.accent(wrap(current.label)) + "\n\n" + wrap(prompt)
		if m.page != "confirm" {
			view += "\n" + m.field.View() + "\n" + fit(l.t("dashboard.enter_confirm_esc"))
		}
		return view
	}
	s := l.summarize(m.w, m.verbose, m.verbose)
	compact := m.appearance("style") == "compact"
	cols := resolveColumns(m.prefs["ui.columns"], m.w.repos)
	showRemote := slices.Contains(cols, "remote")
	showBranch := slices.Contains(cols, "branch")
	showStatus := slices.Contains(cols, "status")
	iconMode := resolveIconMode(m.prefs["ui.icons"], os.Stdout, false)
	title := filepath.Base(m.root) + "  /  " + s.title
	var rows []string
	if !compact || m.verbose {
		paths, remotes, branches := 0, 0, 0
		remoteCells := make([]string, len(s.rows))
		for i, row := range s.rows {
			paths = max(paths, lipgloss.Width(row.name))
			branches = max(branches, lipgloss.Width(row.branch))
			if showRemote {
				cell := formatRemoteCell(row.repo, iconMode)
				remoteCells[i] = cell
				remotes = max(remotes, lipgloss.Width(cell))
			}
		}
		column := func(value string, size int) string {
			value = ansi.Truncate(value, size, "…")
			return value + strings.Repeat(" ", max(0, size-lipgloss.Width(value)))
		}
		for i, row := range s.rows {
			line := "  " + column(row.name, min(paths, width*2/5))
			if showRemote && width >= 40 {
				line += "  " + column(remoteCells[i], min(remotes, 8))
			}
			if showBranch && width >= 48 {
				line += "  " + column(row.branch, min(branches, width/5))
			}
			if showStatus {
				line += "  " + row.state
			}
			rows = append(rows, line)
		}
	}
	if len(s.pins) > 0 {
		row := l.tf("dashboard.snapshots_differ", len(s.pins))
		if !compact || m.verbose {
			row += "   " + strings.Join(s.pins, " · ")
		}
		rows = append(rows, row)
	}
	if len(s.lazy) > 0 {
		row := l.tf("dashboard.lazy_uncloned", len(s.lazy))
		if m.verbose {
			row += "   " + strings.Join(s.lazy, " · ")
		}
		rows = append(rows, row)
	}
	if len(m.w.skipped) > 0 {
		row := l.tf("dashboard.skipped_update_none", len(m.w.skipped))
		if m.verbose {
			row += "   " + strings.Join(m.w.skipped, " · ")
		}
		rows = append(rows, row)
	}
	top := []string{m.accent(fit(title)), ansi.Wrap(s.counts, width, "")}
	footer := l.t("dashboard.footer")
	if m.notice != "" {
		footer = m.notice + " → agent-repos update  ·  " + footer
	}
	count := len(m.choices)
	heading := l.tf("dashboard.actions_heading", m.cursor+1, count)
	if m.cursor == 0 {
		heading += l.t("dashboard.recommended_badge")
	}
	selected := wrap("› " + current.label)
	space := m.height - lipgloss.Height(top[1]) - lipgloss.Height(selected) - 4
	limit := max(0, min(len(rows), space-min(count-1, 4)))
	if limit > 0 {
		start := min(m.scroll, len(rows)-limit)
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
	first := min(max(0, m.cursor-size/2), count-size)
	for i := first; i < first+size; i++ {
		if i == m.cursor {
			top = append(top, m.accent(selected))
		} else {
			top = append(top, fit("  "+m.choices[i].label))
		}
	}
	return strings.Join(append(top, fit(footer)), "\n")
}

var menuSettings = []string{"ui.language", "ui.style", "ui.theme", "ui.icons", "ui.columns", "sync.fetchOnStart"}

func settingValues(key string) []string {
	if key == "ui.columns" {
		return columnPresets
	}
	return preferences[key]
}

func (m *dashboard) selectSetting(index int) {
	m.setting = index
	key := menuSettings[index]
	m.option = max(0, slices.Index(settingValues(key), m.prefs[key]))
}

func (m *dashboard) settingKey(key string) tea.Cmd {
	name := menuSettings[m.setting]
	values := settingValues(name)
	switch key {
	case "up", "k":
		m.selectSetting((m.setting + len(menuSettings) - 1) % len(menuSettings))
	case "down", "j":
		m.selectSetting((m.setting + 1) % len(menuSettings))
	case "left", "h":
		m.option = (m.option + len(values) - 1) % len(values)
	case "right", "l":
		m.option = (m.option + 1) % len(values)
	case "enter":
		if err := editConfig(m.root, []string{"set", name, values[m.option]}); err != nil {
			m.err = err
			return tea.Quit
		}
		m.prefs[name] = values[m.option]
		m.l = commandLanguage(m.cmd)
		if cmd := m.resetChoices(); cmd != nil {
			return cmd
		}
		if m.appearance("style") == "plain" {
			m.action = "plain"
			return tea.Quit
		}
	}
	return nil
}

func (m *dashboard) settingsView() string {
	l := m.l
	labels := []string{
		l.t("dashboard.setting.language"),
		l.t("dashboard.setting.layout"),
		l.t("dashboard.setting.theme"),
		l.t("dashboard.setting.icons"),
		l.t("dashboard.setting.columns"),
		l.t("dashboard.setting.fetch_on_start"),
	}
	rows := []string{l.t("dashboard.settings_title") + "  ·  " + localName, ""}
	for i, name := range menuSettings {
		values := settingValues(name)
		prefix, value := "  ", m.prefs[name]
		if value == "" {
			value = values[0]
		}
		if i == m.setting {
			prefix = "› "
			value = "‹ " + values[m.option] + " ›"
		}
		rows = append(rows, prefix+labels[i]+"   "+value)
	}
	return strings.Join(rows, "\n") + l.t("dashboard.settings_footer")
}
