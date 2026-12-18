package ui

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/mudssky/agent-repos/internal/ops"
	"github.com/mudssky/agent-repos/internal/workspace"
)

const (
	grepDebounceDelay     = 150 * time.Millisecond
	grepMaxHits           = 200
	grepPerRepoMax        = 40
	grepRepoTimeout       = 8 * time.Second
	grepMaxFileBytes      = 2 * 1024 * 1024
	grepWorkspaceMinChars = 2
)

type grepScope uint8

const (
	grepScopeSmart grepScope = iota
	grepScopeAll
)

type grepHit struct {
	repoPath string
	repoDir  string
	file     string
	line     int
	text     string
}

type liveGrepStreamEvent struct {
	seq  int
	repo string
	dir  string
	res  ops.SearchResult
	done bool
	err  error
}

type liveGrepState struct {
	open          bool
	input         textinput.Model
	inputReady    bool
	query         string
	scope         grepScope
	ignoreCase    bool
	searching     bool
	seq           int
	cancel        context.CancelFunc
	stream        <-chan liveGrepStreamEvent
	searchedRepos int
	totalRepos    int
	firstErr      string
	hits          []grepHit
	totalMatches  int
	truncated     bool
	errMsg        string
	cursor        int
	scroll        int
}

type liveGrepDebounceMsg struct {
	seq int
}

type liveGrepStreamMsg struct {
	seq int
	ev  liveGrepStreamEvent
	ok  bool
}

type grepEditorDoneMsg struct {
	editor   string
	repoPath string
	file     string
	line     int
	err      error
}

func (m *Dashboard) openLiveGrep() tea.Cmd {
	if !m.liveGrep.inputReady {
		m.liveGrep.input = textinput.New()
		m.liveGrep.inputReady = true
		m.liveGrep.ignoreCase = true
	}
	m.liveGrep.input.Width = max(18, min(m.Width-24, 56))
	m.liveGrep.input.SetValue("")
	m.liveGrep.query = ""
	m.liveGrep.scope = grepScopeSmart
	m.liveGrep.searching = false
	m.liveGrep.stream = nil
	m.liveGrep.searchedRepos = 0
	m.liveGrep.totalRepos = 0
	m.liveGrep.firstErr = ""
	m.liveGrep.hits = nil
	m.liveGrep.totalMatches = 0
	m.liveGrep.truncated = false
	m.liveGrep.errMsg = ""
	m.liveGrep.cursor = 0
	m.liveGrep.scroll = 0
	m.liveGrep.open = true
	return m.liveGrep.input.Focus()
}

func (m *Dashboard) closeLiveGrep() {
	if m.liveGrep.cancel != nil {
		m.liveGrep.cancel()
		m.liveGrep.cancel = nil
	}
	m.liveGrep.seq++
	m.liveGrep.stream = nil
	m.liveGrep.searching = false
	m.liveGrep.open = false
	m.liveGrep.input.Blur()
}

func (m *Dashboard) liveGrepTargets() (targets []workspace.Repository, scopeBadge string, isWorkspaceWide bool) {
	all := m.browserSourceRepos()
	allCloned := filterSearchableRepos(workspace.FilterOperationalRepos(all))
	if m.liveGrep.scope == grepScopeAll {
		return allCloned, m.L.Tf("dashboard.grep.scope_all", len(allCloned)), true
	}
	if batch := filterSearchableRepos(m.selectedBatchRepos()); len(batch) > 0 {
		return batch, m.L.Tf("dashboard.grep.scope_batch", len(batch)), false
	}
	row, ok := m.selectedBrowserRow(m.buildBrowserRows())
	if !ok {
		return allCloned, m.L.Tf("dashboard.grep.scope_all", len(allCloned)), true
	}
	if !row.isGroup {
		if single := filterSearchableRepos([]workspace.Repository{row.repo}); len(single) == 1 {
			name := single[0].Path
			if name == "." {
				name = m.L.T("common.root")
			}
			return single, name, false
		}
		return allCloned, m.L.Tf("dashboard.grep.scope_all", len(allCloned)), true
	}
	if searchable := filterSearchableRepos(m.reposInGroup(row.groupID)); len(searchable) > 0 {
		return searchable, m.L.Tf("dashboard.grep.scope_group", len(searchable)), false
	}
	return allCloned, m.L.Tf("dashboard.grep.scope_all", len(allCloned)), true
}

