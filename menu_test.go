package main

import (
	"encoding/json"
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
	got := run(t, root)
	for _, want := range []string{"只读预览", "输出冲突检查提示词（推荐）", `冲突 "data"`, `已暂存 "one two"`} {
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
		{repository{Missing: true}, "init"},
		{repository{Kind: "submodule"}, "details"},
		{repository{Kind: "root", Branch: "main", Upstream: "origin/main", Ahead: 1, Behind: 1}, "prompt"},
	} {
		if got := options([]repository{tc.repo})[0].action; got != tc.want {
			t.Errorf("got %s, want %s", got, tc.want)
		}
	}
}
