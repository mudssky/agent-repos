package ui

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/mudssky/agent-repos/internal/config"
	"github.com/mudssky/agent-repos/internal/i18n"
	"github.com/mudssky/agent-repos/internal/workspace"
)

const (
	browserGroupAttention = "attention"
	browserGroupClean     = "clean"
	browserGroupMissing   = "missing"
	browserGroupDeferred  = "deferred"
	browserGroupRuntime   = "runtime"

	browserPaneTree    = 0
	browserPanePreview = 1

	chordWaitTimeout = 220 * time.Millisecond
	twoPaneMinWidth  = 88
)

type browserGroup struct {
	id    string
	repos []workspace.Repository
}

type browserRow struct {
	isGroup bool
	groupID string
	count   int
	repo    workspace.Repository
}

type chordTimeoutMsg struct {
	seq int
	key string
}

func (m *Dashboard) effectiveKeyMap() TUIKeyMap {
	if !m.keyMapLoaded {
		km, err := ResolveTUIKeyMap(m.TUIConfig)
		if err != nil {
			km = DefaultTUIKeyMap()
		}
		m.keyMap = km
		m.keyMapLoaded = true
	}
	return m.keyMap
}

func (m *Dashboard) gitToolDisplayName() string {
	if len(m.TUIConfig.GitTool) > 0 && strings.TrimSpace(m.TUIConfig.GitTool[0]) != "" {
		return filepath.Base(m.TUIConfig.GitTool[0])
	}
	return config.DefaultTUIGitTool
}

func (m *Dashboard) ensureBrowserState() {
	if m.groupCollapsed == nil {
		m.groupCollapsed = map[string]bool{
			browserGroupAttention: false,
			browserGroupClean:     true,
			browserGroupMissing:   true,
			browserGroupDeferred:  true,
			browserGroupRuntime:   true,
		}
	}
	if m.previewCache == nil {
		m.previewCache = map[string]repoPreviewData{}
	}
	if m.repoFilter.Width <= 0 {
		m.repoFilter = textinput.New()
		m.repoFilter.Width = max(1, m.Width-12)
	}
}

func (m *Dashboard) browserSourceRepos() []workspace.Repository {
	if len(m.AllRepos) > 0 {
		return m.AllRepos
	}
	if m.W == nil {
		return nil
	}
	return m.W.Repos
}

func classifyBrowserGroup(r workspace.Repository) string {
	switch {
	case r.IsExplicitOnly():
		return browserGroupRuntime
	case r.IsLazyUncloned() || r.IsScanDeferred():
		return browserGroupDeferred
	case r.Missing:
		return browserGroupMissing
	case IsNoteworthyRepo(r):
		return browserGroupAttention
	default:
		return browserGroupClean
	}
}

func (m *Dashboard) buildBrowserGroups() []browserGroup {
	source := m.browserSourceRepos()
	if len(source) == 0 {
		return nil
	}
	q := strings.ToLower(strings.TrimSpace(m.RepoQuery))
	buckets := map[string][]workspace.Repository{}
	for _, r := range SortReposByPriority(source) {
		gid := classifyBrowserGroup(r)
		if m.RepoDirtyOnly && gid != browserGroupAttention {
			continue
		}
		if q != "" && !repoMatchesBrowserQuery(r, q) {
			continue
		}
		buckets[gid] = append(buckets[gid], r)
	}
	order := []string{
		browserGroupAttention,
		browserGroupClean,
		browserGroupMissing,
		browserGroupDeferred,
		browserGroupRuntime,
	}
	groups := make([]browserGroup, 0, len(order))
	for _, gid := range order {
		if len(buckets[gid]) > 0 {
			groups = append(groups, browserGroup{id: gid, repos: buckets[gid]})
		}
	}
	return groups
}

func (m *Dashboard) isGroupCollapsed(gid string, hasAttention bool) bool {
	if strings.TrimSpace(m.RepoQuery) != "" || m.RepoDirtyOnly {
		return false
	}
	if gid == browserGroupClean && !hasAttention && m.groupCollapsed[gid] && !m.cleanFoldTouched {
		return false
	}
	return m.groupCollapsed[gid]
}

func (m *Dashboard) buildBrowserRows() []browserRow {
	m.ensureBrowserState()
	groups := m.buildBrowserGroups()
	hasAttention := false
	for _, g := range groups {
		if g.id == browserGroupAttention {
			hasAttention = true
			break
		}
	}
	rows := make([]browserRow, 0, len(groups)*4)
	for _, g := range groups {
		rows = append(rows, browserRow{isGroup: true, groupID: g.id, count: len(g.repos)})
		if !m.isGroupCollapsed(g.id, hasAttention) {
			for _, r := range g.repos {
				rows = append(rows, browserRow{isGroup: false, groupID: g.id, repo: r})
			}
		}
	}
	return rows
}

func (m *Dashboard) selectedBrowserRow(rows []browserRow) (browserRow, bool) {
	if len(rows) == 0 {
		return browserRow{}, false
	}
	idx := min(max(0, m.RepoCursor), len(rows)-1)
	return rows[idx], true
}

