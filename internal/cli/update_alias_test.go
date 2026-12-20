package cli

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/mudssky/agent-repos/internal/i18n"
	"github.com/mudssky/agent-repos/internal/ops"
)

func TestUpdateAliasLifecycle(t *testing.T) {
	old := ops.Version
	ops.Version = "v1.0.0"
	defer func() { ops.Version = old }()
	dir := t.TempDir()
	name, alias := "agent-repos", "repos"
	if runtime.GOOS == "windows" {
		name += ".exe"
		alias += ".cmd"
	}
	target, path := filepath.Join(dir, name), filepath.Join(dir, alias)
	if err := os.WriteFile(target, nil, 0o755); err != nil {
		t.Fatal(err)
	}
	tag := ops.Version
	deps := updateDeps{
		latestRelease: func(context.Context) (ops.Release, error) { return ops.Release{Tag: tag}, nil },
		resolveExe:    func() (string, error) { return target, nil },
		detectSource:  ops.DetectInstallSource,
		installBinary: func(context.Context, ops.Release, string) error { return nil },
	}
	run := func(check, dry bool, want string) {
		t.Helper()
		cmd, out := newTestUpdateCmd(true)
		if err := executeUpdate(context.Background(), cmd, i18n.Language("en"), check, dry, true, deps); err != nil {
			t.Fatal(err)
		}
		var v updateJSONOutput
		if err := json.Unmarshal(out.Bytes(), &v); err != nil {
			t.Fatal(err)
		}
		if want == "" && v.Alias != nil || want != "" && (v.Alias == nil || v.Alias.Status != want) {
			t.Fatalf("want %q, got %s", want, out.String())
		}
	}
	for _, source := range []ops.InstallSource{ops.InstallSourceHomebrew, ops.InstallSourceScoop} {
		deps.detectSource = func(string) ops.InstallSource { return source }
		run(false, false, "")
	}
	deps.detectSource = ops.DetectInstallSource
	run(true, false, "")
	run(false, true, "missing")
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Fatal("preview wrote alias")
	}
	run(false, false, "created")
	run(false, false, "ok")
	if runtime.GOOS != "windows" {
		if dest, err := os.Readlink(path); err != nil || dest != name {
			t.Fatalf("link %q: %v", dest, err)
		}
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	tag = "v1.1.0"
	run(false, false, "created")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		if err := os.Symlink("other-tool", path); err != nil {
			t.Fatal(err)
		}
		run(false, false, "conflict")
		if dest, err := os.Readlink(path); err != nil || dest != "other-tool" {
			t.Fatal("replaced dangling link")
		}
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(path, []byte("user"), 0o600); err != nil {
		t.Fatal(err)
	}
	run(false, false, "conflict")
	if b, err := os.ReadFile(path); err != nil || string(b) != "user" {
		t.Fatal("overwrote user command")
	}
}
