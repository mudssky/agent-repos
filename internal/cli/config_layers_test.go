package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mudssky/agent-repos/internal/config"
)

func TestPerKeyPreferences(t *testing.T) {
	root := seed(t, setupIsolated(t), "root")
	t.Setenv("AGENT_REPOS_EXEC_CONCURRENCY", "")
	t.Setenv("AGENT_REPOS_SYNC_FETCH_ON_START", "")
	run(t, root, "config", "--global", "set", "exec.concurrency", "2")
	run(t, root, "config", "--global", "set", "sync.fetchOnStart", "true")
	run(t, root, "config", "set", "ui.theme", "dark")
	run(t, root, "config", "set", "sync.fetchOnStart", "false")
	assertValue := func(key, want string) {
		t.Helper()
		if got := strings.TrimSpace(run(t, root, "config", "get", key)); got != want {
			t.Fatalf("%s: %q != %q", key, got, want)
		}
	}
	assertValue("exec.concurrency", "2")
	assertValue("sync.fetchOnStart", "false")
	run(t, root, "config", "unset", "sync.fetchOnStart")
	assertValue("sync.fetchOnStart", "true")
	write(t, root, "agent-repos.yaml", "version: 1\nexec: {concurrency: 3}\nui: {language: zh-CN}\n")
	assertValue("exec.concurrency", "3")
	if got := run(t, root, "status"); !strings.Contains(got, "状态") {
		t.Fatal(got)
	}
	run(t, root, "config", "set", "exec.concurrency", "4")
	assertValue("exec.concurrency", "4")
	t.Setenv("AGENT_REPOS_EXEC_CONCURRENCY", "5")
	cfg, err := config.Resolve(root, nil)
	if err != nil || cfg.Concurrency != 5 {
		t.Fatal(cfg.Concurrency, err)
	}
	trace := run(t, root, "config", "explain", "exec.concurrency", "-j", "6", "--json")
	var report struct {
		Value, Source string
		Layers        []struct{ Source string }
	}
	if err := json.Unmarshal([]byte(trace), &report); err != nil || report.Value != "6" || report.Source != "flag" || len(report.Layers) != 6 {
		t.Fatal(trace, err)
	}
	for i, src := range []string{"default", "global", "project", "local", "env", "flag"} {
		if report.Layers[i].Source != src {
			t.Fatal(trace)
		}
	}
	if got := run(t, root, "config", "--global", "get", "exec.concurrency"); got != "2\n" {
		t.Fatal(got)
	}
	t.Setenv("AGENT_REPOS_EXEC_CONCURRENCY", "-1")
	if _, err := runWithErr(root, "config", "list"); err == nil {
		t.Fatal("invalid env accepted")
	}
}

func TestPreferenceDiagnosticsBoundaries(t *testing.T) {
	t.Parallel()
	root := seed(t, setup(t), "root")
	for _, s := range []string{"exec: {concurrency: 40}", "exec: {concurrency: 2, concurrency: 3}", "ui: {bogus: hidden}", "sync: {fetchOnStart: true}", "ui: {icons: [auto]}"} {
		write(t, root, "agent-repos.yaml", "version: 1\n"+s+"\n")
		if _, err := runWithErr(root, "config", "list"); err == nil {
			t.Fatalf("accepted %s", s)
		}
	}
	write(t, root, "agent-repos.yaml", "version: 1\nagent: {commitPrompt: hidden-text}\n")
	mustGit(t, root, "config", "repos.commitCommand", `["test","hidden-argument"]`)
	for _, args := range [][]string{{"config", "list", "--json"}, {"config", "explain", "commitCommand"}, {"config", "explain", "commitPrompt", "--json"}} {
		got := run(t, root, args...)
		if strings.Contains(got, "hidden-") || !strings.Contains(got, "[redacted]") {
			t.Fatal(got)
		}
	}
	if _, err := os.Stat(filepath.Join(root, config.LocalName)); !os.IsNotExist(err) {
		t.Fatal("query wrote local preferences")
	}
	write(t, root, config.LocalName, "# preserved\nui: {style: plain}\n")
	run(t, root, "config", "set", "ui.theme", "light")
	data, _ := os.ReadFile(filepath.Join(root, config.LocalName))
	if !strings.Contains(string(data), "# preserved") || !strings.Contains(string(data), "plain") {
		t.Fatal(string(data))
	}
	if _, err := runWithErr(root, "config", "set", "ui.theme", "unknown"); err == nil {
		t.Fatal("invalid write")
	}
	after, _ := os.ReadFile(filepath.Join(root, config.LocalName))
	if !bytes.Equal(after, data) {
		t.Fatal("failed edit wrote file")
	}
}
