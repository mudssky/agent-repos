package ui

import (
	tea "github.com/charmbracelet/bubbletea"
)

const mousePreviewWheelStep = 3

func (m *Dashboard) handleBrowserMouse(msg tea.MouseMsg) tea.Cmd {
	if !m.TUIConfig.MouseEnabled() {
		return nil
	}
	m.ensureBrowserState()
	lay := m.computeBrowserLayout()

	// Route to active modal overlay first so background clicks never leak through.
	switch {
	case m.browserHelp:
		return m.handleHelpModalMouse(msg, lay)
	case m.browserConfirm.open:
		return m.handleConfirmModalMouse(msg, lay)
	case m.liveGrep.open:
		return m.handleLiveGrepMouse(msg, lay)
	case m.scriptPicker.open:
		return m.handleScriptPickerMouse(msg, lay)
	case m.browserActionOpen:
		return m.handleActionModalMouse(msg, lay)
	}

	switch msg.Button {
	case tea.MouseButtonWheelUp:
		return m.handleBrowserWheel(msg.X, msg.Y, -1, lay)
	case tea.MouseButtonWheelDown:
		return m.handleBrowserWheel(msg.X, msg.Y, 1, lay)
	case tea.MouseButtonLeft:
		if msg.Action != tea.MouseActionPress {
			return nil
		}
		return m.handleBrowserLeftClick(msg.X, msg.Y, lay)
	default:
		return nil
	}
}

func (m *Dashboard) handleBrowserWheel(x, y, dir int, lay browserLayout) tea.Cmd {
	if lay.previewRect.contains(x, y) {
		m.previewScroll = max(0, m.previewScroll+dir*mousePreviewWheelStep)
		return nil
	}
	if lay.treeRect.contains(x, y) {
		rows := m.buildBrowserRows()
		return m.moveTreeCursor(rows, dir)
	}
	return nil
}

func (m *Dashboard) moveTreeCursor(rows []browserRow, delta int) tea.Cmd {
	if len(rows) == 0 {
		return nil
	}
	next := min(max(0, m.RepoCursor+delta), len(rows)-1)
	if next == m.RepoCursor {
		return nil
	}
	m.RepoCursor = next
	m.previewScroll = 0
	return m.scheduleSelectedPreview()
}

func (m *Dashboard) handleBrowserLeftClick(x, y int, lay browserLayout) tea.Cmd {
	rows := m.buildBrowserRows()
	if y == lay.footerY {
		return m.handleFooterClick(x, lay.width, rows)
	}
	if lay.previewRect.contains(x, y) {
		if lay.twoPane {
			m.browserPane = browserPanePreview
		}
		return nil
	}
	if !lay.treeRect.contains(x, y) {
		return nil
	}
	m.browserPane = browserPaneTree
	innerH := max(1, lay.treeRect.h-2)
	rowOffset := y - (lay.treeRect.y + 1)
	if rowOffset < 0 || rowOffset >= innerH || len(rows) == 0 {
		return nil
	}
	m.clampTreeScroll(len(rows), innerH)
	idx := m.RepoScroll + rowOffset
	if idx < 0 || idx >= len(rows) {
		return nil
	}
	m.RepoCursor = idx
	m.previewScroll = 0
	row := rows[idx]
	if row.isGroup {
		hasAttention := m.hasAttentionGroup()
		collapsed := m.isGroupCollapsed(row.groupID, hasAttention)
		m.setGroupFold(row.groupID, !collapsed)
		return m.scheduleSelectedPreview()
	}
	return m.schedulePreview(&row.repo)
}

func (m *Dashboard) clampTreeScroll(totalRows, innerH int) {
	if m.RepoCursor < m.RepoScroll {
		m.RepoScroll = m.RepoCursor
	}
	if m.RepoCursor >= m.RepoScroll+innerH {
		m.RepoScroll = m.RepoCursor - innerH + 1
	}
	maxScroll := max(0, totalRows-innerH)
	if m.RepoScroll > maxScroll {
		m.RepoScroll = maxScroll
	}
	if m.RepoScroll < 0 {
		m.RepoScroll = 0
	}
}

func (m *Dashboard) handleFooterClick(x, width int, rows []browserRow) tea.Cmd {
	km := m.effectiveKeyMap()
	ctx := m.footerContextForRows(rows)
	action := footerActionAtX(m.L, km, m.gitToolDisplayName(), ctx, width, x)
	switch action {
	case footerActionOpenActions:
		m.openRepoActionMenu()
		return nil
	case footerActionRunScript:
		return m.openScriptPickerMode(false)
	case footerActionToggleSelect:
		m.toggleCurrentSelection()
		return nil
	case footerActionClearSelect:
		m.clearSelections()
		return nil
	case footerActionRescanAll:
		return m.triggerRescanWorkspace()
	case footerActionFocusTree:
		m.browserPane = browserPaneTree
		return nil
	case footerActionOpenGitTool:
		return m.triggerOpenGitTool()
	case footerActionToggleFold:
		return m.browserToggleFold(rows)
	case footerActionCollapse:
		m.browserCollapse(rows)
		return nil
	case footerActionSearch:
		m.filtering = true
		m.browserPane = browserPaneTree
		m.repoFilter.Width = max(1, m.Width-12)
		m.repoFilter.SetValue(m.RepoQuery)
		return m.repoFilter.Focus()
	case footerActionLiveGrep:
		return m.openLiveGrep()
	case footerActionInitRepo:
		return m.triggerInitSelectedRepo()
	case footerActionRescanRepo:
		return m.triggerRescanSelectedRepo()
	case footerActionCancelTask:
		m.cancelBackgroundTask()
		return nil
	case footerActionHelp:
		m.browserHelp = true
		return nil
	case footerActionQuit:
		return tea.Quit
	default:
		return nil
	}
}