func (m *Dashboard) openRepoBrowser() tea.Cmd {
	m.Page = pageRepos
	m.filtering = false
	m.browserPane = browserPaneTree
	m.previewScroll = 0
	m.pendingKey = ""
	m.ensureBrowserState()
	rows := m.buildBrowserRows()
	m.RepoCursor = 0
	m.RepoScroll = 0
	for i, row := range rows {
		if !row.isGroup {
			m.RepoCursor = i
			break
		}
	}
	if row, ok := m.selectedBrowserRow(rows); ok && !row.isGroup {
		return m.schedulePreview(&row.repo)
	}
	return nil
}

// FilteredRepos returns workspace repositories ordered by priority and matching the
// active browser dirty-only toggle and search query across path, description, tags, remote, branch, and kind.
func (m *Dashboard) FilteredRepos() []workspace.Repository {
	if m.W == nil {
		return nil
	}
	ordered := SortReposByPriority(m.W.Repos)
	q := strings.ToLower(strings.TrimSpace(m.RepoQuery))
	var out []workspace.Repository
	for _, r := range ordered {
		if m.RepoDirtyOnly && !IsNoteworthyRepo(r) {
			continue
		}
		if q != "" && !repoMatchesBrowserQuery(r, q) {
			continue
		}
		out = append(out, r)
	}
	return out
}

func repoMatchesBrowserQuery(r workspace.Repository, q string) bool {
	if strings.Contains(strings.ToLower(r.Path), q) ||
		strings.Contains(strings.ToLower(r.Desc), q) ||
		strings.Contains(strings.ToLower(r.Remote), q) ||
		strings.Contains(strings.ToLower(r.Branch), q) ||
		strings.Contains(strings.ToLower(r.Kind), q) {
		return true
	}
	for _, tag := range r.Tags {
		if strings.Contains(strings.ToLower(tag), q) {
			return true
		}
	}
	return false
}

func (m *Dashboard) repoBrowserKey(msg tea.Msg, keyStr string) tea.Cmd {
	m.ensureBrowserState()
	if m.browserHelp {
		if keyStr == keyEsc || keyStr == "?" || keyStr == "q" || keyStr == keyEnter {
			m.browserHelp = false
		}
		return nil
	}
	if m.filtering {
		return m.handleBrowserFilterKey(msg, keyStr)
	}
	km := m.effectiveKeyMap()
	if m.pendingKey != "" {
		chord := m.pendingKey + keyStr
		m.pendingKey = ""
		if cmd, handled := m.dispatchBrowserAction(km, chord); handled {
			return cmd
		}
		return nil
	}
	if km.IsChordPrefix(keyStr) {
		m.pendingKey = keyStr
		if km.HasSingleKeyAction(keyStr) {
			m.chordSeq++
			seq := m.chordSeq
			pending := keyStr
			return tea.Tick(chordWaitTimeout, func(time.Time) tea.Msg {
				return chordTimeoutMsg{seq: seq, key: pending}
			})
		}
		return nil
	}
	if keyStr == keyEsc {
		return m.handleBrowserEsc()
	}
	cmd, _ := m.dispatchBrowserAction(km, keyStr)
	return cmd
}

func (m *Dashboard) handleChordTimeout(v chordTimeoutMsg) tea.Cmd {
	if m.Page != pageRepos || m.pendingKey == "" || m.pendingKey != v.key || m.chordSeq != v.seq {
		return nil
	}
	keyStr := m.pendingKey
	m.pendingKey = ""
	cmd, _ := m.dispatchBrowserAction(m.effectiveKeyMap(), keyStr)
	return cmd
}

func (m *Dashboard) handleBrowserFilterKey(msg tea.Msg, keyStr string) tea.Cmd {
	switch keyStr {
	case keyEnter:
		m.filtering = false
		m.repoFilter.Blur()
		return m.scheduleSelectedPreview()
	case keyEsc:
		m.filtering = false
		m.RepoQuery = ""
		m.repoFilter.SetValue("")
		m.repoFilter.Blur()
		m.RepoCursor, m.RepoScroll = 0, 0
		return m.scheduleSelectedPreview()
	default:
		var cmd tea.Cmd
		m.repoFilter, cmd = m.repoFilter.Update(msg)
		m.RepoQuery = strings.TrimSpace(m.repoFilter.Value())
		m.RepoCursor, m.RepoScroll = 0, 0
		return cmd
	}
}

func (m *Dashboard) handleBrowserEsc() tea.Cmd {
	if m.browserPane == browserPanePreview {
		m.browserPane = browserPaneTree
		return nil
	}
	if m.RepoQuery != "" {
		m.RepoQuery = ""
		m.repoFilter.SetValue("")
		m.RepoCursor, m.RepoScroll = 0, 0
		return m.scheduleSelectedPreview()
	}
	if m.RepoDirtyOnly {
		m.RepoDirtyOnly = false
		m.RepoCursor, m.RepoScroll = 0, 0
		return m.scheduleSelectedPreview()
	}
	if m.StandaloneTUI {
		return tea.Quit
	}
	m.Page = ""
	return nil
}

