package ui

import (
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
)

// tuiTheme holds semantic Lipgloss styles for the lazygit-style control tower TUI,
// supporting dark, light, auto, and mono (zero-ANSI) rendering cleanly.
type tuiTheme struct {
	enabled         bool
	pal             uiPalette
	borderActive    lipgloss.Style
	borderInactive  lipgloss.Style
	panelTitleAct   lipgloss.Style
	panelTitleInact lipgloss.Style
	appBadge        lipgloss.Style
	selectedRow     lipgloss.Style
	groupHeader     lipgloss.Style
	groupSelected   lipgloss.Style
	tagChip         lipgloss.Style
	kindChip        lipgloss.Style
	keyCap          lipgloss.Style
	keyDesc         lipgloss.Style
	commitSHA       lipgloss.Style
	fileAdded       lipgloss.Style
	fileModified    lipgloss.Style
	fileDeleted     lipgloss.Style
	fileUntracked   lipgloss.Style
	fileConflict    lipgloss.Style
	toastOK         lipgloss.Style
	attentionCall   lipgloss.Style
	searchBar       lipgloss.Style
}

const themeAuto = "auto"

func resolveTUITheme(out io.Writer, theme string) tuiTheme {
	pal := resolvePalette(out, theme, false, false)
	if !pal.enabled {
		return tuiTheme{enabled: false, pal: pal}
	}
	t := strings.ToLower(strings.TrimSpace(theme))
	if t == "" || t == themeAuto {
		if os.Getenv("COLORFGBG") != "" && strings.HasSuffix(os.Getenv("COLORFGBG"), ";15") {
			t = "light"
		} else {
			t = "dark"
		}
	}

	r := lipgloss.NewRenderer(UnwrapWriter(out))
	if r.ColorProfile() == termenv.Ascii {
		r.SetColorProfile(termenv.ANSI256)
	}

	if t == "light" {
		return tuiTheme{
			enabled:         true,
			pal:             pal,
			borderActive:    r.NewStyle().Foreground(lipgloss.Color("28")),
			borderInactive:  r.NewStyle().Foreground(lipgloss.Color("248")),
			panelTitleAct:   r.NewStyle().Bold(true).Foreground(lipgloss.Color("28")),
			panelTitleInact: r.NewStyle().Foreground(lipgloss.Color("242")),
			appBadge:        r.NewStyle().Bold(true).Background(lipgloss.Color("25")).Foreground(lipgloss.Color("255")),
			selectedRow:     r.NewStyle().Bold(true).Background(lipgloss.Color("254")).Foreground(lipgloss.Color("16")),
			groupHeader:     r.NewStyle().Bold(true).Foreground(lipgloss.Color("25")),
			groupSelected:   r.NewStyle().Bold(true).Background(lipgloss.Color("254")).Foreground(lipgloss.Color("25")),
			tagChip:         r.NewStyle().Background(lipgloss.Color("253")).Foreground(lipgloss.Color("25")),
			kindChip:        r.NewStyle().Background(lipgloss.Color("252")).Foreground(lipgloss.Color("236")),
			keyCap:          r.NewStyle().Bold(true).Foreground(lipgloss.Color("25")),
			keyDesc:         r.NewStyle().Foreground(lipgloss.Color("242")),
			commitSHA:       r.NewStyle().Foreground(lipgloss.Color("130")),
			fileAdded:       r.NewStyle().Foreground(lipgloss.Color("28")),
			fileModified:    r.NewStyle().Foreground(lipgloss.Color("130")),
			fileDeleted:     r.NewStyle().Foreground(lipgloss.Color("160")),
			fileUntracked:   r.NewStyle().Foreground(lipgloss.Color("25")),
			fileConflict:    r.NewStyle().Bold(true).Foreground(lipgloss.Color("160")),
			toastOK:         r.NewStyle().Bold(true).Foreground(lipgloss.Color("28")),
			attentionCall:   r.NewStyle().Bold(true).Foreground(lipgloss.Color("130")),
			searchBar:       r.NewStyle().Bold(true).Foreground(lipgloss.Color("25")),
		}
	}

	// Default rich dark palette inspired by lazygit + Tokyo Night / Catppuccin.
	return tuiTheme{
		enabled:         true,
		pal:             pal,
		borderActive:    r.NewStyle().Foreground(lipgloss.Color("78")),
		borderInactive:  r.NewStyle().Foreground(lipgloss.Color("240")),
		panelTitleAct:   r.NewStyle().Bold(true).Foreground(lipgloss.Color("78")),
		panelTitleInact: r.NewStyle().Foreground(lipgloss.Color("246")),
		appBadge:        r.NewStyle().Bold(true).Background(lipgloss.Color("24")).Foreground(lipgloss.Color("255")),
		selectedRow:     r.NewStyle().Bold(true).Background(lipgloss.Color("237")).Foreground(lipgloss.Color("255")),
		groupHeader:     r.NewStyle().Bold(true).Foreground(lipgloss.Color("111")),
		groupSelected:   r.NewStyle().Bold(true).Background(lipgloss.Color("237")).Foreground(lipgloss.Color("81")),
		tagChip:         r.NewStyle().Background(lipgloss.Color("236")).Foreground(lipgloss.Color("117")),
		kindChip:        r.NewStyle().Background(lipgloss.Color("236")).Foreground(lipgloss.Color("250")),
		keyCap:          r.NewStyle().Bold(true).Foreground(lipgloss.Color("81")),
		keyDesc:         r.NewStyle().Foreground(lipgloss.Color("245")),
		commitSHA:       r.NewStyle().Foreground(lipgloss.Color("221")),
		fileAdded:       r.NewStyle().Foreground(lipgloss.Color("78")),
		fileModified:    r.NewStyle().Foreground(lipgloss.Color("221")),
		fileDeleted:     r.NewStyle().Foreground(lipgloss.Color("203")),
		fileUntracked:   r.NewStyle().Foreground(lipgloss.Color("111")),
		fileConflict:    r.NewStyle().Bold(true).Foreground(lipgloss.Color("203")),
		toastOK:         r.NewStyle().Bold(true).Foreground(lipgloss.Color("78")),
		attentionCall:   r.NewStyle().Bold(true).Foreground(lipgloss.Color("221")),
		searchBar:       r.NewStyle().Bold(true).Foreground(lipgloss.Color("81")),
	}
}

