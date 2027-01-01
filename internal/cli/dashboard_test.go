package cli

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/mudssky/agent-repos/internal/config"
	"github.com/mudssky/agent-repos/internal/i18n"
	"github.com/mudssky/agent-repos/internal/ui"
	"github.com/mudssky/agent-repos/internal/workspace"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

func TestDashboardSelection(t *testing.T) {
	t.Parallel()
	w := &workspace.Workspace{Repos: []workspace.Repository{{Path: "apps/sample", Branch: "main", Upstream: "origin/main", Ahead: 1, PointerChanged: true}}, Skipped: []string{"ignored"}}
	l := i18n.Language("zh-CN")
	m := ui.Dashboard{W: w, L: l, Choices: workspace.Options(l, w.Repos), Prefs: map[string]string{"ui.theme": "mono"}, Width: 80, Height: 24}
	if got := m.View(); !strings.Contains(got, "apps/sample") || !strings.Contains(got, "快照差异") || !strings.Contains(got, "已跳过") || strings.Contains(got, "\x1b") {
		t.Fatal(got)
	}
	m.Prefs["ui.style"] = "compact"
	m.Update(tea.WindowSizeMsg{Width: 25, Height: 18})
	if got := m.View(); strings.Contains(got, "apps/sample") || !strings.Contains(got, "推送") || lipgloss.Width(got) > 25 {
		t.Fatal(got)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if m.Page != "confirm" || m.Action != "" {
		t.Fatal("push without confirmation")
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	m.Update(tea.KeyMsg{Type: tea.KeyUp})
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if m.Action != "quit" {
		t.Fatal(m.Action)
	}
}

func TestDashboardCommit(t *testing.T) {
	t.Parallel()
	root := seed(t, setup(t), "root")
	m := ui.Dashboard{Root: root, Choices: []workspace.Choice{{Action: "commit-push", Label: "Commit and push"}}, Width: 80}
	enter := tea.KeyMsg{Type: tea.KeyEnter}
	// Without a configured commitCommand, blank title stays on title input.
	m.Update(enter)
	m.Update(enter)
	if m.Page != "title" || m.Action != "" || m.Delivery.Agent != nil {
		t.Fatalf("unexpected blank submit without agent: page=%s action=%s agent=%v", m.Page, m.Action, m.Delivery.Agent)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	// With an explicit commitCommand configured, blank title enters optional note page.
	run(t, root, "config", "set", "commitCommand", `["claude","-p"]`)
	m.Update(enter)
	m.Update(enter)
	if m.Page != "note" || m.Action != "" || m.Delivery.Agent == nil {
		t.Fatalf("expected note page with configured commitCommand: page=%s agent=%v", m.Page, m.Delivery.Agent)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	m.Update(enter)
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("fix: 示例")})
	m.Update(enter)
	if m.Action != "commit-push" || !m.Delivery.Push || m.Delivery.Message != "fix: 示例" || m.Delivery.Agent != nil {
		t.Fatalf("%+v", m.Delivery)
	}
}

func TestMenuPreferences(t *testing.T) {
	t.Parallel()
	root := seed(t, setup(t), "root")
	run(t, root, "config", "set", "model", "my/model")
	cmd := NewCommand()
	if err := cmd.PersistentFlags().Set("directory", root); err != nil {
		t.Fatal(err)
	}
	m := ui.Dashboard{Cmd: cmd, Root: root, W: &workspace.Workspace{Repos: mustDiscover(t, root)}, Prefs: map[string]string{}}
	key := func(k string) { m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(k)}) }
	key("?")
	if m.Page != "help" {
		t.Fatal(m.Page)
	}
	key("?")
	key("s")
	key("l")
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if m.L != "zh-CN" || m.Err != nil {
		t.Fatal(m.L, m.Err)
	}
	key("s")
	key("j")
	key("l")
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	cfg, err := config.Settings(root)
	if err != nil || cfg["model"] != "my/model" || cfg["ui.language"] != "zh-CN" || cfg["ui.style"] != "dashboard" {
		t.Fatal(cfg, err)
	}
}

func TestAsyncRefresh(t *testing.T) {
	t.Parallel()
	d := setup(t)
	remote := seed(t, d, "remote")
	root := filepath.Join(d, "local")
	mustGit(t, d, "clone", remote, root)
	head := mustGit(t, root, "rev-parse", "HEAD")
	advance(t, remote, "more")
	m := ui.Dashboard{Root: root, W: &workspace.Workspace{Repos: mustDiscover(t, root)}, NoFetch: true, Prefs: map[string]string{"sync.fetchOnStart": "true"}}
	if m.Init() != nil {
		t.Fatal("ignored --no-fetch")
	}
	for _, mode := range []string{"cancel", "refresh", "offline"} {
		if mode == "offline" {
			mustGit(t, root, "remote", "set-url", "origin", filepath.Join(d, "unreachable"))
		}
		batch := m.StartRefresh()().(tea.BatchMsg)
		m.Update(tea.KeyMsg{Type: tea.KeyEnter})
		if m.Action != "" || m.Page != "refresh" {
			t.Fatal("action during refresh")
		}
		if mode == "cancel" {
			m.Update(tea.KeyMsg{Type: tea.KeyEsc})
		}
		m.Update(batch[1]())
		if m.Err != nil || m.Action != "" || m.W.Refreshed != (mode == "refresh") {
			t.Fatal(mode, m.Err, m.Action)
		}
		if mode == "refresh" {
			if m.Choices[0].Action != "behind" {
				t.Fatal(m.Choices)
			}
		} else if m.Page != "problem" {
			t.Fatal(m.Page)
		}
		if mustGit(t, root, "rev-parse", "HEAD") != head {
			t.Fatal("HEAD moved")
		}
	}
}
