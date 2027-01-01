package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mudssky/agent-repos/internal/gitx"
	"github.com/mudssky/agent-repos/internal/workspace"
)

func TestAutoConflictBeforeCommit(t *testing.T) {
	root := conflictRepo(t)
	head := mustGit(t, root, "rev-parse", "HEAD")
	fakeAgent(t, root, "resolve", `["ours\ntheirs"]`)
	t.Setenv("WANT_INPUT", "theirs")
	if got := run(t, root, "auto", "--lang", "zh-CN"); !strings.Contains(got, "手动继续") {
		t.Fatal(got)
	}
	if got := mustGit(t, root, "show", ":data"); got != "keep\nours\ntheirs\nend" {
		t.Fatal(got)
	}
	if mustGit(t, root, "ls-files", "-u") != "" || mustGit(t, root, "rev-parse", "HEAD") != head || mustGit(t, root, "show", ":extra") != "existing" || !gitx.Exists(filepath.Join(root, ".git", "MERGE_HEAD")) {
		t.Fatal("merge state or staged files changed")
	}
	if err := (workspace.Delivery{Message: "unexpected"}).Execute(mustDiscover(t, root)); err == nil {
		t.Fatal("continued merge")
	}
}

func TestRejectConflict(t *testing.T) {
	root := conflictRepo(t)
	rows := mustDiscover(t, root)
	before := mustGit(t, root, "ls-files", "-u")
	for _, bad := range []string{"null", `["<<<<<<< left"]`, `["a","b"]`, `[null]`} {
		fakeAgent(t, root, "resolve", bad)
		if err := workspace.ResolveConflicts(root, rows, ""); err == nil {
			t.Fatalf("accepted %s", bad)
		}
	}
	if before != mustGit(t, root, "ls-files", "-u") {
		t.Fatal("invalid output staged")
	}
}

func TestGitlinkConflictIsVisibleAndNeverResolved(t *testing.T) {
	d := setupIsolated(t)
	root := seed(t, d, "root")
	lib := seed(t, d, "lib")
	mustGit(t, root, "submodule", "add", lib, "module")
	mustGit(t, root, "commit", "-qm", "add module")
	child := filepath.Join(root, "module")
	mustGit(t, root, "switch", "-c", "other")
	mustGit(t, child, "switch", "-c", "topic")
	advance(t, child, "theirs")
	mustGit(t, root, "add", "module")
	mustGit(t, root, "commit", "-qm", "their pin")
	mustGit(t, root, "switch", "main")
	mustGit(t, child, "switch", "main")
	advance(t, child, "ours")
	mustGit(t, root, "add", "module")
	mustGit(t, root, "commit", "-qm", "our pin")
	if _, err := gitx.Git(root, "merge", "other"); err == nil {
		t.Fatal("missing gitlink conflict")
	}
	rows := mustDiscover(t, root)
	if len(rows) != 1 || rows[0].Conflicts != 1 || rows[0].ConflictFiles[0] != "module" {
		t.Fatal(rows)
	}
	before := mustGit(t, root, "ls-files", "-u")
	fakeAgent(t, root, "resolve", `["unsafe"]`)
	if err := workspace.ResolveConflicts(root, rows, ""); err == nil || before != mustGit(t, root, "ls-files", "-u") {
		t.Fatal("resolved gitlink")
	}
}

func TestMixedWorkspaceConflict(t *testing.T) {
	root := conflictRepo(t)
	d := t.TempDir()
	lib := seed(t, d, "lib")
	// Set up independent repositories before introducing their own pending work.
	write(t, root, "agent-repos.yaml", "version: 1\nrepos:\n  api: {url: '"+lib+"'}\n")
	mustGit(t, root, "clone", lib, "api")
	mustGit(t, root, "submodule", "add", lib, "module")
	api := filepath.Join(root, "api")
	child := filepath.Join(root, "module")
	stage(t, api, "data", "do not commit")
	childHead := advance(t, child, "unpublished")
	apiHead := mustGit(t, api, "rev-parse", "HEAD")
	original := mustGit(t, root, "rev-parse", ":module")
	fakeAgent(t, root, "resolve", `["both"]`)
	run(t, root, "auto")
	if mustGit(t, api, "rev-parse", "HEAD") != apiHead || mustGit(t, api, "show", ":data") != "do not commit" || mustGit(t, root, "rev-parse", ":module") != original || mustGit(t, child, "rev-parse", "HEAD") != childHead {
		t.Fatal("conflict resolution exceeded scope")
	}
}

func TestRebaseStateRequiresActiveDirectory(t *testing.T) {
	t.Parallel()
	root := seed(t, setup(t), "root")
	dir := mustGit(t, root, "rev-parse", "--absolute-git-dir")
	write(t, dir, "REBASE_HEAD", mustGit(t, root, "rev-parse", "HEAD")+"\n")
	if mustDiscover(t, root)[0].Operation != "" {
		t.Fatal("stale REBASE_HEAD blocked a clean worktree")
	}
	if err := os.Mkdir(filepath.Join(dir, "rebase-merge"), 0o700); err != nil {
		t.Fatal(err)
	}
	if mustDiscover(t, root)[0].Operation != "rebase-merge" {
		t.Fatal("missed active rebase")
	}
}