func liveGrepNeedsMoreChars(query string, targetCount int, isWorkspaceWide bool) bool {
	if !isWorkspaceWide || targetCount <= 1 {
		return false
	}
	n := len([]rune(query))
	return n > 0 && n < grepWorkspaceMinChars
}

func filterSearchableRepos(repos []workspace.Repository) []workspace.Repository {
	out := make([]workspace.Repository, 0, len(repos))
	for _, r := range repos {
		if r.Dir == "" || r.Missing || r.IsLazyUncloned() || r.IsScanDeferred() {
			continue
		}
		out = append(out, r)
	}
	return out
}

func (m *Dashboard) reposInGroup(groupID string) []workspace.Repository {
	var out []workspace.Repository
	for _, r := range m.browserSourceRepos() {
		if classifyBrowserGroup(r) == groupID {
			out = append(out, r)
		}
	}
	return out
}

func (m *Dashboard) resetLiveGrepResults() {
	m.liveGrep.searching = false
	m.liveGrep.stream = nil
	m.liveGrep.searchedRepos = 0
	m.liveGrep.totalRepos = 0
	m.liveGrep.firstErr = ""
	m.liveGrep.hits = nil
	m.liveGrep.totalMatches = 0
	m.liveGrep.truncated = false
	m.liveGrep.errMsg = ""
	m.liveGrep.cursor = 0
	m.liveGrep.scroll = 0
}

func (m *Dashboard) scheduleLiveGrep() tea.Cmd {
	if m.liveGrep.cancel != nil {
		m.liveGrep.cancel()
		m.liveGrep.cancel = nil
	}
	m.liveGrep.stream = nil
	m.liveGrep.seq++
	seq := m.liveGrep.seq
	q := strings.TrimSpace(m.liveGrep.query)
	if q == "" {
		m.resetLiveGrepResults()
		return nil
	}
	targets, _, isWorkspaceWide := m.liveGrepTargets()
	if liveGrepNeedsMoreChars(q, len(targets), isWorkspaceWide) {
		m.resetLiveGrepResults()
		return nil
	}
	m.liveGrep.searching = true
	m.liveGrep.searchedRepos = 0
	m.liveGrep.totalRepos = len(targets)
	m.liveGrep.errMsg = ""
	m.liveGrep.firstErr = ""
	return tea.Tick(grepDebounceDelay, func(time.Time) tea.Msg {
		return liveGrepDebounceMsg{seq: seq}
	})
}

func (m *Dashboard) handleLiveGrepDebounce(msg liveGrepDebounceMsg) tea.Cmd {
	if !m.liveGrep.open || msg.seq != m.liveGrep.seq {
		return nil
	}
	q := strings.TrimSpace(m.liveGrep.query)
	if q == "" {
		m.resetLiveGrepResults()
		return nil
	}
	targets, _, isWorkspaceWide := m.liveGrepTargets()
	if len(targets) == 0 || liveGrepNeedsMoreChars(q, len(targets), isWorkspaceWide) {
		m.resetLiveGrepResults()
		return nil
	}
	if m.liveGrep.cancel != nil {
		m.liveGrep.cancel()
	}
	ctx, cancel := context.WithCancel(context.Background())
	m.liveGrep.cancel = cancel
	m.liveGrep.searching = true
	m.liveGrep.searchedRepos = 0
	m.liveGrep.totalRepos = len(targets)
	m.liveGrep.firstErr = ""
	m.liveGrep.errMsg = ""
	m.liveGrep.hits = nil
	m.liveGrep.totalMatches = 0
	m.liveGrep.truncated = false
	m.liveGrep.cursor = 0
	m.liveGrep.scroll = 0

	allRepos := append([]workspace.Repository(nil), m.browserSourceRepos()...)
	targetsCopy := append([]workspace.Repository(nil), targets...)
	ch := startLiveGrepStream(ctx, msg.seq, q, m.liveGrep.ignoreCase, targetsCopy, allRepos)
	m.liveGrep.stream = ch
	return waitLiveGrepEventCmd(msg.seq, ch)
}

