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
	if !m.repoFilterReady {
		m.repoFilter = textinput.New()
		m.repoFilter.Width = max(1, m.Width-12)
		m.repoFilterReady = true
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
	if m.browserConfirm.open {
		return m.handleConfirmModalKey(keyStr)
	}
	if m.liveGrep.open {
		return m.handleLiveGrepKey(msg, keyStr)
	}
	if m.scriptPicker.open {
		return m.handleScriptPickerKey(msg, keyStr)
	}
	if m.browserActionOpen {
		return m.handleRepoActionMenuKey(keyStr)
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
	if m.selectedCount() > 0 {
		m.clearSelections()
		return nil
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
	case seq == "1":
		m.browserPane = browserPaneTree
		return nil, true
	case seq == "2":
		if m.Width >= twoPaneMinWidth {
			m.browserPane = browserPanePreview
		}
		return nil, true
	case MatchKey(seq, km.Search):
		m.filtering = true
		m.browserPane = browserPaneTree
		m.repoFilter.Width = max(1, m.Width-12)
		m.repoFilter.SetValue(m.RepoQuery)
		return m.repoFilter.Focus(), true
	case MatchKey(seq, km.LiveGrep):
		return m.openLiveGrep(), true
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
	case MatchKey(seq, km.ToggleSelect):
		m.toggleCurrentSelection()
		return nil, true
	case MatchKey(seq, km.SelectGroup):
		m.toggleCurrentGroupSelection()
		return nil, true
	case MatchKey(seq, km.RunScript):
		return m.openScriptPickerMode(false), true
	case MatchKey(seq, km.RunScriptAll):
		return m.openScriptPickerMode(true), true
	case MatchKey(seq, km.OpenGitTool):
		return m.triggerOpenGitTool(), true
	case MatchKey(seq, km.OpenActions):
		m.openRepoActionMenu()
		return nil, true
	case MatchKey(seq, km.SyncRepo):
		return m.triggerSyncSelectedRepo(), true
	case MatchKey(seq, km.SyncAll):
		return m.promptSyncAllConfirm(), true
	case MatchKey(seq, km.InitRepo):
		return m.triggerInitSelectedRepo(), true
	case MatchKey(seq, km.RescanRepo):
		return m.triggerRescanSelectedRepo(), true
	case MatchKey(seq, km.RescanAll):
		return m.triggerRescanWorkspace(), true
	case MatchKey(seq, km.FetchRepo):
		return m.triggerFetchSelectedRepo(), true
	case MatchKey(seq, km.FetchAll):
		m.promptFetchAllConfirm()
		return nil, true
	case MatchKey(seq, km.CancelTask):
		m.cancelBackgroundTask()
		return nil, true
	default:
		return nil, false
	}
}

func (m *Dashboard) triggerFetchSelectedRepo() tea.Cmd {
	r, ok := m.selectedRepo()
	if !ok {
		return nil
	}
	if r.IsDirLink() {
		m.browserStatus = m.L.Tf("dashboard.browser.dir_no_git", r.Path)
		return nil
	}
	if r.Missing || r.IsLazyUncloned() || r.Dir == "" {
		m.browserStatus = m.L.Tf("dashboard.browser.not_cloned_hint", r.Path)
		return nil
	}
	m.browserStatus = m.L.Tf("dashboard.browser.fetching_repo", r.Path)
	return fetchSingleRepoCmd(r)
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
	if r.IsDirLink() {
		m.browserStatus = m.L.Tf("dashboard.browser.dir_no_git", r.Path)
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
	if r.IsDirLink() {
		m.browserStatus = m.L.Tf("dashboard.browser.dir_no_git", r.Path)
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

func (m *Dashboard) rescanRepoIfFound(path string) tea.Cmd {
	if r, ok := m.findRepoByPath(path); ok {
		return rescanSingleRepoCmd(r, m.ScanTimeout)
	}
	return nil
}

func (m *Dashboard) finishSingleRepoOp(path string, err error, errPrefix, okKey string) tea.Cmd {
	if err != nil {
		m.browserStatus = fmt.Sprintf("%s %s: %v", errPrefix, path, err)
	} else {
		m.browserStatus = m.L.Tf(okKey, path)
	}
	return m.rescanRepoIfFound(path)
}

func (m *Dashboard) handleBrowserAsyncMsg(msg tea.Msg) (tea.Cmd, bool) {
	switch v := msg.(type) {
	case chordTimeoutMsg:
		return m.handleChordTimeout(v), true
	case liveGrepDebounceMsg:
		return m.handleLiveGrepDebounce(v), true
	case liveGrepStreamMsg:
		return m.handleLiveGrepStream(v), true
	case grepEditorDoneMsg:
		if v.err != nil {
			m.browserStatus = m.L.Tf("dashboard.grep.editor_failed", v.err.Error())
		} else {
			m.browserStatus = m.L.Tf("dashboard.grep.editor_done", v.editor, v.file, v.line)
		}
		return m.rescanRepoIfFound(v.repoPath), true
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
	case bgFetchTickMsg:
		return m.handleBgFetchTick(v), true
	case bgRescanAllMsg:
		return m.handleBgRescanAll(v), true
	case bgBatchInitMsg:
		return m.handleBgBatchInit(v), true
	case bgBatchSyncMsg:
		return m.handleBgBatchSync(v), true
	default:
		return m.handleBrowserRepoOpMsg(msg)
	}
}

func (m *Dashboard) handleBrowserRepoOpMsg(msg tea.Msg) (tea.Cmd, bool) {
	switch v := msg.(type) {
	case gitToolDoneMsg:
		delete(m.previewCache, v.path)
		if v.err != nil {
			m.browserStatus = fmt.Sprintf("%s: %v", v.path, v.err)
		} else {
			m.browserStatus = m.L.Tf("dashboard.browser.returned_rescan", v.path)
		}
		return m.rescanRepoIfFound(v.path), true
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
		return m.rescanRepoIfFound(v.path), true
	case repoFetchMsg:
		return m.finishSingleRepoOp(v.path, v.err, "fetch", "dashboard.browser.fetched_repo"), true
	case repoPushMsg:
		return m.finishSingleRepoOp(v.path, v.err, "push", "dashboard.browser.pushed_repo"), true
	case scriptExecDoneMsg:
		if v.err != nil {
			m.browserStatus = m.L.Tf("dashboard.scripts.exec_failed", v.name, v.err.Error())
		} else {
			m.browserStatus = m.L.Tf("dashboard.scripts.exec_done", v.name)
		}
		return m.triggerRescanWorkspace(), true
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

func (m *Dashboard) tuiTheme() tuiTheme {
	return resolveTUITheme(os.Stdout, m.appearance("theme"))
}

func (m *Dashboard) footerContextForRows(rows []browserRow) browserFooterContext {
	ctx := browserFooterContext{
		inPreview:     m.browserPane == browserPanePreview,
		selectedCount: m.selectedCount(),
		bgRunning:     m.bgFetch.active,
	}
	row, ok := m.selectedBrowserRow(rows)
	if !ok {
		return ctx
	}
	if row.isGroup {
		ctx.onGroup = true
		return ctx
	}
	ctx.onRepo = true
	switch {
	case row.repo.IsDirLink():
		ctx.onDirLink = true
	case row.repo.Missing || row.repo.IsLazyUncloned():
		ctx.onMissing = true
	case row.repo.IsExplicitOnly():
		ctx.onRuntime = true
	}
	return ctx
}

type browserLayout struct {
	width       int
	height      int
	twoPane     bool
	treeRect    uiRect
	previewRect uiRect
	footerY     int
}

func (m *Dashboard) browserTopLineCount() int {
	n := 1
	if m.filtering || m.RepoQuery != "" {
		n++
	}
	if m.formatBgStatusLine() != "" {
		n++
	}
	return n
}

func (m *Dashboard) computeBrowserLayout() browserLayout {
	width := max(26, m.Width-1)
	height := max(12, m.Height)
	topCount := m.browserTopLineCount()
	bodyHeight := max(6, height-topCount-1)
	if width >= twoPaneMinWidth {
		leftW := max(34, width*45/100)
		rightW := max(26, width-leftW-1)
		return browserLayout{
			width:       width,
			height:      height,
			twoPane:     true,
			treeRect:    uiRect{x: 0, y: topCount, w: leftW, h: bodyHeight},
			previewRect: uiRect{x: leftW + 1, y: topCount, w: rightW, h: bodyHeight},
			footerY:     topCount + bodyHeight,
		}
	}
	treeH := max(5, bodyHeight*55/100)
	prevH := max(5, bodyHeight-treeH)
	if treeH+prevH > bodyHeight {
		prevH = max(3, bodyHeight-treeH)
	}
	return browserLayout{
		width:       width,
		height:      height,
		twoPane:     false,
		treeRect:    uiRect{x: 0, y: topCount, w: width, h: treeH},
		previewRect: uiRect{x: 0, y: topCount + treeH, w: width, h: prevH},
		footerY:     topCount + treeH + prevH,
	}
}

// ReposView renders the lazygit-style rounded two-pane interactive control tower
// (gracefully degrading to stacked rounded panels on narrow terminals), with dimmed-background
// modal overlays for help (`?`), confirm prompts, script picker (`x`), and actions (`a`).
func (m *Dashboard) ReposView() string {
	l := m.L
	lay := m.computeBrowserLayout()
	width, height := lay.width, lay.height
	th := m.tuiTheme()
	km := m.effectiveKeyMap()
	fit := func(s string) string { return ansi.Truncate(s, width, "…") }
	rows := m.buildBrowserRows()
	if m.RepoCursor >= len(rows) {
		m.RepoCursor = max(0, len(rows)-1)
	}

	topLines := []string{m.renderBrowserHeader(l, width, th)}
	if m.filtering {
		topLines = append(topLines, fit(" "+th.style(th.searchBar, l.T("dashboard.repos.search_prompt"))+" "+m.repoFilter.View()))
	} else if m.RepoQuery != "" {
		topLines = append(topLines, th.style(th.searchBar, fit(" "+l.Tf("dashboard.repos.search_active", m.RepoQuery))))
	}
	if statusLine := m.formatBgStatusLine(); statusLine != "" {
		topLines = append(topLines, th.style(th.toastOK, fit(" ● "+statusLine)))
	}
	footerCtx := m.footerContextForRows(rows)
	footer := fit(RenderStyledBrowserFooter(l, km, m.gitToolDisplayName(), footerCtx, th))

	var body string
	if lay.twoPane {
		body = m.renderTwoPaneBody(l, rows, lay, th)
	} else {
		body = m.renderStackedBody(l, rows, lay, th)
	}
	baseView := strings.Join(append(topLines, body, footer), "\n")
	switch {
	case m.browserHelp:
		return RenderKeyHelpModal(baseView, l, km, m.gitToolDisplayName(), th, width, height)
	case m.browserConfirm.open:
		return m.renderConfirmModal(baseView, width, height, th)
	case m.liveGrep.open:
		return m.renderLiveGrepModal(baseView, width, height, th)
	case m.scriptPicker.open:
		return m.renderScriptPickerModal(baseView, width, height, th)
	case m.browserActionOpen:
		return m.renderRepoActionModal(baseView, width, height, th)
	default:
		return baseView
	}
}

func (m *Dashboard) renderBrowserHeader(l i18n.Language, width int, th tuiTheme) string {
	all := m.browserSourceRepos()
	counts := map[string]int{}
	for _, r := range all {
		counts[classifyBrowserGroup(r)]++
	}
	wsName := filepath.Base(m.Root)
	if wsName == "" || wsName == "." {
		wsName = "workspace"
	}
	left := th.style(th.appBadge, " "+wsName+" ") + " " + th.style(th.pal.title, l.T("dashboard.repos.title"))
	if m.RepoDirtyOnly {
		left += " " + th.style(th.attentionCall, l.T("dashboard.repos.dirty_badge"))
	}
	if n := m.selectedCount(); n > 0 {
		left += " " + th.style(th.tagChip, fmt.Sprintf(" ✓%d ", n))
	}
	var pills []string
	if n := counts[browserGroupAttention]; n > 0 {
		pills = append(pills, th.style(th.pal.warn, fmt.Sprintf("!%d", n)))
	}
	if n := counts[browserGroupClean]; n > 0 {
		pills = append(pills, th.style(th.pal.ok, fmt.Sprintf("✓%d", n)))
	}
	if n := counts[browserGroupMissing]; n > 0 {
		pills = append(pills, th.style(th.pal.dim, fmt.Sprintf("missing:%d", n)))
	}
	if n := counts[browserGroupDeferred]; n > 0 {
		pills = append(pills, th.style(th.pal.dim, fmt.Sprintf("deferred:%d", n)))
	}
	if n := counts[browserGroupRuntime]; n > 0 {
		pills = append(pills, th.style(th.pal.sync, fmt.Sprintf("@runtime:%d", n)))
	}
	right := strings.Join(pills, "  ")
	gap := width - lipgloss.Width(left) - lipgloss.Width(right)
	if gap >= 2 && right != "" {
		return left + strings.Repeat(" ", gap) + right
	}
	if right != "" {
		return ansi.Truncate(left+"  "+right, width, "…")
	}
	return ansi.Truncate(left, width, "…")
}

func (m *Dashboard) panelTitles(l i18n.Language, rows []browserRow) (leftTitle, leftMeta, rightTitle, rightMeta string) {
	leftTitle = fmt.Sprintf("[1] %s", l.T("dashboard.panel.repos"))
	if len(rows) > 0 {
		leftMeta = fmt.Sprintf("%d/%d", m.RepoCursor+1, len(rows))
	}
	rightTitle = fmt.Sprintf("[2] %s", l.T("dashboard.panel.preview"))
	if row, ok := m.selectedBrowserRow(rows); ok && !row.isGroup {
		if row.repo.IsDirLink() {
			rightMeta = l.T("common.dir")
		} else {
			br := row.repo.Branch
			if br == "" {
				br = row.repo.Target
			}
			rightMeta = br
		}
	}
	return leftTitle, leftMeta, rightTitle, rightMeta
}

func (m *Dashboard) renderTwoPaneBody(l i18n.Language, rows []browserRow, lay browserLayout, th tuiTheme) string {
	leftW := lay.treeRect.w
	rightW := lay.previewRect.w
	bodyHeight := lay.treeRect.h
	leftTitle, leftMeta, rightTitle, rightMeta := m.panelTitles(l, rows)

	leftBody := m.renderTreePaneBody(l, rows, leftW-2, bodyHeight-2, th)
	rightBody := m.renderPreviewPaneBody(l, rows, rightW-2, bodyHeight-2, th)

	leftPanel := renderTitledPanel(leftTitle, leftMeta, leftBody, leftW, bodyHeight, m.browserPane == browserPaneTree, th)
	rightPanel := renderTitledPanel(rightTitle, rightMeta, rightBody, rightW, bodyHeight, m.browserPane == browserPanePreview, th)

	combined := make([]string, bodyHeight)
	for i := range bodyHeight {
		combined[i] = leftPanel[i] + " " + rightPanel[i]
	}
	return strings.Join(combined, "\n")
}

func (m *Dashboard) renderStackedBody(l i18n.Language, rows []browserRow, lay browserLayout, th tuiTheme) string {
	treeH := lay.treeRect.h
	prevH := lay.previewRect.h
	width := lay.width
	leftTitle, leftMeta, rightTitle, rightMeta := m.panelTitles(l, rows)
	leftBody := m.renderTreePaneBody(l, rows, width-2, max(1, treeH-2), th)
	rightBody := m.renderPreviewPaneBody(l, rows, width-2, max(1, prevH-2), th)

	topPanel := renderTitledPanel(leftTitle, leftMeta, leftBody, width, treeH, m.browserPane == browserPaneTree, th)
	bottomPanel := renderTitledPanel(rightTitle, rightMeta, rightBody, width, prevH, m.browserPane == browserPanePreview, th)
	all := make([]string, 0, len(topPanel)+len(bottomPanel))
	all = append(all, topPanel...)
	all = append(all, bottomPanel...)
	return strings.Join(all, "\n")
}

func (m *Dashboard) renderTreePaneBody(l i18n.Language, rows []browserRow, innerW, innerH int, th tuiTheme) []string {
	if len(rows) == 0 {
		return padLines([]string{th.style(th.pal.dim, ansi.Truncate("  "+l.T("display.no_matches"), innerW, "…"))}, innerH)
	}
	if m.RepoCursor < m.RepoScroll {
		m.RepoScroll = m.RepoCursor
	}
	if m.RepoCursor >= m.RepoScroll+innerH {
		m.RepoScroll = m.RepoCursor - innerH + 1
	}
	maxScroll := max(0, len(rows)-innerH)
	if m.RepoScroll > maxScroll {
		m.RepoScroll = maxScroll
	}
	hasAttention := m.hasAttentionGroup()
	end := min(len(rows), m.RepoScroll+innerH)
	lines := make([]string, 0, innerH)
	for i := m.RepoScroll; i < end; i++ {
		lines = append(lines, m.renderTreeRow(l, rows[i], i == m.RepoCursor, hasAttention, innerW, th))
	}
	return padLines(lines, innerH)
}

func (m *Dashboard) renderTreeRow(l i18n.Language, row browserRow, selected, hasAttention bool, innerW int, th tuiTheme) string {
	if row.isGroup {
		glyph := "▾"
		if m.isGroupCollapsed(row.groupID, hasAttention) {
			glyph = "▸"
		}
		prefix := " "
		if selected {
			prefix = "▌"
		}
		raw := ansi.Truncate(fmt.Sprintf("%s %s %s", prefix, glyph, browserGroupTitle(l, row.groupID, row.count)), innerW, "…")
		pad := max(0, innerW-lipgloss.Width(raw))
		if selected {
			return th.style(th.groupSelected, raw+strings.Repeat(" ", pad))
		}
		return th.style(th.groupHeader, raw)
	}

	name := row.repo.Path
	if name == "." {
		name = l.T("common.root")
	}
	state := repoBriefState(l, row.repo)
	stateW := lipgloss.Width(state)
	mark := " "
	if m.isPathSelected(row.repo.Path) {
		mark = "✓"
	}
	prefix := " " + mark + " "
	if selected {
		prefix = "▌" + mark + " "
	}
	// Reserve 1 space trailing margin inside rounded border so right-aligned status breathes cleanly.
	availW := max(12, innerW-1)
	nameMax := max(8, availW-lipgloss.Width(prefix)-stateW-2)
	nameDisp := TruncatePathDisplay(name, nameMax)
	gap := max(1, availW-lipgloss.Width(prefix)-lipgloss.Width(nameDisp)-stateW)
	if selected {
		plainRow := ansi.Truncate(prefix+nameDisp+strings.Repeat(" ", gap)+state, innerW, "…")
		trail := max(0, innerW-lipgloss.Width(plainRow))
		return th.style(th.selectedRow, plainRow+strings.Repeat(" ", trail))
	}
	styledPrefix := prefix
	if mark == "✓" {
		styledPrefix = " " + th.style(th.pal.ok, mark) + " "
	}
	colored := styledPrefix + th.pal.stylePath(row.repo, nameDisp) + strings.Repeat(" ", gap) + th.pal.styleStatus(row.repo, state)
	return ansi.Truncate(colored, innerW, "…")
}

func (m *Dashboard) renderPreviewPaneBody(l i18n.Language, rows []browserRow, innerW, innerH int, th tuiTheme) []string {
	contentW := max(10, innerW-2)
	fit := func(s string) string { return ansi.Truncate(s, contentW, "…") }
	wrap := func(s string) string { return ansi.Hardwrap(s, contentW, false) }
	row, ok := m.selectedBrowserRow(rows)
	if !ok {
		return padLines([]string{" " + th.style(th.pal.dim, fit(l.T("display.no_matches")))}, innerH)
	}
	var content []string
	if row.isGroup {
		content = m.renderGroupPreview(l, row, contentW, th)
	} else {
		content = m.buildRepoPreviewLines(l, row.repo, contentW, fit, wrap, th)
	}
	maxScroll := max(0, len(content)-innerH)
	if m.previewScroll > maxScroll {
		m.previewScroll = maxScroll
	}
	end := min(len(content), m.previewScroll+innerH)
	out := make([]string, 0, innerH)
	for _, ln := range content[m.previewScroll:end] {
		out = append(out, " "+ln)
	}
	return padLines(out, innerH)
}

func (m *Dashboard) renderGroupPreview(l i18n.Language, row browserRow, contentW int, th tuiTheme) []string {
	fit := func(s string) string { return ansi.Truncate(s, contentW, "…") }
	km := m.effectiveKeyMap()
	return []string{
		th.style(th.pal.title, fit(browserGroupTitle(l, row.groupID, row.count))),
		th.style(th.pal.dim, strings.Repeat("─", min(contentW, 48))),
		th.style(th.pal.dim, fit(l.Tf("dashboard.group.fold_hint", primaryKey(km.Expand), primaryKey(km.Collapse)))),
	}
}

func formatAttentionCallout(l i18n.Language, r workspace.Repository) string {
	switch {
	case r.Conflicts > 0:
		return l.T("dashboard.attention.conflicts")
	case r.Operation != "":
		return l.Tf("dashboard.attention.operation", r.Operation)
	case r.Ahead > 0 && r.Behind > 0:
		return l.T("dashboard.attention.diverged")
	case r.PointerChanged && r.Changes == 0 && !r.Staged && r.Ahead == 0 && r.Behind == 0:
		return l.T("dashboard.attention.pointer_changed")
	case r.HasInspectProblem():
		return formatInspectProblemLabel(r)
	case r.HasLinkProblem():
		return "link " + r.LinkStatus
	case r.IsDirLink():
		return ""
	case (r.Kind != "submodule" || r.Target != "") && r.Upstream == "" && !r.Missing:
		return l.T("dashboard.attention.no_upstream")
	case r.Target != "" && r.Target != "." && r.Branch != r.Target && !r.Missing:
		return l.Tf("dashboard.attention.wrong_branch", r.Branch, r.Target)
	default:
		return ""
	}
}

func (m *Dashboard) buildRepoPreviewLines(l i18n.Language, sel workspace.Repository, contentW int, fit, wrap func(string) string, th tuiTheme) []string {
	if sel.IsDirLink() {
		return m.buildDirLinkPreviewLines(l, sel, contentW, fit, wrap, th)
	}
	name := sel.Path
	if name == "." {
		name = l.T("common.root")
	}
	kindBadge := th.style(th.kindChip, " "+sel.Kind+" ")
	lines := []string{th.style(th.pal.title, fit(name)) + "  " + kindBadge}

	branchInfo := sel.Branch
	if branchInfo == "" {
		branchInfo = sel.Target
	}
	if sel.Upstream != "" {
		branchInfo += " → " + sel.Upstream
	}
	iconMode := ResolveIconMode(m.Prefs["ui.icons"], os.Stdout, false)
	stateBadge := th.pal.styleStatus(sel, repoBriefState(l, sel))
	meta := fmt.Sprintf("%s  ·  %s  ·  %s", branchInfo, FormatRemoteCell(sel, iconMode), stateBadge)
	lines = append(lines, fit(meta))
	if urlStr := sel.EffectiveURL(); urlStr != "" {
		lines = append(lines, th.style(th.pal.dim, fit("remote: "+urlStr)))
	}
	if len(sel.Tags) > 0 {
		if !th.enabled {
			lines = append(lines, fit("tags: "+strings.Join(sel.Tags, ", ")))
		} else {
			chips := make([]string, len(sel.Tags))
			for i, tag := range sel.Tags {
				chips[i] = th.style(th.tagChip, " "+tag+" ")
			}
			lines = append(lines, fit(th.style(th.pal.dim, "tags:")+" "+strings.Join(chips, " ")))
		}
	}
	if callout := formatAttentionCallout(l, sel); callout != "" {
		lines = append(lines, "", th.style(th.attentionCall, fit("⚠ "+callout)))
	}
	if desc := strings.TrimSpace(sel.Desc); desc != "" {
		lines = append(lines, "")
		lines = append(lines, strings.Split(wrap(desc), "\n")...)
	} else {
		lines = append(lines, th.style(th.pal.dim, fit(l.T("dashboard.repos.no_desc"))))
	}

	if sel.Missing || sel.IsLazyUncloned() {
		km := m.effectiveKeyMap()
		lines = append(lines, "", th.style(th.pal.dim, fit(l.Tf("dashboard.browser.init_prompt", primaryKey(km.InitRepo)))))
		return lines
	}
	lines = append(lines, m.buildRepoLivePreviewSections(l, sel, contentW, fit, th)...)
	return lines
}

func (m *Dashboard) buildRepoLivePreviewSections(l i18n.Language, sel workspace.Repository, contentW int, fit func(string) string, th tuiTheme) []string {
	var extra []string
	cached, hasCached := m.previewCache[sel.Path]
	if !hasCached && m.RepoExpanded && sel.Dir != "" {
		extra = append(extra, "", th.style(th.pal.dim, strings.Repeat("─", min(contentW, 48))))
		extra = append(extra, buildExpandedRepoDetails(l, sel, fit)...)
		return extra
	}
	if !hasCached {
		extra = append(extra, "", th.style(th.pal.dim, fit(l.T("dashboard.browser.preview_loading"))))
		return extra
	}
	extra = append(extra, "", th.style(th.pal.dim, strings.Repeat("─", min(contentW, 48))))
	if len(cached.Files) > 0 {
		extra = append(extra, th.style(th.groupHeader, fit(l.Tf("dashboard.browser.changed_files", len(cached.Files)))))
		for _, f := range cached.Files {
			extra = append(extra, stylePreviewFileLine(f, contentW, th))
		}
	} else if sel.Changes == 0 && !sel.Staged && sel.Conflicts == 0 {
		extra = append(extra, th.style(th.pal.ok, fit(l.T("dashboard.browser.clean_tree"))))
	}
	if len(cached.Commits) > 0 {
		extra = append(extra, "", th.style(th.groupHeader, fit(l.T("dashboard.browser.recent_commits"))))
		for _, c := range cached.Commits {
			extra = append(extra, stylePreviewCommitLine(c, contentW, th))
		}
	}
	if len(cached.Scripts) > 0 {
		extra = append(extra, "", th.style(th.pal.dim, fit("scripts: "+strings.Join(cached.Scripts, ", "))))
	}
	return extra
}

func shortenHomePath(p string) string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return p
	}
	if p == home {
		return "~"
	}
	if strings.HasPrefix(p, home+string(filepath.Separator)) {
		return "~" + p[len(home):]
	}
	return p
}

func (m *Dashboard) buildDirLinkPreviewLines(l i18n.Language, sel workspace.Repository, contentW int, fit, wrap func(string) string, th tuiTheme) []string {
	kindBadge := th.style(th.kindChip, " linked:dir ")
	lines := []string{th.style(th.pal.title, fit(sel.Path)) + "  " + kindBadge}

	stateBadge := th.pal.styleStatus(sel, repoBriefState(l, sel))
	target := shortenHomePath(sel.Dir)
	lines = append(lines, fit(th.style(th.pal.dim, target)+"  ·  "+stateBadge))
	if len(sel.Tags) > 0 {
		if !th.enabled {
			lines = append(lines, fit("tags: "+strings.Join(sel.Tags, ", ")))
		} else {
			chips := make([]string, len(sel.Tags))
			for i, tag := range sel.Tags {
				chips[i] = th.style(th.tagChip, " "+tag+" ")
			}
			lines = append(lines, fit(th.style(th.pal.dim, "tags:")+" "+strings.Join(chips, " ")))
		}
	}
	if callout := formatAttentionCallout(l, sel); callout != "" {
		lines = append(lines, "", th.style(th.attentionCall, fit("⚠ "+callout)))
	}
	if desc := strings.TrimSpace(sel.Desc); desc != "" {
		lines = append(lines, "")
		lines = append(lines, strings.Split(wrap(desc), "\n")...)
	} else {
		lines = append(lines, th.style(th.pal.dim, fit(l.T("dashboard.repos.no_desc"))))
	}
	if sel.Missing {
		return lines
	}
	cached, hasCached := m.previewCache[sel.Path]
	if !hasCached {
		lines = append(lines, "", th.style(th.pal.dim, fit(l.T("dashboard.browser.preview_loading"))))
		return lines
	}
	lines = append(lines, "", th.style(th.pal.dim, strings.Repeat("─", min(contentW, 48))))
	if len(cached.DirEntries) == 0 {
		lines = append(lines, th.style(th.pal.dim, fit(l.T("dashboard.browser.dir_empty"))))
		return lines
	}
	lines = append(lines, th.style(th.groupHeader, fit(l.Tf("dashboard.browser.dir_contents", len(cached.DirEntries)))))
	for _, entry := range cached.DirEntries {
		if strings.Contains(entry, "/") {
			lines = append(lines, th.style(th.pal.sync, fit("  "+entry)))
		} else {
			lines = append(lines, fit("  "+entry))
		}
	}
	return lines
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