func (m *Dashboard) dispatchBrowserAction(km TUIKeyMap, seq string) (tea.Cmd, bool) {
	switch {
	case MatchKey(seq, km.Quit):
		return tea.Quit, true
	case MatchKey(seq, km.Back):
		if m.StandaloneTUI {
			return tea.Quit, true
		}
		m.Page = ""
		return nil, true
	case MatchKey(seq, km.Help):
		m.browserHelp = true
		return nil, true
	case MatchKey(seq, km.SwitchPane):
		if m.Width >= twoPaneMinWidth {
			if m.browserPane == browserPaneTree {
				m.browserPane = browserPanePreview
			} else {
				m.browserPane = browserPaneTree
			}
		}
		return nil, true
	case MatchKey(seq, km.Search):
		m.filtering = true
		m.browserPane = browserPaneTree
		m.repoFilter.Width = max(1, m.Width-12)
		m.repoFilter.SetValue(m.RepoQuery)
		return m.repoFilter.Focus(), true
	case MatchKey(seq, km.ToggleDirty):
		m.RepoDirtyOnly = !m.RepoDirtyOnly
		m.RepoCursor, m.RepoScroll = 0, 0
		return m.focusFirstRepoOrPreview(), true
	case MatchKey(seq, km.ToggleMissing):
		return m.toggleMissingGroup(), true
	case MatchKey(seq, km.OpenAllFolds):
		return m.setAllGroupFolds(false), true
	case MatchKey(seq, km.CloseAllFolds):
		return m.setAllGroupFolds(true), true
	}
	if cmd, handled := m.dispatchBrowserMotion(km, seq); handled {
		return cmd, true
	}
	return m.dispatchBrowserRepoAction(km, seq)
}

func (m *Dashboard) moveBrowserCursor(rows []browserRow, delta int, wrap bool) tea.Cmd {
	if m.browserPane == browserPanePreview {
		m.previewScroll = max(0, m.previewScroll+delta)
		return nil
	}
	if len(rows) > 0 {
		if wrap {
			m.RepoCursor = (m.RepoCursor + delta + len(rows)) % len(rows)
		} else {
			m.RepoCursor = min(max(0, m.RepoCursor+delta), len(rows)-1)
		}
		m.previewScroll = 0
	}
	return m.scheduleSelectedPreview()
}

func (m *Dashboard) dispatchBrowserMotion(km TUIKeyMap, seq string) (tea.Cmd, bool) {
	rows := m.buildBrowserRows()
	halfStep := max(3, (m.Height-6)/2)
	switch {
	case MatchKey(seq, km.Down):
		return m.moveBrowserCursor(rows, 1, true), true
	case MatchKey(seq, km.Up):
		return m.moveBrowserCursor(rows, -1, true), true
	case MatchKey(seq, km.Top):
		if m.browserPane == browserPanePreview {
			m.previewScroll = 0
			return nil, true
		}
		m.RepoCursor, m.RepoScroll, m.previewScroll = 0, 0, 0
		return m.scheduleSelectedPreview(), true
	case MatchKey(seq, km.Bottom):
		if m.browserPane == browserPanePreview {
			m.previewScroll += 20
			return nil, true
		}
		if len(rows) > 0 {
			m.RepoCursor = len(rows) - 1
			m.previewScroll = 0
		}
		return m.scheduleSelectedPreview(), true
	case MatchKey(seq, km.HalfPageDown):
		return m.moveBrowserCursor(rows, halfStep, false), true
	case MatchKey(seq, km.HalfPageUp):
		return m.moveBrowserCursor(rows, -halfStep, false), true
	case MatchKey(seq, km.Expand):
		return m.browserExpand(rows), true
	case MatchKey(seq, km.Collapse):
		m.browserCollapse(rows)
		return nil, true
	case MatchKey(seq, km.ToggleFold):
		return m.browserToggleFold(rows), true
	default:
		return nil, false
	}
}

func (m *Dashboard) dispatchBrowserRepoAction(km TUIKeyMap, seq string) (tea.Cmd, bool) {
	switch {
	case MatchKey(seq, km.OpenGitTool):
		return m.triggerOpenGitTool(), true
	case MatchKey(seq, km.SyncRepo):
		return m.triggerSyncSelectedRepo(), true
	case MatchKey(seq, km.SyncAll):
		return m.triggerSyncWorkspace(), true
	case MatchKey(seq, km.InitRepo):
		return m.triggerInitSelectedRepo(), true
	case MatchKey(seq, km.RescanRepo):
		return m.triggerRescanSelectedRepo(), true
	case MatchKey(seq, km.FetchAll):
		return m.StartRefresh(), true
	default:
		return nil, false
	}
}

