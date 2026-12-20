package ops

import (
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/charmbracelet/bubbles/progress"
	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/term"
	"github.com/mattn/go-isatty"

	"github.com/mudssky/agent-repos/internal/runstate"
)

const (
	defaultProgressShowDelay       = 300 * time.Millisecond
	defaultProgressBarDelay        = 1500 * time.Millisecond
	defaultProgressRefreshInterval = 120 * time.Millisecond
	defaultProgressTermWidth       = 80
	progressBarWidth               = 16
)

// ProgressOptions configures stderr progress reporting for multi-repo exec/run.
type ProgressOptions struct {
	Enabled         bool
	Writer          io.Writer
	Total           int
	CommandLabel    string
	IsTTY           *bool // nil auto-detects from Writer
	Width           int   // 0 auto-detects terminal width
	ShowDelay       time.Duration
	BarDelay        time.Duration
	RefreshInterval time.Duration
}

type activeRepo struct {
	path      string
	startedAt time.Time
}

// execProgress renders non-intrusive progress exclusively to stderr.
// On TTY terminals it uses a two-stage grace delay (300ms for active repo status,
// 1.5s+ for a bubbles/progress bar on multi-repo runs) and clears the line on Finish.
// On non-TTY writers (CI/pipes/Agent) it emits plain-text start/finish event lines
// with zero ANSI overwrite escapes.
type execProgress struct {
	mu       sync.Mutex
	enabled  bool
	isTTY    bool
	w        io.Writer
	width    int
	total    int
	cmdLabel string

	showDelay time.Duration
	barDelay  time.Duration
	interval  time.Duration
	startedAt time.Time

	bar       progress.Model
	started   int
	completed int
	succeeded int
	failed    int
	active    map[string]activeRepo
	drawn     bool
	stopped   bool
	stopCh    chan struct{}
	doneCh    chan struct{}
}

func detectWriterTTY(w io.Writer) (bool, int) {
	for {
		u, ok := w.(interface{ Unwrap() io.Writer })
		if !ok {
			break
		}
		next := u.Unwrap()
		if next == nil || next == w {
			break
		}
		w = next
	}
	f, ok := w.(*os.File)
	if !ok {
		return false, defaultProgressTermWidth
	}
	fd := f.Fd()
	if !isatty.IsTerminal(fd) && !isatty.IsCygwinTerminal(fd) {
		return false, defaultProgressTermWidth
	}
	width, _, err := term.GetSize(fd)
	if err != nil || width <= 0 {
		width = defaultProgressTermWidth
	}
	return true, width
}

func newExecProgress(opts ProgressOptions) *execProgress {
	if !opts.Enabled || opts.Writer == nil || opts.Total <= 0 {
		return &execProgress{}
	}
	isTTY, detectedWidth := detectWriterTTY(opts.Writer)
	if opts.IsTTY != nil {
		isTTY = *opts.IsTTY
	}
	width := opts.Width
	if width <= 0 {
		width = detectedWidth
	}
	showDelay := opts.ShowDelay
	if showDelay <= 0 {
		showDelay = defaultProgressShowDelay
	}
	barDelay := opts.BarDelay
	if barDelay <= 0 {
		barDelay = defaultProgressBarDelay
	}
	interval := opts.RefreshInterval
	if interval <= 0 {
		interval = defaultProgressRefreshInterval
	}

	p := &execProgress{
		enabled:   true,
		isTTY:     isTTY,
		w:         opts.Writer,
		width:     width,
		total:     opts.Total,
		cmdLabel:  strings.TrimSpace(opts.CommandLabel),
		showDelay: showDelay,
		barDelay:  barDelay,
		interval:  interval,
		startedAt: time.Now(),
		bar: progress.New(
			progress.WithDefaultGradient(),
			progress.WithoutPercentage(),
			progress.WithWidth(progressBarWidth),
		),
		active: make(map[string]activeRepo),
	}
	if isTTY {
		p.stopCh = make(chan struct{})
		p.doneCh = make(chan struct{})
		go p.runTicker()
	}
	return p
}

func (p *execProgress) runTicker() {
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
				p.renderTTYLocked(now)
			}
			p.mu.Unlock()
		}
	}
}

