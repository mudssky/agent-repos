package ui

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"sort"
	"strings"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/mudssky/agent-repos/internal/manifest"
	"github.com/mudssky/agent-repos/internal/workspace"
)

const (
	scriptScopeRoot  = "root"
	scriptScopeRepo  = "repo"
	scriptScopeBatch = "batch"
)

type scriptPickerEntry struct {
	name       string
	scope      string // root, repo, batch
	desc       string
	cmdPreview string
	repoPath   string   // single repo path (for scope=repo)
	targets    []string // matching repo paths (for scope=batch)
	totalBatch int
}

type scriptPickerState struct {
	open       bool
	allScope   bool
	input      textinput.Model
	inputReady bool
	query      string
	cursor     int
	scroll     int
	allEntries []scriptPickerEntry
}

type scriptExecDoneMsg struct {
	name string
	err  error
}

func formatScriptCmdPreview(spec manifest.ScriptSpec) string {
	if s := strings.TrimSpace(spec.Shell); s != "" {
		return s
	}
	if len(spec.Args) > 0 {
		return strings.Join(spec.Args, " ")
	}
	return ""
}

// collectScriptPickerEntries gathers runnable scripts from the workspace root and either
// the selected batch repositories or the focused repository, preserving ScriptSpec.Desc.
func collectScriptPickerEntries(root string, selected []workspace.Repository, current *workspace.Repository) []scriptPickerEntry {
	var out []scriptPickerEntry
	if root != "" {
		if rootScripts, err := manifest.EffectiveScripts(root); err == nil {
			names := sortedScriptNames(rootScripts)
			for _, name := range names {
				spec := rootScripts[name]
				out = append(out, scriptPickerEntry{
					name:       name,
					scope:      scriptScopeRoot,
					desc:       strings.TrimSpace(spec.Desc),
					cmdPreview: formatScriptCmdPreview(spec),
					repoPath:   ".",
				})
			}
		}
	}
	if len(selected) > 0 {
		return append(out, collectBatchScriptEntries(selected)...)
	}
	if current != nil && current.Dir != "" && current.Path != "." && !current.Missing && !current.IsLazyUncloned() {
		if repoScripts, err := manifest.EffectiveScripts(current.Dir); err == nil {
			for _, name := range sortedScriptNames(repoScripts) {
				spec := repoScripts[name]
				out = append(out, scriptPickerEntry{
					name:       name,
					scope:      scriptScopeRepo,
					desc:       strings.TrimSpace(spec.Desc),
					cmdPreview: formatScriptCmdPreview(spec),
					repoPath:   current.Path,
				})
			}
		}
	}
	return out
}

func collectBatchScriptEntries(selected []workspace.Repository) []scriptPickerEntry {
	type agg struct {
		desc       string
		cmdPreview string
		targets    []string
	}
	byName := map[string]*agg{}
	clonedCount := 0
	for _, r := range selected {
		if r.Dir == "" || r.Missing || r.IsLazyUncloned() {
			continue
		}
		clonedCount++
		scripts, err := manifest.EffectiveScripts(r.Dir)
		if err != nil {
			continue
		}
		for name, spec := range scripts {
			a, ok := byName[name]
			if !ok {
				a = &agg{desc: strings.TrimSpace(spec.Desc), cmdPreview: formatScriptCmdPreview(spec)}
				byName[name] = a
			} else if a.desc == "" && strings.TrimSpace(spec.Desc) != "" {
				a.desc = strings.TrimSpace(spec.Desc)
			}
			a.targets = append(a.targets, r.Path)
		}
	}
	names := make([]string, 0, len(byName))
	for name := range byName {
		names = append(names, name)
	}
	sort.Strings(names)
	out := make([]scriptPickerEntry, 0, len(names))
	for _, name := range names {
		a := byName[name]
		sort.Strings(a.targets)
		out = append(out, scriptPickerEntry{
			name:       name,
			scope:      scriptScopeBatch,
			desc:       a.desc,
			cmdPreview: a.cmdPreview,
			targets:    a.targets,
			totalBatch: clonedCount,
		})
	}
	return out
}