func startLiveGrepStream(
	ctx context.Context,
	seq int,
	query string,
	ignoreCase bool,
	targets []workspace.Repository,
	allRepos []workspace.Repository,
) <-chan liveGrepStreamEvent {
	dirByPath := make(map[string]string, len(targets))
	for _, r := range targets {
		dirByPath[r.Path] = r.Dir
	}
	ch := make(chan liveGrepStreamEvent, max(16, len(targets)+4))
	go func() {
		defer close(ch)
		_, err := ops.RunSearchInRepos(ctx, targets, ops.SearchOptions{
			Args:       []string{"--max-count", strconv.Itoa(grepPerRepoMax), "--", query},
			AllRepos:   allRepos,
			IgnoreCase: ignoreCase,
			Timeout:    grepRepoTimeout,
			OnResult: func(res ops.SearchResult) {
				if ctx.Err() != nil {
					return
				}
				ch <- liveGrepStreamEvent{
					seq:  seq,
					repo: res.Path,
					dir:  dirByPath[res.Path],
					res:  res,
				}
			},
		})
		if ctx.Err() != nil {
			return
		}
		ch <- liveGrepStreamEvent{seq: seq, done: true, err: err}
	}()
	return ch
}

func waitLiveGrepEventCmd(seq int, ch <-chan liveGrepStreamEvent) tea.Cmd {
	return func() tea.Msg {
		ev, ok := <-ch
		return liveGrepStreamMsg{seq: seq, ev: ev, ok: ok}
	}
}

func appendLiveGrepRepoResult(st *liveGrepState, res ops.SearchResult, repoDir string) {
	if res.Status == "failed" && st.firstErr == "" {
		if s := strings.TrimSpace(res.Stderr); s != "" {
			st.firstErr = s
		} else if res.Error != "" {
			st.firstErr = res.Error
		}
	}
	if res.Status != "matched" || res.Stdout == "" {
		return
	}
	if res.Truncated {
		st.truncated = true
	}
	for rawLine := range strings.SplitSeq(res.Stdout, "\n") {
		if rawLine == "" {
			continue
		}
		hit, ok := parseRipgrepLine(res.Path, repoDir, rawLine)
		if !ok {
			continue
		}
		st.totalMatches++
		if len(st.hits) < grepMaxHits {
			st.hits = append(st.hits, hit)
		} else {
			st.truncated = true
		}
	}
}

func parseRipgrepLine(repoPath, repoDir, raw string) (grepHit, bool) {
	file, rest, ok := strings.Cut(raw, ":")
	if !ok || file == "" {
		return grepHit{}, false
	}
	lineStr, text, ok := strings.Cut(rest, ":")
	if !ok {
		return grepHit{}, false
	}
	lineNo, err := strconv.Atoi(lineStr)
	if err != nil || lineNo <= 0 {
		return grepHit{}, false
	}
	return grepHit{
		repoPath: repoPath,
		repoDir:  repoDir,
		file:     file,
		line:     lineNo,
		text:     strings.TrimRight(text, "\r"),
	}, true
}

func (m *Dashboard) handleLiveGrepStream(msg liveGrepStreamMsg) tea.Cmd {
	if !m.liveGrep.open || msg.seq != m.liveGrep.seq {
		return nil
	}
	if !msg.ok || msg.ev.done {
		m.finishLiveGrepStream(msg.ev.err)
		return nil
	}
	m.liveGrep.searchedRepos++
	appendLiveGrepRepoResult(&m.liveGrep, msg.ev.res, msg.ev.dir)
	if m.liveGrep.stream != nil {
		return waitLiveGrepEventCmd(msg.seq, m.liveGrep.stream)
	}
	return nil
}

