package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mudssky/agent-repos/internal/i18n"
	"github.com/mudssky/agent-repos/internal/ui"
	"github.com/mudssky/agent-repos/internal/workspace"
)

func TestBatchProgressModesAndTTYBehavior(t *testing.T) {
	t.Parallel()
	// 1. stream mode on TTY: emits persistent highlight lines + transient progress bar + clears on Finish.
	ttyTrue := true
	var streamBuf bytes.Buffer
	bp := ui.NewBatchProgress(ui.BatchProgressOptions{
		Enabled:         true,
		Mode:            ui.ProgressModeStream,
		Language:        i18n.Language("zh-CN"),
		Writer:          &streamBuf,
		IsTTY:           &ttyTrue,
		Width:           100,
		ShowDelay:       time.Millisecond,
		RefreshInterval: 50 * time.Millisecond,
	})
	obs := bp.Observer()
	obs(workspace.BatchEvent{Kind: workspace.BatchEventPhase, Phase: workspace.PhaseFetch, Total: 2})
	obs(workspace.BatchEvent{Kind: workspace.BatchEventItemStart, Phase: workspace.PhaseFetch, Total: 2, RepoPath: "apps/a"})
	obs(workspace.BatchEvent{Kind: workspace.BatchEventItemDone, Phase: workspace.PhaseFetch, Total: 2, RepoPath: "apps/a", Status: "skipped", Duration: 100 * time.Millisecond})
	obs(workspace.BatchEvent{Kind: workspace.BatchEventPhase, Phase: workspace.PhasePush, Total: 1})
	obs(workspace.BatchEvent{Kind: workspace.BatchEventItemStart, Phase: workspace.PhasePush, Total: 1, RepoPath: "apps/a"})
	obs(workspace.BatchEvent{Kind: workspace.BatchEventItemDone, Phase: workspace.PhasePush, Total: 1, RepoPath: "apps/a", Operation: "push", Status: "succeeded", Duration: 350 * time.Millisecond, Highlight: true})
	bp.Finish()

	streamOut := streamBuf.String()
	if bp.StreamedCount() != 1 {
		t.Fatalf("expected StreamedCount=1, got %d", bp.StreamedCount())
	}
	if !strings.Contains(streamOut, "正在拉取") || !strings.Contains(streamOut, "✓ apps/a") || !strings.Contains(streamOut, "push") {
		t.Fatalf("expected Chinese phase bar and streamed push line, got:\n%q", streamOut)
	}
	if !strings.HasSuffix(streamOut, "\n") && !strings.HasSuffix(streamOut, "\r\x1b[2K") {
		t.Fatalf("expected Finish to leave terminal cleanly at line start, got suffix %q", streamOut)
	}

	// 2. bar mode on TTY: draws transient bar without emitting highlight lines (StreamedCount=0)
	// and erases the transient line on Finish.
	var barBuf bytes.Buffer
	barP := ui.NewBatchProgress(ui.BatchProgressOptions{
		Enabled:   true,
		Mode:      ui.ProgressModeBar,
		Language:  i18n.Language("en"),
		Writer:    &barBuf,
		IsTTY:     &ttyTrue,
		Width:     100,
		ShowDelay: time.Millisecond,
	})
	barP.Observe(workspace.BatchEvent{Kind: workspace.BatchEventPhase, Phase: workspace.PhasePush, Total: 2})
	barP.Observe(workspace.BatchEvent{Kind: workspace.BatchEventItemStart, Phase: workspace.PhasePush, Total: 2, RepoPath: "apps/a"})
	barP.Observe(workspace.BatchEvent{Kind: workspace.BatchEventItemDone, Phase: workspace.PhasePush, Total: 2, RepoPath: "apps/a", Operation: "push", Status: "succeeded", Highlight: true})
	barP.Finish()
	if barP.StreamedCount() != 0 {
		t.Fatalf("bar mode should not count streamed lines, got %d", barP.StreamedCount())
	}
	if !strings.Contains(barBuf.String(), "Pushing") || !strings.HasSuffix(barBuf.String(), "\r\x1b[2K") {
		t.Fatalf("bar mode should draw phase label and clear line on Finish, got %q", barBuf.String())
	}

	// 3. stream mode on non-TTY: emits zero bytes (keeps pipes and tests clean).
	ttyFalse := false
	var nonTTYBuf bytes.Buffer
	nonTTY := ui.NewBatchProgress(ui.BatchProgressOptions{
		Enabled:  true,
		Mode:     ui.ProgressModeStream,
		Language: i18n.Language("en"),
		Writer:   &nonTTYBuf,
		IsTTY:    &ttyFalse,
	})
	nonTTY.Observe(workspace.BatchEvent{Kind: workspace.BatchEventPhase, Phase: workspace.PhaseFetch, Total: 1})
	nonTTY.Observe(workspace.BatchEvent{Kind: workspace.BatchEventItemDone, Phase: workspace.PhaseFetch, Total: 1, RepoPath: "apps/a", Status: "succeeded", Highlight: true})
	nonTTY.Finish()
	if nonTTYBuf.Len() != 0 {
		t.Fatalf("non-TTY stream mode must remain silent, got %q", nonTTYBuf.String())
	}

	// 4. log mode on non-TTY: emits plain line-by-line progress with zero ANSI escapes.
	var logBuf bytes.Buffer
	logP := ui.NewBatchProgress(ui.BatchProgressOptions{
		Enabled:  true,
		Mode:     ui.ProgressModeLog,
		Language: i18n.Language("zh-CN"),
		Writer:   &logBuf,
		IsTTY:    &ttyFalse,
	})
	logP.Observe(workspace.BatchEvent{Kind: workspace.BatchEventPhase, Phase: workspace.PhaseFastForward, Total: 1})
	logP.Observe(workspace.BatchEvent{Kind: workspace.BatchEventItemDone, Phase: workspace.PhaseFastForward, Total: 1, RepoPath: "apps/a", Status: "succeeded", Detail: "1111111->2222222", Duration: 250 * time.Millisecond, Highlight: true})
	logP.Finish()
	logOut := logBuf.String()
	if strings.Contains(logOut, "\x1b") {
		t.Fatalf("log mode must not emit ANSI escapes, got %q", logOut)
	}
	if !strings.Contains(logOut, "[1/1] 正在快进 apps/a · 1111111->2222222") {
		t.Fatalf("unexpected log mode output: %q", logOut)
	}

	// 5. off mode disables progress even on TTY.
	var offBuf bytes.Buffer
	offP := ui.NewBatchProgress(ui.BatchProgressOptions{
		Enabled: true,
		Mode:    ui.ProgressModeOff,
		Writer:  &offBuf,
		IsTTY:   &ttyTrue,
	})
	if offP.Enabled() || offP.Observer() != nil {
		t.Fatalf("off mode must disable progress reporter")
	}
}

