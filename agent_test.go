package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"testing"
)

func TestFakeAgent(t *testing.T) {
	if os.Getenv("AGENT_REPOS_TEST_HELPER") != "1" {
		return
	}
	data, err := io.ReadAll(os.Stdin)
	if err != nil || !strings.Contains(string(data), os.Getenv("WANT_INPUT")) {
		os.Exit(2)
	}
	if os.Getenv("REPLACE_INDEX") == "1" {
		if os.WriteFile("data", []byte("changed"), 0644) != nil {
			os.Exit(3)
		}
		if _, err := git(".", "add", "data"); err != nil {
			os.Exit(4)
		}
	}
	fmt.Println(os.Getenv("AGENT_REPLY"))
	os.Exit(0)
}

func fakeAgent(t *testing.T, root, action, reply string) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	args, _ := json.Marshal([]string{exe, "-test.run=^TestFakeAgent$"})
	mustGit(t, root, "config", "repos."+action+"Command", string(args))
	t.Setenv("AGENT_REPOS_TEST_HELPER", "1")
	t.Setenv("AGENT_REPLY", reply)
}

func TestAutoCommit(t *testing.T) {
	root := seed(t, setup(t), "root")
	cfg := run(t, root, "config")
	if !strings.Contains(cfg, "manual") || strings.Contains(cfg, "Pi ·") {
		t.Fatalf("expected unconfigured commands to default to manual without pi: %s", cfg)
	}
	stage(t, root, "data", "only staged")
	cmd := command()
	cmd.SetArgs([]string{"-C", root, "commit", "--agent"})
	if err := cmd.Execute(); err == nil || !strings.Contains(err.Error(), "no commitCommand configured") {
		t.Fatalf("expected unconfigured commitCommand error, got %v", err)
	}
	fakeAgent(t, root, "commit", "feat: 生成说明")
	mustGit(t, root, "config", "repos.commitPrompt", "团队要求")
	t.Setenv("WANT_INPUT", "团队要求\n额外要求\ndiff --git")
	write(t, root, "data", "extra")
	run(t, root, "auto", "--note", "额外要求")
	if mustGit(t, root, "log", "-1", "--format=%s") != "feat: 生成说明" || mustGit(t, root, "show", "HEAD:data") != "only staged" {
		t.Fatal("incorrect generated commit")
	}
	mustGit(t, root, "config", "repos.commitCommand", "manual")
	if !strings.Contains(run(t, root, "config"), "manual") {
		t.Fatal("no manual mode")
	}
}

func TestRejectAgentCommit(t *testing.T) {
	for _, reason := range []string{"sensitive", "oversized", "changed", "multiline", "manual"} {
		t.Run(reason, func(t *testing.T) {
			root := seed(t, setup(t), "root")
			fakeAgent(t, root, "commit", "feat: test")
			head := mustGit(t, root, "rev-parse", "HEAD")
			stage(t, root, "data", "proposed")
			switch reason {
			case "sensitive":
				stage(t, root, ".env.local", "private")
			case "oversized":
				stage(t, root, "large", strings.Repeat("a", maxInput))
			case "changed":
				t.Setenv("REPLACE_INDEX", "1")
			case "multiline":
				t.Setenv("AGENT_REPLY", "bad\ntitle")
			case "manual":
				mustGit(t, root, "config", "repos.commitCommand", "manual")
			}
			cmd := command()
			cmd.SetArgs([]string{"-C", root, "commit", "--agent"})
			if err := cmd.Execute(); err == nil || mustGit(t, root, "rev-parse", "HEAD") != head {
				t.Fatalf("unsafe commit %v", err)
			}
		})
	}
}

func TestAgentSettingsAndHandoff(t *testing.T) {
	root := seed(t, setup(t), "root")
	run(t, root, "config", "set", "model", "local/other")
	a, err := loadAgent(root, "commit")
	if err != nil || len(a.args) != 0 || a.label != "manual" {
		t.Fatalf("expected manual before explicit command config, got %+v %v", a, err)
	}
	run(t, root, "config", "set", "commitCommand", "pi")
	a, err = loadAgent(root, "commit")
	if err != nil || len(a.args) < 4 || a.args[3] != "local/other" {
		t.Fatalf("%v %v", a, err)
	}
	run(t, root, "config", "set", "commitPrompt", "team commit")
	stage(t, root, "data", "ready")
	if got := run(t, root, "prompt", "--note", "once"); !strings.Contains(got, "team commit") || !strings.Contains(got, "once") {
		t.Fatal(got)
	}
	run(t, root, "config", "set", "syncPrompt", "team sync")
	write(t, root, "repos.yaml", "version: 1\nrepos:\n  lib: {url: 'https://example.com/lib'}\n")
	if got := run(t, root, "prompt"); !strings.Contains(got, "team sync") || strings.Contains(got, "team commit") {
		t.Fatal(got)
	}
	got := run(t, root, "config", "set", "commitCommand", `["claude","-p","hidden-argument"]`, "--json")
	if !json.Valid([]byte(got)) || strings.Contains(got, "hidden-argument") || !strings.Contains(got, "claude (custom)") || !strings.Contains(got, "manual") {
		t.Fatal(got)
	}
	run(t, root, "config", "unset", "commitCommand")
	c := command()
	c.SetArgs([]string{"-C", root, "config", "set", "commitCommand", "not a command array"})
	if c.Execute() == nil {
		t.Fatal("invalid command")
	}
	if got := run(t, root, "config"); strings.Contains(got, "Pi ·") || !strings.Contains(got, "manual") {
		t.Fatal(got)
	}
	run(t, root, "config", "set", "commitCommand", "pi")
	if got := run(t, root, "config"); !strings.Contains(got, "Pi · local/other") {
		t.Fatal(got)
	}
	root = conflictRepo(t)
	run(t, root, "config", "set", "resolvePrompt", "team conflict")
	if got := run(t, root, "prompt"); !strings.Contains(got, "team conflict") {
		t.Fatal(got)
	}
}