func (m *Dashboard) finishLiveGrepStream(streamErr error) {
	m.liveGrep.searching = false
	m.liveGrep.stream = nil
	m.liveGrep.cancel = nil
	if len(m.liveGrep.hits) == 0 {
		switch {
		case m.liveGrep.firstErr != "":
			m.liveGrep.errMsg = m.liveGrep.firstErr
		case streamErr != nil:
			m.liveGrep.errMsg = streamErr.Error()
		}
	}
	if m.liveGrep.cursor >= len(m.liveGrep.hits) {
		m.liveGrep.cursor = max(0, len(m.liveGrep.hits)-1)
	}
	if m.liveGrep.scroll > m.liveGrep.cursor {
		m.liveGrep.scroll = m.liveGrep.cursor
	}
}

func (m *Dashboard) handleLiveGrepKey(msg tea.Msg, keyStr string) tea.Cmd {
	switch keyStr {
	case keyEsc:
		m.closeLiveGrep()
		return nil
	case "tab":
		if m.liveGrep.scope == grepScopeSmart {
			m.liveGrep.scope = grepScopeAll
		} else {
			m.liveGrep.scope = grepScopeSmart
		}
		m.liveGrep.cursor = 0
		m.liveGrep.scroll = 0
		return m.scheduleLiveGrep()
	case "ctrl+t", "alt+i":
		m.liveGrep.ignoreCase = !m.liveGrep.ignoreCase
		m.liveGrep.cursor = 0
		m.liveGrep.scroll = 0
		return m.scheduleLiveGrep()
	case keyDown, "ctrl+j", "ctrl+n":
		if len(m.liveGrep.hits) > 0 {
			m.liveGrep.cursor = (m.liveGrep.cursor + 1) % len(m.liveGrep.hits)
		}
		return nil
	case keyUp, "ctrl+k", "ctrl+p":
		if len(m.liveGrep.hits) > 0 {
			m.liveGrep.cursor = (m.liveGrep.cursor + len(m.liveGrep.hits) - 1) % len(m.liveGrep.hits)
		}
		return nil
	case keyEnter:
		return m.jumpToSelectedGrepHit()
	case "ctrl+e":
		return m.openSelectedGrepHitInEditor()
	default:
		var cmd tea.Cmd
		m.liveGrep.input, cmd = m.liveGrep.input.Update(msg)
		nextQ := m.liveGrep.input.Value()
		if nextQ != m.liveGrep.query {
			m.liveGrep.query = nextQ
			m.liveGrep.cursor = 0
			m.liveGrep.scroll = 0
			return tea.Batch(cmd, m.scheduleLiveGrep())
		}
		return cmd
	}
}

func (m *Dashboard) jumpToSelectedGrepHit() tea.Cmd {
	if len(m.liveGrep.hits) == 0 {
		return nil
	}
	hit := m.liveGrep.hits[min(max(0, m.liveGrep.cursor), len(m.liveGrep.hits)-1)]
	m.closeLiveGrep()
	return m.focusRepoByPath(hit.repoPath, m.L.Tf("dashboard.grep.jumped", hit.repoPath, hit.file, hit.line))
}

func (m *Dashboard) focusRepoByPath(repoPath, status string) tea.Cmd {
	if r, ok := m.findRepoByPath(repoPath); ok {
		gid := classifyBrowserGroup(r)
		m.setGroupFold(gid, false)
	}
	// Clear tree query if the target repo would otherwise be hidden by a filter.
	rows := m.buildBrowserRows()
	found := findRepoRowIndex(rows, repoPath)
	if found < 0 && (m.RepoQuery != "" || m.RepoDirtyOnly) {
		m.RepoQuery = ""
		m.RepoDirtyOnly = false
		if m.repoFilterReady {
			m.repoFilter.SetValue("")
		}
		rows = m.buildBrowserRows()
		found = findRepoRowIndex(rows, repoPath)
	}
	if found >= 0 {
		m.RepoCursor = found
		m.previewScroll = 0
		m.browserPane = browserPaneTree
	}
	if status != "" {
		m.browserStatus = status
	}
	return m.scheduleSelectedPreview()
}

