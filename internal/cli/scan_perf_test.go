package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/mudssky/agent-repos/internal/config"
	"github.com/mudssky/agent-repos/internal/gitx"
	"github.com/mudssky/agent-repos/internal/i18n"
	"github.com/mudssky/agent-repos/internal/ops"
	"github.com/mudssky/agent-repos/internal/ui"
	"github.com/mudssky/agent-repos/internal/workspace"
)

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// setupSlowGitWorkspace creates a workspace with root, apps/fast, and apps/slow, plus a
// controllable fake `git` wrapper prepended to PATH that spawns a tracked grandchild sleep
// process when `git status` runs inside apps/slow.
func setupSlowGitWorkspace(t *testing.T, slowSleepSeconds int) (root, childPIDFile string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("shell-based slow git wrapper test runs on Unix")
	}
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatalf("locate git: %v", err)
	}
	base := setupIsolated(t)
	remotes := filepath.Join(base, "remotes")
	if err := os.MkdirAll(remotes, 0o750); err != nil {
		t.Fatal(err)
	}
	fastRemote := seed(t, remotes, "fast")
	slowRemote := seed(t, remotes, "slow")

	root = seed(t, base, "ws")
	manifestYAML := fmt.Sprintf(`version: 1
defaults:
  remote: local
  branch: main
remotes:
  local: %s
repos:
  apps/fast:
    url: %s
  apps/slow:
    url: %s
`, remotes, fastRemote, slowRemote)
	write(t, root, "agent-repos.yaml", manifestYAML)
	mustGit(t, root, "add", "agent-repos.yaml")
	mustGit(t, root, "commit", "-qm", "add manifest")
	run(t, root, "init")
	mustGit(t, root, "add", ".gitignore")
	mustGit(t, root, "commit", "-qm", "ignore clones")

	// Make apps/fast dirty so we can confirm healthy repos still report accurate status.
	write(t, filepath.Join(root, "apps", "fast"), "dirty.txt", "changed\n")

	binDir := filepath.Join(base, "fakebin")
	if err := os.MkdirAll(binDir, 0o750); err != nil {
		t.Fatal(err)
	}
	childPIDFile = filepath.Join(base, "slow-grandchild.pid")
	slowAbs := filepath.Join(root, "apps", "slow")
	wrapper := fmt.Sprintf(`#!/bin/sh
if [ "$PWD" = %q ]; then
  for arg in "$@"; do
    if [ "$arg" = "status" ]; then
      sleep %d &
      echo "$!" > %q
      wait
      exit 0
    fi
  done
fi
exec %q "$@"
`, slowAbs, slowSleepSeconds, childPIDFile, realGit)
	wrapperPath := filepath.Join(binDir, "git")
	if err := os.WriteFile(wrapperPath, []byte(wrapper), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return root, childPIDFile
}