func (m *Dashboard) browserExpand(rows []browserRow) tea.Cmd {
	row, ok := m.selectedBrowserRow(rows)
	if !ok {
		return nil
	}
	if row.isGroup {
		if m.groupCollapsed[row.groupID] {
			m.setGroupFold(row.groupID, false)
			return m.scheduleSelectedPreview()
		}
		if m.RepoCursor+1 < len(rows) && !rows[m.RepoCursor+1].isGroup {
			m.RepoCursor++
			m.previewScroll = 0
			return m.scheduleSelectedPreview()
		}
		return nil
	}
	if m.Width >= twoPaneMinWidth {
		m.browserPane = browserPanePreview
	} else {
		m.RepoExpanded = true
	}
	return m.schedulePreview(&row.repo)
}

func (m *Dashboard) browserCollapse(rows []browserRow) {
	if m.browserPane == browserPanePreview {
		m.browserPane = browserPaneTree
		return
	}
	row, ok := m.selectedBrowserRow(rows)
	if !ok {
		return
	}
	if row.isGroup {
		m.setGroupFold(row.groupID, true)
		return
	}
	for i := m.RepoCursor - 1; i >= 0; i-- {
		if rows[i].isGroup && rows[i].groupID == row.groupID {
			m.RepoCursor = i
			m.previewScroll = 0
			return
		}
	}
}

func (m *Dashboard) browserToggleFold(rows []browserRow) tea.Cmd {
	row, ok := m.selectedBrowserRow(rows)
	if !ok {
		return nil
	}
	if row.isGroup {
		hasAttention := m.hasAttentionGroup()
		next := !m.isGroupCollapsed(row.groupID, hasAttention)
		m.setGroupFold(row.groupID, next)
		return nil
	}
	m.RepoExpanded = !m.RepoExpanded
	return m.schedulePreview(&row.repo)
}

func (m *Dashboard) setGroupFold(gid string, collapsed bool) {
	m.ensureBrowserState()
	m.groupCollapsed[gid] = collapsed
	if gid == browserGroupClean {
		m.cleanFoldTouched = true
	}
}

func (m *Dashboard) setAllGroupFolds(collapsed bool) tea.Cmd {
	m.ensureBrowserState()
	m.cleanFoldTouched = true
	for _, gid := range []string{
		browserGroupAttention,
		browserGroupClean,
		browserGroupMissing,
		browserGroupDeferred,
		browserGroupRuntime,
	} {
		m.groupCollapsed[gid] = collapsed
	}
	rows := m.buildBrowserRows()
	if m.RepoCursor >= len(rows) {
		m.RepoCursor = max(0, len(rows)-1)
	}
	return m.scheduleSelectedPreview()
}

func (m *Dashboard) toggleMissingGroup() tea.Cmd {
	m.ensureBrowserState()
	nextCollapsed := !m.groupCollapsed[browserGroupMissing]
	m.groupCollapsed[browserGroupMissing] = nextCollapsed
	if !nextCollapsed {
		rows := m.buildBrowserRows()
		for i, row := range rows {
			if row.isGroup && row.groupID == browserGroupMissing {
				m.RepoCursor = i
				break
			}
		}
	}
	return m.scheduleSelectedPreview()
}

func (m *Dashboard) hasAttentionGroup() bool {
	for _, r := range m.browserSourceRepos() {
		if classifyBrowserGroup(r) == browserGroupAttention {
			return true
		}
	}
	return false
}

func (m *Dashboard) focusFirstRepoOrPreview() tea.Cmd {
	rows := m.buildBrowserRows()
	for i, row := range rows {
		if !row.isGroup {
			m.RepoCursor = i
			return m.schedulePreview(&row.repo)
		}
	}
	return nil
}

func (m *Dashboard) scheduleSelectedPreview() tea.Cmd {
	rows := m.buildBrowserRows()
	if row, ok := m.selectedBrowserRow(rows); ok && !row.isGroup {
		return m.schedulePreview(&row.repo)
	}
	return nil
}

func (m *Dashboard) selectedRepo() (workspace.Repository, bool) {
	rows := m.buildBrowserRows()
	row, ok := m.selectedBrowserRow(rows)
	if !ok || row.isGroup {
		return workspace.Repository{}, false
	}
	return row.repo, true
}

func (m *Dashboard) triggerOpenGitTool() tea.Cmd {
	r, ok := m.selectedRepo()
	if !ok {
		return nil
	}
	if r.Missing || r.IsLazyUncloned() || r.Dir == "" {
		m.browserStatus = m.L.Tf("dashboard.browser.not_cloned_hint", r.Path)
		return nil
	}
	cmd, _, err := buildGitToolCommand(m.TUIConfig.GitTool, r.Dir)
	if err != nil {
		m.browserStatus = err.Error()
		return nil
	}
	repoPath := r.Path
	return tea.ExecProcess(cmd, func(execErr error) tea.Msg {
		return gitToolDoneMsg{path: repoPath, err: execErr}
	})
}

