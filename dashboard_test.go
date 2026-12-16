package main

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

func TestDashboardSelection(t *testing.T) {
	w := &workspace{repos: []repository{{Path: "apps/sample", Branch: "main", Upstream: "origin/main", Ahead: 1, PointerChanged: true}}, skipped: []string{"ignored"}}
	l := language("zh-CN")
	m := dashboard{w: w, l: l, choices: l.options(w.repos), prefs: map[string]string{"ui.theme": "mono"}, width: 80, height: 24}
	if got := m.View(); !strings.Contains(got, "apps/sample") || !strings.Contains(got, "快照差异") || !strings.Contains(got, "已跳过") || strings.Contains(got, "\x1b") {
		t.Fatal(got)
	}
	m.prefs["ui.style"] = "compact"
	m.Update(tea.WindowSizeMsg{Width: 25, Height: 18})
	if got := m.View(); strings.Contains(got, "apps/sample") || !strings.Contains(got, "推送") || lipgloss.Width(got) > 25 {
		t.Fatal(got)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if m.page != "confirm" || m.action != "" {
		t.Fatal("push without confirmation")
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	m.Update(tea.KeyMsg{Type: tea.KeyUp})
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if m.action != "quit" {
		t.Fatal(m.action)
	}
}

func TestDashboardCommit(t *testing.T) {
	root := seed(t, setup(t), "root")
	m := dashboard{root: root, choices: []choice{{"commit-push", "Commit and push"}}, width: 80}
	enter := tea.KeyMsg{Type: tea.KeyEnter}
	m.Update(enter)
	m.Update(enter)
	if m.page != "note" || m.action != "" {
		t.Fatal(m.page)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	m.Update(enter)
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("fix: 示例")})
	m.Update(enter)
	if m.action != "commit-push" || !m.d.push || m.d.message != "fix: 示例" || m.d.agent != nil {
		t.Fatalf("%+v", m.d)
	}
}
