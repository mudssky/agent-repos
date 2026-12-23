package ui

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/mudssky/agent-repos/internal/gitx"
	"github.com/mudssky/agent-repos/internal/manifest"
	"github.com/mudssky/agent-repos/internal/workspace"
)

const (
	confirmKindFetchAll = "fetch_all"
	confirmKindSyncAll  = "sync_all"

	defaultSingleFetchTimeout = 15 * time.Second
)

type browserConfirmState struct {
	open    bool
	kind    string
	title   string
	message string
	targets []workspace.Repository
}

type bgFetchState struct {
	active    bool
	total     int
	done      int
	failed    int
	lastPath  string
	startedAt time.Time
	cancel    context.CancelFunc
	events    <-chan bgFetchEvent
}

type bgFetchEvent struct {
	path string
	repo workspace.Repository
	err  error
	done bool
}

type bgFetchTickMsg struct {
	ev bgFetchEvent
}

type bgRescanAllMsg struct {
	w   *workspace.Workspace
	err error
}

type bgBatchInitMsg struct {
	cloned int
	failed int
	last   string
}

type bgBatchSyncMsg struct {
	report workspace.ExecutionReport
	err    error
}

func (m *Dashboard) openConfirmModal(kind, title, message string, targets []workspace.Repository) {
	m.browserConfirm = browserConfirmState{
		open:    true,
		kind:    kind,
		title:   title,
		message: message,
		targets: targets,
	}
}

func (m *Dashboard) handleConfirmModalKey(keyStr string) tea.Cmd {
	switch keyStr {
	case keyEsc, "n", "N", "q":
		m.browserConfirm = browserConfirmState{}
		return nil
	case keyEnter, "y", "Y":
		c := m.browserConfirm
		m.browserConfirm = browserConfirmState{}
		return m.executeConfirmedAction(c)
	default:
		return nil
	}
}

func (m *Dashboard) executeConfirmedAction(c browserConfirmState) tea.Cmd {
	switch c.kind {
	case confirmKindFetchAll:
		return m.startAsyncFetchRepos(c.targets)
	case confirmKindSyncAll:
		return m.startWorkspaceSyncNow()
	default:
		return nil
	}
}

func (m *Dashboard) buildConfirmModalParts(width int) (title, footer string, lines []string) {
	c := m.browserConfirm
	wrapW := min(max(36, width-12), 62)
	return c.title, m.L.T("dashboard.confirm.footer"), strings.Split(ansi.Wordwrap(c.message, wrapW, ""), "\n")
}

func (m *Dashboard) renderConfirmModal(baseView string, width, height int, th tuiTheme) string {
	title, footer, lines := m.buildConfirmModalParts(width)
	return compositeCenteredModal(baseView, title, footer, lines, width, height, th)
}

func (m *Dashboard) promptFetchAllConfirm() {
	if m.bgFetch.active {
		m.browserStatus = m.L.T("dashboard.bg.already_running")
		return
	}
	all := m.browserSourceRepos()
	var targets []workspace.Repository
	skipped := 0
	for _, r := range all {
		if r.IsExplicitOnly() || r.IsScanDeferred() || r.IsSyncExplicit() || r.IsLazyUncloned() || r.Missing || !workspace.CanRefresh(r) {
			skipped++
			continue
		}
		targets = append(targets, r)
	}
	if len(targets) == 0 {
		m.browserStatus = m.L.T("dashboard.bg.no_refreshable")
		return
	}
	m.openConfirmModal(
		confirmKindFetchAll,
		m.L.T("dashboard.confirm.fetch_all_title"),
		m.L.Tf("dashboard.confirm.fetch_all_body", len(targets), skipped),
		targets,
	)
}

func (m *Dashboard) promptSyncAllConfirm() tea.Cmd {
	if m.W != nil && len(m.W.IncompleteRepos()) > 0 {
		m.browserStatus = m.L.T("dashboard.browser.write_locked")
		return nil
	}
	all := m.browserSourceRepos()
	opRepos := workspace.FilterSyncRepos(all)
	if len(opRepos) == 0 {
		return nil
	}
	m.openConfirmModal(
		confirmKindSyncAll,
		m.L.T("dashboard.confirm.sync_all_title"),
		m.L.Tf("dashboard.confirm.sync_all_body", len(opRepos)),
		opRepos,
	)
	return nil
}

