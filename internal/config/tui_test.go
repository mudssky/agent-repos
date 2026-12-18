package config

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mudssky/agent-repos/internal/gitx"
)

func TestLoadTUIConfigMergesGlobalAndLocalOverrides(t *testing.T) {
	dir := t.TempDir()
	globalFile := filepath.Join(dir, "global.yaml")
	t.Setenv("AGENT_REPOS_CONFIG", globalFile)

	globalYAML := `tui:
  gitTool: gitui
  startView: browser
  keys:
    expand: ["l", "right"]
    openGitTool: "G"
    toggleFold: ["Enter", "space"]
`
	if err := os.WriteFile(globalFile, []byte(globalYAML), 0o600); err != nil {
		t.Fatal(err)
	}

	wsRoot := filepath.Join(dir, "ws")
	if err := os.MkdirAll(wsRoot, 0o750); err != nil {
		t.Fatal(err)
	}
	if _, err := gitx.Git(wsRoot, "init", "-q"); err != nil {
		t.Fatal(err)
	}
	localYAML := `tui:
  gitTool: ["lazygit", "-ucd", "/tmp/lg"]
  keys:
    openGitTool: ["o"]
`
	if err := os.WriteFile(filepath.Join(wsRoot, LocalName), []byte(localYAML), 0o600); err != nil {
		t.Fatal(err)
	}

	cfg, err := LoadTUIConfig(wsRoot)
	if err != nil {
		t.Fatalf("LoadTUIConfig failed: %v", err)
	}
	if !slices.Equal(cfg.GitTool, []string{"lazygit", "-ucd", "/tmp/lg"}) {
		t.Fatalf("GitTool = %v, want local override", cfg.GitTool)
	}
	if cfg.StartView != TUIStartBrowser {
		t.Fatalf("StartView = %q, want %q", cfg.StartView, TUIStartBrowser)
	}
	if !slices.Equal(cfg.Keys["openGitTool"], []string{"o"}) {
		t.Fatalf("openGitTool = %v, want [o]", cfg.Keys["openGitTool"])
	}
	if !slices.Equal(cfg.Keys["toggleFold"], []string{"enter", " "}) {
		t.Fatalf("toggleFold = %v, want normalized [enter, ' ']", cfg.Keys["toggleFold"])
	}
}

func TestLoadTUIConfigRejectsUnknownActionAndInvalidStartView(t *testing.T) {
	dir := t.TempDir()
	globalFile := filepath.Join(dir, "global.yaml")
	t.Setenv("AGENT_REPOS_CONFIG", globalFile)

	if err := os.WriteFile(globalFile, []byte("tui:\n  startView: bogus\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadTUIConfig(""); err == nil || !strings.Contains(err.Error(), "startView") {
		t.Fatalf("expected invalid startView error, got %v", err)
	}

	if err := os.WriteFile(globalFile, []byte("tui:\n  keys:\n    nonexistentAction: [\"x\"]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadTUIConfig(""); err == nil || !strings.Contains(err.Error(), "unknown tui.keys action") {
		t.Fatalf("expected unknown action error, got %v", err)
	}

	if err := os.WriteFile(globalFile, []byte("tui:\n  mouse: \"yes\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadTUIConfig(""); err == nil || !strings.Contains(err.Error(), "tui.mouse") {
		t.Fatalf("expected invalid tui.mouse error, got %v", err)
	}
}

func TestLoadTUIConfigMouseDefaultAndOverride(t *testing.T) {
	dir := t.TempDir()
	globalFile := filepath.Join(dir, "global.yaml")
	t.Setenv("AGENT_REPOS_CONFIG", globalFile)

	cfg, err := LoadTUIConfig("")
	if err != nil {
		t.Fatalf("LoadTUIConfig default failed: %v", err)
	}
	if !cfg.MouseEnabled() {
		t.Fatal("expected tui.mouse to default to true")
	}

	if err := os.WriteFile(globalFile, []byte("tui:\n  mouse: false\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err = LoadTUIConfig("")
	if err != nil {
		t.Fatalf("LoadTUIConfig false failed: %v", err)
	}
	if cfg.MouseEnabled() {
		t.Fatal("expected tui.mouse=false to disable mouse")
	}
}