// collectAllWorkspaceScriptEntries gathers runnable scripts from the workspace root and every
// cloned non-runtime repository in the workspace for workspace-wide script search.
func collectAllWorkspaceScriptEntries(root string, repos []workspace.Repository) []scriptPickerEntry {
	out := collectScriptPickerEntries(root, nil, nil)
	sorted := append([]workspace.Repository(nil), repos...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Path < sorted[j].Path })
	for _, r := range sorted {
		if r.Path == "." || r.Dir == "" || r.Missing || r.IsLazyUncloned() || r.IsExplicitOnly() {
			continue
		}
		repoScripts, err := manifest.EffectiveScripts(r.Dir)
		if err != nil {
			continue
		}
		for _, name := range sortedScriptNames(repoScripts) {
			spec := repoScripts[name]
			out = append(out, scriptPickerEntry{
				name:       name,
				scope:      scriptScopeRepo,
				desc:       strings.TrimSpace(spec.Desc),
				cmdPreview: formatScriptCmdPreview(spec),
				repoPath:   r.Path,
			})
		}
	}
	return out
}

func sortedScriptNames(m map[string]manifest.ScriptSpec) []string {
	names := make([]string, 0, len(m))
	for k := range m {
		names = append(names, k)
	}
	sort.Strings(names)
	return names
}

func filterScriptEntries(entries []scriptPickerEntry, query string) []scriptPickerEntry {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return entries
	}
	tokens := strings.Fields(q)
	out := make([]scriptPickerEntry, 0, len(entries))
	for _, e := range entries {
		haystack := strings.ToLower(e.name + " " + e.desc + " " + e.cmdPreview + " " + e.scope + " " + e.repoPath)
		matched := true
		for _, tok := range tokens {
			if !strings.Contains(haystack, tok) {
				matched = false
				break
			}
		}
		if matched {
			out = append(out, e)
		}
	}
	return out
}

func (m *Dashboard) loadScriptPickerEntries(allScope bool) []scriptPickerEntry {
	if allScope {
		return collectAllWorkspaceScriptEntries(m.Root, m.browserSourceRepos())
	}
	selected := m.selectedBatchRepos()
	var current *workspace.Repository
	if r, ok := m.selectedRepo(); ok {
		rc := r
		current = &rc
	}
	return collectScriptPickerEntries(m.Root, selected, current)
}

func (m *Dashboard) openScriptPicker() tea.Cmd {
	return m.openScriptPickerMode(false)
}

func (m *Dashboard) openScriptPickerMode(allScope bool) tea.Cmd {
	if !m.scriptPicker.inputReady {
		m.scriptPicker.input = textinput.New()
		m.scriptPicker.inputReady = true
	}
	m.scriptPicker.input.Width = max(16, min(m.Width-20, 52))
	m.scriptPicker.input.SetValue("")
	m.scriptPicker.query = ""
	m.scriptPicker.cursor = 0
	m.scriptPicker.scroll = 0
	m.scriptPicker.allScope = allScope
	m.scriptPicker.allEntries = m.loadScriptPickerEntries(allScope)
	m.scriptPicker.open = true
	return m.scriptPicker.input.Focus()
}

func (m *Dashboard) handleScriptPickerKey(msg tea.Msg, keyStr string) tea.Cmd {
	filtered := filterScriptEntries(m.scriptPicker.allEntries, m.scriptPicker.query)
	switch keyStr {
	case keyEsc:
		m.scriptPicker.open = false
		m.scriptPicker.input.Blur()
		return nil
	case "tab":
		m.scriptPicker.allScope = !m.scriptPicker.allScope
		m.scriptPicker.allEntries = m.loadScriptPickerEntries(m.scriptPicker.allScope)
		m.scriptPicker.cursor = 0
		m.scriptPicker.scroll = 0
		return nil
	case keyDown, "ctrl+j", "ctrl+n":
		if len(filtered) > 0 {
			m.scriptPicker.cursor = (m.scriptPicker.cursor + 1) % len(filtered)
		}
		return nil
	case keyUp, "ctrl+k", "ctrl+p":
		if len(filtered) > 0 {
			m.scriptPicker.cursor = (m.scriptPicker.cursor + len(filtered) - 1) % len(filtered)
		}
		return nil
	case keyEnter:
		if len(filtered) == 0 {
			return nil
		}
		idx := min(max(0, m.scriptPicker.cursor), len(filtered)-1)
		chosen := filtered[idx]
		m.scriptPicker.open = false
		m.scriptPicker.input.Blur()
		return m.executePickedScript(chosen)
	default:
		var cmd tea.Cmd
		m.scriptPicker.input, cmd = m.scriptPicker.input.Update(msg)
		nextQ := strings.TrimSpace(m.scriptPicker.input.Value())
		if nextQ != m.scriptPicker.query {
			m.scriptPicker.query = nextQ
			m.scriptPicker.cursor = 0
			m.scriptPicker.scroll = 0
		}
		return cmd
	}
}

