package ui

import (
	"fmt"
	"io"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/charmbracelet/bubbles/progress"
	"github.com/charmbracelet/x/ansi"

	"github.com/mudssky/agent-repos/internal/i18n"
	"github.com/mudssky/agent-repos/internal/workspace"
)

const (
	// ProgressModeStream shows a transient bottom progress bar plus live streamed highlight lines (default).
	ProgressModeStream = "stream"
	// ProgressModeBar shows only a transient single-line bottom progress bar on TTYs.
	ProgressModeBar = "bar"
	// ProgressModeLog emits plain line-by-line progress events without cursor overwrite.
	ProgressModeLog = "log"
	// ProgressModeOff disables batch progress reporting.
	ProgressModeOff = "off"

	defaultBatchShowDelay       = 80 * time.Millisecond
	defaultBatchRefreshInterval = 100 * time.Millisecond
	batchProgressBarWidth       = 14
)

// ValidateProgressMode normalizes and validates a progress mode ("", stream, bar, log, or off).
func ValidateProgressMode(raw string) (string, error) {
	v := strings.ToLower(strings.TrimSpace(raw))
	switch v {
	case "", ProgressModeStream:
		return ProgressModeStream, nil
	case ProgressModeBar, ProgressModeLog, ProgressModeOff:
		return v, nil
	default:
		return "", fmt.Errorf("--progress: invalid mode %q (expected stream, bar, log, or off)", raw)
	}
}

// BatchProgressOptions configures streaming progress for multi-repo CLI commands.
// Mode controls presentation:
//   - "stream" (default): on TTYs, transient bottom progress bar + live streamed highlight lines
//   - "bar": on TTYs, transient bottom progress bar only (no scrolled highlight lines)
//   - "log": plain line-by-line progress output without ANSI cursor overwrite (works on non-TTY too)
//   - "off": disabled
type BatchProgressOptions struct {
	Enabled         bool
	Mode            string
	Language        i18n.Language
	Writer          io.Writer
	IsTTY           *bool // nil auto-detects from Writer
	Width           int   // 0 auto-detects terminal width
	ShowDelay       time.Duration
	RefreshInterval time.Duration
}

type activeBatchItem struct {
	path      string
	startedAt time.Time
}

// BatchProgress renders streaming progress (hybrid stream, bar-only, or line-by-line log)
// to stderr while keeping pipes, JSON output, and non-TTY tests clean by default.
type BatchProgress struct {
	mu        sync.Mutex
	enabled   bool
	mode      string
	isTTY     bool
	lang      i18n.Language
	w         io.Writer
	width     int
	showDelay time.Duration
	interval  time.Duration
	bar       progress.Model

	startedAt     time.Time
	phase         string
	total         int
	completed     int
	streamedCount int
	active        map[string]activeBatchItem

	drawn   bool
	stopped bool
	stopCh  chan struct{}
	doneCh  chan struct{}
}

// NewBatchProgress constructs a progress reporter honoring opts.Mode and TTY detection.
func NewBatchProgress(opts BatchProgressOptions) *BatchProgress {
	mode, err := ValidateProgressMode(opts.Mode)
	if err != nil {
		mode = ProgressModeStream
	}
	if !opts.Enabled || opts.Writer == nil || mode == ProgressModeOff {
		return &BatchProgress{mode: ProgressModeOff}
	}
	isTTY, detectedWidth := detectScanTTY(opts.Writer)
	if opts.IsTTY != nil {
		isTTY = *opts.IsTTY
	}
	// stream and bar modes require an interactive TTY so pipes and tests receive zero ANSI noise;
	// explicit log mode emits plain text lines even on non-TTY writers.
	if !isTTY && mode != ProgressModeLog {
		return &BatchProgress{mode: mode}
	}
	width := opts.Width
	if width <= 0 {
		width = detectedWidth
	}
	showDelay := opts.ShowDelay
	if showDelay <= 0 {
		showDelay = defaultBatchShowDelay
	}
	interval := opts.RefreshInterval
	if interval <= 0 {
		interval = defaultBatchRefreshInterval
	}
	lang := opts.Language
	if lang == "" {
		lang = i18n.Language("en")
	}
	p := &BatchProgress{
		enabled:   true,
		mode:      mode,
		isTTY:     isTTY,
		lang:      lang,
		w:         opts.Writer,
		width:     width,
		showDelay: showDelay,
		interval:  interval,
		bar: progress.New(
			progress.WithDefaultGradient(),
			progress.WithoutPercentage(),
			progress.WithWidth(batchProgressBarWidth),
		),
		startedAt: time.Now(),
		active:    make(map[string]activeBatchItem),
	}
	if mode != ProgressModeLog {
		p.stopCh = make(chan struct{})
		p.doneCh = make(chan struct{})
		go p.runTicker()
	}
	return p
}

