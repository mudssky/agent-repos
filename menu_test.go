package main

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

func TestMenuPreview(t *testing.T) {
	d := setup(t)
	root := seed(t, d, "root")
	mustGit(t, root, "switch", "-c", "other")
	advance(t, root, "theirs")
	mustGit(t, root, "switch", "main")
	head := advance(t, root, "ours")
	if _, err := git(root, "merge", "other"); err == nil {
		t.Fatal("expected conflict")
	}
	write(t, root, "one two", "stage")
	mustGit(t, root, "add", "one two")
	got := run(t, root, "--lang", "zh-CN")
	for _, want := range []string{"只读预览", "输出冲突检查提示词", `冲突 "data"`, `已暂存 "one two"`} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %s in %s", want, got)
		}
	}
	if !strings.Contains(run(t, root, "prompt"), `"data"`) {
		t.Fatal("missing conflict path")
	}
	var rows []repository
	if err := json.Unmarshal([]byte(run(t, root, "--json")), &rows); err != nil || len(rows) != 1 || rows[0].Conflicts != 1 || len(rows[0].StagedFiles) != 1 || rows[0].Head != head {
		t.Fatalf("%v %v", rows, err)
	}
}

func TestRecommendations(t *testing.T) {
	clean := repository{Kind: "root", Branch: "main", Upstream: "origin/main"}
	for _, tc := range []struct {
		repo repository
		want string
	}{
		{clean, "sync"},
		{repository{Missing: true}, "init-sync"},
		{repository{Kind: "submodule"}, "details"},
		{repository{Kind: "root", Branch: "main", Upstream: "origin/main", Ahead: 1, Behind: 1}, "prompt"},
	} {
		if got := language("en").options([]repository{tc.repo})[0].action; got != tc.want {
			t.Errorf("got %s, want %s", got, tc.want)
		}
	}
}

func TestRefreshRecommendationsAndInitSync(t *testing.T) {
	d := setup(t)
	src := seed(t, d, "source")
	lib := seed(t, d, "lib")
	mustGit(t, src, "submodule", "add", "-b", "main", lib, "module")
	mustGit(t, src, "commit", "-qm", "module")
	root := filepath.Join(d, "root")
	mustGit(t, d, "clone", src, root)
	latest := advance(t, lib, "upstream")
	run(t, root, "sync", "--init")
	child := filepath.Join(root, "module")
	if got := mustGit(t, child, "rev-parse", "HEAD"); got != latest {
		t.Fatal(got)
	}
	advance(t, root, "ahead")
	advance(t, lib, "behind")
	if got := run(t, root, "status"); strings.Contains(got, "↓") {
		t.Fatal("unexpected fetch")
	}
	if got := run(t, root, "status", "--fetch"); !strings.Contains(got, "↓1") {
		t.Fatal(got)
	}
	if mustGit(t, child, "rev-parse", "HEAD") != latest {
		t.Fatal("fetch moved worktree")
	}
	if got := language("en").options(mustDiscover(t, root))[0].action; got != "sync-push" {
		t.Fatal(got)
	}
	stage(t, root, "data", "pending")
	if got := language("en").options(mustDiscover(t, root))[0].action; got != "sync-commit-push" {
		t.Fatal(got)
	}
	write(t, child, "data", "dirty")
	for _, option := range language("en").options(mustDiscover(t, root)) {
		if strings.HasPrefix(option.action, "sync-") || option.action == "behind" {
			t.Fatal(option)
		}
	}
}

func TestLocalFirst(t *testing.T) {
	d := setup(t)
	src := seed(t, d, "remote")
	root := filepath.Join(d, "local")
	mustGit(t, d, "clone", src, root)
	before := mustGit(t, root, "rev-parse", "origin/main")
	advance(t, src, "remote changed")
	if got := run(t, root, "--lang", "zh-CN"); !strings.Contains(got, "刷新远端") || strings.Contains(got, "↓1") {
		t.Fatal(got)
	}
	run(t, root, "config", "set", "sync.fetchOnStart", "true")
	_, prefs, err := localConfig(root)
	if err != nil || prefs["sync.fetchOnStart"] != "true" {
		t.Fatal(prefs, err)
	}
	run(t, root, "--lang", "zh-CN")
	run(t, root, "--json")
	if mustGit(t, root, "rev-parse", "origin/main") != before {
		t.Fatal("preview fetched")
	}
	if got := run(t, root, "status", "--fetch"); !strings.Contains(got, "↓1") {
		t.Fatal(got)
	}
	if mustGit(t, root, "rev-parse", "HEAD") != before {
		t.Fatal("refresh moved HEAD")
	}
}

func TestAgentPlan(t *testing.T) {
	d := setup(t)
	remote := seed(t, d, "remote")
	root := filepath.Join(d, "clone")
	mustGit(t, d, "clone", remote, root)
	run(t, root, "config", "set", "sync.fetchOnStart", "true")
	stage(t, root, "data", "mine")
	before := mustGit(t, root, "rev-parse", "origin/main")
	advance(t, remote, "theirs")
	got := run(t, root, "plan", "--json", "-v", "--lang", "zh-CN")
	if got != run(t, root, "plan", "--json", "--lang", "en") {
		t.Fatal(got)
	}
	var p struct {
		Recommended  string
		Actions      []string
		Repositories []repository
		SyncBlockers map[string]string
	}
	if err := json.Unmarshal([]byte(got), &p); err != nil || p.Recommended != "commit-push" || p.Actions[0] != p.Recommended || len(p.Repositories) != 1 || p.SyncBlockers["."] != "local changes" || strings.Contains(got, "quit") {
		t.Fatal(got, err)
	}
	if plain := run(t, root, "--plain"); strings.Contains(plain, "\x1b") || !strings.Contains(plain, "Read-only preview") {
		t.Fatal(plain)
	}
	if mustGit(t, root, "rev-parse", "origin/main") != before || mustGit(t, root, "rev-parse", "HEAD") != before || mustGit(t, root, "diff", "--cached", "--name-only") != "data" {
		t.Fatal("preview changed Git state")
	}
	write(t, root, "repos.yaml", "version: 1\nrepos:\n  child: {url: https://example.org/child}\n")
	if got := run(t, root, "plan", "child", "--json"); strings.Contains(got, `"init"`) || strings.Contains(got, `"init-sync"`) || strings.Contains(got, `"path":"."`) {
		t.Fatal(got)
	}
}
