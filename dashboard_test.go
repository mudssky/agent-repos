package main

import (
	"path/filepath"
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
	// Without a configured commitCommand, blank title stays on title input.
	m.Update(enter)
	m.Update(enter)
	if m.page != "title" || m.action != "" || m.d.agent != nil {
		t.Fatalf("unexpected blank submit without agent: page=%s action=%s agent=%v", m.page, m.action, m.d.agent)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	// With an explicit commitCommand configured, blank title enters optional note page.
	run(t, root, "config", "set", "commitCommand", `["claude","-p"]`)
	m.Update(enter)
	m.Update(enter)
	if m.page != "note" || m.action != "" || m.d.agent == nil {
		t.Fatalf("expected note page with configured commitCommand: page=%s agent=%v", m.page, m.d.agent)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	m.Update(enter)
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("fix: 示例")})
	m.Update(enter)
	if m.action != "commit-push" || !m.d.push || m.d.message != "fix: 示例" || m.d.agent != nil {
		t.Fatalf("%+v", m.d)
	}
}

func TestMenuPreferences(t *testing.T) {
	root := seed(t, setup(t), "root")
	run(t, root, "config", "set", "model", "my/model")
	cmd := command()
	if err := cmd.PersistentFlags().Set("directory", root); err != nil {
		t.Fatal(err)
	}
	m := dashboard{cmd: cmd, root: root, w: &workspace{repos: mustDiscover(t, root)}, prefs: map[string]string{}}
	key := func(k string) { m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(k)}) }
	key("?")
	if m.page != "help" {
		t.Fatal(m.page)
	}
	key("?")
	key("s")
	key("l")
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if m.l != "zh-CN" || m.err != nil {
		t.Fatal(m.l, m.err)
	}
	key("s")
	key("j")
	key("l")
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	_, cfg, err := localConfig(root)
	if err != nil || cfg["model"] != "my/model" || cfg["ui.language"] != "zh-CN" || cfg["ui.style"] != "dashboard" {
		t.Fatal(cfg, err)
	}
}

func TestAsyncRefresh(t *testing.T) {
	d := setup(t)
	remote := seed(t, d, "remote")
	root := filepath.Join(d, "local")
	mustGit(t, d, "clone", remote, root)
	head := mustGit(t, root, "rev-parse", "HEAD")
	advance(t, remote, "more")
	m := dashboard{root: root, w: &workspace{repos: mustDiscover(t, root)}, noFetch: true, prefs: map[string]string{"sync.fetchOnStart": "true"}}
	if m.Init() != nil {
		t.Fatal("ignored --no-fetch")
	}
	for _, mode := range []string{"cancel", "refresh", "offline"} {
		if mode == "offline" {
			mustGit(t, root, "remote", "set-url", "origin", filepath.Join(d, "unreachable"))
		}
		batch := m.startRefresh()().(tea.BatchMsg)
		m.Update(tea.KeyMsg{Type: tea.KeyEnter})
		if m.action != "" || m.page != "refresh" {
			t.Fatal("action during refresh")
		}
		if mode == "cancel" {
			m.Update(tea.KeyMsg{Type: tea.KeyEsc})
		}
		m.Update(batch[1]())
		if m.err != nil || m.action != "" || m.w.refreshed != (mode == "refresh") {
			t.Fatal(mode, m.err, m.action)
		}
		if mode == "refresh" {
			if m.choices[0].action != "behind" {
				t.Fatal(m.choices)
			}
		} else if m.page != "problem" {
			t.Fatal(m.page)
		}
		if mustGit(t, root, "rev-parse", "HEAD") != head {
			t.Fatal("HEAD moved")
		}
	}
}