func (m *Dashboard) startWorkspaceSyncNow() tea.Cmd {
	all := m.browserSourceRepos()
	if len(all) == 0 {
		return nil
	}
	m.browserStatus = m.L.T("dashboard.browser.syncing_all")
	return syncWorkspaceSkipBlockedCmd(all)
}

func (m *Dashboard) triggerRescanWorkspace() tea.Cmd {
	if m.bgRescanning {
		m.browserStatus = m.L.T("dashboard.bg.rescan_running")
		return nil
	}
	m.bgRescanning = true
	m.browserStatus = m.L.T("dashboard.bg.rescan_started")
	root := m.Root
	cfg := workspace.DiscoverConfig{
		Concurrency: m.ScanConcurrency,
		Timeout:     m.ScanTimeout,
		Fresh:       true,
	}
	return func() tea.Msg {
		w, err := workspace.DiscoverWithConfig(context.Background(), root, cfg)
		return bgRescanAllMsg{w: w, err: err}
	}
}

func (m *Dashboard) startAsyncFetchRepos(targets []workspace.Repository) tea.Cmd {
	if len(targets) == 0 {
		m.browserStatus = m.L.T("dashboard.bg.no_refreshable")
		return nil
	}
	if m.bgFetch.cancel != nil {
		m.bgFetch.cancel()
	}
	ctx, cancel := context.WithCancel(context.Background())
	ch := make(chan bgFetchEvent, len(targets)+2)
	timeout := m.ScanTimeout
	if timeout <= 0 {
		timeout = defaultSingleFetchTimeout
	}
	netLimit := gitx.DefaultNetworkConcurrency()
	reposCopy := append([]workspace.Repository(nil), targets...)

	go runAsyncFetchStream(ctx, reposCopy, netLimit, timeout, ch)

	m.bgFetch = bgFetchState{
		active:    true,
		total:     len(targets),
		startedAt: time.Now(),
		cancel:    cancel,
		events:    ch,
	}
	m.browserStatus = m.L.Tf("dashboard.bg.fetch_progress", 0, len(targets), targets[0].Path)
	return waitBgFetchEventCmd(ch)
}

func runAsyncFetchStream(ctx context.Context, targets []workspace.Repository, netLimit int, perRepoTimeout time.Duration, ch chan<- bgFetchEvent) {
	defer func() {
		ch <- bgFetchEvent{done: true}
		close(ch)
	}()
	_, _ = gitx.RunBounded(ctx, len(targets), netLimit, func(workerCtx context.Context, k int) (struct{}, error) {
		r := targets[k]
		repoCtx, cancel := context.WithTimeout(workerCtx, perRepoTimeout)
		defer cancel()

		var fetchErr error
		if r.Branch != "" {
			ref := "refs/heads/" + r.Branch + ":refs/remotes/origin/" + r.Branch
			_, fetchErr = gitx.GitContext(repoCtx, r.Dir, "fetch", "--quiet", "--no-tags", "--no-recurse-submodules", "origin", ref)
		} else {
			_, fetchErr = gitx.GitContext(repoCtx, r.Dir, "fetch", "--quiet", "--no-tags", "--no-recurse-submodules", "origin")
		}
		updated := r
		if fetchErr == nil {
			updated.ScanCached = false
			updated.ScanDeferred = false
			_ = updated.InspectContext(repoCtx)
		}
		ch <- bgFetchEvent{path: r.Path, repo: updated, err: fetchErr}
		return struct{}{}, nil
	})
}

func waitBgFetchEventCmd(ch <-chan bgFetchEvent) tea.Cmd {
	return func() tea.Msg {
		ev, ok := <-ch
		if !ok {
			return bgFetchTickMsg{ev: bgFetchEvent{done: true}}
		}
		return bgFetchTickMsg{ev: ev}
	}
}

func (m *Dashboard) cancelBackgroundTask() {
	if !m.bgFetch.active {
		return
	}
	if m.bgFetch.cancel != nil {
		m.bgFetch.cancel()
	}
	m.browserStatus = m.L.Tf("dashboard.bg.fetch_canceling", m.bgFetch.done, m.bgFetch.total)
}