func (th tuiTheme) style(s lipgloss.Style, text string) string {
	if !th.enabled || text == "" {
		return text
	}
	return s.Render(text)
}

// renderTitledPanel draws a rounded lazygit-style panel with title and optional right-aligned
// counter embedded directly into the top border line. Every rendered line is guaranteed to have
// exact display width equal to panelW, and exact height equal to panelH.
func renderTitledPanel(title, rightMeta string, bodyLines []string, panelW, panelH int, active bool, th tuiTheme) []string {
	if panelW < 6 {
		panelW = 6
	}
	if panelH < 3 {
		panelH = 3
	}
	innerW := panelW - 2
	innerH := panelH - 2

	borderStyle := th.borderInactive
	titleStyle := th.panelTitleInact
	if active {
		borderStyle = th.borderActive
		titleStyle = th.panelTitleAct
	}
	drawBorder := func(s string) string { return th.style(borderStyle, s) }
	drawTitle := func(s string) string { return th.style(titleStyle, s) }

	topBorder := buildTitledTopBorder(title, rightMeta, innerW, active, th.enabled, drawBorder, drawTitle)
	bottomBorder := drawBorder("╰" + strings.Repeat("─", innerW) + "╯")

	out := make([]string, 0, panelH)
	out = append(out, topBorder)
	vBar := drawBorder("│")
	for i := range innerH {
		content := ""
		if i < len(bodyLines) {
			content = ansi.Truncate(bodyLines[i], innerW, "…")
		}
		pad := max(0, innerW-lipgloss.Width(content))
		out = append(out, vBar+content+strings.Repeat(" ", pad)+vBar)
	}
	out = append(out, bottomBorder)
	return out
}