func (m *Dashboard) triggerSyncSelectedRepo() tea.Cmd {
	r, ok := m.selectedRepo()
	if !ok {
		return nil
	}
	if m.W != nil && len(m.W.IncompleteRepos()) > 0 {
		m.browserStatus = m.L.T("dashboard.browser.write_locked")
		return nil
	}
	if r.IsExplicitOnly() {
		m.browserStatus = m.L.Tf("dashboard.browser.runtime_protected", r.Path)
		return nil
	}
	if r.Missing || r.IsLazyUncloned() {
		m.browserStatus = m.L.Tf("dashboard.browser.not_cloned_hint", r.Path)
		return nil
	}
	m.browserStatus = m.L.Tf("dashboard.browser.syncing_repo", r.Path)
	return syncSingleRepoCmd(r)
}

func (m *Dashboard) triggerSyncWorkspace() tea.Cmd {
	if m.W != nil && len(m.W.IncompleteRepos()) > 0 {
		m.browserStatus = m.L.T("dashboard.browser.write_locked")
		return nil
	}
	all := m.browserSourceRepos()
	if len(all) == 0 {
		return nil
	}
	m.browserStatus = m.L.T("dashboard.browser.syncing_all")
	return syncWorkspaceSkipBlockedCmd(all)
}

func (m *Dashboard) triggerInitSelectedRepo() tea.Cmd {
	r, ok := m.selectedRepo()
	if !ok {
		return nil
	}
	if !r.Missing && !r.IsLazyUncloned() {
		m.browserStatus = m.L.Tf("dashboard.browser.already_cloned", r.Path)
		return nil
	}
	if r.IsExplicitOnly() || r.EffectiveURL() == "" {
		m.browserStatus = m.L.Tf("dashboard.browser.cannot_init", r.Path)
		return nil
	}
	m.browserStatus = m.L.Tf("dashboard.browser.initing_repo", r.Path)
	return initSingleRepoCmd(m.Root, r)
}

func (m *Dashboard) triggerRescanSelectedRepo() tea.Cmd {
	r, ok := m.selectedRepo()
	if !ok {
		return nil
	}
	delete(m.previewCache, r.Path)
	m.browserStatus = m.L.Tf("dashboard.browser.rescanning_repo", r.Path)
	return rescanSingleRepoCmd(r, m.ScanTimeout)
}

func (m *Dashboard) replaceRepoState(updated workspace.Repository) {
	if m.W != nil {
		for i := range m.W.Repos {
			if m.W.Repos[i].Path == updated.Path {
				m.W.Repos[i] = updated
			}
		}
	}
	for i := range m.AllRepos {
		if m.AllRepos[i].Path == updated.Path {
			m.AllRepos[i] = updated
		}
	}
	delete(m.previewCache, updated.Path)
}

func (m *Dashboard) findRepoByPath(p string) (workspace.Repository, bool) {
	for _, r := range m.browserSourceRepos() {
		if r.Path == p {
			return r, true
		}
	}
	return workspace.Repository{}, false
}

func (m *Dashboard) handleBrowserAsyncMsg(msg tea.Msg) (tea.Cmd, bool) {
	switch v := msg.(type) {
	case chordTimeoutMsg:
		return m.handleChordTimeout(v), true
	case previewDebounceMsg:
		if v.seq != m.previewSeq || m.Page != pageRepos {
			return nil, true
		}
		if r, ok := m.findRepoByPath(v.path); ok {
			return loadRepoPreviewCmd(v.seq, r), true
		}
		return nil, true
	case previewLoadedMsg:
		if m.previewCache == nil {
			m.previewCache = map[string]repoPreviewData{}
		}
		m.previewCache[v.data.Path] = v.data
		return nil, true
	case gitToolDoneMsg:
		delete(m.previewCache, v.path)
		if v.err != nil {
			m.browserStatus = fmt.Sprintf("%s: %v", v.path, v.err)
		} else {
			m.browserStatus = m.L.Tf("dashboard.browser.returned_rescan", v.path)
		}
		if r, ok := m.findRepoByPath(v.path); ok {
			return rescanSingleRepoCmd(r, m.ScanTimeout), true
		}
		return nil, true
	case repoRescanMsg:
		if v.err != nil {
			m.browserStatus = fmt.Sprintf("%s: %v", v.path, v.err)
			return nil, true
		}
		m.replaceRepoState(v.repo)
		m.browserStatus = m.L.Tf("dashboard.browser.rescanned_repo", v.path)
		return m.schedulePreview(&v.repo), true
	case repoSyncMsg:
		return m.handleRepoSyncMsg(v), true
	case workspaceSyncMsg:
		return m.handleWorkspaceSyncMsg(v), true
	case repoInitMsg:
		if v.err != nil {
			m.browserStatus = fmt.Sprintf("init %s: %v", v.path, v.err)
			return nil, true
		}
		m.browserStatus = m.L.Tf("dashboard.browser.inited_repo", v.path)
		if r, ok := m.findRepoByPath(v.path); ok {
			return rescanSingleRepoCmd(r, m.ScanTimeout), true
		}
		return nil, true
	default:
		return nil, false
	}
}

