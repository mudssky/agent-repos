package ui

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/mudssky/agent-repos/internal/workspace"
)

type browserRepoAction struct {
	id    string
	label string
}

func (m *Dashboard) buildRepoActionMenu(r workspace.Repository) []browserRepoAction {
	l := m.L
	var actions []browserRepoAction
	if r.Missing || r.IsLazyUncloned() {
		if !r.IsExplicitOnly() && r.EffectiveURL() != "" {
			actions = append(actions, browserRepoAction{id: "init", label: l.T("dashboard.action.init_repo")})
		}
		actions = append(actions, browserRepoAction{id: "sync_all", label: l.T("dashboard.action.sync_all")})
		return actions
	}
	actions = append(actions, browserRepoAction{
		id:    "git_tool",
		label: l.Tf("dashboard.action.open_git_tool", m.gitToolDisplayName()),
	})
	if !r.IsExplicitOnly() {
		actions = append(actions, browserRepoAction{id: "sync_repo", label: l.T("dashboard.action.sync_repo")})
	}
	actions = append(actions, browserRepoAction{id: "fetch_repo", label: l.T("dashboard.action.fetch_repo")})
	if r.Ahead > 0 && r.Conflicts == 0 && !r.IsExplicitOnly() {
		actions = append(actions, browserRepoAction{id: "push_repo", label: l.Tf("dashboard.action.push_repo", r.Ahead)})
	}
	actions = append(actions,
		browserRepoAction{id: "open_shell", label: l.T("dashboard.action.open_shell")},
		browserRepoAction{id: "rescan_repo", label: l.T("dashboard.action.rescan_repo")},
		browserRepoAction{id: "sync_all", label: l.T("dashboard.action.sync_all")},
	)
	return actions
}

func (m *Dashboard) openRepoActionMenu() {
	if _, ok := m.selectedRepo(); !ok {
		return
	}
	m.browserActionOpen = true
	m.browserActionIdx = 0
}

func (m *Dashboard) handleRepoActionMenuKey(keyStr string) tea.Cmd {
	r, ok := m.selectedRepo()
	if !ok {
		m.browserActionOpen = false
		return nil
	}
	items := m.buildRepoActionMenu(r)
	if len(items) == 0 {
		m.browserActionOpen = false
		return nil
	}
	switch keyStr {
	case keyEsc, "q", "a":
		m.browserActionOpen = false
		return nil
	case "j", keyDown:
		m.browserActionIdx = (m.browserActionIdx + 1) % len(items)
		return nil
	case "k", keyUp:
		m.browserActionIdx = (m.browserActionIdx + len(items) - 1) % len(items)
		return nil
	case keyEnter, " ":
		idx := min(max(0, m.browserActionIdx), len(items)-1)
		m.browserActionOpen = false
		return m.executeBrowserRepoAction(r, items[idx].id)
	case "1", "2", "3", "4", "5", "6", "7", "8", "9":
		idx := int(keyStr[0] - '1')
		if idx < len(items) {
			m.browserActionOpen = false
			return m.executeBrowserRepoAction(r, items[idx].id)
		}
		return nil
	default:
		return nil
	}
}

func (m *Dashboard) executeBrowserRepoAction(r workspace.Repository, actionID string) tea.Cmd {
	switch actionID {
	case "git_tool":
		return m.triggerOpenGitTool()
	case "sync_repo":
		return m.triggerSyncSelectedRepo()
	case "fetch_repo":
		m.browserStatus = m.L.Tf("dashboard.browser.fetching_repo", r.Path)
		return fetchSingleRepoCmd(r)
	case "push_repo":
		if m.W != nil && len(m.W.IncompleteRepos()) > 0 {
			m.browserStatus = m.L.T("dashboard.browser.write_locked")
			return nil
		}
		m.browserStatus = m.L.Tf("dashboard.browser.pushing_repo", r.Path)
		return pushSingleRepoCmd(r)
	case "open_shell":
		return m.triggerOpenRepoShell(r)
	case "init":
		return m.triggerInitSelectedRepo()
	case "rescan_repo":
		return m.triggerRescanSelectedRepo()
	case "sync_all":
		return m.triggerSyncWorkspace()
	default:
		return nil
	}
}

func (m *Dashboard) triggerOpenRepoShell(r workspace.Repository) tea.Cmd {
	if r.Missing || r.IsLazyUncloned() || r.Dir == "" {
		m.browserStatus = m.L.Tf("dashboard.browser.not_cloned_hint", r.Path)
		return nil
	}
	cmd, _, err := buildRepoShellCommand(r.Dir)
	if err != nil {
		m.browserStatus = err.Error()
		return nil
	}
	repoPath := r.Path
	return tea.ExecProcess(cmd, func(execErr error) tea.Msg {
		return gitToolDoneMsg{path: repoPath, err: execErr}
	})
}

func (m *Dashboard) renderRepoActionModal(baseView string, width, height int, th tuiTheme) string {
	r, ok := m.selectedRepo()
	if !ok {
		return baseView
	}
	l := m.L
	items := m.buildRepoActionMenu(r)
	name := r.Path
	if name == "." {
		name = l.T("common.root")
	}
	title := fmt.Sprintf("%s · %s", l.T("dashboard.action.title"), name)
	footer := l.T("dashboard.action.footer")
	modalInner := min(max(38, width-12), 56)

	lines := make([]string, 0, len(items)+1)
	lines = append(lines, th.style(th.pal.dim, ansi.Truncate(fmt.Sprintf("%s  ·  %s", r.Branch, repoBriefState(l, r)), modalInner, "…")), "")
	for i, item := range items {
		selected := i == m.browserActionIdx
		prefix := "  "
		if selected {
			prefix = "▌ "
		}
		rowText := fmt.Sprintf("%s%d. %s", prefix, i+1, item.label)
		if selected {
			pad := max(0, modalInner-lipgloss.Width(rowText))
			lines = append(lines, th.style(th.selectedRow, rowText+strings.Repeat(" ", pad)))
		} else {
			lines = append(lines, rowText)
		}
	}
	return compositeCenteredModal(baseView, title, footer, lines, width, height, th)
}