func (p *execProgress) StartRepo(repoPath string) {
	if !p.enabled {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.stopped {
		return
	}
	p.started++
	p.active[repoPath] = activeRepo{path: repoPath, startedAt: time.Now()}
	if !p.isTTY {
		if p.total >= 2 {
			if p.cmdLabel != "" {
				fmt.Fprintf(p.w, "[%d/%d] start %s · %s\n", p.started, p.total, repoPath, p.cmdLabel)
			} else {
				fmt.Fprintf(p.w, "[%d/%d] start %s\n", p.started, p.total, repoPath)
			}
		}
		return
	}
	p.renderTTYLocked(time.Now())
}

func (p *execProgress) FinishRepo(repoPath, status string, exitCode int, durationMs int64) {
	if !p.enabled {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.stopped {
		return
	}
	delete(p.active, repoPath)
	p.completed++
	if status == runstate.StatusSucceeded {
		p.succeeded++
	} else {
		p.failed++
	}
	if !p.isTTY {
		if p.total >= 2 {
			dur := formatProgressDuration(time.Duration(durationMs) * time.Millisecond)
			switch status {
			case runstate.StatusSucceeded:
				fmt.Fprintf(p.w, "[%d/%d] ok %s (%s)\n", p.completed, p.total, repoPath, dur)
			case runstate.StatusTimedOut:
				fmt.Fprintf(p.w, "[%d/%d] timed_out %s (%s)\n", p.completed, p.total, repoPath, dur)
			case runstate.StatusCanceled:
				fmt.Fprintf(p.w, "[%d/%d] canceled %s (%s)\n", p.completed, p.total, repoPath, dur)
			default:
				fmt.Fprintf(p.w, "[%d/%d] fail %s (exit %d, %s)\n", p.completed, p.total, repoPath, exitCode, dur)
			}
		}
		return
	}
	p.renderTTYLocked(time.Now())
}

func (p *execProgress) Finish() {
	if !p.enabled {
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
	if p.isTTY && p.drawn {
		_, _ = io.WriteString(p.w, "\r\x1b[2K")
		p.drawn = false
	}
}

func (p *execProgress) renderTTYLocked(now time.Time) {
	elapsed := now.Sub(p.startedAt)
	if elapsed < p.showDelay {
		return
	}
	line := p.formatTTYLineLocked(elapsed)
	maxWidth := p.width - 1
	if maxWidth > 10 {
		line = ansi.Truncate(line, maxWidth, "…")
	}
	_, _ = io.WriteString(p.w, "\r\x1b[2K"+line)
	p.drawn = true
}

func (p *execProgress) formatTTYLineLocked(elapsed time.Duration) string {
	activeNames := make([]string, 0, len(p.active))
	for name := range p.active {
		activeNames = append(activeNames, name)
	}
	sort.Strings(activeNames)

	activeSummary := formatActiveSummary(activeNames)
	durText := formatProgressDuration(elapsed)
	counter := fmt.Sprintf("[%d/%d]", p.completed, p.total)
	if p.completed == 0 && p.started > 0 {
		counter = fmt.Sprintf("[%d/%d]", p.started, p.total)
	}

	if p.total >= 2 && elapsed >= p.barDelay {
		ratio := float64(p.completed) / float64(p.total)
		barView := p.bar.ViewAs(ratio)
		parts := []string{
			barView,
			fmt.Sprintf("%d/%d", p.completed, p.total),
			fmt.Sprintf("ok:%d fail:%d", p.succeeded, p.failed),
		}
		if activeSummary != "" {
			parts = append(parts, "running "+activeSummary)
		}
		return strings.Join(parts, " · ") + " (" + durText + ")"
	}

	var b strings.Builder
	b.WriteString(counter)
	if activeSummary != "" {
		b.WriteString(" running ")
		b.WriteString(activeSummary)
	} else {
		b.WriteString(" running")
	}
	if p.cmdLabel != "" {
		b.WriteString(" · ")
		b.WriteString(p.cmdLabel)
	}
	b.WriteString(" (")
	b.WriteString(durText)
	b.WriteByte(')')
	return b.String()
}

func formatActiveSummary(names []string) string {
	switch len(names) {
	case 0:
		return ""
	case 1:
		return names[0]
	case 2:
		return fmt.Sprintf("(2): %s, %s", names[0], names[1])
	default:
		return fmt.Sprintf("(%d): %s, %s +%d", len(names), names[0], names[1], len(names)-2)
	}
}

func formatProgressDuration(d time.Duration) string {
	if d < time.Second {
		return fmt.Sprintf("%dms", d.Milliseconds())
	}
	if d < time.Minute {
		return fmt.Sprintf("%.1fs", d.Seconds())
	}
	mins := int(d / time.Minute)
	secs := int((d % time.Minute) / time.Second)
	return fmt.Sprintf("%dm%02ds", mins, secs)
}
