package view

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/mudssky/agent-repos/internal/config"
	"github.com/mudssky/agent-repos/internal/gitx"
)

func recoveryPlan(t *testing.T) *View {
	t.Helper()
	base := t.TempDir()
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("AGENT_REPOS_STATE_DIR", filepath.Join(base, "state"))
	for _, path := range []string{"source", "source/a", "source/b"} {
		if _, err := gitx.Git(base, "init", "-qb", "main", path); err != nil {
			t.Fatal(err)
		}
		if _, err := gitx.Git(filepath.Join(base, path), "-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "--allow-empty", "-qm", "base"); err != nil {
			t.Fatal(err)
		}
	}
	src, err := filepath.EvalSymlinks(filepath.Join(base, "source"))
	if err != nil {
		t.Fatal(err)
	}
	opts := config.ViewSettings{BaseDir: filepath.Join(base, "views"), ParentMode: Directory}
	plan, err := Plan(src, "test", "topic", opts, []Member{{Path: "a", Kind: "clone"}, {Path: "b", Kind: "clone"}})
	if err != nil {
		t.Fatal(err)
	}
	unlock, err := Lock(src, "test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(unlock)
	return plan
}

func TestCreationRollback(t *testing.T) {
	plan := recoveryPlan(t)
	// A second process claims the second branch after the read-only preview.
	if _, err := gitx.Git(filepath.Join(plan.Source, "b"), "branch", "topic"); err != nil {
		t.Fatal(err)
	}
	if err := plan.Create(); err == nil {
		t.Fatal("branch race not detected")
	}
	if _, err := os.Stat(plan.Root); !os.IsNotExist(err) {
		t.Fatal("partial worktree left behind")
	}
	if _, err := gitx.Git(filepath.Join(plan.Source, "b"), "rev-parse", "topic"); err != nil {
		t.Fatal("lost existing branch")
	}
	if views, err := List(plan.Source); err != nil || len(views) != 0 {
		t.Fatal(views, err)
	}
}

func TestRemovalRecovery(t *testing.T) {
	v := recoveryPlan(t)
	if err := v.Create(); err != nil {
		t.Fatal(err)
	}
	v.Status = removing
	if err := v.save(); err != nil {
		t.Fatal(err)
	}
	if _, err := gitx.Git(v.Members[1].Common, "worktree", "remove", filepath.Join(v.Root, "b")); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(v.Root); err == nil {
		t.Fatal("opened partially removed view")
	}
	resumed, err := Lookup(v.Source, v.Name)
	if err != nil {
		t.Fatal(err)
	}
	if err := resumed.Remove(false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(v.Root); !os.IsNotExist(err) {
		t.Fatal("view remains")
	}
}

func TestReservedBoundaryAndUnknownContent(t *testing.T) {
	v := recoveryPlan(t)
	if err := v.Create(); err != nil {
		t.Fatal(err)
	}
	stray := filepath.Join(v.Root, "notes.txt")
	if err := os.WriteFile(stray, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := v.Remove(false); err == nil {
		t.Fatal("accepted unrelated user files")
	}
	if _, err := Open(v.Root); err != nil {
		t.Fatal("partial removal", err)
	}
	if err := os.Remove(stray); err != nil {
		t.Fatal(err)
	}
	t.Run("missing registration", func(t *testing.T) {
		t.Setenv("AGENT_REPOS_STATE_DIR", t.TempDir())
		if _, err := Boundary(filepath.Join(v.Root, "a")); err == nil {
			t.Fatal("missing record should not fall back to parent discovery")
		}
	})
	if err := v.Remove(false); err != nil {
		t.Fatal(err)
	}
}