func buildTitledTopBorder(
	title, rightMeta string,
	innerW int,
	active, colorEnabled bool,
	drawBorder, drawTitle func(string) string,
) string {
	titleText := strings.TrimSpace(title)
	if active && !colorEnabled {
		titleText = "● " + titleText
	}
	leftLabel := ""
	if titleText != "" {
		maxLeft := max(1, innerW-2)
		if rightMeta != "" && innerW > 14 {
			maxLeft = max(1, innerW-lipgloss.Width(rightMeta)-5)
		}
		leftLabel = " " + ansi.Truncate(titleText, maxLeft, "…") + " "
	}
	rightLabel := ""
	if rightMeta != "" {
		rem := innerW - lipgloss.Width(leftLabel) - 2
		if rem >= lipgloss.Width(rightMeta)+2 {
			rightLabel = " " + rightMeta + " "
		}
	}
	leftDash := 1
	rightDash := 1
	if leftLabel == "" {
		leftDash = 0
	}
	if rightLabel == "" {
		rightDash = 0
	}
	midDash := max(0, innerW-leftDash-lipgloss.Width(leftLabel)-lipgloss.Width(rightLabel)-rightDash)
	return drawBorder("╭"+strings.Repeat("─", leftDash)) +
		drawTitle(leftLabel) +
		drawBorder(strings.Repeat("─", midDash)) +
		drawTitle(rightLabel) +
		drawBorder(strings.Repeat("─", rightDash)+"╮")
}

type uiRect struct {
	x int
	y int
	w int
	h int
}

func (r uiRect) contains(x, y int) bool {
	return r.w > 0 && r.h > 0 && x >= r.x && x < r.x+r.w && y >= r.y && y < r.y+r.h
}

// modalInnerWidth returns the exact usable content width inside a centered modal
// (matching computeModalBox's innerW - 2), ensuring dividers, rows, and highlight bars
// stretch cleanly across the modal with zero right-side whitespace gap.
func modalInnerWidth(termW, desiredModalW int, title, footer string) int {
	maxW := max(24, termW-4)
	w := max(36, desiredModalW)
	if tw := lipgloss.Width(title) + 8; tw > w {
		w = tw
	}
	if fw := lipgloss.Width(footer) + 4; fw > w {
		w = fw
	}
	modalW := min(w, maxW)
	return max(10, modalW-4)
}

func computeModalBox(title, footer string, contentLines []string, termW, termH int) (rect uiRect, bodyLines []string) {
	maxContentW := lipgloss.Width(title) + 6
	if w := lipgloss.Width(footer) + 2; w > maxContentW {
		maxContentW = w
	}
	for _, line := range contentLines {
		if w := lipgloss.Width(line) + 2; w > maxContentW {
			maxContentW = w
		}
	}
	modalW := min(max(36, maxContentW+2), max(24, termW-4))
	innerW := max(10, modalW-2)

	body := make([]string, 0, len(contentLines)+2)
	for _, line := range contentLines {
		body = append(body, " "+ansi.Truncate(line, max(1, innerW-2), "…"))
	}
	if footer != "" {
		body = append(body, "", " "+ansi.Truncate(footer, max(1, innerW-2), "…"))
	}
	modalH := min(len(body)+2, max(6, termH-2))
	topRow := max(0, (termH-modalH)/2)
	leftCol := max(0, (termW-modalW)/2)
	return uiRect{x: leftCol, y: topRow, w: modalW, h: modalH}, body
}

