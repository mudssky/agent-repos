package cli

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/mudssky/agent-repos/internal/i18n"
	"github.com/mudssky/agent-repos/internal/workspace"
)

func TestCommitPushAndRecheck(t *testing.T) {
	t.Parallel()
	d := setup(t)
	src := seed(t, d, "src")
	remote := filepath.Join(d, "remote")
	mustGit(t, d, "clone", "--bare", src, remote)
	root := filepath.Join(d, "root")
	mustGit(t, d, "clone", remote, root)
	stage(t, root, "data", "first")
	w, err := workspace.Discover(root, false)
	if err != nil {
		t.Fatal(err)
	}
	if got := workspace.Options(i18n.Language("en"), w.Repos)[0].Action; got != "commit-push" {
		t.Fatal(got)
	}
	stage(t, root, "data", "second")
	if err := (workspace.Delivery{Message: "stale"}).Execute(w.Repos); err == nil {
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
	t.Parallel()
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
	w, err := workspace.Discover(root, false)
	if err != nil {
		t.Fatal(err)
	}
	err = (workspace.Delivery{Message: "snapshot", Snapshot: true, Push: true}).Execute(w.Repos)
	if err == nil || !strings.Contains(err.Error(), "git push") {
		t.Fatal(err)
	}
	if mustGit(t, root, "rev-parse", "HEAD:lib") != tip || mustGit(t, remote, "rev-parse", "HEAD") != mustGit(t, src, "rev-parse", "HEAD") {
		t.Fatal("bad snapshot or published parent")
	}
}

func TestSyncThenCommit(t *testing.T) {
	t.Parallel()
	d := setup(t)
	src := seed(t, d, "origin")
	root := seed(t, d, "root")
	write(t, root, "agent-repos.yaml", "version: 1\nrepos:\n  lib: {url: '"+src+"'}\n")
	run(t, root, "init")
	child := filepath.Join(root, "lib")
	mustGit(t, root, "add", ".gitignore", "agent-repos.yaml")
	latest := advance(t, src, "fast-forward")
	mustGit(t, child, "fetch")
	run(t, root, "commit", "--sync-first", "-m", "declare lib")
	if mustGit(t, child, "rev-parse", "HEAD") != latest || mustGit(t, root, "status", "--porcelain") != "" {
		t.Fatal("sync-first failed")
	}
}

func TestSyncBehindAndPushSyncFirst(t *testing.T) {
	t.Parallel()
	d := setup(t)
	src := seed(t, d, "origin")
	lib := seed(t, d, "lib")
	remote := filepath.Join(d, "remote")
	mustGit(t, d, "clone", "--bare", src, remote)
	root := filepath.Join(d, "root")
	mustGit(t, d, "clone", remote, root)
	write(t, root, "agent-repos.yaml", "version: 1\nrepos:\n  lib: {url: '"+lib+"', branch: main}\n")
	run(t, root, "init")
	mustGit(t, root, "add", ".gitignore", "agent-repos.yaml")
	mustGit(t, root, "commit", "-qm", "setup")
	mustGit(t, root, "push")

	child := filepath.Join(root, "lib")
	latest := advance(t, lib, "upstream-1")
	mustGit(t, child, "fetch")
	// Root has local dirty edits: strict sync is blocked, while sync --behind fast-forwards only lib.
	write(t, root, "data", "dirty root")
	cmd := NewCommand()
	cmd.SetArgs([]string{"-C", root, "sync", "--strict"})
	if err := cmd.Execute(); err == nil || !strings.Contains(err.Error(), "local changes") {
		t.Fatalf("expected strict sync blocked by dirty root, got %v", err)
	}
	run(t, root, "sync", "--behind")
	if mustGit(t, child, "rev-parse", "HEAD") != latest {
		t.Fatal("sync --behind did not fast-forward clean behind child")
	}
	if mustGit(t, root, "status", "--porcelain") == "" {
		t.Fatal("dirty root edit lost")
	}

	// push --sync-first fast-forwards behind child while pushing ahead root.
	mustGit(t, root, "add", "data")
	mustGit(t, root, "commit", "-qm", "root ahead")
	latest2 := advance(t, lib, "upstream-2")
	run(t, root, "push", "--sync-first")
	if mustGit(t, child, "rev-parse", "HEAD") != latest2 {
		t.Fatal("push --sync-first did not fast-forward child")
	}
	if mustGit(t, remote, "show", "HEAD:data") != "dirty root" {
		t.Fatal("push --sync-first did not push root")
	}
}
