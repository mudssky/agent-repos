package ops

import (
	"bytes"
	"strings"
	"testing"
	"time"
)

func boolPtr(v bool) *bool { return &v }

func TestExecProgressNonTTYEvents(t *testing.T) {
	var buf bytes.Buffer
	p := newExecProgress(ProgressOptions{
		Enabled:      true,
		Writer:       &buf,
		Total:        2,
		CommandLabel: "run qa",
		IsTTY:        boolPtr(false),
	})
	p.StartRepo("apps/a")
	p.FinishRepo("apps/a", "succeeded", 0, 120)
	p.StartRepo("apps/b")
	p.FinishRepo("apps/b", "failed", 2, 1500)
	p.Finish()

	got := buf.String()
	if strings.Contains(got, "\x1b[") || strings.Contains(got, "\r") {
		t.Fatalf("non-TTY progress must not contain ANSI overwrite escapes: %q", got)
	}
	for _, want := range []string{
		"[1/2] start apps/a · run qa",
		"[1/2] ok apps/a (120ms)",
		"[2/2] start apps/b · run qa",
		"[2/2] fail apps/b (exit 2, 1.5s)",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q in non-TTY progress:\n%s", want, got)
		}
	}
}

func TestExecProgressTTYGraceDelayAndClear(t *testing.T) {
	// Fast run below ShowDelay should produce zero output on stderr.
	var fastBuf bytes.Buffer
	fast := newExecProgress(ProgressOptions{
		Enabled:         true,
		Writer:          &fastBuf,
		Total:           2,
		CommandLabel:    "echo hi",
		IsTTY:           boolPtr(true),
		Width:           100,
		ShowDelay:       500 * time.Millisecond,
		BarDelay:        1000 * time.Millisecond,
		RefreshInterval: 20 * time.Millisecond,
	})
	fast.StartRepo("apps/a")
	fast.FinishRepo("apps/a", "succeeded", 0, 5)
	fast.Finish()
	if fastBuf.Len() != 0 {
		t.Fatalf("expected zero output for fast run within ShowDelay, got %q", fastBuf.String())
	}

	// Slow multi-repo run should display active repo, then bubbles/progress bar, then clear on Finish.
	var slowBuf bytes.Buffer
	slow := newExecProgress(ProgressOptions{
		Enabled:         true,
		Writer:          &slowBuf,
		Total:           3,
		CommandLabel:    "run qa",
		IsTTY:           boolPtr(true),
		Width:           100,
		ShowDelay:       15 * time.Millisecond,
		BarDelay:        45 * time.Millisecond,
		RefreshInterval: 15 * time.Millisecond,
	})
	slow.StartRepo("apps/sitehub")
	time.Sleep(30 * time.Millisecond)
	slow.FinishRepo("apps/sitehub", "succeeded", 0, 30)
	slow.StartRepo("tools/agent-repos")
	time.Sleep(45 * time.Millisecond)
	slow.Finish()

	got := slowBuf.String()
	if !strings.Contains(got, "apps/sitehub") {
		t.Fatalf("expected active repo name in TTY progress, got %q", got)
	}
	if !strings.Contains(got, "ok:1 fail:0") {
		t.Fatalf("expected second-stage bar counters in TTY progress, got %q", got)
	}
	if !strings.HasSuffix(got, "\r\x1b[2K") {
		t.Fatalf("expected Finish to clear TTY progress line, got suffix %q", got[max(0, len(got)-16):])
	}
}
