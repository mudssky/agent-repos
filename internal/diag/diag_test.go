package diag

import (
	"bytes"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSanitizeURLAndString(t *testing.T) {
	credURL := "https://" + "alice" + ":" + "demo-pass-123" + "@github.com/org/repo.git"
	cloneCmd := "git clone " + "https://" + "user" + ":" + "pass" + "@git.internal:3000/org/app.git"
	cases := []struct {
		in   string
		want string
	}{
		{
			in:   credURL,
			want: "https://alice:***@github.com/org/repo.git",
		},
		{
			in:   "https://demo-only-cred@github.com/org/repo.git",
			want: "https://***@github.com/org/repo.git",
		},
		{
			in:   "Authorization: Bearer demo-bearer-placeholder",
			want: "Authorization: Bearer ***",
		},
		{
			in:   "GITHUB_TOKEN=demo-env-placeholder foo=bar",
			want: "GITHUB_TOKEN=*** foo=bar",
		},
		{
			in:   cloneCmd,
			want: "git clone https://user:***@git.internal:3000/org/app.git",
		},
	}
	for _, tc := range cases {
		got := SanitizeString(tc.in)
		if got != tc.want {
			t.Errorf("SanitizeString(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestSanitizeArgs(t *testing.T) {
	rawURL := "https://" + "u" + ":" + "p" + "@example.com/repo.git"
	got := SanitizeArgs([]string{
		"clone",
		"--token", "super-secret",
		"--api-key=abc123",
		rawURL,
		"normal-arg",
	})
	want := []string{
		"clone",
		"--token", "***",
		"--api-key=***",
		"https://u:***@example.com/repo.git",
		"normal-arg",
	}
	if len(got) != len(want) {
		t.Fatalf("len=%d, want %d", len(got), len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("arg[%d] = %q, want %q", i, got[i], want[i])
		}
	}
}

func TestConfigureStderrAndLogFile(t *testing.T) {
	var buf bytes.Buffer
	cleanup, err := Configure(Options{Debug: true, Stderr: &buf})
	if err != nil {
		t.Fatalf("Configure stderr: %v", err)
	}
	Logger().Debug("test_event", slog.String("repo_path", "apps/demo"))
	cleanup()
	if !strings.Contains(buf.String(), "test_event") || !strings.Contains(buf.String(), "apps/demo") {
		t.Fatalf("unexpected stderr log output: %q", buf.String())
	}

	logFile := filepath.Join(t.TempDir(), "nested", "cli.log")
	cleanup2, err := Configure(Options{LogFile: logFile})
	if err != nil {
		t.Fatalf("Configure file: %v", err)
	}
	Logger().Info("file_event", slog.Int("count", 3))
	cleanup2()
	data, err := os.ReadFile(logFile)
	if err != nil {
		t.Fatalf("read log file: %v", err)
	}
	if !strings.Contains(string(data), "file_event") || !strings.Contains(string(data), "count=3") {
		t.Fatalf("unexpected file log output: %q", string(data))
	}
}
