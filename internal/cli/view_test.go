package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mudssky/agent-repos/internal/view"
)

func viewFixture(t *testing.T) (string, string) {
	t.Helper()
	d := setupIsolated(t)
	root := seed(t, d, "source")
	a := seed(t, d, "api")
	b := seed(t, d, "lib")
	other := seed(t, d, "extra")
	base := filepath.Join(d, "views test")
	t.Setenv("AGENT_REPOS_VIEW_BASE_DIR", base)
	t.Setenv("AGENT_REPOS_VIEW_PARENT_MODE", "")
	t.Setenv("AGENT_REPOS_VIEW_BRANCH_TEMPLATE", "")
	write(t, root, "agent-repos.yaml", fmt.Sprintf(`version: 1
repos:
  apps/api: {url: %q, branch: main, tags: [go]}
  lib: {url: %q, branch: main}
  other: {url: %q, branch: main}
groups: {pair: [apps/api, lib]}
view: {branchTemplate: "feature/{name}"}
`, a, b, other))
	run(t, root, "init")
	mustGit(t, root, "add", "agent-repos.yaml", ".gitignore")
	mustGit(t, root, "commit", "-qm", "workspace")
	return root, base
}

func TestViewLifecycle(t *testing.T) {
	for _, mode := range []string{"directory", "worktree"} {
		t.Run(mode, func(t *testing.T) {
			root, base := viewFixture(t)
			args := []string{"view", "create", "demo", "@pair", "--parent-mode", mode, "--json"}
			var v view.View
			if err := json.Unmarshal([]byte(run(t, root, append(args, "--dry-run")...)), &v); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(base); !os.IsNotExist(err) {
				t.Fatal("dry-run mutated filesystem")
			}
			if got := run(t, root, "view", "list", "--json"); got != "[]\n" {
				t.Fatal(got)
			}
			if err := json.Unmarshal([]byte(run(t, root, args...)), &v); err != nil {
				t.Fatal(err)
			}
			if v.ParentMode != mode || v.Branch != "feature/demo" || v.Status != "ready" {
				t.Fatal(v)
			}
			t.Setenv("AGENT_REPOS_VIEW_BASE_DIR", filepath.Join(base, "changed"))
			if got := strings.TrimSpace(run(t, root, "view", "path", "demo")); got != v.Root {
				t.Fatal(got)
			}
			leaf := filepath.Join(v.Root, "apps", "api")
			if got := run(t, leaf, "list"); got != "apps/api\nlib\n" {
				t.Fatal(got)
			}
			for _, cmd := range []string{"catalog", "status", "plan"} {
				got := run(t, v.Root, cmd, "--json")
				if !strings.Contains(got, "apps/api") || strings.Contains(got, `"path": "other"`) || strings.Contains(got, `"path":"other"`) {
					t.Fatal(got)
				}
			}
			if got := run(t, root, "view", "run", "demo", "--", "git", "-C", "apps/api", "branch", "--show-current"); strings.TrimSpace(got) != "feature/demo" {
				t.Fatal(got)
			}
			if mode == "worktree" {
				if got := run(t, v.Root, "list", "--exact", "."); got != ".\n" {
					t.Fatal(got)
				}
				if got := mustGit(t, v.Root, "status", "--porcelain"); got != "" {
					t.Fatal(got)
				}
			}
			stage(t, leaf, "data", "isolated")
			if got := run(t, leaf, "commit", "--dry-run", "-m", "test", "--json"); !strings.Contains(got, "apps/api") {
				t.Fatal(got)
			}
			if got := mustGit(t, filepath.Join(root, "apps", "api"), "status", "--porcelain"); got != "" {
				t.Fatal(got)
			}
			if _, err := runWithErr(root, "view", "rm", "demo"); err == nil {
				t.Fatal("removed staged change")
			}
			if _, err := os.Stat(filepath.Join(v.Root, "lib", "data")); err != nil {
				t.Fatal("removed sibling before checking all")
			}
			mustGit(t, leaf, "restore", "--staged", "--worktree", "data")
			run(t, root, "view", "rm", "demo", "--dry-run")
			run(t, root, "view", "rm", "demo")
			if _, err := os.Stat(v.Root); !os.IsNotExist(err) {
				t.Fatal("view left behind")
			}
			if got := mustGit(t, root, "status", "--porcelain"); got != "" {
				t.Fatal(got)
			}
			if _, err := runWithErr(root, args...); err == nil {
				t.Fatal("overwrote retained branch")
			}
		})
	}
}

