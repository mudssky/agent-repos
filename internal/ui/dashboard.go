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
		return Overview(l, out, w, true)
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