func (m *Dashboard) handleHelpModalMouse(msg tea.MouseMsg, lay browserLayout) tea.Cmd {
	if msg.Button != tea.MouseButtonLeft || msg.Action != tea.MouseActionPress {
		return nil
	}
	title, footer, lines := buildKeyHelpModalParts(m.L, m.effectiveKeyMap(), m.gitToolDisplayName(), m.tuiTheme())
	rect, _ := computeModalBox(title, footer, lines, lay.width, lay.height)
	if !rect.contains(msg.X, msg.Y) {
		m.browserHelp = false
	}
	return nil
}

func (m *Dashboard) handleConfirmModalMouse(msg tea.MouseMsg, lay browserLayout) tea.Cmd {
	if msg.Button != tea.MouseButtonLeft || msg.Action != tea.MouseActionPress {
		return nil
	}
	title, footer, lines := m.buildConfirmModalParts(lay.width)
	rect, _ := computeModalBox(title, footer, lines, lay.width, lay.height)
	if !rect.contains(msg.X, msg.Y) {
		m.browserConfirm = browserConfirmState{}
	}
	return nil
}

func (m *Dashboard) handleActionModalMouse(msg tea.MouseMsg, lay browserLayout) tea.Cmd {
	st := m.buildRepoActionModalState(lay.width, m.tuiTheme())
	if !st.ok || len(st.items) == 0 {
		m.browserActionOpen = false
		return nil
	}
	rect, _ := computeModalBox(st.title, st.footer, st.lines, lay.width, lay.height)
	switch msg.Button {
	case tea.MouseButtonWheelUp:
		m.browserActionIdx = (m.browserActionIdx + len(st.items) - 1) % len(st.items)
		return nil
	case tea.MouseButtonWheelDown:
		m.browserActionIdx = (m.browserActionIdx + 1) % len(st.items)
		return nil
	case tea.MouseButtonLeft:
		if msg.Action != tea.MouseActionPress {
			return nil
		}
		if !rect.contains(msg.X, msg.Y) {
			m.browserActionOpen = false
			return nil
		}
		// Option rows start after top border (+1), subtitle (+1), and blank divider (+1).
		idx := msg.Y - (rect.y + 3)
		if idx >= 0 && idx < len(st.items) {
			m.browserActionIdx = idx
			m.browserActionOpen = false
			return m.executeModalAction(st.target, st.batch, st.items[idx].id)
		}
		return nil
	default:
		return nil
	}
}

func (m *Dashboard) handleScriptPickerMouse(msg tea.MouseMsg, lay browserLayout) tea.Cmd {
	spec := m.buildScriptPickerModalSpec(lay.width, lay.height, m.tuiTheme())
	rect, _ := computeModalBox(spec.title, spec.footer, spec.lines, lay.width, lay.height)
	switch msg.Button {
	case tea.MouseButtonWheelUp:
		if len(spec.filtered) > 0 {
			m.scriptPicker.cursor = (m.scriptPicker.cursor + len(spec.filtered) - 1) % len(spec.filtered)
		}
		return nil
	case tea.MouseButtonWheelDown:
		if len(spec.filtered) > 0 {
			m.scriptPicker.cursor = (m.scriptPicker.cursor + 1) % len(spec.filtered)
		}
		return nil
	case tea.MouseButtonLeft:
		if msg.Action != tea.MouseActionPress {
			return nil
		}
		if !rect.contains(msg.X, msg.Y) {
			m.scriptPicker.open = false
			m.scriptPicker.input.Blur()
			return nil
		}
		// List rows start after top border (+1), search input (+1), and divider (+1).
		rowOff := msg.Y - (rect.y + 3)
		if rowOff >= 0 && rowOff < spec.rowCount {
			idx := m.scriptPicker.scroll + rowOff
			if idx >= 0 && idx < len(spec.filtered) {
				if idx == m.scriptPicker.cursor {
					chosen := spec.filtered[idx]
					m.scriptPicker.open = false
					m.scriptPicker.input.Blur()
					return m.executePickedScript(chosen)
				}
				m.scriptPicker.cursor = idx
			}
		}
		return nil
	default:
		return nil
	}
}

func (m *Dashboard) handleLiveGrepMouse(msg tea.MouseMsg, lay browserLayout) tea.Cmd {
	spec := m.buildLiveGrepModalSpec(lay.width, lay.height, m.tuiTheme())
	rect, _ := computeModalBox(spec.title, spec.footer, spec.lines, lay.width, lay.height)
	switch msg.Button {
	case tea.MouseButtonWheelUp:
		if len(m.liveGrep.hits) > 0 {
			m.liveGrep.cursor = (m.liveGrep.cursor + len(m.liveGrep.hits) - 1) % len(m.liveGrep.hits)
		}
		return nil
	case tea.MouseButtonWheelDown:
		if len(m.liveGrep.hits) > 0 {
			m.liveGrep.cursor = (m.liveGrep.cursor + 1) % len(m.liveGrep.hits)
		}
		return nil
	case tea.MouseButtonLeft:
		if msg.Action != tea.MouseActionPress {
			return nil
		}
		if !rect.contains(msg.X, msg.Y) {
			m.closeLiveGrep()
			return nil
		}
		// Hit rows start after top border (+1), search input (+1), and divider (+1).
		rowOff := msg.Y - (rect.y + 3)
		if rowOff >= 0 && rowOff < spec.rowCount {
			idx := m.liveGrep.scroll + rowOff
			if idx >= 0 && idx < len(m.liveGrep.hits) {
				if idx == m.liveGrep.cursor {
					return m.jumpToSelectedGrepHit()
				}
				m.liveGrep.cursor = idx
			}
		}
		return nil
	default:
		return nil
	}
}
