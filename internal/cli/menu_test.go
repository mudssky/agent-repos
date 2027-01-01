package cli

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mudssky/agent-repos/internal/config"
	"github.com/mudssky/agent-repos/internal/gitx"
	"github.com/mudssky/agent-repos/internal/i18n"
	"github.com/mudssky/agent-repos/internal/workspace"
)

func TestMenuPreview(t *testing.T) {
	t.Parallel()
	d := setup(t)
	root := seed(t, d, "root")
	mustGit(t, root, "switch", "-c", "other")
	advance(t, root, "theirs")
	mustGit(t, root, "switch", "main")
	head := advance(t, root, "ours")
	if _, err := gitx.Git(root, "merge", "other"); err == nil {
		t.Fatal("expected conflict")
	}
	write(t, root, "one two", "stage")
	mustGit(t, root, "add", "one two")
	got := run(t, root, "--lang", "zh-CN")
	for _, want := range []string{"本地记录", `冲突 "data"`, `已暂存 "one two"`} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %s in %s", want, got)
		}
	}
	if strings.Contains(got, "只读预览") || strings.Contains(got, "\x1b") {
		t.Fatalf("bare command should print read-only overview, got %s", got)
	}
	menuGot := run(t, root, "menu", "--lang", "zh-CN")
	for _, want := range []string{"只读预览", "输出冲突检查提示词", `冲突 "data"`, `已暂存 "one two"`} {
		if !strings.Contains(menuGot, want) {
			t.Fatalf("missing %s in %s", want, menuGot)
		}
	}
	if !strings.Contains(run(t, root, "prompt"), `"data"`) {
		t.Fatal("missing conflict path")
	}
	var rows []workspace.Repository
	if err := json.Unmarshal([]byte(run(t, root, "--json")), &rows); err != nil || len(rows) != 1 || rows[0].Conflicts != 1 || len(rows[0].StagedFiles) != 1 || rows[0].Head != head {
		t.Fatalf("%v %v", rows, err)
	}
}

func TestRecommendations(t *testing.T) {
	t.Parallel()
	clean := workspace.Repository{Kind: "root", Branch: "main", Upstream: "origin/main"}
	for _, tc := range []struct {
		repo workspace.Repository
		want string
	}{
		{clean, "sync"},
		{workspace.Repository{Missing: true}, "init-sync"},
		{workspace.Repository{Kind: "submodule"}, "details"},
		{workspace.Repository{Kind: "root", Branch: "main", Upstream: "origin/main", Ahead: 1, Behind: 1}, "prompt"},
	} {
		if got := workspace.Options(i18n.Language("en"), []workspace.Repository{tc.repo})[0].Action; got != tc.want {
			t.Errorf("got %s, want %s", got, tc.want)
		}
	}
}

func TestRefreshRecommendationsAndInitSync(t *testing.T) {
	t.Parallel()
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
	if got := workspace.Options(i18n.Language("en"), mustDiscover(t, root))[0].Action; got != "sync-push" {
		t.Fatal(got)
	}
	stage(t, root, "data", "pending")
	if got := workspace.Options(i18n.Language("en"), mustDiscover(t, root))[0].Action; got != "sync-commit-push" {
		t.Fatal(got)
	}
	write(t, child, "data", "dirty")
	for _, option := range workspace.Options(i18n.Language("en"), mustDiscover(t, root)) {
		if strings.HasPrefix(option.Action, "sync-") || option.Action == "behind" {
			t.Fatal(option)
		}
	}
}

func TestLocalFirst(t *testing.T) {
	t.Parallel()
	d := setup(t)
	src := seed(t, d, "remote")
	root := filepath.Join(d, "local")
	mustGit(t, d, "clone", src, root)
	before := mustGit(t, root, "rev-parse", "origin/main")
	advance(t, src, "remote changed")
	if got := run(t, root, "--lang", "zh-CN"); !strings.Contains(got, "本地记录") || strings.Contains(got, "↓1") {
		t.Fatal(got)
	}
	if got := run(t, root, "menu", "--lang", "zh-CN"); !strings.Contains(got, "刷新远端") || strings.Contains(got, "↓1") {
		t.Fatal(got)
	}
	run(t, root, "config", "set", "sync.fetchOnStart", "true")
	_, prefs, err := config.LocalConfig(root)
	if err != nil || prefs["sync.fetchOnStart"] != "true" {
		t.Fatal(prefs, err)
	}
	run(t, root, "--lang", "zh-CN")
	run(t, root, "menu", "--plain", "--lang", "zh-CN")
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
	t.Parallel()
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
		Repositories []workspace.Repository
		SyncBlockers map[string]string
	}
	if err := json.Unmarshal([]byte(got), &p); err != nil || p.Recommended != "commit-push" || p.Actions[0] != p.Recommended || len(p.Repositories) != 1 || p.SyncBlockers["."] != "local changes" || strings.Contains(got, "quit") {
		t.Fatal(got, err)
	}
	if plain := run(t, root, "menu", "--plain"); strings.Contains(plain, "\x1b") || !strings.Contains(plain, "Read-only preview") {
		t.Fatal(plain)
	}
	if mustGit(t, root, "rev-parse", "origin/main") != before || mustGit(t, root, "rev-parse", "HEAD") != before || mustGit(t, root, "diff", "--cached", "--name-only") != "data" {
		t.Fatal("preview changed Git state")
	}
	write(t, root, "agent-repos.yaml", "version: 1\nrepos:\n  child: {url: https://example.org/child}\n")
	if got := run(t, root, "plan", "child", "--json"); strings.Contains(got, `"init"`) || strings.Contains(got, `"init-sync"`) || strings.Contains(got, `"path":"."`) {
		t.Fatal(got)
	}
}

func TestPlanDecoupledFromResolveCommand(t *testing.T) {
	root := conflictRepo(t)
	fakeAgent(t, root, "resolve", `["merged"]`)
	got := run(t, root, "plan", "--json")
	var p struct {
		Recommended string
		Actions     []string
	}
	if err := json.Unmarshal([]byte(got), &p); err != nil {
		t.Fatal(err)
	}
	if p.Recommended != "prompt" || strings.Contains(got, `"resolve"`) {
		t.Fatalf("plan should not recommend external resolve command: %s", got)
	}
	w, err := workspace.Discover(root, false)
	if err != nil {
		t.Fatal(err)
	}
	choices, err := workspace.Recommend(i18n.Language("en"), root, w, true)
	if err != nil || len(choices) == 0 || choices[0].Action != "resolve" {
		t.Fatalf("menu should still offer configured resolve command: %v %v", choices, err)
	}
}
