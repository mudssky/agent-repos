package ui

import (
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/term"
	"github.com/mattn/go-isatty"

	"github.com/mudssky/agent-repos/internal/workspace"
)

const (
	defaultScanShowDelay       = 150 * time.Millisecond
	defaultScanRefreshInterval = 100 * time.Millisecond
	defaultScanTermWidth       = 80
)

// ScanProgressOptions configures transient stderr progress reporting during workspace scans.
type ScanProgressOptions struct {
	Enabled         bool
	Writer          io.Writer
	IsTTY           *bool // nil auto-detects from Writer
	Width           int   // 0 auto-detects terminal width
	ShowDelay       time.Duration
	RefreshInterval time.Duration
}

type activeScanRepo struct {
	path      string
	step      string
	startedAt time.Time
}

// ScanProgressSnapshot captures a point-in-time view of scan progress for CLI or TUI rendering.
type ScanProgressSnapshot struct {
	Discovering     bool
	Total           int
	Completed       int
	TimedOut        int
	Failed          int
	ActiveCount     int
	SlowestPath     string
	SlowestStep     string
	SlowestDuration time.Duration
	Elapsed         time.Duration
}

// ScanProgressTracker aggregates concurrent workspace.ScanEvent updates into snapshots.
type ScanProgressTracker struct {
	mu          sync.Mutex
	startedAt   time.Time
	discovering bool
	total       int
	completed   int
	timedOut    int
	failed      int
	active      map[string]activeScanRepo
}

// NewScanProgressTracker initializes a concurrency-safe scan progress tracker.
func NewScanProgressTracker() *ScanProgressTracker {
	return &ScanProgressTracker{
		startedAt:   time.Now(),
		discovering: true,
		active:      make(map[string]activeScanRepo),
	}
}

// Observe records a scan progress event from a discovery or inspection worker.
func (t *ScanProgressTracker) Observe(ev workspace.ScanEvent) {
	t.mu.Lock()
	defer t.mu.Unlock()
	switch ev.Kind {
	case workspace.ScanEventDiscovering:
		t.discovering = true
	case workspace.ScanEventDiscovered:
		t.discovering = false
		t.total = ev.Total
	case workspace.ScanEventRepoStart:
		t.discovering = false
		if ev.Total > 0 {
			t.total = ev.Total
		}
		t.active[ev.RepoPath] = activeScanRepo{
			path:      ev.RepoPath,
			step:      ev.Step,
			startedAt: time.Now(),
		}
	case workspace.ScanEventRepoStep:
		if cur, ok := t.active[ev.RepoPath]; ok {
			cur.step = ev.Step
			t.active[ev.RepoPath] = cur
		} else {
			t.active[ev.RepoPath] = activeScanRepo{
				path:      ev.RepoPath,
				step:      ev.Step,
				startedAt: time.Now(),
			}
		}
	case workspace.ScanEventRepoDone:
		delete(t.active, ev.RepoPath)
		if ev.Total > 0 {
			t.total = ev.Total
		}
		t.completed = ev.Completed
		t.timedOut = ev.TimedOut
		t.failed = ev.Failed
	}
}

// Snapshot returns a consistent summary including the slowest currently active repository.
func (t *ScanProgressTracker) Snapshot(now time.Time) ScanProgressSnapshot {
	t.mu.Lock()
	defer t.mu.Unlock()
	snap := ScanProgressSnapshot{
		Discovering: t.discovering,
		Total:       t.total,
		Completed:   t.completed,
		TimedOut:    t.timedOut,
		Failed:      t.failed,
		ActiveCount: len(t.active),
		Elapsed:     now.Sub(t.startedAt),
	}
	if len(t.active) == 0 {
		return snap
	}
	// Pick the longest-running active repository; break ties deterministically by path.
	activeList := make([]activeScanRepo, 0, len(t.active))
	for _, item := range t.active {
		activeList = append(activeList, item)
	}
	sort.Slice(activeList, func(i, j int) bool {
		if !activeList[i].startedAt.Equal(activeList[j].startedAt) {
			return activeList[i].startedAt.Before(activeList[j].startedAt)
		}
		return activeList[i].path < activeList[j].path
	})
	slowest := activeList[0]
	snap.SlowestPath = slowest.path
	snap.SlowestStep = slowest.step
	snap.SlowestDuration = max(0, now.Sub(slowest.startedAt))
	return snap
}