func (m *Dashboard) handleRepoSyncMsg(v repoSyncMsg) tea.Cmd {
	if v.err != nil {
		m.browserStatus = fmt.Sprintf("sync %s: %v", v.path, v.err)
	} else if v.report.Summary != nil {
		s := v.report.Summary
		switch {
		case s.Updated > 0:
			m.browserStatus = m.L.Tf("dashboard.browser.synced_updated", v.path)
		case s.Blocked > 0 && len(v.report.Attention) > 0:
			m.browserStatus = fmt.Sprintf("%s: %s", v.path, v.report.Attention[0].Reason)
		default:
			m.browserStatus = m.L.Tf("dashboard.browser.synced_uptodate", v.path)
		}
	}
	if r, ok := m.findRepoByPath(v.path); ok {
		return rescanSingleRepoCmd(r, m.ScanTimeout)
	}
	return nil
}

func (m *Dashboard) handleWorkspaceSyncMsg(v workspaceSyncMsg) tea.Cmd {
	if v.err != nil {
		m.browserStatus = fmt.Sprintf("sync --skip-blocked: %v", v.err)
	} else if v.report.Summary != nil {
		s := v.report.Summary
		m.browserStatus = m.L.Tf("dashboard.browser.synced_all_summary", s.Updated, s.UpToDate, s.Blocked, s.Missing)
	}
	m.previewCache = map[string]repoPreviewData{}
	if len(v.report.Repositories) > 0 {
		for _, r := range v.report.Repositories {
			m.replaceRepoState(r)
		}
	}
	return m.StartScan()
}

func browserGroupTitle(l i18n.Language, gid string, count int) string {
	switch gid {
	case browserGroupAttention:
		return l.Tf("dashboard.group.attention", count)
	case browserGroupClean:
		return l.Tf("dashboard.group.clean", count)
	case browserGroupMissing:
		return l.Tf("dashboard.group.missing", count)
	case browserGroupDeferred:
		return l.Tf("dashboard.group.deferred", count)
	case browserGroupRuntime:
		return l.Tf("dashboard.group.runtime", count)
	default:
		return fmt.Sprintf("%s (%d)", gid, count)
	}
}

// ReposView renders the Neovim-style two-pane interactive control tower (or single-pane stacked layout on narrow terminals).
func (m *Dashboard) ReposView() string {
	l := m.L
	width := max(24, m.Width-1)
	height := max(10, m.Height)
	pal := m.palette()
	km := m.effectiveKeyMap()
	if m.browserHelp {
		return ansi.Hardwrap(RenderKeyHelpOverlay(l, km, m.gitToolDisplayName(), pal, width), width, false)
	}
	fit := func(s string) string { return ansi.Truncate(s, width, "…") }
	rows := m.buildBrowserRows()
	if m.RepoCursor >= len(rows) {
		m.RepoCursor = max(0, len(rows)-1)
	}

	header := m.renderBrowserHeader(l, width)
	topLines := []string{header}
	if m.filtering {
		topLines = append(topLines, fit(fmt.Sprintf("%s %s", l.T("dashboard.repos.search_prompt"), m.repoFilter.View())))
	} else if m.RepoQuery != "" {
		topLines = append(topLines, pal.render(pal.dim, fit(l.Tf("dashboard.repos.search_active", m.RepoQuery))))
	}
	if m.browserStatus != "" {
		topLines = append(topLines, pal.render(pal.ok, fit("  "+m.browserStatus)))
	}
	footer := pal.render(pal.dim, fit(RenderBrowserFooter(l, km, m.gitToolDisplayName())))
	bodyHeight := max(4, height-len(topLines)-1)

	var body string
	if width >= twoPaneMinWidth {
		body = m.renderTwoPaneBody(l, rows, width, bodyHeight, pal)
	} else {
		body = m.renderStackedBody(l, rows, width, bodyHeight, pal)
	}
	return strings.Join(append(topLines, body, footer), "\n")
}

func (m *Dashboard) renderBrowserHeader(l i18n.Language, width int) string {
	all := m.browserSourceRepos()
	counts := map[string]int{}
	for _, r := range all {
		counts[classifyBrowserGroup(r)]++
	}
	header := fmt.Sprintf("%s  /  %s (%d)", filepath.Base(m.Root), l.T("dashboard.repos.title"), len(all))
	if counts[browserGroupAttention] > 0 {
		header += fmt.Sprintf(" · !%d", counts[browserGroupAttention])
	}
	if counts[browserGroupMissing] > 0 {
		header += fmt.Sprintf(" · missing:%d", counts[browserGroupMissing])
	}
	if m.RepoDirtyOnly {
		header += "  " + l.T("dashboard.repos.dirty_badge")
	}
	return m.accent(ansi.Truncate(header, width, "…"))
}