func TestUIProgressConfigAndBatchCLILogStreaming(t *testing.T) {
	t.Parallel()
	base := setup(t)
	remotes := filepath.Join(base, "remotes")
	if err := os.MkdirAll(remotes, 0o750); err != nil {
		t.Fatal(err)
	}
	rootBare, _ := seedBareRemote(t, remotes, "ws")
	appBare, appSrc := seedBareRemote(t, remotes, "app")
	root := filepath.Join(base, "ws")
	mustGit(t, base, "clone", "-q", rootBare, root)
	write(t, root, "agent-repos.yaml", fmt.Sprintf(`version: 1
defaults:
  remote: local
  branch: main
remotes:
  local: %s
repos:
  apps/app: {url: %q}
`, remotes, appBare))
	mustGit(t, root, "add", "agent-repos.yaml")
	mustGit(t, root, "commit", "-qm", "add manifest")
	mustGit(t, root, "push", "-q", "origin", "main")

	// 1. Validate ui.progress config setting, explain, and invalid flag rejection.
	run(t, root, "config", "set", "ui.progress", "log")
	explain := run(t, root, "config", "explain", "ui.progress")
	if !strings.Contains(explain, "ui.progress = log") {
		t.Fatalf("expected ui.progress=log in config explain, got:\n%s", explain)
	}
	if _, err := runWithErr(root, "--progress", "bogus", "status"); err == nil || !strings.Contains(err.Error(), "--progress") {
		t.Fatalf("expected invalid --progress error, got %v", err)
	}

	// 2. init with ui.progress=log streams clone progress on stderr.
	initCmd := NewCommand()
	var initOut, initErr bytes.Buffer
	initCmd.SetOut(&initOut)
	initCmd.SetErr(&initErr)
	initCmd.SetArgs([]string{"-C", root, "--lang", "zh-CN", "init"})
	if err := initCmd.Execute(); err != nil {
		t.Fatalf("init failed: %v\nstderr=%s", err, initErr.String())
	}
	if !strings.Contains(initErr.String(), "正在初始化 apps/app") || !strings.Contains(initErr.String(), "cloned") {
		t.Fatalf("expected init log progress on stderr, got:\n%s", initErr.String())
	}
	mustGit(t, root, "add", ".gitignore")
	mustGit(t, root, "commit", "-qm", "ignore clones")
	mustGit(t, root, "push", "-q", "origin", "main")

	// 3. Advance remote and run `sync` with ui.progress=log: stderr streams fetch & fast-forward,
	// stdout keeps summary without duplicating the streamed fast-forward line.
	_ = advance(t, appSrc, "remote-v2")
	mustGit(t, appSrc, "push", "-q", "origin", "main")
	syncCmd := NewCommand()
	var syncOut, syncErr bytes.Buffer
	syncCmd.SetOut(&syncOut)
	syncCmd.SetErr(&syncErr)
	syncCmd.SetArgs([]string{"-C", root, "--lang", "zh-CN", "sync"})
	if err := syncCmd.Execute(); err != nil {
		t.Fatalf("sync failed: %v\nstderr=%s", err, syncErr.String())
	}
	if !strings.Contains(syncErr.String(), "正在拉取") || !strings.Contains(syncErr.String(), "正在快进 apps/app") {
		t.Fatalf("expected fetch and fast-forward log progress on stderr, got:\n%s", syncErr.String())
	}
	if !strings.Contains(syncOut.String(), "同步汇总：1 已拉取") {
		t.Fatalf("expected summary on stdout, got:\n%s", syncOut.String())
	}

	// 4. --no-progress suppresses stderr progress even when ui.progress=log.
	_ = advance(t, filepath.Join(root, "apps", "app"), "local-ahead")
	noProgCmd := NewCommand()
	var npOut, npErr bytes.Buffer
	noProgCmd.SetOut(&npOut)
	noProgCmd.SetErr(&npErr)
	noProgCmd.SetArgs([]string{"-C", root, "--no-progress", "sync"})
	if err := noProgCmd.Execute(); err != nil {
		t.Fatalf("sync --no-progress failed: %v", err)
	}
	if npErr.Len() != 0 {
		t.Fatalf("--no-progress must produce empty stderr, got:\n%s", npErr.String())
	}

	// 5. --json must stay pure JSON with zero progress noise even when ui.progress=log.
	jsonCmd := NewCommand()
	var jOut, jErr bytes.Buffer
	jsonCmd.SetOut(&jOut)
	jsonCmd.SetErr(&jErr)
	jsonCmd.SetArgs([]string{"-C", root, "sync", "--json"})
	if err := jsonCmd.Execute(); err != nil {
		t.Fatalf("sync --json failed: %v", err)
	}
	if jErr.Len() != 0 {
		t.Fatalf("sync --json must not emit progress on stderr, got:\n%s", jErr.String())
	}
	var rep workspace.ExecutionReport
	if err := json.Unmarshal(jOut.Bytes(), &rep); err != nil {
		t.Fatalf("sync --json output polluted: %v\n%s", err, jOut.String())
	}
}
