package workspace

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/mudssky/agent-repos/internal/gitx"
)

func TestConflictSafetyChecks(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_AUTHOR_NAME", "Test")
	t.Setenv("GIT_AUTHOR_EMAIL", "test@example.com")
	t.Setenv("GIT_COMMITTER_NAME", "Test")
	t.Setenv("GIT_COMMITTER_EMAIL", "test@example.com")

	root := filepath.Join(dir, "root")
	must := func(args ...string) {
		t.Helper()
		if _, err := gitx.Git(root, args...); err != nil {
			t.Fatal(err)
		}
	}
	writeFile := func(name, data string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, name), []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	if _, err := gitx.Git(dir, "init", "-q", "-b", "main", root); err != nil {
		t.Fatal(err)
	}
	writeFile("data", "keep\nbase\nend\n")
	must("add", "data")
	must("commit", "-qm", "base")
	must("switch", "-c", "other")
	writeFile("data", "keep\ntheirs\nend\n")
	must("add", "data")
	must("commit", "-qm", "theirs")
	must("switch", "main")
	writeFile("data", "keep\nours\nend\n")
	must("add", "data")
	must("commit", "-qm", "ours")
	if _, err := gitx.Git(root, "merge", "other"); err == nil {
		t.Fatal("missing conflict")
	}
	writeFile("extra", "existing")
	must("add", "extra")

	w, err := Discover(root, false)
	if err != nil {
		t.Fatal(err)
	}
	e, err := readConflict(w.Repos[0], "data")
	if err != nil {
		t.Fatal(err)
	}
	writeFile("data", "manual")
	if err := e.apply(); err == nil {
		t.Fatal("overwrote manual edit")
	}
	writeFile("data", "text\x00binary")
	if _, err := readConflict(w.Repos[0], "data"); err == nil {
		t.Fatal("binary conflict")
	}
	if err := os.Remove(filepath.Join(root, "data")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("extra", filepath.Join(root, "data")); err == nil {
		if _, err := readConflict(w.Repos[0], "data"); err == nil {
			t.Fatal("symlink conflict")
		}
	}
}