func findRepoRowIndex(rows []browserRow, repoPath string) int {
	for i, row := range rows {
		if !row.isGroup && row.repo.Path == repoPath {
			return i
		}
	}
	return -1
}

// BuildEditorArgs builds the executable name and line-jump arguments for common terminal and GUI editors.
func BuildEditorArgs(editorSpec, filePath string, line int) (bin string, args []string) {
	fields := strings.Fields(strings.TrimSpace(editorSpec))
	if len(fields) == 0 {
		return "", nil
	}
	bin = fields[0]
	args = append(args, fields[1:]...)
	if line <= 0 {
		return bin, append(args, filePath)
	}
	base := strings.TrimSuffix(strings.ToLower(filepath.Base(bin)), ".exe")
	switch base {
	case "nvim", "vim", "vi", "nano", "emacs", "micro", "joe":
		args = append(args, fmt.Sprintf("+%d", line), filePath)
	case "code", "code-insiders", "codium", "cursor", "windsurf":
		args = append(args, "-g", fmt.Sprintf("%s:%d", filePath, line))
	case "hx", "helix", "zed", "subl", "sublime_text":
		args = append(args, fmt.Sprintf("%s:%d", filePath, line))
	default:
		args = append(args, filePath)
	}
	return bin, args
}

func resolveEditorSpec() string {
	for _, envName := range []string{"EDITOR", "VISUAL"} {
		if val := strings.TrimSpace(os.Getenv(envName)); val != "" {
			return val
		}
	}
	for _, candidate := range []string{"nvim", "vim", "vi", "nano"} {
		if _, err := exec.LookPath(candidate); err == nil {
			return candidate
		}
	}
	return ""
}

func (m *Dashboard) openSelectedGrepHitInEditor() tea.Cmd {
	if len(m.liveGrep.hits) == 0 {
		return nil
	}
	hit := m.liveGrep.hits[min(max(0, m.liveGrep.cursor), len(m.liveGrep.hits)-1)]
	spec := resolveEditorSpec()
	if spec == "" {
		m.liveGrep.errMsg = m.L.Tf("dashboard.grep.editor_failed", "$EDITOR is not set and nvim/vim/vi/nano were not found on PATH")
		return nil
	}
	targetFile := filepath.Join(hit.repoDir, hit.file)
	bin, args := BuildEditorArgs(spec, targetFile, hit.line)
	resolved, err := exec.LookPath(bin)
	if err != nil {
		m.liveGrep.errMsg = m.L.Tf("dashboard.grep.editor_failed", err.Error())
		return nil
	}
	cmd := exec.CommandContext(context.Background(), resolved, args...)
	cmd.Dir = hit.repoDir
	editorName := filepath.Base(resolved)
	m.closeLiveGrep()
	return tea.ExecProcess(cmd, func(execErr error) tea.Msg {
		return grepEditorDoneMsg{
			editor:   editorName,
			repoPath: hit.repoPath,
			file:     hit.file,
			line:     hit.line,
			err:      execErr,
		}
	})
}

type liveGrepModalSpec struct {
	title    string
	footer   string
	lines    []string
	rowCount int
}

func (m *Dashboard) liveGrepStatusBadge(q string, needsMoreChars bool) string {
	l := m.L
	caseBadge := "Aa"
	if m.liveGrep.ignoreCase {
		caseBadge = "aa"
	}
	switch {
	case m.liveGrep.searching:
		prog := l.T("dashboard.grep.searching")
		if m.liveGrep.totalRepos > 1 {
			prog = l.Tf("dashboard.grep.searching_progress", m.liveGrep.searchedRepos, m.liveGrep.totalRepos)
		}
		if len(m.liveGrep.hits) > 0 {
			return prog + " · " + l.Tf("dashboard.grep.count_hint", len(m.liveGrep.hits)) + " · " + caseBadge
		}
		return prog + " · " + caseBadge
	case needsMoreChars:
		return caseBadge
	case m.liveGrep.truncated:
		return l.Tf("dashboard.grep.truncated_hint", m.liveGrep.totalMatches, len(m.liveGrep.hits)) + " · " + caseBadge
	case q != "":
		return l.Tf("dashboard.grep.count_hint", len(m.liveGrep.hits)) + " · " + caseBadge
	default:
		return caseBadge
	}
}