func (m *Dashboard) handleBgFetchTick(v bgFetchTickMsg) tea.Cmd {
	if !m.bgFetch.active {
		return nil
	}
	ev := v.ev
	if ev.done {
		done, total, failed := m.bgFetch.done, m.bgFetch.total, m.bgFetch.failed
		m.bgFetch = bgFetchState{}
		m.browserStatus = m.L.Tf("dashboard.bg.fetch_done", done-failed, total, failed)
		return m.scheduleSelectedPreview()
	}
	m.bgFetch.done++
	m.bgFetch.lastPath = ev.path
	if ev.err != nil {
		m.bgFetch.failed++
	} else {
		m.replaceRepoState(ev.repo)
	}
	m.browserStatus = m.L.Tf("dashboard.bg.fetch_progress", m.bgFetch.done, m.bgFetch.total, ev.path)
	return waitBgFetchEventCmd(m.bgFetch.events)
}

func (m *Dashboard) handleBgRescanAll(v bgRescanAllMsg) tea.Cmd {
	m.bgRescanning = false
	if v.err != nil {
		m.browserStatus = fmt.Sprintf("rescan: %v", v.err)
		return nil
	}
	prevPath := ""
	if r, ok := m.selectedRepo(); ok {
		prevPath = r.Path
	}
	m.AllRepos = append([]workspace.Repository(nil), v.w.Repos...)
	opW := *v.w
	opW.Repos = workspace.FilterOperationalRepos(v.w.Repos)
	m.W = &opW
	m.previewCache = map[string]repoPreviewData{}
	m.restoreBrowserCursor(prevPath)
	m.browserStatus = m.L.Tf("dashboard.bg.rescan_done", len(m.AllRepos))
	return m.scheduleSelectedPreview()
}

func (m *Dashboard) restoreBrowserCursor(targetPath string) {
	if targetPath == "" {
		return
	}
	rows := m.buildBrowserRows()
	for i, row := range rows {
		if !row.isGroup && row.repo.Path == targetPath {
			m.RepoCursor = i
			return
		}
	}
}

func batchInitReposCmd(root string, targets []workspace.Repository) tea.Cmd {
	return func() tea.Msg {
		cloned, failed := 0, 0
		last := ""
		for _, r := range targets {
			child := manifest.Child{
				Path:   r.Path,
				URL:    r.EffectiveURL(),
				Branch: r.Target,
			}
			if err := workspace.Initialize(root, child); err != nil {
				failed++
				last = fmt.Sprintf("%s: %v", r.Path, err)
				continue
			}
			cloned++
		}
		return bgBatchInitMsg{cloned: cloned, failed: failed, last: last}
	}
}

func batchSyncReposCmd(targets, allRepos []workspace.Repository) tea.Cmd {
	return func() tea.Msg {
		rep, err := workspace.SyncSkipBlockedWithOptions(context.Background(), targets, workspace.SyncSkipBlockedOptions{
			AllRepos: allRepos,
		})
		return bgBatchSyncMsg{report: rep, err: err}
	}
}

func (m *Dashboard) handleBgBatchInit(v bgBatchInitMsg) tea.Cmd {
	if v.failed > 0 && v.last != "" {
		m.browserStatus = m.L.Tf("dashboard.batch.init_partial", v.cloned, v.failed, v.last)
	} else {
		m.browserStatus = m.L.Tf("dashboard.batch.init_done", v.cloned)
	}
	m.clearSelections()
	return m.triggerRescanWorkspace()
}

func (m *Dashboard) handleBgBatchSync(v bgBatchSyncMsg) tea.Cmd {
	if v.err != nil {
		m.browserStatus = fmt.Sprintf("batch sync: %v", v.err)
	} else if v.report.Summary != nil {
		s := v.report.Summary
		m.browserStatus = m.L.Tf("dashboard.browser.synced_all_summary", s.Updated, s.UpToDate, s.Blocked, s.Missing)
	}
	m.clearSelections()
	return m.triggerRescanWorkspace()
}

func (m *Dashboard) formatBgStatusLine() string {
	if m.bgFetch.active {
		elapsed := time.Since(m.bgFetch.startedAt).Truncate(100 * time.Millisecond)
		return fmt.Sprintf("⠋ fetch %d/%d (%s) · %s · [%s]",
			m.bgFetch.done, m.bgFetch.total, elapsed,
			filepath.Base(m.bgFetch.lastPath),
			primaryKey(m.effectiveKeyMap().CancelTask),
		)
	}
	return m.browserStatus
}
