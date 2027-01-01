package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mudssky/agent-repos/internal/config"
	"github.com/mudssky/agent-repos/internal/workspace"
)

func TestLocalAndSharedAgentSettings(t *testing.T) {
	t.Parallel()
	root := seed(t, setup(t), "root")
	write(t, root, "agent-repos.yaml", "version: 1\nagent:\n  commitPrompt: project\n  resolvePrompt: shared\n")
	mustGit(t, root, "add", "agent-repos.yaml")
	mustGit(t, root, "commit", "-qm", "manifest")
	mustGit(t, root, "config", "repos.commitPrompt", "legacy")
	run(t, root, "config", "init")
	if got := mustGit(t, root, "status", "--porcelain"); got != "" {
		t.Fatal(got)
	}
	if err := config.EditConfig(root, []string{"init"}); err == nil {
		t.Fatal("overwrote config")
	}
	run(t, root, "config", "set", "commitPrompt", "local")
	a, err := config.LoadAgent(root, "commit")
	if err != nil || a.Prompt != "local" {
		t.Fatalf("%+v %v", a, err)
	}
	if got := mustGit(t, root, "config", "--get", "repos.commitPrompt"); got != "legacy" {
		t.Fatal(got)
	}
	run(t, root, "config", "unset", "commitPrompt")
	a, err = config.LoadAgent(root, "commit")
	if err != nil || a.Prompt != "legacy" {
		t.Fatalf("%+v %v", a, err)
	}
	mustGit(t, root, "config", "--unset", "repos.commitPrompt")
	write(t, root, config.LocalName, "model: local/other\ncommitCommand: [tool, --input]\n")
	a, err = config.LoadAgent(root, "commit")
	if err != nil || a.Prompt != "project" || strings.Join(a.Args, " ") != "tool --input" {
		t.Fatalf("%+v %v", a, err)
	}
	a, err = config.LoadAgent(root, "resolve")
	if err != nil || a.Prompt != "shared" || a.Args != nil {
		t.Fatal(a, err)
	}
}

func TestConfigBoundaries(t *testing.T) {
	t.Parallel()
	root := seed(t, setup(t), "root")
	write(t, root, "agent-repos.yaml", "version: 1\nagent: {commitCommand: unsafe}\n")
	if _, err := config.LoadAgent(root, "commit"); err == nil {
		t.Fatal("executables in shared manifest")
	}
	write(t, root, "agent-repos.yaml", "version: 1\n")
	for _, data := range []string{"unknown: value", "model: a\nmodel: b", "model: a\n---\nmodel: b", "commitCommand: [tool, 2]"} {
		write(t, root, config.LocalName, data)
		if _, err := config.LoadAgent(root, "commit"); err == nil {
			t.Fatal(data)
		}
	}
	write(t, root, config.LocalName, "commitCommand: [tool]\n")
	mustGit(t, root, "add", "-f", config.LocalName)
	if _, err := config.LoadAgent(root, "commit"); err == nil {
		t.Fatal("loaded tracked commands")
	}
	mustGit(t, root, "rm", "-f", config.LocalName)
	if err := os.Symlink("agent-repos.yaml", filepath.Join(root, config.LocalName)); err == nil {
		if err := config.EditConfig(root, []string{"set", "model", "new"}); err == nil {
			t.Fatal("wrote through symlink")
		}
	}
}

func TestAutoRootDiscoveryAndGlobalConfig(t *testing.T) {
	d := setupIsolated(t)
	root := seed(t, d, "workspace")
	api := seed(t, d, "api")
	write(t, root, "agent-repos.yaml", "version: 1\nrepos:\n  apps/api: {url: '"+api+"', branch: main}\n")
	run(t, root, "init")

	// Nested directory inside a managed child clone auto-discovers the top workspace root.
	nestedDir := filepath.Join(root, "apps", "api", "pkg", "sub")
	if err := os.MkdirAll(nestedDir, 0o755); err != nil {
		t.Fatal(err)
	}
	resolved, err := workspace.ResolveRoot(nestedDir, false)
	if err != nil || resolved != root {
		t.Fatalf("workspace.ResolveRoot(nested, false) = %q, %v; want %q", resolved, err, root)
	}
	// Explicit -C does NOT jump upward.
	explicitResolved, err := workspace.ResolveRoot(filepath.Join(root, "apps", "api"), true)
	if err != nil || explicitResolved != filepath.Join(root, "apps", "api") {
		t.Fatalf("workspace.ResolveRoot(explicit) = %q, %v", explicitResolved, err)
	}

	// Unrelated standalone repo outside agent-repos.yaml should stay at its own Git root.
	standalone := seed(t, d, "standalone")
	if got, err := workspace.ResolveRoot(standalone, false); err != nil || got != standalone {
		t.Fatalf("standalone repo resolved to %q, %v", got, err)
	}

	// Global config works outside a Git repo and acts as fallback for workspace settings & language.
	nonGit := filepath.Join(d, "non-git")
	if err := os.MkdirAll(nonGit, 0o755); err != nil {
		t.Fatal(err)
	}
	c := NewCommand()
	c.SetArgs([]string{"-C", nonGit, "config", "--global", "set", "ui.language", "zh-CN"})
	if err := c.Execute(); err != nil {
		t.Fatalf("config --global set outside git failed: %v", err)
	}
	c = NewCommand()
	c.SetArgs([]string{"-C", nonGit, "config", "--global", "set", "commitCommand", `["claude","-p"]`})
	if err := c.Execute(); err != nil {
		t.Fatalf("config --global set commitCommand failed: %v", err)
	}
	// Workspace without agent-repos.local.yaml inherits global defaults.
	if got := run(t, root, "status"); !strings.Contains(got, "状态") {
		t.Fatalf("expected global ui.language zh-CN to take effect, got:\n%s", got)
	}
	a, err := config.LoadAgent(root, "commit")
	if err != nil || len(a.Args) != 2 || a.Args[0] != "claude" {
		t.Fatalf("expected global commitCommand fallback, got %+v %v", a, err)
	}
	// Workspace agent-repos.local.yaml overrides global config.
	run(t, root, "config", "set", "ui.language", "en")
	run(t, root, "config", "set", "commitCommand", "manual")
	if got := run(t, root, "status"); !strings.Contains(got, "STATUS") {
		t.Fatalf("expected local ui.language override, got:\n%s", got)
	}
	a, err = config.LoadAgent(root, "commit")
	if err != nil || len(a.Args) != 0 {
		t.Fatalf("expected local manual override, got %+v %v", a, err)
	}
}