// Enabled reports whether this progress reporter is actively rendering on a TTY.
func (p *BatchProgress) Enabled() bool {
	return p != nil && p.enabled
}

// StreamedCount returns how many highlighted item lines were already streamed during execution.
func (p *BatchProgress) StreamedCount() int {
	if p == nil || !p.enabled {
		return 0
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.streamedCount
}

// Observer returns a concurrency-safe workspace.BatchObserver wired to this reporter.
func (p *BatchProgress) Observer() workspace.BatchObserver {
	if p == nil || !p.enabled {
		return nil
	}
	return p.Observe
}

// Observe processes a single batch lifecycle event, streaming notable completions above
// the transient progress line and refreshing the bottom status bar.
func (p *BatchProgress) Observe(ev workspace.BatchEvent) {
	if p == nil || !p.enabled {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.stopped {
		return
	}
	now := time.Now()
	switch ev.Kind {
	case workspace.BatchEventPhase:
		p.phase = ev.Phase
		p.total = ev.Total
		p.completed = 0
		clear(p.active)
		if p.mode != ProgressModeLog {
			p.renderBarLocked(now, true)
		}
	case workspace.BatchEventItemStart:
		if ev.Phase != "" && ev.Phase != p.phase {
			p.phase = ev.Phase
		}
		if ev.Total > 0 {
			p.total = ev.Total
		}
		if ev.RepoPath != "" {
			p.active[ev.RepoPath] = activeBatchItem{path: ev.RepoPath, startedAt: now}
		}
		if p.mode != ProgressModeLog {
			p.renderBarLocked(now, false)
		}
	case workspace.BatchEventItemDone:
		if ev.RepoPath != "" {
			delete(p.active, ev.RepoPath)
		}
		p.completed++
		if ev.Total > 0 {
			p.total = ev.Total
		}
		switch p.mode {
		case ProgressModeLog:
			p.writeLogLineLocked(ev)
			if ev.Highlight {
				p.streamedCount++
			}
		case ProgressModeStream:
			if ev.Highlight {
				p.writeStreamLineLocked(ev)
				p.streamedCount++
			}
			p.renderBarLocked(now, false)
		default:
			p.renderBarLocked(now, false)
		}
	}
}

// Finish stops the background ticker and cleanly erases any transient progress line.
func (p *BatchProgress) Finish() {
	if p == nil || !p.enabled {
		return
	}
	p.mu.Lock()
	if p.stopped {
		p.mu.Unlock()
		return
	}
	p.stopped = true
	stopCh := p.stopCh
	doneCh := p.doneCh
	p.mu.Unlock()

	if stopCh != nil {
		close(stopCh)
		<-doneCh
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	if p.drawn {
		_, _ = io.WriteString(p.w, "\r\x1b[2K")
		p.drawn = false
	}
}

func (p *BatchProgress) runTicker() {
	defer close(p.doneCh)
	ticker := time.NewTicker(p.interval)
	defer ticker.Stop()
	for {
		select {
		case <-p.stopCh:
			return
		case now := <-ticker.C:
			p.mu.Lock()
			if !p.stopped {
				p.renderBarLocked(now, false)
			}
			p.mu.Unlock()
		}
	}
}

func (p *BatchProgress) writeLogLineLocked(ev workspace.BatchEvent) {
	phaseLabel := p.localizedPhaseLabel(ev.Phase)
	prefix := ""
	if p.total > 0 {
		prefix = fmt.Sprintf("[%d/%d] ", p.completed, p.total)
	}
	dur := ""
	if ev.Duration > 0 {
		dur = " (" + formatScanDuration(ev.Duration) + ")"
	}
	detail := ev.Status
	if ev.Detail != "" {
		if ev.Status == "failed" {
			detail = ev.Status + ": " + ev.Detail
		} else {
			detail = ev.Detail
		}
	}
	_, _ = fmt.Fprintf(p.w, "%s%s %s · %s%s\n", prefix, phaseLabel, ev.RepoPath, detail, dur)
}

func (p *BatchProgress) writeStreamLineLocked(ev workspace.BatchEvent) {
	if p.drawn {
		_, _ = io.WriteString(p.w, "\r\x1b[2K")
		p.drawn = false
	}
	line := FormatBatchStreamLine(ev)
	maxWidth := p.width - 1
	if maxWidth > 10 {
		line = ansi.Truncate(line, maxWidth, "…")
	}
	_, _ = io.WriteString(p.w, line+"\n")
}

func (p *BatchProgress) renderBarLocked(now time.Time, force bool) {
	elapsed := now.Sub(p.startedAt)
	if !force && elapsed < p.showDelay {
		return
	}
	if p.phase == "" && len(p.active) == 0 && p.total == 0 {
		return
	}
	line := p.formatBarLineLocked(elapsed)
	maxWidth := p.width - 1
	if maxWidth > 10 {
		line = ansi.Truncate(line, maxWidth, "…")
	}
	_, _ = io.WriteString(p.w, "\r\x1b[2K"+line)
	p.drawn = true
}

func (p *BatchProgress) formatBarLineLocked(elapsed time.Duration) string {
	phaseLabel := p.localizedPhaseLabel(p.phase)
	durText := formatScanDuration(elapsed)

	var parts []string
	if p.total >= 2 {
		ratio := min(1.0, float64(p.completed)/float64(p.total))
		parts = append(parts, p.bar.ViewAs(ratio), fmt.Sprintf("%d/%d", p.completed, p.total))
	} else if p.total == 1 {
		parts = append(parts, fmt.Sprintf("%d/1", p.completed))
	}

	activeSummary := formatBatchActiveSummary(p.active)
	if activeSummary != "" {
		parts = append(parts, phaseLabel+" "+activeSummary)
	} else if phaseLabel != "" {
		parts = append(parts, phaseLabel)
	}

	return "  " + strings.Join(parts, " · ") + " (" + durText + ")"
}

func (p *BatchProgress) localizedPhaseLabel(phase string) string {
	switch phase {
	case workspace.PhaseFetch:
		return p.lang.T("progress.phase.fetch")
	case workspace.PhaseFastForward:
		return p.lang.T("progress.phase.fast_forward")
	case workspace.PhasePush:
		return p.lang.T("progress.phase.push")
	case workspace.PhaseCommit:
		return p.lang.T("progress.phase.commit")
	case workspace.PhaseInit:
		return p.lang.T("progress.phase.init")
	case workspace.PhaseHooks:
		return p.lang.T("progress.phase.hooks")
	case workspace.PhaseRefresh:
		return p.lang.T("progress.phase.refresh")
	default:
		return phase
	}
}

func formatBatchActiveSummary(active map[string]activeBatchItem) string {
	if len(active) == 0 {
		return ""
	}
	list := make([]activeBatchItem, 0, len(active))
	for _, item := range active {
		list = append(list, item)
	}
	sort.Slice(list, func(i, j int) bool {
		if !list[i].startedAt.Equal(list[j].startedAt) {
			return list[i].startedAt.Before(list[j].startedAt)
		}
		return list[i].path < list[j].path
	})
	switch len(list) {
	case 1:
		return list[0].path
	case 2:
		return fmt.Sprintf("(2): %s, %s", list[0].path, list[1].path)
	default:
		return fmt.Sprintf("(%d): %s, %s +%d", len(list), list[0].path, list[1].path, len(list)-2)
	}
}

// FormatBatchStreamLine renders a single persistent highlight line for a completed batch item.
func FormatBatchStreamLine(ev workspace.BatchEvent) string {
	mark := "•"
	switch ev.Status {
	case "succeeded":
		mark = "✓"
	case "failed":
		mark = "✗"
	case "blocked":
		mark = "!"
	case "skipped":
		mark = "-"
	}
	op := ev.Operation
	if op == "" {
		op = ev.Phase
	}
	detail := ev.Status
	if ev.Detail != "" {
		if ev.Status == "failed" {
			detail = ev.Status + ": " + ev.Detail
		} else {
			detail = ev.Detail
		}
	}
	dur := ""
	if ev.Duration > 0 {
		dur = " (" + formatScanDuration(ev.Duration) + ")"
	}
	return fmt.Sprintf("  %s %-20s %-12s %s%s", mark, ev.RepoPath, op, detail, dur)
}