func (m *Dashboard) renderTwoPaneBody(l i18n.Language, rows []browserRow, width, bodyHeight int, pal uiPalette) string {
	leftW := max(30, width*44/100)
	rightW := max(24, width-leftW-3)
	leftLines := m.renderTreePane(l, rows, leftW, bodyHeight, pal)
	rightLines := m.renderPreviewPane(l, rows, rightW, bodyHeight, pal)

	sep := pal.render(pal.dim, " │ ")
	combined := make([]string, bodyHeight)
	for i := range bodyHeight {
		lLine := ""
		if i < len(leftLines) {
			lLine = leftLines[i]
		}
		rLine := ""
		if i < len(rightLines) {
			rLine = rightLines[i]
		}
		lPad := max(0, leftW-lipgloss.Width(lLine))
		combined[i] = lLine + strings.Repeat(" ", lPad) + sep + rLine
	}
	return strings.Join(combined, "\n")
}

func (m *Dashboard) renderStackedBody(l i18n.Language, rows []browserRow, width, bodyHeight int, pal uiPalette) string {
	treeH := max(3, bodyHeight*55/100)
	prevH := max(2, bodyHeight-treeH-1)
	leftLines := m.renderTreePane(l, rows, width, treeH, pal)
	rightLines := m.renderPreviewPane(l, rows, width, prevH, pal)
	divider := pal.render(pal.dim, strings.Repeat("─", min(width, 76)))
	all := make([]string, 0, bodyHeight)
	all = append(all, leftLines...)
	all = append(all, divider)
	all = append(all, rightLines...)
	return strings.Join(all, "\n")
}

func (m *Dashboard) renderTreePane(l i18n.Language, rows []browserRow, paneW, paneH int, pal uiPalette) []string {
	fit := func(s string) string { return ansi.Truncate(s, paneW, "…") }
	colHeader := fmt.Sprintf("  %s", ColumnHeader(l, colPath))
	if m.browserPane == browserPaneTree {
		colHeader = pal.render(pal.header, fit(colHeader))
	} else {
		colHeader = pal.render(pal.dim, fit(colHeader))
	}
	lines := []string{colHeader}
	listH := max(1, paneH-1)
	if len(rows) == 0 {
		lines = append(lines, pal.render(pal.dim, fit("  "+l.T("display.no_matches"))))
		return padLines(lines, paneH)
	}
	if m.RepoCursor < m.RepoScroll {
		m.RepoScroll = m.RepoCursor
	}
	if m.RepoCursor >= m.RepoScroll+listH {
		m.RepoScroll = m.RepoCursor - listH + 1
	}
	maxScroll := max(0, len(rows)-listH)
	if m.RepoScroll > maxScroll {
		m.RepoScroll = maxScroll
	}
	hasAttention := m.hasAttentionGroup()
	end := min(len(rows), m.RepoScroll+listH)
	for i := m.RepoScroll; i < end; i++ {
		lines = append(lines, m.renderTreeRow(l, rows[i], i == m.RepoCursor, hasAttention, paneW, pal))
	}
	return padLines(lines, paneH)
}

func (m *Dashboard) renderTreeRow(l i18n.Language, row browserRow, selected, hasAttention bool, paneW int, pal uiPalette) string {
	fit := func(s string) string { return ansi.Truncate(s, paneW, "…") }
	cursor := "  "
	if selected {
		cursor = "› "
	}
	if row.isGroup {
		glyph := "▾"
		if m.isGroupCollapsed(row.groupID, hasAttention) {
			glyph = "▸"
		}
		text := fit(fmt.Sprintf("%s%s %s", cursor, glyph, browserGroupTitle(l, row.groupID, row.count)))
		if selected {
			return m.accent(text)
		}
		return pal.render(pal.header, text)
	}
	name := row.repo.Path
	if name == "." {
		name = l.T("common.root")
	}
	state := repoBriefState(l, row.repo)
	stateW := lipgloss.Width(state)
	nameMax := max(10, paneW-stateW-6)
	nameDisp := TruncatePathDisplay(name, nameMax)
	pad := max(1, paneW-lipgloss.Width(cursor)-2-lipgloss.Width(nameDisp)-stateW)
	raw := cursor + "  " + nameDisp + strings.Repeat(" ", pad) + state
	if selected {
		return m.accent(fit(raw))
	}
	colored := cursor + "  " + pal.stylePath(row.repo, nameDisp) + strings.Repeat(" ", pad) + pal.styleStatus(row.repo, state)
	return fit(colored)
}

func (m *Dashboard) renderPreviewPane(l i18n.Language, rows []browserRow, paneW, paneH int, pal uiPalette) []string {
	fit := func(s string) string { return ansi.Truncate(s, paneW, "…") }
	wrap := func(s string) string { return ansi.Hardwrap(s, paneW, false) }
	row, ok := m.selectedBrowserRow(rows)
	if !ok {
		return padLines([]string{pal.render(pal.dim, fit(l.T("display.no_matches")))}, paneH)
	}
	if row.isGroup {
		return padLines(m.renderGroupPreview(l, row, paneW, pal), paneH)
	}
	content := m.buildRepoPreviewLines(l, row.repo, paneW, fit, wrap, pal)
	maxScroll := max(0, len(content)-paneH)
	if m.previewScroll > maxScroll {
		m.previewScroll = maxScroll
	}
	end := min(len(content), m.previewScroll+paneH)
	return padLines(content[m.previewScroll:end], paneH)
}