func (m *Dashboard) buildLiveGrepModalSpec(width, height int, th tuiTheme) liveGrepModalSpec {
	l := m.L
	targets, scopeBadge, isWorkspaceWide := m.liveGrepTargets()
	q := strings.TrimSpace(m.liveGrep.query)
	needsMoreChars := liveGrepNeedsMoreChars(q, len(targets), isWorkspaceWide)
	statusBadge := m.liveGrepStatusBadge(q, needsMoreChars)
	title := l.Tf("dashboard.grep.title", scopeBadge, statusBadge)
	footer := l.T("dashboard.grep.footer")
	desiredW := min(max(76, width*92/100), 200)
	modalInner := modalInnerWidth(width, desiredW, title, footer)
	if m.liveGrep.inputReady {
		m.liveGrep.input.Width = max(18, modalInner-4)
	}

	targetH := min(max(16, height*86/100), max(8, height-2))
	contentH := max(6, targetH-4)
	avail := max(4, contentH-2)
	previewH := max(5, avail*44/100)
	listMax := max(3, avail-previewH)

	lines := []string{
		th.style(th.searchBar, "/ ") + m.liveGrep.input.View(),
		th.style(th.pal.dim, strings.Repeat("─", modalInner)),
	}
	rowLines, rowCount := m.renderLiveGrepRows(modalInner, listMax, needsMoreChars, th)
	lines = append(lines, rowLines...)
	for len(lines) < 2+listMax {
		lines = append(lines, "")
	}
	if len(m.liveGrep.hits) > 0 {
		sel := m.liveGrep.hits[min(max(0, m.liveGrep.cursor), len(m.liveGrep.hits)-1)]
		lines = append(lines, renderLiveGrepPreview(sel, modalInner, max(1, previewH-2), th)...)
	}
	for len(lines) < contentH {
		lines = append(lines, "")
	}
	if len(lines) > contentH {
		lines = lines[:contentH]
	}
	return liveGrepModalSpec{
		title:    title,
		footer:   footer,
		lines:    lines,
		rowCount: rowCount,
	}
}

func (m *Dashboard) renderLiveGrepRows(modalInner, listMax int, needsMoreChars bool, th tuiTheme) (lines []string, rowCount int) {
	if m.liveGrep.errMsg != "" {
		return []string{th.style(th.pal.danger, ansi.Truncate("  "+m.liveGrep.errMsg, modalInner, "…"))}, 0
	}
	if strings.TrimSpace(m.liveGrep.query) == "" {
		return []string{th.style(th.pal.dim, ansi.Truncate("  "+m.L.T("dashboard.grep.prompt_hint"), modalInner, "…"))}, 0
	}
	if needsMoreChars {
		return []string{th.style(th.pal.dim, ansi.Truncate("  "+m.L.T("dashboard.grep.min_chars_hint"), modalInner, "…"))}, 0
	}
	if len(m.liveGrep.hits) == 0 {
		if m.liveGrep.searching {
			msg := m.L.T("dashboard.grep.searching")
			if m.liveGrep.totalRepos > 1 {
				msg = m.L.Tf("dashboard.grep.searching_progress", m.liveGrep.searchedRepos, m.liveGrep.totalRepos)
			}
			return []string{th.style(th.pal.dim, "  "+msg)}, 0
		}
		return []string{th.style(th.pal.dim, "  "+m.L.T("dashboard.grep.no_matches"))}, 0
	}
	if m.liveGrep.cursor < m.liveGrep.scroll {
		m.liveGrep.scroll = m.liveGrep.cursor
	}
	if m.liveGrep.cursor >= m.liveGrep.scroll+listMax {
		m.liveGrep.scroll = m.liveGrep.cursor - listMax + 1
	}
	end := min(len(m.liveGrep.hits), m.liveGrep.scroll+listMax)
	out := make([]string, 0, end-m.liveGrep.scroll)
	for i := m.liveGrep.scroll; i < end; i++ {
		h := m.liveGrep.hits[i]
		selected := i == m.liveGrep.cursor
		prefix := "  "
		if selected {
			prefix = "▌ "
		}
		loc := fmt.Sprintf("%s · %s:%d", h.repoPath, h.file, h.line)
		snippet := strings.TrimSpace(h.text)
		locW := min(max(20, modalInner*45/100), lipgloss.Width(loc))
		locDisp := TruncatePathDisplay(loc, locW)
		snipMax := max(8, modalInner-lipgloss.Width(prefix)-lipgloss.Width(locDisp)-2)
		snipDisp := ansi.Truncate(snippet, snipMax, "…")
		if selected {
			plain := prefix + locDisp + "  " + snipDisp
			pad := max(0, modalInner-lipgloss.Width(plain))
			out = append(out, th.style(th.selectedRow, plain+strings.Repeat(" ", pad)))
		} else {
			styled := prefix + th.style(th.keyCap, locDisp) + "  " + th.style(th.pal.dim, snipDisp)
			out = append(out, ansi.Truncate(styled, modalInner, "…"))
		}
	}
	return out, len(out)
}

