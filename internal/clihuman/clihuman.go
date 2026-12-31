// Synced from modules/modules/cli-human/go; edit upstream and re-sync.

// Package clihuman 提供零第三方依赖的终端人类可读格式化原语（Spec v1）。
//
// 约束：仅依赖 Go 标准库，不引用任何宿主业务类型，支持 Copy-and-Sync 整目录复制。
package clihuman

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"unicode"
)

// Align 表示终端表格列的对齐方向。
type Align int

const (
	// AlignLeft 左对齐（文本列）。
	AlignLeft Align = iota
	// AlignRight 右对齐（数值列）。
	AlignRight
)

// Column 定义表格列标题与对齐方向。
type Column struct {
	Header string
	Align  Align
}

// FormatBytes 将字节数格式化为人类易读的动态单位（B / KB / MB / GB）。
func FormatBytes(bytes uint64) string {
	const (
		kib = 1024.0
		mib = 1024.0 * 1024.0
		gib = 1024.0 * 1024.0 * 1024.0
	)
	b := float64(bytes)
	switch {
	case bytes < 1024:
		return fmt.Sprintf("%d B", bytes)
	case b < mib:
		return fmt.Sprintf("%.1f KB", b/kib)
	case b < 10.0*mib:
		return fmt.Sprintf("%.2f MB", b/mib)
	case b < gib:
		return fmt.Sprintf("%.1f MB", b/mib)
	default:
		return fmt.Sprintf("%.2f GB", b/gib)
	}
}

// FormatCount 为非负整数添加千分位逗号（如 3370 -> 3,370）。
func FormatCount(n uint64) string {
	digits := strconv.FormatUint(n, 10)
	length := len(digits)
	if length <= 3 {
		return digits
	}
	var b strings.Builder
	b.Grow(length + length/3)
	for i := range length {
		if i > 0 && (length-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteByte(digits[i])
	}
	return b.String()
}

// FormatDurationSecs 将秒数格式化为 mm:ss 或 h:mm:ss；非有限或负数返回 "-"。
func FormatDurationSecs(seconds float64) string {
	if math.IsNaN(seconds) || math.IsInf(seconds, 0) || seconds < 0 {
		return "-"
	}
	total := uint64(math.Round(seconds))
	hours := total / 3600
	mins := (total % 3600) / 60
	secs := total % 60
	if hours > 0 {
		return fmt.Sprintf("%d:%02d:%02d", hours, mins, secs)
	}
	return fmt.Sprintf("%02d:%02d", mins, secs)
}

// FormatElapsedMs 将毫秒耗时格式化为 ms / s / m s。
func FormatElapsedMs(ms uint64) string {
	switch {
	case ms < 1000:
		return fmt.Sprintf("%d ms", ms)
	case ms < 60_000:
		return fmt.Sprintf("%.1f s", float64(ms)/1000.0)
	default:
		totalSecs := ms / 1000
		mins := totalSecs / 60
		secs := totalSecs % 60
		return fmt.Sprintf("%dm %ds", mins, secs)
	}
}

// FormatPercent 计算百分比并格式化为一位小数（分母为 0 返回 0.0%）。
func FormatPercent(part, total uint64) string {
	if total == 0 {
		return "0.0%"
	}
	return fmt.Sprintf("%.1f%%", float64(part)*100.0/float64(total))
}

// FormatDimensions 格式化图片分辨率（均为正数返回 W×H，否则 "-"）。
func FormatDimensions(width, height uint32) string {
	if width == 0 || height == 0 {
		return "-"
	}
	return fmt.Sprintf("%d×%d", width, height)
}

// DisplayWidth 计算终端显示列宽（中日韩宽字符、全角标点与常见 Emoji 计为 2 列）。
func DisplayWidth(text string) int {
	w := 0
	for _, r := range text {
		w += runeDisplayWidth(r)
	}
	return w
}

func runeDisplayWidth(r rune) int {
	if unicode.IsControl(r) {
		return 0
	}
	cp := uint32(r)
	isWide := (cp >= 0x1100 && cp <= 0x115F) ||
		(cp >= 0x2E80 && cp <= 0x303E) ||
		(cp >= 0x3041 && cp <= 0x33FF) ||
		(cp >= 0x3400 && cp <= 0x4DBF) ||
		(cp >= 0x4E00 && cp <= 0x9FFF) ||
		(cp >= 0xA000 && cp <= 0xA4CF) ||
		(cp >= 0xAC00 && cp <= 0xD7AF) ||
		(cp >= 0xF900 && cp <= 0xFAFF) ||
		(cp >= 0xFE10 && cp <= 0xFE19) ||
		(cp >= 0xFE30 && cp <= 0xFE6F) ||
		(cp >= 0xFF01 && cp <= 0xFF60) ||
		(cp >= 0xFFE0 && cp <= 0xFFE6) ||
		(cp >= 0x1F300 && cp <= 0x1FAFF) ||
		(cp >= 0x20000 && cp <= 0x2FFFD)
	if isWide {
		return 2
	}
	return 1
}

// TruncateDisplay 按终端显示列宽截断过长文本并追加 "…"。
func TruncateDisplay(text string, maxWidth int) string {
	if DisplayWidth(text) <= maxWidth {
		return text
	}
	if maxWidth <= 1 {
		return "…"
	}
	var b strings.Builder
	used := 0
	limit := maxWidth - 1
	for _, r := range text {
		w := runeDisplayWidth(r)
		if used+w > limit {
			break
		}
		b.WriteRune(r)
		used += w
	}
	b.WriteRune('…')
	return b.String()
}

func padCell(text string, width int, align Align) string {
	w := DisplayWidth(text)
	if w >= width {
		return text
	}
	pad := strings.Repeat(" ", width-w)
	if align == AlignRight {
		return pad + text
	}
	return text + pad
}

func computeColumnWidths(cols []Column, rows [][]string) []int {
	widths := make([]int, len(cols))
	for i, c := range cols {
		widths[i] = DisplayWidth(c.Header)
	}
	for _, row := range rows {
		for i := range min(len(cols), len(row)) {
			if w := DisplayWidth(row[i]); w > widths[i] {
				widths[i] = w
			}
		}
	}
	return widths
}

func writeTableRow(b *strings.Builder, indent string, cols []Column, widths []int, cells []string) {
	b.WriteString(indent)
	colCount := len(cols)
	for i, c := range cols {
		if i > 0 {
			b.WriteString("  ")
		}
		cell := ""
		if i < len(cells) {
			cell = cells[i]
		}
		if i+1 == colCount && c.Align == AlignLeft {
			b.WriteString(cell)
		} else {
			b.WriteString(padCell(cell, widths[i], c.Align))
		}
	}
	b.WriteByte('\n')
}

// RenderTable 渲染支持 CJK 宽字符对齐的轻量终端表格。
func RenderTable(cols []Column, rows [][]string, indent string) string {
	widths := computeColumnWidths(cols, rows)
	headers := make([]string, len(cols))
	for i, c := range cols {
		headers[i] = c.Header
	}

	var b strings.Builder
	writeTableRow(&b, indent, cols, widths, headers)

	b.WriteString(indent)
	for i, w := range widths {
		if i > 0 {
			b.WriteString("  ")
		}
		b.WriteString(strings.Repeat("-", max(w, 2)))
	}
	b.WriteByte('\n')

	for _, row := range rows {
		writeTableRow(&b, indent, cols, widths, row)
	}
	return strings.TrimRight(b.String(), "\n")
}