func TestViewBoundaryAndCleanupGuards(t *testing.T) {
	root, base := viewFixture(t)
	run(t, root, "config", "--global", "set", "view.baseDir", base)
	t.Setenv("AGENT_REPOS_VIEW_BASE_DIR", "")
	run(t, root, "config", "set", "view.parentMode", "worktree")
	run(t, root, "view", "create", "focus", "--tag", "go", "--branch", "topic")
	dir := strings.TrimSpace(run(t, root, "view", "path", "focus"))
	leaf := filepath.Join(dir, "apps", "api")
	if mustGit(t, dir, "branch", "--show-current") != "topic" {
		t.Fatal("parent setting not applied")
	}
	// The nested manifest, tracked full parent manifest and local links must not expand selection.
	write(t, leaf, "agent-repos.yaml", "version: 1\nrepos:\n  private: {url: /unselected}\n")
	write(t, dir, "agent-repos.local.yaml", fmt.Sprintf("links:\n  external/extra: %q\n", filepath.Join(root, "other")))
	if got := run(t, leaf, "list"); got != "apps/api\n" {
		t.Fatal(got)
	}
	cmd := NewCommand()
	c, _, _ := cmd.Find([]string{"status"})
	cmd.PersistentFlags().Set("directory", leaf)
	choices, _ := completeSelectors(c, nil, "")
	if strings.Join(choices, ",") != "apps/api" {
		t.Fatal(choices)
	}
	for _, args := range [][]string{{"--top", "status"}, {"init"}, {"hooks", "install"}, {"logs", "--all"}, {"run", "missing"}, {"sync", "--locked"}, {"commit", "other", "--dry-run"}, {"catalog", "--write", "README.md"}} {
		if _, err := runWithErr(leaf, args...); err == nil {
			t.Fatal("out-of-bound action accepted", args)
		}
	}
	t.Run("inside", func(t *testing.T) {
		t.Chdir(leaf)
		if _, err := runWithErr(root, "list"); err == nil {
			t.Fatal("escaped by -C")
		}
		if got := run(t, leaf, "root"); strings.TrimSpace(got) != dir {
			t.Fatal(got)
		}
	})
	if _, err := runWithErr(root, "view", "rm", "focus"); err == nil {
		t.Fatal("deleted untracked files")
	}
	for _, path := range []string{filepath.Join(dir, "agent-repos.local.yaml"), filepath.Join(leaf, "agent-repos.yaml")} {
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
	write(t, leaf, "local.tmp", "keep")
	exclude := mustGit(t, leaf, "rev-parse", "--path-format=absolute", "--git-path", "info/exclude")
	if err := os.WriteFile(exclude, []byte("local.tmp\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := runWithErr(root, "view", "rm", "focus"); err == nil || !strings.Contains(err.Error(), "ignored") {
		t.Fatal("ignored content not blocked", err)
	}
	if err := os.Remove(filepath.Join(leaf, "local.tmp")); err != nil {
		t.Fatal(err)
	}
	advance(t, leaf, "new")
	if _, err := runWithErr(root, "view", "rm", "focus", "--dry-run"); err == nil || !strings.Contains(err.Error(), "unpushed") {
		t.Fatal(err)
	}
}

func TestViewValidationAndLocks(t *testing.T) {
	root, base := viewFixture(t)
	for _, args := range [][]string{{"../escape", "lib"}, {"test", "."}, {"test", "lib", "--base-dir", root}, {"test", "lib", "--parent-mode", "symlink"}, {"test", "lib", "--branch", "main"}, {"test"}, {"test", "lib", "--branch", "../invalid"}} {
		if _, err := runWithErr(root, append([]string{"view", "create"}, args...)...); err == nil {
			t.Fatal(args)
		}
	}
	if _, err := os.Stat(base); !os.IsNotExist(err) {
		t.Fatal(err)
	}
	unlock, err := view.Lock(root, "busy")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := runWithErr(root, "view", "create", "busy", "lib"); err == nil {
		t.Fatal("lock ignored")
	}
	unlock()
	run(t, root, "view", "create", "busy", "lib")
	dir := strings.TrimSpace(run(t, root, "view", "path", "busy"))
	leaf := filepath.Join(dir, "lib")
	moved := filepath.Join(dir, "old")
	if err := os.Rename(leaf, moved); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, "other"), leaf); err == nil {
		if _, err := runWithErr(root, "view", "rm", "busy"); err == nil {
			t.Fatal("followed substituted link")
		}
		if _, err := runWithErr(dir, "list"); err == nil {
			t.Fatal("accepted substituted member")
		}
		if err := os.Remove(leaf); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Rename(moved, leaf); err != nil {
		t.Fatal(err)
	}
	run(t, root, "view", "rm", "busy")
}

func TestViewNestedLeafAndNoParent(t *testing.T) {
	root, _ := viewFixture(t)
	hub := filepath.Join(root, "lib")
	other := filepath.Join(root, "other")
	write(t, hub, "agent-repos.yaml", fmt.Sprintf("version: 1\nrepos:\n  nested: {url: %q, branch: main}\n", other))
	run(t, hub, "init")
	leaf := filepath.Join(hub, "nested")
	t.Run("nearest", func(t *testing.T) {
		t.Chdir(leaf)
		for _, tc := range []struct {
			args []string
			want string
		}{{[]string{"root"}, hub}, {[]string{"--top", "root"}, root}, {[]string{"--no-parent", "root"}, leaf}} {
			cmd := NewCommand()
			cmd.SetArgs(tc.args)
			var buf strings.Builder
			cmd.SetOut(&buf)
			if err := cmd.Execute(); err != nil || strings.TrimSpace(buf.String()) != tc.want {
				t.Fatal(tc, buf.String(), err)
			}
		}
		t.Setenv("AGENT_REPOS_NO_UPWARD", "1")
		if _, err := runWithErr(root, "--top", "root"); err == nil {
			t.Fatal("conflicting flags accepted")
		}
	})
	if _, err := runWithErr(root, "view", "create", "bad", "lib"); err == nil {
		t.Fatal("overlap accepted")
	}
	for _, source := range []string{hub, root} {
		arg := "nested"
		if source == root {
			arg = "lib/nested"
		}
		name := "nested"
		run(t, source, "view", "create", name, arg, "--branch", filepath.Base(source)+"-test")
		dir := strings.TrimSpace(run(t, source, "view", "path", name))
		if got := run(t, dir, "list"); strings.TrimSpace(got) != arg {
			t.Fatal(got)
		}
	}
	run(t, root, "view", "rm", "nested")
	run(t, hub, "view", "rm", "nested")
}

func TestViewParentCollisionAndOverrides(t *testing.T) {
	root, base := viewFixture(t)
	// A tracked path can collide with a currently untracked child checkout
	// even when the parent working tree no longer contains the tracked file.
	child := filepath.Join(root, "lib")
	backup := filepath.Join(filepath.Dir(root), "lib-backup")
	if err := os.Rename(child, backup); err != nil {
		t.Fatal(err)
	}
	write(t, root, "lib", "tracked")
	mustGit(t, root, "add", "-f", "lib")
	mustGit(t, root, "commit", "-qm", "collision")
	if err := os.Remove(child); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(backup, child); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AGENT_REPOS_VIEW_PARENT_MODE", "worktree")
	if _, err := runWithErr(root, "view", "create", "conflict", "lib", "--dry-run"); err == nil {
		t.Fatal("accepted tracked collision")
	}
	alt := filepath.Join(filepath.Dir(base), "alternative")
	var v view.View
	out := run(t, root, "view", "create", "other", "apps/api", "--base-dir", alt, "--parent-mode", "directory", "--dry-run", "--json")
	if err := json.Unmarshal([]byte(out), &v); err != nil || v.ParentMode != "directory" || filepath.Dir(filepath.Dir(v.Root)) != alt {
		t.Fatal(out, err)
	}
	if _, err := os.Stat(alt); !os.IsNotExist(err) {
		t.Fatal(err)
	}
}
