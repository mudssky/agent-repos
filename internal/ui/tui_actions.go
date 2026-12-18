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

func (m *Dashboard) selectedCount() int {
	return len(m.selectedPaths)
}

func (m *Dashboard) isPathSelected(p string) bool {
	return m.selectedPaths != nil && m.selectedPaths[p]
}

func (m *Dashboard) clearSelections() {
	m.selectedPaths = nil
}

func (m *Dashboard) selectedBatchRepos() []workspace.Repository {
	if len(m.selectedPaths) == 0 {
		return nil
	}
	all := m.browserSourceRepos()
	out := make([]workspace.Repository, 0, len(m.selectedPaths))
	for _, r := range all {
		if m.selectedPaths[r.Path] {
			out = append(out, r)
		}
	}
	return out
}

func (m *Dashboard) toggleCurrentSelection() {
	m.ensureBrowserState()
	rows := m.buildBrowserRows()
	row, ok := m.selectedBrowserRow(rows)
	if !ok {
		return
	}
	if row.isGroup {
		m.toggleGroupSelection(row.groupID)
		return
	}
	if m.selectedPaths == nil {
		m.selectedPaths = map[string]bool{}
	}
	if m.selectedPaths[row.repo.Path] {
		delete(m.selectedPaths, row.repo.Path)
	} else {
		m.selectedPaths[row.repo.Path] = true
	}
}

func (m *Dashboard) toggleCurrentGroupSelection() {
	rows := m.buildBrowserRows()
	row, ok := m.selectedBrowserRow(rows)
	if !ok {
		return
	}
	m.toggleGroupSelection(row.groupID)
}

func (m *Dashboard) toggleGroupSelection(gid string) {
	groups := m.buildBrowserGroups()
	var members []workspace.Repository
	for _, g := range groups {
		if g.id == gid {
			members = g.repos
			break
		}
	}
	if len(members) == 0 {
		return
	}
	if m.selectedPaths == nil {
		m.selectedPaths = map[string]bool{}
	}
	allSelected := true
	for _, r := range members {
		if !m.selectedPaths[r.Path] {
			allSelected = false
			break
		}
	}
	for _, r := range members {
		if allSelected {
			delete(m.selectedPaths, r.Path)
		} else {
			m.selectedPaths[r.Path] = true
		}
	}
}

func (m *Dashboard) buildRepoActionMenu(r workspace.Repository) []browserRepoAction {
	l := m.L
	if r.IsDirLink() {
		return []browserRepoAction{
			{id: "live_grep", label: l.T("dashboard.action.live_grep")},
			{id: "open_shell", label: l.T("dashboard.action.open_dir_shell")},
			{id: "rescan_repo", label: l.T("dashboard.action.rescan_dir")},
			{id: "sync_all", label: l.T("dashboard.action.sync_all")},
		}
	}
	var actions []browserRepoAction
	if r.Missing || r.IsLazyUncloned() {
		if !r.IsExplicitOnly() && r.EffectiveURL() != "" {
			actions = append(actions, browserRepoAction{id: "init", label: l.T("dashboard.action.init_repo")})
		}
		actions = append(actions,
			browserRepoAction{id: "run_script", label: l.T("dashboard.action.run_script")},
			browserRepoAction{id: "sync_all", label: l.T("dashboard.action.sync_all")},
		)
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
		browserRepoAction{id: "run_script", label: l.T("dashboard.action.run_script")},
		browserRepoAction{id: "open_shell", label: l.T("dashboard.action.open_shell")},
		browserRepoAction{id: "rescan_repo", label: l.T("dashboard.action.rescan_repo")},
		browserRepoAction{id: "sync_all", label: l.T("dashboard.action.sync_all")},
	)
	return actions
}

func (m *Dashboard) buildBatchActionMenu(selected []workspace.Repository) []browserRepoAction {
	l := m.L
	syncable, fetchable, initable, runtimeSkipped := partitionBatchRepos(selected)
	var actions []browserRepoAction
	if len(syncable) > 0 {
		label := l.Tf("dashboard.batch.sync_selected", len(syncable))
		if runtimeSkipped > 0 {
			label += l.Tf("dashboard.batch.runtime_skip_suffix", runtimeSkipped)
		}
		actions = append(actions, browserRepoAction{id: "batch_sync", label: label})
	}
	if len(fetchable) > 0 {
		actions = append(actions, browserRepoAction{id: "batch_fetch", label: l.Tf("dashboard.batch.fetch_selected", len(fetchable))})
	}
	if len(initable) > 0 {
		actions = append(actions, browserRepoAction{id: "batch_init", label: l.Tf("dashboard.batch.init_selected", len(initable))})
	}
	actions = append(actions,
		browserRepoAction{id: "run_script", label: l.Tf("dashboard.batch.run_script", len(selected))},
		browserRepoAction{id: "clear_selection", label: l.T("dashboard.batch.clear_selection")},
	)
	return actions
}

func partitionBatchRepos(selected []workspace.Repository) (syncable, fetchable, initable []workspace.Repository, runtimeSkipped int) {
	for _, r := range selected {
		if r.IsDirLink() {
			runtimeSkipped++
			continue
		}
		if r.IsExplicitOnly() {
			runtimeSkipped++
			if !r.Missing && workspace.CanRefresh(r) {
				fetchable = append(fetchable, r)
			}
			continue
		}
		if r.Missing || r.IsLazyUncloned() {
			if r.EffectiveURL() != "" {
				initable = append(initable, r)
			}
			continue
		}
		syncable = append(syncable, r)
		if workspace.CanRefresh(r) {
			fetchable = append(fetchable, r)
		}
	}
	return syncable, fetchable, initable, runtimeSkipped
}