// FormatScanProgressLine renders a single-line human-readable progress summary for snap.
func FormatScanProgressLine(snap ScanProgressSnapshot) string {
	durText := formatScanDuration(snap.Elapsed)
	if snap.Discovering && snap.Total == 0 {
		return fmt.Sprintf("Discovering workspace… (%s)", durText)
	}
	var parts []string
	if snap.Total > 0 {
		parts = append(parts, fmt.Sprintf("Scanning [%d/%d]", snap.Completed, snap.Total))
	} else {
		parts = append(parts, "Scanning")
	}
	if snap.SlowestPath != "" {
		repoLabel := snap.SlowestPath
		if snap.SlowestStep != "" {
			repoLabel += fmt.Sprintf(" (%s, %s)", snap.SlowestStep, formatScanDuration(snap.SlowestDuration))
		} else {
			repoLabel += fmt.Sprintf(" (%s)", formatScanDuration(snap.SlowestDuration))
		}
		if snap.ActiveCount > 1 {
			repoLabel += fmt.Sprintf(" +%d", snap.ActiveCount-1)
		}
		parts = append(parts, repoLabel)
	}
	if snap.TimedOut > 0 {
		parts = append(parts, fmt.Sprintf("timeout:%d", snap.TimedOut))
	}
	return strings.Join(parts, " · ") + " (" + durText + ")"
}

// ScanProgress renders non-intrusive single-line scan progress exclusively to a TTY stderr
// and clears the line cleanly on Finish. Non-TTY writers never receive progress or ANSI bytes.
type ScanProgress struct {
	mu        sync.Mutex
	enabled   bool
	w         io.Writer
	width     int
	showDelay time.Duration
	interval  time.Duration
	tracker   *ScanProgressTracker
	drawn     bool
	stopped   bool
	stopCh    chan struct{}
	doneCh    chan struct{}
}

func detectScanTTY(w io.Writer) (bool, int) {
	f, ok := UnwrapWriter(w).(*os.File)
	if !ok {
		return false, defaultScanTermWidth
	}
	fd := f.Fd()
	if !isatty.IsTerminal(fd) && !isatty.IsCygwinTerminal(fd) {
		return false, defaultScanTermWidth
	}
	width, _, err := term.GetSize(fd)
	if err != nil || width <= 0 {
		width = defaultScanTermWidth
	}
	return true, width
}

// NewScanProgress constructs a TTY-only stderr scan progress reporter.
func NewScanProgress(opts ScanProgressOptions) *ScanProgress {
	tracker := NewScanProgressTracker()
	if !opts.Enabled || opts.Writer == nil {
		return &ScanProgress{tracker: tracker}
	}
	isTTY, detectedWidth := detectScanTTY(opts.Writer)
	if opts.IsTTY != nil {
		isTTY = *opts.IsTTY
	}
	if !isTTY {
		return &ScanProgress{tracker: tracker}
	}
	width := opts.Width
	if width <= 0 {
		width = detectedWidth
	}
	showDelay := opts.ShowDelay
	if showDelay <= 0 {
		showDelay = defaultScanShowDelay
	}
	interval := opts.RefreshInterval
	if interval <= 0 {
		interval = defaultScanRefreshInterval
	}
	p := &ScanProgress{
		enabled:   true,
		w:         opts.Writer,
		width:     width,
		showDelay: showDelay,
		interval:  interval,
		tracker:   tracker,
		stopCh:    make(chan struct{}),
		doneCh:    make(chan struct{}),
	}
	go p.runTicker()
	return p
}

// Observer returns a workspace.ScanObserver wired to this progress reporter.
func (p *ScanProgress) Observer() workspace.ScanObserver {
	if p == nil || !p.enabled {
		return nil
	}
	return func(ev workspace.ScanEvent) {
		p.tracker.Observe(ev)
		p.mu.Lock()
		if !p.stopped {
			p.renderLocked(time.Now())
		}
		p.mu.Unlock()
	}
}

// Finish stops the background ticker and clears any transient progress line from stderr.
func (p *ScanProgress) Finish() {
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

func (p *ScanProgress) runTicker() {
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
				p.renderLocked(now)
			}
			p.mu.Unlock()
		}
	}
}

func (p *ScanProgress) renderLocked(now time.Time) {
	snap := p.tracker.Snapshot(now)
	if snap.Elapsed < p.showDelay {
		return
	}
	line := FormatScanProgressLine(snap)
	maxWidth := p.width - 1
	if maxWidth > 10 {
		line = ansi.Truncate(line, maxWidth, "…")
	}
	_, _ = io.WriteString(p.w, "\r\x1b[2K"+line)
	p.drawn = true
}

func formatScanDuration(d time.Duration) string {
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