func waitForPIDGone(t *testing.T, pidFile string, maxWait time.Duration) {
	t.Helper()
	data, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatalf("expected slow grandchild pid file %s to exist: %v", pidFile, err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil || pid <= 0 {
		t.Fatalf("invalid pid in %s: %q", pidFile, string(data))
	}
	deadline := time.Now().Add(maxWait)
	for time.Now().Before(deadline) {
		err := syscall.Kill(pid, 0)
		if errors.Is(err, syscall.ESRCH) {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("grandchild process %d is still alive after cancellation/timeout", pid)
}

func TestSlowRepoProgressTimeoutAndProcessReclaim(t *testing.T) {
	root, pidFile := setupSlowGitWorkspace(t, 15)

	var progBuf syncBuffer
	isTTY := true
	prog := ui.NewScanProgress(ui.ScanProgressOptions{
		Enabled:         true,
		Writer:          &progBuf,
		IsTTY:           &isTTY,
		Width:           100,
		ShowDelay:       20 * time.Millisecond,
		RefreshInterval: 30 * time.Millisecond,
	})
	defer prog.Finish()

	var eventsMu sync.Mutex
	var sawDiscover, sawFastDone, sawSlowStepBeforeEnd bool
	obs := func(ev workspace.ScanEvent) {
		prog.Observer()(ev)
		eventsMu.Lock()
		defer eventsMu.Unlock()
		switch ev.Kind {
		case workspace.ScanEventDiscovered:
			sawDiscover = ev.Total == 3
		case workspace.ScanEventRepoStep:
			if ev.RepoPath == "apps/slow" && ev.Step == "status" {
				sawSlowStepBeforeEnd = true
			}
		case workspace.ScanEventRepoDone:
			if ev.RepoPath == "apps/fast" && ev.Err == nil {
				sawFastDone = true
			}
		default:
		}
	}

	started := time.Now()
	w, err := workspace.DiscoverWithConfig(context.Background(), root, workspace.DiscoverConfig{
		Concurrency: 4,
		Timeout:     450 * time.Millisecond,
		Observer:    obs,
	})
	prog.Finish()
	elapsed := time.Since(started)
	if err != nil {
		t.Fatalf("DiscoverWithConfig should record per-repo timeout without aborting other repos: %v", err)
	}
	if elapsed > 3*time.Second {
		t.Fatalf("scan took too long (%s), per-repo timeout did not fire promptly", elapsed)
	}

	if !sawDiscover || !sawFastDone || !sawSlowStepBeforeEnd {
		t.Fatalf("missing expected progress events: discover=%v fastDone=%v slowStep=%v", sawDiscover, sawFastDone, sawSlowStepBeforeEnd)
	}
	rendered := progBuf.String()
	if !strings.Contains(rendered, "Scanning [") || !strings.Contains(rendered, "apps/slow") || !strings.Contains(rendered, "status") {
		t.Fatalf("expected TTY progress output to report count, slow repo, and step, got:\n%q", rendered)
	}
	if !strings.HasSuffix(rendered, "\r\x1b[2K") {
		t.Fatalf("expected Finish() to clear the transient progress line, tail=%q", rendered[max(0, len(rendered)-16):])
	}

	// Verify healthy repos completed and slow repo is explicitly marked timed_out (never clean).
	byPath := map[string]workspace.Repository{}
	for _, r := range w.Repos {
		byPath[r.Path] = r
	}
	if byPath["apps/fast"].Changes != 1 || byPath["apps/fast"].HasInspectProblem() {
		t.Fatalf("expected apps/fast to finish normally with 1 change, got %+v", byPath["apps/fast"])
	}
	slow := byPath["apps/slow"]
	if !slow.IsTimedOut() || !slow.HasInspectProblem() || slow.InspectStep != "status" {
		t.Fatalf("expected apps/slow to be marked timed_out at status, got %+v", slow)
	}
	if slow.Blocker() == "" {
		t.Fatalf("timed out repo must report a non-empty Blocker()")
	}
	cleanRepos, err := w.SelectAndFilter(context.Background(), nil, workspace.Filter{Clean: true}, 2)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range cleanRepos {
		if r.Path == "apps/slow" {
			t.Fatalf("timed out repo must never match --clean filter")
		}
	}

	waitForPIDGone(t, pidFile, 2*time.Second)
}

func TestCancelSignalAbortsScanAndReclaimsGrandchild(t *testing.T) {
	root, pidFile := setupSlowGitWorkspace(t, 20)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		// Wait until slow wrapper writes the grandchild PID, then simulate Ctrl+C cancellation.
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			if b, err := os.ReadFile(pidFile); err == nil && strings.TrimSpace(string(b)) != "" {
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
		cancel()
	}()

	started := time.Now()
	_, err := workspace.DiscoverWithConfig(ctx, root, workspace.DiscoverConfig{
		Concurrency: 4,
		Timeout:     10 * time.Second,
	})
	elapsed := time.Since(started)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled on interrupt, got %v", err)
	}
	if elapsed > 4*time.Second {
		t.Fatalf("cancelled scan took too long (%s)", elapsed)
	}
	waitForPIDGone(t, pidFile, 2*time.Second)
}

func TestCLISlowRepoOutputsExitCodesIsolationAndGuards(t *testing.T) {
	root, pidFile := setupSlowGitWorkspace(t, 15)

	// 1. Targeted status on apps/fast skips apps/slow completely and exits 0.
	fastOut := run(t, root, "status", "--scan-timeout", "400ms", "apps/fast")
	if !strings.Contains(fastOut, "apps/fast") || strings.Contains(fastOut, "apps/slow") {
		t.Fatalf("targeted status should only inspect apps/fast, got:\n%s", fastOut)
	}
	if _, err := os.Stat(pidFile); err == nil {
		t.Fatalf("targeted status on apps/fast should not have invoked git status in apps/slow")
	}

	// 2. Root overview (--plain) surfaces healthy + timed-out repos, emits no ANSI/progress, and exits non-zero.
	c := NewCommand()
	c.SetArgs([]string{"-C", root, "--plain", "--scan-timeout", "400ms"})
	var stdout, stderr bytes.Buffer
	c.SetOut(&stdout)
	c.SetErr(&stderr)
	err := c.Execute()
	if err == nil {
		t.Fatalf("expected non-zero error when a repo times out during overview")
	}
	if strings.Contains(stdout.String(), "\x1b") || strings.Contains(stderr.String(), "\x1b") {
		t.Fatalf("--plain output must not contain ANSI control sequences: stdout=%q stderr=%q", stdout.String(), stderr.String())
	}
	if !strings.Contains(stdout.String(), "apps/fast") || !strings.Contains(stdout.String(), "apps/slow") || !strings.Contains(stdout.String(), "timed out") {
		t.Fatalf("expected overview to display both apps/fast and timed out apps/slow, got:\n%s", stdout.String())
	}
	waitForPIDGone(t, pidFile, 2*time.Second)

	// 3. status --json writes valid JSON with inspectStatus="timed_out" and zero ANSI escapes, returning ReportedError.
	cj := NewCommand()
	cj.SetArgs([]string{"-C", root, "status", "--json", "--scan-timeout", "400ms"})
	var jOut, jErr bytes.Buffer
	cj.SetOut(&jOut)
	cj.SetErr(&jErr)
	err = cj.Execute()
	if err == nil || !workspace.IsReportedError(err) {
		t.Fatalf("expected ReportedError for status --json with timeout, got %v", err)
	}
	if strings.Contains(jOut.String(), "\x1b") || strings.Contains(jErr.String(), "\x1b") || jErr.Len() != 0 {
		t.Fatalf("--json must not emit ANSI escapes or progress to stderr: err=%q", jErr.String())
	}
	var repos []workspace.Repository
	if uerr := json.Unmarshal(jOut.Bytes(), &repos); uerr != nil {
		t.Fatalf("status --json output is not valid JSON: %v\n%s", uerr, jOut.String())
	}
	foundSlow := false
	for _, r := range repos {
		if r.Path == "apps/slow" {
			foundSlow = true
			if r.InspectStatus != workspace.InspectStatusTimedOut {
				t.Fatalf("expected apps/slow inspectStatus=timed_out in JSON, got %+v", r)
			}
		}
	}
	if !foundSlow {
		t.Fatalf("expected apps/slow in JSON output")
	}

	// 4. Write/plan/exec commands must refuse to proceed when timed-out repos are in scope.
	for _, cmdArgs := range [][]string{
		{"plan", "--scan-timeout", "400ms"},
		{"sync", "--dry-run", "--scan-timeout", "400ms"},
		{"commit", "--dry-run", "--scan-timeout", "400ms"},
		{"exec", "--scan-timeout", "400ms", "--", "true"},
	} {
		out, cerr := runWithErr(root, cmdArgs...)
		if cerr == nil {
			t.Fatalf("expected %v to block on timed-out repo, got success:\n%s", cmdArgs, out)
		}
		if !strings.Contains(cerr.Error(), "incomplete scan") {
			t.Fatalf("expected incomplete scan error for %v, got %v", cmdArgs, cerr)
		}
	}
}

func TestScanTimeoutConfigPrecedenceAndSharedManifestGuard(t *testing.T) {
	base := setup(t)
	root := seed(t, base, "ws")

	// Default is 15s.
	res, err := config.Resolve(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.ScanTimeout != config.DefaultScanTimeout {
		t.Fatalf("expected default scan.timeout %s, got %s", config.DefaultScanTimeout, res.ScanTimeout)
	}

	// Local config overrides default.
	run(t, root, "config", "set", "scan.timeout", "7s")
	res, err = config.Resolve(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.ScanTimeout != 7*time.Second {
		t.Fatalf("expected local scan.timeout 7s, got %s", res.ScanTimeout)
	}

	// Env overrides local config (including 0 to disable).
	t.Setenv(config.EnvScanTimeout, "0")
	res, err = config.Resolve(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.ScanTimeout != 0 {
		t.Fatalf("expected env scan.timeout 0, got %s", res.ScanTimeout)
	}

	// Flag overrides env.
	effective, err := resolveEffectiveScanTimeout(root, 3*time.Second, true)
	if err != nil {
		t.Fatal(err)
	}
	if effective != 3*time.Second {
		t.Fatalf("expected flag scan.timeout 3s, got %s", effective)
	}

	// Invalid env fails fast.
	t.Setenv(config.EnvScanTimeout, "-5s")
	if _, err := resolveEffectiveScanTimeout(root, 0, false); err == nil {
		t.Fatalf("expected negative AGENT_REPOS_SCAN_TIMEOUT to fail")
	}
	t.Setenv(config.EnvScanTimeout, "")

	// Shared agent-repos.yaml must reject scan.timeout.
	write(t, root, "agent-repos.yaml", "version: 1\nscan:\n  timeout: 5s\n")
	if _, err := workspace.Discover(root, false); err == nil {
		t.Fatalf("expected shared agent-repos.yaml with scan.timeout to be rejected")
	}
}

func TestScanConcurrencyPrecedenceSharedGuardAndDoctorUntrackedCache(t *testing.T) {
	base := setupIsolated(t)
	root := seed(t, base, "ws")

	// 1. Default scan.concurrency resolves to gitx.DefaultLocalConcurrency().
	res, err := config.Resolve(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.ScanConcurrency != gitx.DefaultLocalConcurrency() {
		t.Fatalf("expected default scan.concurrency %d, got %d", gitx.DefaultLocalConcurrency(), res.ScanConcurrency)
	}

	// 2. Global < local < env < -j flag precedence.
	run(t, root, "config", "--global", "set", "scan.concurrency", "3")
	res, err = config.Resolve(root, nil)
	if err != nil || res.ScanConcurrency != 3 {
		t.Fatalf("expected global scan.concurrency=3, got %d (err=%v)", res.ScanConcurrency, err)
	}

	run(t, root, "config", "set", "scan.concurrency", "2")
	res, err = config.Resolve(root, nil)
	if err != nil || res.ScanConcurrency != 2 {
		t.Fatalf("expected local scan.concurrency=2, got %d (err=%v)", res.ScanConcurrency, err)
	}

	t.Setenv(config.EnvScanConcurrency, "4")
	st, err := resolveEffectiveScanSettings(root, 0, false, 0, false)
	if err != nil || st.concurrency != 4 {
		t.Fatalf("expected env scan.concurrency=4, got %d (err=%v)", st.concurrency, err)
	}

	st, err = resolveEffectiveScanSettings(root, 0, false, 5, true)
	if err != nil || st.concurrency != 5 {
		t.Fatalf("expected flag scan.concurrency=5, got %d (err=%v)", st.concurrency, err)
	}

	explain := run(t, root, "config", "explain", "scan.concurrency", "-j", "5", "--json")
	if !strings.Contains(explain, `"source":"flag"`) || !strings.Contains(explain, `"value":"5"`) {
		t.Fatalf("expected config explain to include -j flag layer for scan.concurrency, got:\n%s", explain)
	}

	t.Setenv(config.EnvScanConcurrency, "99")
	if _, err := resolveEffectiveScanSettings(root, 0, false, 0, false); err == nil {
		t.Fatalf("expected out-of-range AGENT_REPOS_SCAN_CONCURRENCY=99 to fail")
	}
	t.Setenv(config.EnvScanConcurrency, "")

	// 3. Doctor large-repo untrackedCache advisory (read-only, threshold-based, clears once enabled).
	checks := ops.InspectLargeRepoUntrackedCache(context.Background(), []workspace.Repository{
		{Path: ".", Dir: root, Kind: "root"},
	}, 1)
	if len(checks) != 1 || checks[0].Category != "scan" || checks[0].Status != "warn" || !strings.Contains(checks[0].Hint, "core.untrackedCache true") {
		t.Fatalf("expected untrackedCache warning for repo over threshold, got %+v", checks)
	}
	mustGit(t, root, "config", "--local", "core.untrackedCache", "true")
	checksAfter := ops.InspectLargeRepoUntrackedCache(context.Background(), []workspace.Repository{
		{Path: ".", Dir: root, Kind: "root"},
	}, 1)
	if len(checksAfter) != 0 {
		t.Fatalf("expected untrackedCache warning to disappear once enabled, got %+v", checksAfter)
	}

	// 4. Shared agent-repos.yaml must reject scan.concurrency.
	write(t, root, "agent-repos.yaml", "version: 1\nscan:\n  concurrency: 2\n")
	if _, err := workspace.Discover(root, false); err == nil {
		t.Fatalf("expected shared agent-repos.yaml with scan.concurrency to be rejected")
	}
}

func TestDashboardAsyncScanCancelAndPartialReadOnlyLock(t *testing.T) {
	t.Parallel()
	l := i18n.Resolve("en")
	partialW := &workspace.Workspace{
		Repos: []workspace.Repository{
			{Path: ".", Kind: "root", Branch: "main", Changes: 1, Staged: true, StagedFiles: []string{"a.txt"}},
			{
				Path:              "apps/slow",
				Kind:              "clone",
				InspectStatus:     workspace.InspectStatusTimedOut,
				InspectStep:       "status",
				InspectError:      "scan timed out at status after 15s",
				InspectDurationMs: 15000,
			},
		},
	}

	// Options must lock out write/sync/commit/push actions when partial scan results exist.
	choices := workspace.Options(l, partialW.Repos)
	for _, ch := range choices {
		if ch.Action != "details" && ch.Action != "quit" {
			t.Fatalf("expected only read-only actions on partial scan, found %q", ch.Action)
		}
	}

	// Dashboard main view renders the partial scan banner.
	m := &ui.Dashboard{
		Root:    "/tmp/ws",
		L:       l,
		W:       partialW,
		Choices: choices,
		Prefs:   map[string]string{"ui.style": "dashboard", "ui.theme": "mono", "ui.icons": "ascii", "ui.columns": "auto"},
		Width:   100,
		Height:  24,
	}
	view := m.View()
	if !strings.Contains(view, "Partial scan") || !strings.Contains(view, "Write actions locked") {
		t.Fatalf("expected partial scan warning banner in dashboard view, got:\n%s", view)
	}

	// Scan page renders live progress and cancels cleanly on Esc.
	tracker := ui.NewScanProgressTracker()
	tracker.Observe(workspace.ScanEvent{Kind: workspace.ScanEventDiscovered, Total: 4})
	tracker.Observe(workspace.ScanEvent{Kind: workspace.ScanEventRepoStart, RepoPath: "apps/slow", Step: "status", Total: 4})
	scanModel := &ui.Dashboard{
		Root:   "/tmp/ws",
		L:      l,
		Page:   "scan",
		Prefs:  map[string]string{"ui.style": "dashboard", "ui.theme": "mono"},
		Width:  100,
		Height: 24,
	}
	line := ui.FormatScanProgressLine(tracker.Snapshot(time.Now().Add(500 * time.Millisecond)))
	if !strings.Contains(line, "Scanning [0/4]") || !strings.Contains(line, "apps/slow") || !strings.Contains(line, "status") {
		t.Fatalf("unexpected formatted scan progress line: %q", line)
	}
	updated, cmd := scanModel.Update(tea.KeyMsg{Type: tea.KeyEsc})
	dm := updated.(*ui.Dashboard)
	if !errors.Is(dm.Err, context.Canceled) {
		t.Fatalf("expected Esc on scan page to set context.Canceled, got %v", dm.Err)
	}
	if cmd == nil {
		t.Fatalf("expected Esc on scan page to return tea.Quit cmd")
	}
}