func buildInteractiveScriptExecCmd(root string, entry scriptPickerEntry) (*exec.Cmd, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, fmt.Errorf("resolve agent-repos binary: %w", err)
	}
	cliArgs := []string{"-C", root, "run"}
	switch entry.scope {
	case scriptScopeRoot:
		cliArgs = append(cliArgs, "-w", entry.name)
	case scriptScopeRepo:
		cliArgs = append(cliArgs, "-r", "--stream", entry.name, entry.repoPath)
	case scriptScopeBatch:
		cliArgs = append(cliArgs, "-r", "--stream", entry.name)
		cliArgs = append(cliArgs, entry.targets...)
	}
	if runtime.GOOS == "windows" {
		full := append([]string{"/C", exe}, cliArgs...)
		full = append(full, "&", "pause")
		cmd := exec.CommandContext(context.Background(), "cmd", full...)
		cmd.Dir = root
		return cmd, nil
	}
	shellArgs := append([]string{"-c", `"$@" ; st=$? ; printf '\n[exit %d] Press Enter to return to TUI...' "$st" ; read -r _ ; exit "$st"`, "_", exe}, cliArgs...)
	cmd := exec.CommandContext(context.Background(), "sh", shellArgs...)
	cmd.Dir = root
	return cmd, nil
}

func (m *Dashboard) executePickedScript(entry scriptPickerEntry) tea.Cmd {
	cmd, err := buildInteractiveScriptExecCmd(m.Root, entry)
	if err != nil {
		m.browserStatus = err.Error()
		return nil
	}
	name := entry.name
	return tea.ExecProcess(cmd, func(execErr error) tea.Msg {
		return scriptExecDoneMsg{name: name, err: execErr}
	})
}

type scriptPickerModalSpec struct {
	title    string
	footer   string
	lines    []string
	filtered []scriptPickerEntry
	rowCount int
}

func (m *Dashboard) buildScriptPickerModalSpec(width, height int, th tuiTheme) scriptPickerModalSpec {
	l := m.L
	filtered := filterScriptEntries(m.scriptPicker.allEntries, m.scriptPicker.query)
	if m.scriptPicker.cursor >= len(filtered) {
		m.scriptPicker.cursor = max(0, len(filtered)-1)
	}
	scopeLabel := l.T("dashboard.scripts.scope_current")
	if m.scriptPicker.allScope {
		scopeLabel = l.T("dashboard.scripts.scope_all")
	}
	title := l.Tf("dashboard.scripts.title", scopeLabel, len(filtered), len(m.scriptPicker.allEntries))
	footer := l.T("dashboard.scripts.footer")
	desiredW := min(max(72, width*90/100), 196)
	modalInner := modalInnerWidth(width, desiredW, title, footer)
	m.scriptPicker.input.Width = max(16, modalInner-4)

	targetH := min(max(16, height*82/100), max(8, height-2))
	contentH := max(6, targetH-4)
	var previewLines []string
	if len(filtered) > 0 {
		sel := filtered[m.scriptPicker.cursor]
		previewLines = m.renderScriptPickerPreview(sel, modalInner, th)
		if len(previewLines) > 6 {
			previewLines = previewLines[:6]
		}
	}
	listMax := max(4, contentH-2-len(previewLines))

	lines := []string{
		th.style(th.searchBar, "/ ") + m.scriptPicker.input.View(),
		th.style(th.pal.dim, strings.Repeat("─", modalInner)),
	}
	rowLines := m.renderScriptPickerRows(filtered, modalInner, listMax, th)
	lines = append(lines, rowLines...)
	rowCount := 0
	if len(filtered) > 0 {
		rowCount = len(rowLines)
	}
	for len(lines) < 2+listMax {
		lines = append(lines, "")
	}
	lines = append(lines, previewLines...)
	for len(lines) < contentH {
		lines = append(lines, "")
	}
	if len(lines) > contentH {
		lines = lines[:contentH]
	}
	return scriptPickerModalSpec{
		title:    title,
		footer:   footer,
		lines:    lines,
		filtered: filtered,
		rowCount: rowCount,
	}
}

