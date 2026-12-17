package workspace

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/mudssky/agent-repos/internal/gitx"
)

func testMustGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := gitx.Git(dir, args...)
	if err != nil {
		t.Fatalf("git %v in %s: %v", args, dir, err)
	}
	return out
}

func testWriteFile(t *testing.T, dir, name, data string) {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
}

// TestInspectSubmoduleGitlinkSemantics verifies that skipping diff --cached on clean indices
// preserves exact staged/unstaged/pointer semantics for regular files and submodules.
func TestInspectSubmoduleGitlinkSemantics(t *testing.T) {
	base := t.TempDir()
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_AUTHOR_NAME", "Test")
	t.Setenv("GIT_AUTHOR_EMAIL", "test@example.com")
	t.Setenv("GIT_COMMITTER_NAME", "Test")
	t.Setenv("GIT_COMMITTER_EMAIL", "test@example.com")
	t.Setenv("GIT_ALLOW_PROTOCOL", "file")

	subRemote := filepath.Join(base, "sub-remote")
	testMustGit(t, base, "init", "-q", "-b", "main", subRemote)
	testWriteFile(t, subRemote, "a.txt", "v1\n")
	testMustGit(t, subRemote, "add", "a.txt")
	testMustGit(t, subRemote, "commit", "-qm", "v1")

	root := filepath.Join(base, "ws")
	testMustGit(t, base, "init", "-q", "-b", "main", root)
	testWriteFile(t, root, "README.md", "root\n")
	testMustGit(t, root, "add", "README.md")
	testMustGit(t, root, "commit", "-qm", "init root")
	testMustGit(t, root, "-c", "protocol.file.allow=always", "submodule", "add", subRemote, "mods/sub")
	testMustGit(t, root, "commit", "-qm", "add submodule")

	// 1. Clean workspace: root and submodule both clean, no staged files.
	w, err := Discover(root, false)
	if err != nil {
		t.Fatalf("Discover clean: %v", err)
	}
	if len(w.Repos) != 2 {
		t.Fatalf("expected 2 repos, got %d", len(w.Repos))
	}
	if w.Repos[0].Changes != 0 || w.Repos[0].Staged || w.Repos[1].PointerChanged {
		t.Fatalf("expected clean state, got root=%+v sub=%+v", w.Repos[0], w.Repos[1])
	}

	// 2. Unstaged submodule commit: root must NOT count changed gitlink as a file edit,
	//    while submodule reports PointerChanged=true.
	subDir := filepath.Join(root, "mods", "sub")
	testWriteFile(t, subDir, "a.txt", "v2\n")
	testMustGit(t, subDir, "add", "a.txt")
	testMustGit(t, subDir, "commit", "-qm", "v2")

	w2, err := Discover(root, false)
	if err != nil {
		t.Fatalf("Discover unstaged gitlink: %v", err)
	}
	if w2.Repos[0].Changes != 0 || w2.Repos[0].Staged {
		t.Fatalf("unstaged gitlink must not count as root edit: %+v", w2.Repos[0])
	}
	if !w2.Repos[1].PointerChanged {
		t.Fatalf("expected submodule PointerChanged=true, got %+v", w2.Repos[1])
	}

	// 3. Staged submodule pointer update: root must trigger diff --cached and report Staged=true.
	testMustGit(t, root, "add", "mods/sub")
	w3, err := Discover(root, false)
	if err != nil {
		t.Fatalf("Discover staged gitlink: %v", err)
	}
	if !w3.Repos[0].Staged || !slices.Contains(w3.Repos[0].StagedFiles, "mods/sub") {
		t.Fatalf("expected staged gitlink mods/sub in root, got %+v", w3.Repos[0])
	}
	if w3.Repos[0].index == "" {
		t.Fatalf("expected non-empty raw index fingerprint for staged gitlink")
	}
	if w3.Repos[1].PointerChanged {
		t.Fatalf("expected PointerChanged=false once gitlink is staged to match HEAD")
	}

	// 4. Untracked file in root must remain detected (never dropped for speed).
	testWriteFile(t, root, "untracked.txt", "hello\n")
	w4, err := Discover(root, false)
	if err != nil {
		t.Fatalf("Discover untracked: %v", err)
	}
	withFiles := WithFiles(w4.Repos)
	if !slices.Contains(withFiles[0].UntrackedFiles, "untracked.txt") {
		t.Fatalf("expected untracked.txt in root, got %+v", withFiles[0].UntrackedFiles)
	}
}

// TestOrderInspectIndicesByIndexSize verifies LPT scheduling dispatches larger repositories
// first while keeping ties stable and never mutating the caller's repository slice order.
func TestOrderInspectIndicesByIndexSize(t *testing.T) {
	base := t.TempDir()
	makeRepoWithIndex := func(name string, size int) Repository {
		dir := filepath.Join(base, name)
		if err := os.MkdirAll(filepath.Join(dir, ".git"), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, ".git", "index"), make([]byte, size), 0o600); err != nil {
			t.Fatal(err)
		}
		return Repository{Path: name, Dir: dir}
	}

	repos := []Repository{
		makeRepoWithIndex("apps/small-a", 1024),
		makeRepoWithIndex("infra/huge", 500*1024),
		makeRepoWithIndex("apps/small-b", 1024),
		makeRepoWithIndex("apps/medium", 64*1024),
	}
	indices := []int{0, 1, 2, 3}
	got := orderInspectIndicesByIndexSize(repos, indices)
	want := []int{1, 3, 0, 2}
	if !slices.Equal(got, want) {
		t.Fatalf("LPT dispatch order = %v, want %v", got, want)
	}
	if !slices.Equal(indices, []int{0, 1, 2, 3}) {
		t.Fatalf("input indices mutated: %v", indices)
	}
}