func (m *Dashboard) renderGroupPreview(l i18n.Language, row browserRow, paneW int, pal uiPalette) []string {
	fit := func(s string) string { return ansi.Truncate(s, paneW, "…") }
	km := m.effectiveKeyMap()
	lines := []string{
		m.accent(fit(browserGroupTitle(l, row.groupID, row.count))),
		pal.render(pal.dim, strings.Repeat("─", min(paneW, 48))),
		pal.render(pal.dim, fit(l.Tf("dashboard.group.fold_hint", primaryKey(km.Expand), primaryKey(km.Collapse)))),
	}
	return lines
}

func (m *Dashboard) buildRepoPreviewLines(l i18n.Language, sel workspace.Repository, paneW int, fit, wrap func(string) string, pal uiPalette) []string {
	name := sel.Path
	if name == "." {
		name = l.T("common.root")
	}
	paneMark := ""
	if m.browserPane == browserPanePreview {
		paneMark = " ●"
	}
	title := fmt.Sprintf("%s  [%s]%s", name, sel.Kind, paneMark)
	lines := []string{m.accent(fit(title))}

	branchInfo := sel.Branch
	if branchInfo == "" {
		branchInfo = sel.Target
	}
	if sel.Upstream != "" {
		branchInfo += " → " + sel.Upstream
	}
	iconMode := ResolveIconMode(m.Prefs["ui.icons"], os.Stdout, false)
	meta := fmt.Sprintf("%s  ·  %s  ·  %s", branchInfo, FormatRemoteCell(sel, iconMode), repoBriefState(l, sel))
	lines = append(lines, fit(meta))
	if urlStr := sel.EffectiveURL(); urlStr != "" {
		lines = append(lines, pal.render(pal.dim, fit("remote: "+urlStr)))
	}
	if len(sel.Tags) > 0 {
		lines = append(lines, fit("tags: "+strings.Join(sel.Tags, ", ")))
	}
	if desc := strings.TrimSpace(sel.Desc); desc != "" {
		lines = append(lines, "")
		lines = append(lines, strings.Split(wrap(desc), "\n")...)
	} else {
		lines = append(lines, pal.render(pal.dim, fit(l.T("dashboard.repos.no_desc"))))
	}

	if sel.Missing || sel.IsLazyUncloned() {
		km := m.effectiveKeyMap()
		lines = append(lines, "", pal.render(pal.dim, fit(l.Tf("dashboard.browser.init_prompt", primaryKey(km.InitRepo)))))
		return lines
	}
	lines = append(lines, m.buildRepoLivePreviewSections(l, sel, paneW, fit, pal)...)
	return lines
}

func (m *Dashboard) buildRepoLivePreviewSections(l i18n.Language, sel workspace.Repository, paneW int, fit func(string) string, pal uiPalette) []string {
	var extra []string
	cached, hasCached := m.previewCache[sel.Path]
	if !hasCached && m.RepoExpanded && sel.Dir != "" {
		extra = append(extra, "", pal.render(pal.dim, strings.Repeat("─", min(paneW, 48))))
		extra = append(extra, buildExpandedRepoDetails(l, sel, fit)...)
		return extra
	}
	if !hasCached {
		extra = append(extra, "", pal.render(pal.dim, fit(l.T("dashboard.browser.preview_loading"))))
		return extra
	}
	extra = append(extra, "", pal.render(pal.dim, strings.Repeat("─", min(paneW, 48))))
	if len(cached.Files) > 0 {
		extra = append(extra, pal.render(pal.header, fit(l.Tf("dashboard.browser.changed_files", len(cached.Files)))))
		for _, f := range cached.Files {
			extra = append(extra, fit("  "+f))
		}
	} else if sel.Changes == 0 && !sel.Staged && sel.Conflicts == 0 {
		extra = append(extra, pal.render(pal.ok, fit(l.T("dashboard.browser.clean_tree"))))
	}
	if len(cached.Commits) > 0 {
		extra = append(extra, "", pal.render(pal.header, fit(l.T("dashboard.browser.recent_commits"))))
		for _, c := range cached.Commits {
			extra = append(extra, pal.render(pal.dim, fit("  "+c)))
		}
	}
	if len(cached.Scripts) > 0 {
		extra = append(extra, "", fit("scripts: "+strings.Join(cached.Scripts, ", ")))
	}
	return extra
}

func padLines(lines []string, target int) []string {
	for len(lines) < target {
		lines = append(lines, "")
	}
	if len(lines) > target {
		return lines[:target]
	}
	return lines
}