func renderLiveGrepPreview(hit grepHit, modalInner, codeLinesH int, th tuiTheme) []string {
	lines := []string{
		th.style(th.pal.dim, strings.Repeat("─", modalInner)),
		th.style(th.groupHeader, ansi.Truncate(fmt.Sprintf("%s/%s:%d", hit.repoPath, hit.file, hit.line), modalInner, "…")),
	}
	ctxLines := readGrepContextLines(filepath.Join(hit.repoDir, hit.file), hit.line, codeLinesH)
	if len(ctxLines) == 0 {
		lines = append(lines, th.style(th.attentionCall, ansi.Truncate(fmt.Sprintf("▶ %4d │ %s", hit.line, hit.text), modalInner, "…")))
	} else {
		for _, cl := range ctxLines {
			content := strings.ReplaceAll(cl.text, "\t", "  ")
			row := ansi.Truncate(fmt.Sprintf("%s %4d │ %s", cl.marker(), cl.num, content), modalInner, "…")
			if cl.isMatch {
				pad := max(0, modalInner-lipgloss.Width(row))
				lines = append(lines, th.style(th.selectedRow, row+strings.Repeat(" ", pad)))
			} else {
				lines = append(lines, th.style(th.pal.dim, row))
			}
		}
	}
	target := 2 + codeLinesH
	for len(lines) < target {
		lines = append(lines, "")
	}
	if len(lines) > target {
		lines = lines[:target]
	}
	return lines
}

type grepContextLine struct {
	num     int
	text    string
	isMatch bool
}

func (c grepContextLine) marker() string {
	if c.isMatch {
		return "▶"
	}
	return " "
}

func readGrepContextLines(filePath string, targetLine, maxLines int) []grepContextLine {
	info, err := os.Stat(filePath)
	if err != nil || info.IsDir() || info.Size() > grepMaxFileBytes {
		return nil
	}
	f, err := os.Open(filePath)
	if err != nil {
		return nil
	}
	defer func() { _ = f.Close() }()

	if maxLines < 1 {
		maxLines = 1
	}
	radius := (maxLines - 1) / 2
	startLine := max(1, targetLine-radius)
	endLine := startLine + maxLines - 1
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 16*1024), 256*1024)
	out := make([]grepContextLine, 0, maxLines)
	lineNo := 0
	for scanner.Scan() {
		lineNo++
		if lineNo < startLine {
			continue
		}
		if lineNo > endLine {
			break
		}
		out = append(out, grepContextLine{
			num:     lineNo,
			text:    scanner.Text(),
			isMatch: lineNo == targetLine,
		})
	}
	return out
}

func (m *Dashboard) renderLiveGrepModal(baseView string, width, height int, th tuiTheme) string {
	spec := m.buildLiveGrepModalSpec(width, height, th)
	return compositeCenteredModal(baseView, spec.title, spec.footer, spec.lines, width, height, th)
}