func (m *Dashboard) renderScriptPickerModal(baseView string, width, height int, th tuiTheme) string {
	spec := m.buildScriptPickerModalSpec(width, height, th)
	return compositeCenteredModal(baseView, spec.title, spec.footer, spec.lines, width, height, th)
}

func (m *Dashboard) renderScriptPickerRows(filtered []scriptPickerEntry, modalInner, listMax int, th tuiTheme) []string {
	if len(filtered) == 0 {
		return []string{th.style(th.pal.dim, "  "+m.L.T("dashboard.scripts.empty"))}
	}
	if m.scriptPicker.cursor < m.scriptPicker.scroll {
		m.scriptPicker.scroll = m.scriptPicker.cursor
	}
	if m.scriptPicker.cursor >= m.scriptPicker.scroll+listMax {
		m.scriptPicker.scroll = m.scriptPicker.cursor - listMax + 1
	}
	end := min(len(filtered), m.scriptPicker.scroll+listMax)
	nameColW := min(20, max(12, modalInner*18/100))
	badgeColW := min(36, max(14, modalInner*30/100))
	leadW := 2 + nameColW + 1 + badgeColW
	descAvail := max(6, modalInner-leadW-2)

	rows := make([]string, 0, end-m.scriptPicker.scroll)
	for i := m.scriptPicker.scroll; i < end; i++ {
		e := filtered[i]
		selected := i == m.scriptPicker.cursor
		prefix := "  "
		if selected {
			prefix = "▌ "
		}
		namePlain := padDisplayRight(ansi.Truncate(e.name, nameColW, "…"), nameColW)
		badgePlain := padDisplayRight(ansi.Truncate(formatScriptScopeBadge(e), badgeColW, "…"), badgeColW)
		descPart := ansi.Truncate(e.desc, descAvail, "…")
		if selected {
			line := prefix + namePlain + " " + badgePlain
			if descPart != "" {
				line += "  " + descPart
			}
			pad := max(0, modalInner-lipgloss.Width(line))
			rows = append(rows, th.style(th.selectedRow, line+strings.Repeat(" ", pad)))
		} else {
			styledLine := prefix + th.style(th.keyCap, namePlain) + " " + th.style(th.pal.dim, badgePlain)
			if descPart != "" {
				styledLine += "  " + th.style(th.pal.dim, descPart)
			}
			rows = append(rows, ansi.Truncate(styledLine, modalInner, "…"))
		}
	}
	return rows
}

func padDisplayRight(s string, width int) string {
	w := lipgloss.Width(s)
	if w >= width {
		return s
	}
	return s + strings.Repeat(" ", width-w)
}

func (m *Dashboard) renderScriptPickerPreview(sel scriptPickerEntry, modalInner int, th tuiTheme) []string {
	lines := []string{th.style(th.pal.dim, strings.Repeat("─", modalInner))}
	if sel.desc != "" {
		lines = append(lines, strings.Split(ansi.Hardwrap(sel.desc, modalInner, false), "\n")...)
	}
	if sel.cmdPreview != "" {
		lines = append(lines, th.style(th.commitSHA, ansi.Truncate("$ "+sel.cmdPreview, modalInner, "…")))
	}
	return lines
}

func formatScriptScopeBadge(e scriptPickerEntry) string {
	switch e.scope {
	case scriptScopeRoot:
		return "[root]"
	case scriptScopeBatch:
		return fmt.Sprintf("[%d/%d]", len(e.targets), e.totalBatch)
	default:
		return "[" + e.repoPath + "]"
	}
}
