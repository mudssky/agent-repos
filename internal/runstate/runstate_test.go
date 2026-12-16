package runstate

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestRecorderLifecycleAndLoad(t *testing.T) {
	runsDir := filepath.Join(t.TempDir(), "runs")
	ws := filepath.Join(t.TempDir(), "ws")
	sig := ComputeSignature("exec", "", []string{"echo", "hi"}, nil)

	rec, err := NewRecorder(runsDir, RunState{
		Kind:        "exec",
		Workspace:   ws,
		Command:     []string{"echo", "hi"},
		Signature:   sig,
		Concurrency: 2,
		Repos: []RepoState{
			{Path: "a", Status: StatusPending},
			{Path: "b", Status: StatusPending},
		},
	})
	if err != nil {
		t.Fatalf("NewRecorder: %v", err)
	}

	lw, logPath, err := rec.OpenRepoLog("a", "# repo a\n")
	if err != nil {
		t.Fatalf("OpenRepoLog: %v", err)
	}
	_, _ = lw.Write([]byte("hello world\n"))
	_ = lw.Close()

	if err := rec.MarkRunning(0, logPath, "abc123", "clean"); err != nil {
		t.Fatalf("MarkRunning: %v", err)
	}
	// Simulate crash before MarkFinished on repo 1: repo 0 finishes, repo 1 stays pending.
	if err := rec.MarkFinished(0, RepoFinish{
		Status:      StatusSucceeded,
		ExitCode:    0,
		DurationMs:  42,
		LogFile:     logPath,
		Head:        "abc123",
		DirtyDigest: "clean",
	}); err != nil {
		t.Fatalf("MarkFinished: %v", err)
	}

	loaded, err := LoadRun(runsDir, "last", ws)
	if err != nil {
		t.Fatalf("LoadRun last: %v", err)
	}
	if loaded.RunID != rec.RunID() {
		t.Fatalf("loaded RunID = %q, want %q", loaded.RunID, rec.RunID())
	}
	if !IsResumable(loaded) {
		t.Fatalf("expected unfinished run to be resumable")
	}
	if loaded.Repos[0].Status != StatusSucceeded || loaded.Repos[0].LogFile != logPath {
		t.Fatalf("unexpected repo[0] state: %+v", loaded.Repos[0])
	}
	if loaded.Repos[1].Status != StatusPending {
		t.Fatalf("expected repo[1] pending, got %q", loaded.Repos[1].Status)
	}
	logBytes, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("read log file: %v", err)
	}
	if string(logBytes) != "# repo a\nhello world\n" {
		t.Fatalf("unexpected log content: %q", string(logBytes))
	}
}

func TestPruneByKeepAndAge(t *testing.T) {
	runsDir := filepath.Join(t.TempDir(), "runs")
	now := time.Now().UTC()
	ids := []string{"20261201-000001-0001", "20261215-000002-0002", "20261216-000003-0003", "20261216-000004-0004"}
	times := []time.Time{
		now.Add(-20 * 24 * time.Hour),
		now.Add(-2 * 24 * time.Hour),
		now.Add(-1 * time.Hour),
		now,
	}
	for i, id := range ids {
		if _, err := NewRecorder(runsDir, RunState{
			RunID:     id,
			Kind:      "exec",
			Workspace: "/tmp/ws",
			StartedAt: times[i],
			Repos:     []RepoState{{Path: ".", Status: StatusSucceeded}},
		}); err != nil {
			t.Fatalf("seed %s: %v", id, err)
		}
	}

	dry, err := Prune(runsDir, RetentionPolicy{Keep: 2, MaxAge: 14 * 24 * time.Hour}, "", true)
	if err != nil {
		t.Fatalf("Prune dry-run: %v", err)
	}
	if dry.Removed != 2 || dry.Kept != 2 {
		t.Fatalf("unexpected dry-run prune result: %+v", dry)
	}

	actual, err := Prune(runsDir, RetentionPolicy{Keep: 2, MaxAge: 14 * 24 * time.Hour}, "", false)
	if err != nil {
		t.Fatalf("Prune real: %v", err)
	}
	if actual.Removed != 2 || actual.Kept != 2 {
		t.Fatalf("unexpected prune result: %+v", actual)
	}
	remaining, err := ListRuns(runsDir, "")
	if err != nil {
		t.Fatalf("ListRuns: %v", err)
	}
	if len(remaining) != 2 || remaining[0].RunID != ids[3] || remaining[1].RunID != ids[2] {
		t.Fatalf("unexpected remaining runs: %+v", remaining)
	}
}

func TestParseMaxAge(t *testing.T) {
	d, err := ParseMaxAge("14d")
	if err != nil || d != 14*24*time.Hour {
		t.Fatalf("14d => %v, %v", d, err)
	}
	d, err = ParseMaxAge("2w")
	if err != nil || d != 14*24*time.Hour {
		t.Fatalf("2w => %v, %v", d, err)
	}
	d, err = ParseMaxAge("0")
	if err != nil || d != 0 {
		t.Fatalf("0 => %v, %v", d, err)
	}
	if _, err := ParseMaxAge("-5d"); err == nil {
		t.Fatalf("expected error for negative maxAge")
	}
}