// compositeCenteredModal overlays a centered rounded popup directly on top of the dimmed
// background view so the user retains spatial context instead of seeing a blank screen.
func compositeCenteredModal(baseView, title, footer string, contentLines []string, termW, termH int, th tuiTheme) string {
	rect, body := computeModalBox(title, footer, contentLines, termW, termH)
	if footer != "" && len(body) > 0 {
		innerW := max(10, rect.w-2)
		body[len(body)-1] = " " + th.style(th.keyDesc, ansi.Truncate(footer, max(1, innerW-2), "…"))
	}
	panelLines := renderTitledPanel(title, "", body, rect.w, rect.h, true, th)

	if strings.TrimSpace(baseView) == "" {
		return renderModalStandalone(panelLines, rect.w, termW, termH)
	}

	bgLines := strings.Split(baseView, "\n")
	for len(bgLines) < termH {
		bgLines = append(bgLines, "")
	}
	if len(bgLines) > termH {
		bgLines = bgLines[:termH]
	}

	topRow := rect.y
	leftCol := rect.x
	rightCol := leftCol + rect.w

	out := make([]string, termH)
	for y := range termH {
		plainBg := ansi.Strip(bgLines[y])
		if w := lipgloss.Width(plainBg); w < termW {
			plainBg += strings.Repeat(" ", termW-w)
		}
		if y < topRow || y >= topRow+len(panelLines) {
			out[y] = th.style(th.pal.dim, ansi.Truncate(plainBg, termW, ""))
			continue
		}
		leftPart := ansi.Cut(plainBg, 0, leftCol)
		if lw := lipgloss.Width(leftPart); lw < leftCol {
			leftPart += strings.Repeat(" ", leftCol-lw)
		}
		rightPart := ""
		if rightCol < termW {
			rightPart = ansi.Cut(plainBg, rightCol, termW)
		}
		out[y] = th.style(th.pal.dim, leftPart) + panelLines[y-topRow] + th.style(th.pal.dim, rightPart)
	}
	return strings.Join(out, "\n")
}

func renderModalStandalone(panelLines []string, modalW, termW, termH int) string {
	topPad := max(0, (termH-len(panelLines))/2)
	leftPad := strings.Repeat(" ", max(0, (termW-modalW)/2))
	out := make([]string, 0, termH)
	for range topPad {
		out = append(out, "")
	}
	for _, line := range panelLines {
		out = append(out, leftPad+line)
	}
	return strings.Join(out, "\n")
}

func stylePreviewFileLine(raw string, maxW int, th tuiTheme) string {
	trimmed := strings.TrimRight(raw, " \t")
	if len(trimmed) < 3 {
		return ansi.Truncate("  "+trimmed, maxW, "…")
	}
	code := trimmed[:2]
	pathPart := strings.TrimSpace(trimmed[2:])
	var styledCode string
	switch {
	case strings.Contains(code, "U") || code == "AA" || code == "DD":
		styledCode = th.style(th.fileConflict, code)
	case code == "??":
		styledCode = th.style(th.fileUntracked, code)
	case strings.Contains(code, "D"):
		styledCode = th.style(th.fileDeleted, code)
	case strings.Contains(code, "A"):
		styledCode = th.style(th.fileAdded, code)
	default:
		styledCode = th.style(th.fileModified, code)
	}
	availPath := max(4, maxW-5)
	return fmt.Sprintf("  %s %s", styledCode, TruncatePathDisplay(pathPart, availPath))
}

func stylePreviewCommitLine(raw string, maxW int, th tuiTheme) string {
	sha, subject, ok := strings.Cut(strings.TrimSpace(raw), " ")
	if !ok {
		return th.style(th.pal.dim, ansi.Truncate("  "+raw, maxW, "…"))
	}
	availSubj := max(4, maxW-lipgloss.Width(sha)-3)
	return fmt.Sprintf("  %s %s", th.style(th.commitSHA, sha), ansi.Truncate(strings.TrimSpace(subject), availSubj, "…"))
}

func renderKeyCapPair(keyText, desc string, th tuiTheme) string {
	return th.style(th.keyCap, keyText) + " " + th.style(th.keyDesc, desc)
}
