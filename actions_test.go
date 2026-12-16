package main

import (
	"path/filepath"
	"strings"
	"testing"
)

func stage(t *testing.T, dir, name, data string) {
	t.Helper()
	write(t, dir, name, data)
	mustGit(t, dir, "add", "--", name)
}

func TestCommitPushAndRecheck(t *testing.T) {
	d := setup(t)
	src := seed(t, d, "src")
	remote := filepath.Join(d, "remote")
	mustGit(t, d, "clone", "--bare", src, remote)
	root := filepath.Join(d, "root")
	mustGit(t, d, "clone", remote, root)
	stage(t, root, "data", "first")
	w, err := discover(root, false)
	if err != nil {
		t.Fatal(err)
	}
	if got := language("en").options(w.repos)[0].action; got != "commit-push" {
		t.Fatal(got)
	}
	stage(t, root, "data", "second")
	if err := (delivery{message: "stale"}).execute(w.repos); err == nil {
		t.Fatal("accepted replaced index")
	}
	write(t, root, "data", "unstaged")
	run(t, root, "commit", "-m", "keep unstaged")
	if mustGit(t, root, "show", "HEAD:data") != "second" || mustGit(t, root, "diff") == "" || mustGit(t, remote, "show", "HEAD:data") != "start" {
		t.Fatal("bad scope")
	}
	run(t, root, "push")
	if mustGit(t, remote, "show", "HEAD:data") != "second" {
		t.Fatal("push failed")
	}
	stage(t, root, "data", "published")
	run(t, root, "commit", "--push", "-m", "publish")
	if mustGit(t, remote, "show", "HEAD:data") != "published" {
		t.Fatal("commit push failed")
	}
}

func TestExplicitSnapshotAndPushFailure(t *testing.T) {
	d := setup(t)
	src := seed(t, d, "source")
	lib := seed(t, d, "lib")
	mustGit(t, src, "submodule", "add", "-b", "main", lib, "lib")
	mustGit(t, src, "commit", "-qm", "pin")
	remote := filepath.Join(d, "remote")
	mustGit(t, d, "clone", "--bare", src, remote)
	root := filepath.Join(d, "root")
	mustGit(t, d, "clone", remote, root)
	run(t, root, "init")
	child := filepath.Join(root, "lib")
	mustGit(t, child, "switch", "main")
	pin := mustGit(t, root, "rev-parse", "HEAD:lib")
	stage(t, child, "data", "child changes")
	stage(t, root, "data", "parent changes")
	run(t, root, "commit", "-m", "independent")
	tip := mustGit(t, child, "rev-parse", "HEAD")
	if tip == pin || mustGit(t, root, "rev-parse", "HEAD:lib") != pin {
		t.Fatal("implicit snapshot")
	}
	// A non-bare remote rejects pushes to its checked-out branch.
	mustGit(t, lib, "config", "receive.denyCurrentBranch", "refuse")
	w, err := discover(root, false)
	if err != nil {
		t.Fatal(err)
	}
	err = (delivery{message: "snapshot", snapshot: true, push: true}).execute(w.repos)
	if err == nil || !strings.Contains(err.Error(), "git push") {
		t.Fatal(err)
	}
	if mustGit(t, root, "rev-parse", "HEAD:lib") != tip || mustGit(t, remote, "rev-parse", "HEAD") != mustGit(t, src, "rev-parse", "HEAD") {
		t.Fatal("bad snapshot or published parent")
	}
}

func TestSyncThenCommit(t *testing.T) {
	d := setup(t)
	src := seed(t, d, "origin")
	root := seed(t, d, "root")
	write(t, root, "repos.yaml", "version: 1\nrepos:\n  lib: {url: '"+src+"'}\n")
	run(t, root, "init")
	child := filepath.Join(root, "lib")
	mustGit(t, root, "add", ".gitignore", "repos.yaml")
	latest := advance(t, src, "fast-forward")
	mustGit(t, child, "fetch")
	run(t, root, "commit", "--sync-first", "-m", "declare lib")
	if mustGit(t, child, "rev-parse", "HEAD") != latest || mustGit(t, root, "status", "--porcelain") != "" {
		t.Fatal("sync-first failed")
	}
}
