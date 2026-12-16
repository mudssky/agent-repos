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
			m.problem = m.l.text("Refresh failed. Check local state.", "刷新失败，请复核本地状态。") + "\n" + v.fetchErr.Error()
			if v.fetchErr == context.Canceled {
				m.problem = m.l.text("Refresh cancelled. Local state reloaded.", "已取消刷新，已重新读取本地状态。")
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
		return wrap(l.text("Workspace shortcuts\n\n↑↓ or j/k   Choose an action\nEnter       Confirm the selection\nr           Refresh tracking refs only\ns           Workspace settings\nd           Print detailed status and exit\nPgUp/PgDn   Scroll repositories\nEsc         Cancel or return\n\n↑ ahead · ↓ behind · Push includes existing commits. Only snapshot actions add submodule pointers.", "工作区快捷键\n\n↑↓ 或 j/k   移动光标\n回车        确认所选操作\nr           仅刷新远端跟踪分支\ns           工作区设置\nd           输出详细状态并退出\nPgUp/PgDn   滚动仓库列表\nEsc         取消或返回\n\n↑ 领先 · ↓ 落后。推送包含已有的领先提交。仅快照操作会额外暂存子模块指针。"))
	case "settings":
		return wrap(m.settingsView())
	case "refresh":
		return m.spin.View() + " " + wrap(l.text("Refreshing tracking refs…  Esc cancel", "正在刷新跟踪分支…  Esc 取消"))
	case "problem":
		return wrap(m.problem + "\n\n" + l.text("Esc to return", "Esc 返回"))
	}
	current := m.choices[m.cursor]
	if m.page != "" {
		prompt := l.text("Enter to push · Esc to cancel", "回车确认推送 · Esc 取消")
		switch m.page {
		case "title":
			prompt = l.text("Commit message (required)", "提交说明（必填）")
			if m.d.agent != nil {
				prompt = fmt.Sprintf(l.text("Commit message (blank to send staged diff to %s)", "提交说明（留空发送暂存差异给 %s）"), m.d.agent.label)
			}
		case "note":
			prompt = l.text("Additional instructions (optional)", "补充要求（留空使用默认提示词）")
		}
		view := m.accent(wrap(current.label)) + "\n\n" + wrap(prompt)
		if m.page != "confirm" {
			view += "\n" + m.field.View() + "\n" + fit(l.text("Enter confirm · Esc cancel", "回车确认 · Esc 取消"))
		}
		return view
	}
	s := l.summarize(m.w, m.verbose, m.verbose)
	compact := m.appearance("style") == "compact"
	title := filepath.Base(m.root) + "  /  " + s.title
	var rows []string
	if !compact || m.verbose {
		paths, branches := 0, 0
		for _, row := range s.rows {
			paths = max(paths, lipgloss.Width(row[0]))
			branches = max(branches, lipgloss.Width(row[1]))
		}
		column := func(value string, size int) string {
			value = ansi.Truncate(value, size, "…")
			return value + strings.Repeat(" ", max(0, size-lipgloss.Width(value)))
		}
		for _, row := range s.rows {
			line := "  " + column(row[0], min(paths, width*2/5)) + "  "
			if width >= 48 {
				line += column(row[1], min(branches, width/5)) + "  "
			}
			rows = append(rows, line+row[2])
		}
	}
	if len(s.pins) > 0 {
		row := fmt.Sprintf(l.text("  Snapshots differ (%d)", "  快照差异 (%d)"), len(s.pins))
		if !compact || m.verbose {
			row += "   " + strings.Join(s.pins, " · ")
		}
		rows = append(rows, row)
	}
	if len(m.w.skipped) > 0 {
		row := fmt.Sprintf(l.text("  Skipped (%d)   update=none", "  已跳过 (%d)   update=none"), len(m.w.skipped))
		if m.verbose {
			row += "   " + strings.Join(m.w.skipped, " · ")
		}
		rows = append(rows, row)
	}
	top := []string{m.accent(fit(title)), ansi.Wrap(s.counts, width, "")}
	footer := l.text("↑↓ move  Enter select  ? help  s settings  r refresh  Esc exit", "↑↓ 移动  回车选择  ? 帮助  s 设置  r 刷新  Esc 退出")
	if m.notice != "" {
		footer = m.notice + " → agent-repos update  ·  " + footer
	}
	count := len(m.choices)
	heading := fmt.Sprintf(l.text("Actions  %d/%d", "操作  %d/%d"), m.cursor+1, count)
	if m.cursor == 0 {
		heading += l.text("  ·  Recommended", "  ·  推荐")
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

var menuSettings = []string{"ui.language", "ui.style", "ui.theme", "sync.fetchOnStart"}

func (m *dashboard) selectSetting(index int) {
	m.setting = index
	key := menuSettings[index]
	m.option = max(0, slices.Index(preferences[key], m.prefs[key]))
}

func (m *dashboard) settingKey(key string) tea.Cmd {
	name := menuSettings[m.setting]
	values := preferences[name]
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
	labels := []string{l.text("Language", "语言"), l.text("Layout", "风格"), l.text("Theme", "主题"), l.text("Fetch on startup", "启动刷新")}
	rows := []string{l.text("Workspace settings", "工作区设置") + "  ·  " + localName, ""}
	for i, name := range menuSettings {
		prefix, value := "  ", m.prefs[name]
		if value == "" {
			value = preferences[name][0]
		}
		if i == m.setting {
			prefix = "› "
			value = "‹ " + preferences[name][m.option] + " ›"
		}
		rows = append(rows, prefix+labels[i]+"   "+value)
	}
	return strings.Join(rows, "\n") + l.text("\n\n↑↓ setting   ←→ value   Enter save row   Esc cancel\nFlags and AGENT_REPOS_LANG override saved values.", "\n\n↑↓ 选择设置   ←→ 切换值   回车保存当前项   Esc 取消\n命令行选项及 AGENT_REPOS_LANG 优先。")
}