func (m *Dashboard) openRepoActionMenu() {
	if m.selectedCount() > 0 {
		m.browserActionOpen = true
		m.browserActionIdx = 0
		return
	}
	if _, ok := m.selectedRepo(); !ok {
		return
	}
	m.browserActionOpen = true
	m.browserActionIdx = 0
}

func (m *Dashboard) handleRepoActionMenuKey(keyStr string) tea.Cmd {
	var items []browserRepoAction
	var targetRepo workspace.Repository
	batch := m.selectedBatchRepos()
	if len(batch) > 0 {
		items = m.buildBatchActionMenu(batch)
	} else {
		r, ok := m.selectedRepo()
		if !ok {
			m.browserActionOpen = false
			return nil
		}
		targetRepo = r
		items = m.buildRepoActionMenu(r)
	}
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
		return m.executeModalAction(targetRepo, batch, items[idx].id)
	case "1", "2", "3", "4", "5", "6", "7", "8", "9":
		idx := int(keyStr[0] - '1')
		if idx < len(items) {
			m.browserActionOpen = false
			return m.executeModalAction(targetRepo, batch, items[idx].id)
		}
		return nil
	default:
		return nil
	}
}

func (m *Dashboard) executeModalAction(r workspace.Repository, batch []workspace.Repository, actionID string) tea.Cmd {
	switch actionID {
	case "batch_sync":
		if m.W != nil && len(m.W.IncompleteRepos()) > 0 {
			m.browserStatus = m.L.T("dashboard.browser.write_locked")
			return nil
		}
		syncable, _, _, _ := partitionBatchRepos(batch)
		if len(syncable) == 0 {
			return nil
		}
		m.browserStatus = m.L.Tf("dashboard.batch.syncing", len(syncable))
		return batchSyncReposCmd(syncable, m.browserSourceRepos())
	case "batch_fetch":
		_, fetchable, _, _ := partitionBatchRepos(batch)
		return m.startAsyncFetchRepos(fetchable)
	case "batch_init":
		_, _, initable, _ := partitionBatchRepos(batch)
		if len(initable) == 0 {
			return nil
		}
		m.browserStatus = m.L.Tf("dashboard.batch.initing", len(initable))
		return batchInitReposCmd(m.Root, initable)
	case "clear_selection":
		m.clearSelections()
		return nil
	case "run_script":
		return m.openScriptPicker()
	default:
		return m.executeBrowserRepoAction(r, actionID)
	}
}

func (m *Dashboard) executeBrowserRepoAction(r workspace.Repository, actionID string) tea.Cmd {
	switch actionID {
	case "live_grep":
		return m.openLiveGrep()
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
		return m.promptSyncAllConfirm()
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

type repoActionModalState struct {
	title  string
	footer string
	lines  []string
	items  []browserRepoAction
	target workspace.Repository
	batch  []workspace.Repository
	ok     bool
}

func (m *Dashboard) buildRepoActionModalState(width int, th tuiTheme) repoActionModalState {
	l := m.L
	var state repoActionModalState
	var subtitle string
	if batch := m.selectedBatchRepos(); len(batch) > 0 {
		state.batch = batch
		state.items = m.buildBatchActionMenu(batch)
		state.title = l.Tf("dashboard.batch.title", len(batch))
		subtitle = l.Tf("dashboard.batch.subtitle", len(batch))
	} else {
		r, ok := m.selectedRepo()
		if !ok {
			return state
		}
		state.target = r
		state.items = m.buildRepoActionMenu(r)
		name := r.Path
		if name == "." {
			name = l.T("common.root")
		}
		state.title = fmt.Sprintf("%s · %s", l.T("dashboard.action.title"), name)
		if r.IsDirLink() {
			subtitle = fmt.Sprintf("%s  ·  %s", repoBriefState(l, r), shortenHomePath(r.Dir))
		} else {
			subtitle = fmt.Sprintf("%s  ·  %s", r.Branch, repoBriefState(l, r))
		}
	}

	state.footer = l.T("dashboard.action.footer")
	desiredW := min(max(52, width*58/100), 82)
	for i, item := range state.items {
		rowW := lipgloss.Width(fmt.Sprintf("▌ %d. %s", i+1, item.label)) + 4
		if rowW > desiredW {
			desiredW = rowW
		}
	}
	modalInner := modalInnerWidth(width, desiredW, state.title, state.footer)
	lines := make([]string, 0, len(state.items)+2)
	lines = append(lines, th.style(th.pal.dim, ansi.Truncate(subtitle, modalInner, "…")), "")
	for i, item := range state.items {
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
	state.lines = lines
	state.ok = true
	return state
}

func (m *Dashboard) renderRepoActionModal(baseView string, width, height int, th tuiTheme) string {
	st := m.buildRepoActionModalState(width, th)
	if !st.ok {
		return baseView
	}
	return compositeCenteredModal(baseView, st.title, st.footer, st.lines, width, height, th)
}
