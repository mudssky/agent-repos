package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/mudssky/cli-telemetry/cobrax"
	"github.com/mudssky/cli-telemetry/telemetry"
)

func TestTelemetryCaptureAndStatsCommand(t *testing.T) {
	ws := t.TempDir()
	manifestYAML := "version: 1\nremotes:\n  origin: https://example.com/org\nrepos:\n  apps/demo:\n    remote: origin\n    desc: demo app\n"
	if err := os.WriteFile(filepath.Join(ws, "agent-repos.yaml"), []byte(manifestYAML), 0o600); err != nil {
		t.Fatalf("write manifest: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(ws, "apps", "demo", ".git"), 0o755); err != nil {
		t.Fatalf("mkdir repo: %v", err)
	}

	tdir := t.TempDir()
	t.Setenv("AGENT_CLI_TELEMETRY_DIR", tdir)
	t.Setenv("CLAUDECODE", "1")
	t.Setenv("AGENT_CLI_MODEL", "claude-opus-4-7")
	t.Setenv("DO_NOT_TRACK", "")

	// 1. Run `agent-repos list --json` via cobrax wrapper -> emits telemetry event
	var out bytes.Buffer
	root := NewCommand()
	root.SetOut(&out)
	root.SetErr(&bytes.Buffer{})
	root.SetArgs([]string{"-C", ws, "list", "--json"})
	if err := cobrax.ExecuteContext(context.Background(), root, cobrax.Options{
		App:        "agent-repos",
		AppVersion: "v0.16.0-test",
	}); err != nil {
		t.Fatalf("list --json failed: %v", err)
	}

	// 2. Run `agent-repos list --no-telemetry` -> must NOT emit another event
	out.Reset()
	root = NewCommand()
	root.SetOut(&out)
	root.SetErr(&bytes.Buffer{})
	root.SetArgs([]string{"-C", ws, "list", "--no-telemetry"})
	if err := cobrax.ExecuteContext(context.Background(), root, cobrax.Options{
		App:        "agent-repos",
		AppVersion: "v0.16.0-test",
	}); err != nil {
		t.Fatalf("list --no-telemetry failed: %v", err)
	}

	// 3. Query `agent-repos stats --json` -> returns exact 1 event with claude + model + tokens
	var statsOut bytes.Buffer
	statsRoot := NewCommand()
	statsRoot.SetOut(&statsOut)
	statsRoot.SetErr(&bytes.Buffer{})
	statsRoot.SetArgs([]string{"stats", "--json"})
	if err := cobrax.ExecuteContext(context.Background(), statsRoot, cobrax.Options{
		App: "agent-repos",
	}); err != nil {
		t.Fatalf("stats --json failed: %v", err)
	}

	var summary telemetry.Summary
	if err := json.Unmarshal(statsOut.Bytes(), &summary); err != nil {
		t.Fatalf("decode stats summary: %v\nraw=%s", err, statsOut.String())
	}
	if summary.TotalEvents != 1 {
		t.Fatalf("expected 1 recorded event (stats self-excluded & --no-telemetry suppressed), got %d", summary.TotalEvents)
	}
	if summary.TotalTokens <= 0 {
		t.Fatalf("expected positive estimated tokens, got %d", summary.TotalTokens)
	}
	if len(summary.ByHarness) != 1 || summary.ByHarness[0].Key != "claude" {
		t.Fatalf("expected harness=claude, got %+v", summary.ByHarness)
	}
	if len(summary.ByModel) != 1 || summary.ByModel[0].Key != "claude-opus-4-7" {
		t.Fatalf("expected model=claude-opus-4-7, got %+v", summary.ByModel)
	}
}

func TestTelemetryCustomDirConfigAndAutoRegistry(t *testing.T) {
	ws := t.TempDir()
	manifestYAML := "version: 1\nremotes:\n  origin: https://example.com/org\nrepos:\n  apps/demo:\n    remote: origin\n    desc: demo app\n"
	if err := os.WriteFile(filepath.Join(ws, "agent-repos.yaml"), []byte(manifestYAML), 0o600); err != nil {
		t.Fatalf("write manifest: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(ws, "apps", "demo", ".git"), 0o755); err != nil {
		t.Fatalf("mkdir repo: %v", err)
	}

	tmp := t.TempDir()
	stateRoot := filepath.Join(tmp, "state")
	customDir := filepath.Join(tmp, "custom-telemetry", "agent-repos")
	cfgFile := filepath.Join(tmp, "config.yaml")
	if err := os.WriteFile(cfgFile, []byte("telemetry:\n  dir: "+customDir+"\n"), 0o600); err != nil {
		t.Fatalf("write global config: %v", err)
	}

	t.Setenv("XDG_STATE_HOME", stateRoot)
	t.Setenv("AGENT_REPOS_CONFIG", cfgFile)
	t.Setenv("AGENT_CLI_TELEMETRY_DIR", "")
	t.Setenv("AGENT_REPOS_TELEMETRY_DIR", "")
	t.Setenv("DO_NOT_TRACK", "")

	var out bytes.Buffer
	root := NewCommand()
	root.SetOut(&out)
	root.SetErr(&bytes.Buffer{})
	root.SetArgs([]string{"-C", ws, "list", "--json"})
	if err := cobrax.ExecuteContext(context.Background(), root, cobrax.Options{
		App:       "agent-repos",
		ConfigDir: customDir,
	}); err != nil {
		t.Fatalf("list --json with custom telemetry.dir failed: %v", err)
	}

	// Verify auto-registry entry written into XDG_STATE_HOME/cli-telemetry/registry.json
	reg := telemetry.LoadRegistry(filepath.Join(stateRoot, "cli-telemetry", "registry.json"))
	if reg.Apps["agent-repos"].Dir != customDir {
		t.Fatalf("expected auto-registered dir %q, got %+v", customDir, reg.Apps)
	}

	// Verify `agent-repos stats --json` automatically reads from telemetry.dir
	var statsOut bytes.Buffer
	statsRoot := NewCommand()
	statsRoot.SetOut(&statsOut)
	statsRoot.SetErr(&bytes.Buffer{})
	statsRoot.SetArgs([]string{"stats", "--json"})
	if err := cobrax.ExecuteContext(context.Background(), statsRoot, cobrax.Options{
		App:       "agent-repos",
		ConfigDir: customDir,
	}); err != nil {
		t.Fatalf("stats --json failed: %v", err)
	}
	var summary telemetry.Summary
	if err := json.Unmarshal(statsOut.Bytes(), &summary); err != nil {
		t.Fatalf("decode summary: %v", err)
	}
	if summary.TotalEvents != 1 {
		t.Fatalf("expected 1 event from custom telemetry.dir, got %d", summary.TotalEvents)
	}
}

func TestStatsRespectsEmptyCustomCardsAndAppOwnership(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("AGENT_REPOS_TELEMETRY_DIR", dir)
	t.Setenv("AGENT_REPOS_CONFIG", filepath.Join(t.TempDir(), "config.yaml"))
	if resolved, err := resolveAgentReposTelemetryDir(); err != nil || resolved != dir {
		t.Fatalf("expected isolated telemetry directory, got %q: %v", resolved, err)
	}
	writer, err := telemetry.NewWriter(telemetry.WriterOptions{
		App: appName, Dir: dir, Lookup: telemetry.MapEnvLookup(nil),
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, ev := range []telemetry.Event{
		{Timestamp: "2026-01-01T12:00:00Z", Command: "list", Extra: map[string]any{"budget_exceeded": true}},
		{Timestamp: "2026-02-01T12:00:00Z", Command: "other", App: "other-cli"},
	} {
		if err := writer.Write(ev); err != nil {
			t.Fatal(err)
		}
	}
	if err := telemetry.WriteDashboardManifest(dir, telemetry.DashboardManifest{
		Charts: []telemetry.PluginChartSpec{{ID: "budget", ExtraKey: "budget_exceeded"}},
	}); err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	cmd := statsCommand()
	cmd.SetOut(&out)
	if err := runStatsReport(cmd, 0, "", "", false, true); err != nil {
		t.Fatal(err)
	}
	var summary telemetry.Summary
	if err := json.Unmarshal(out.Bytes(), &summary); err != nil {
		t.Fatal(err)
	}
	if summary.TotalEvents != 1 || summary.PluginCards == nil || len(summary.PluginCards) != 0 {
		t.Errorf("expected one app event and no fallback cards, got %+v", summary)
	}

	if err := runStatsClear(cmd, false, 0, true); err == nil {
		t.Error("expected a warning for another app's month")
	}
	remaining, err := telemetry.ReadEvents(telemetry.ReadOptions{Dirs: []string{dir}})
	if err != nil || len(remaining) != 1 || remaining[0].App != "other-cli" {
		t.Fatalf("clear should keep the other CLI's month: %+v, %v", remaining, err)
	}
}
