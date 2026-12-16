package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

type dashboard struct {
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

func (m *dashboard) Init() tea.Cmd { return nil }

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
	case tea.WindowSizeMsg:
		m.width, m.height = v.Width, v.Height
		m.field.Width = max(1, m.width-5)
	case tea.KeyMsg:
		key := v.String()
		switch key {
		case "ctrl+c":
			return m, tea.Quit
		case "esc":
			if m.page != "" {
				m.page = ""
				return m, nil
			}
			return m, tea.Quit
		case "enter":
			return m, m.choose()
		}
		if m.page == "" {
			switch key {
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
	theme := m.prefs["ui.theme"]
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
	s := l.summarize(m.w, m.verbose)
	compact := m.prefs["ui.style"] == "compact"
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
	footer := l.text("↑↓ move   Enter select   d details   Esc exit", "↑↓ 移动   回车选择   d 明细   Esc 退出")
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
