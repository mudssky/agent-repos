package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func setup(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("LANG", "C")
	t.Setenv("LC_ALL", "C")
	t.Setenv("AGENT_REPOS_LANG", "")
	t.Setenv("AGENT_REPOS_CONFIG", filepath.Join(dir, "global-config.yaml"))
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_AUTHOR_NAME", "Test")
	t.Setenv("GIT_AUTHOR_EMAIL", "test@example.com")
	t.Setenv("GIT_COMMITTER_NAME", "Test")
	t.Setenv("GIT_COMMITTER_EMAIL", "test@example.com")
	t.Setenv("GIT_ALLOW_PROTOCOL", "file")
	return dir
}
func mustGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := git(dir, args...)
	if err != nil {
		t.Fatal(err)
	}
	return out
}
func write(t *testing.T, dir, name, data string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0644); err != nil {
		t.Fatal(err)
	}
}
func seed(t *testing.T, base, name string) string {
	t.Helper()
	d := filepath.Join(base, name)
	mustGit(t, base, "init", "-q", "-b", "main", d)
	advance(t, d, "start")
	return d
}
func advance(t *testing.T, dir, content string) string {
	t.Helper()
	write(t, dir, "data", content)
	mustGit(t, dir, "add", "data")
	mustGit(t, dir, "commit", "-qm", content)
	return mustGit(t, dir, "rev-parse", "HEAD")
}
func run(t *testing.T, dir string, args ...string) string {
	t.Helper()
	c := command()
	c.SetArgs(append([]string{"-C", dir}, args...))
	var buf bytes.Buffer
	c.SetOut(&buf)
	if err := c.Execute(); err != nil {
		t.Fatal(err)
	}
	return buf.String()
}

func TestManifestInitStatusAndGroups(t *testing.T) {
	d := setup(t)
	root := seed(t, d, "root")
	web := seed(t, d, "web.git")
	api := seed(t, d, "backend.git")
	write(t, root, "repos.yaml", fmt.Sprintf(`version: 1
defaults: {remote: team, branch: main}
remotes: {team: %q}
repos:
  apps/web: {}
  apps/api: {repo: backend}
groups: {product: ["apps/*"]}
`, d))
	if got := run(t, root, "status", "@product"); strings.Count(got, "missing") != 2 || exists(filepath.Join(root, "apps")) {
		t.Fatal(got)
	}
	run(t, root, "init")
	run(t, root, "init")
	data, err := os.ReadFile(filepath.Join(root, ".gitignore"))
	if err != nil || string(data) != "/apps/api/\n/apps/web/\n" {
		t.Fatalf("%s %v", data, err)
	}
	var repos []repository
	if err := json.Unmarshal([]byte(run(t, root, "status", "apps", "--json")), &repos); err != nil || len(repos) != 2 || repos[0].Path != "apps/api" || repos[1].Branch != "main" {
		t.Fatalf("%v %v", repos, err)
	}
	if got := run(t, root, "workspace", "apps/api"); !strings.Contains(got, "apps/api") || strings.Contains(got, "apps/web") {
		t.Fatal(got)
	}
	checkout := filepath.Join(root, "apps/api")
	before := mustGit(t, checkout, "rev-parse", "HEAD")
	want := advance(t, api, "api next")
	advance(t, web, "web next")
	write(t, filepath.Join(root, "apps/web"), "untracked", "local")
	cmd := command()
	cmd.SetArgs([]string{"-C", root, "sync", "@product"})
	if err := cmd.Execute(); err == nil || !strings.Contains(err.Error(), "local changes") {
		t.Fatal(err)
	}
	if mustGit(t, checkout, "rev-parse", "HEAD") != before {
		t.Fatal("partial fast-forward")
	}
	run(t, root, "sync", "apps/api")
	if mustGit(t, checkout, "rev-parse", "HEAD") != want {
		t.Fatal("failed fast-forward")
	}
	local := advance(t, checkout, "private")
	advance(t, api, "remote")
	cmd = command()
	cmd.SetArgs([]string{"-C", root, "sync", "apps/api"})
	if err := cmd.Execute(); err == nil || !strings.Contains(err.Error(), "diverged") {
		t.Fatal(err)
	}
	if mustGit(t, checkout, "rev-parse", "HEAD") != local {
		t.Fatal("lost local commit")
	}
}

func TestPureSubmodulesAndNestedManifest(t *testing.T) {
	d := setup(t)
	parent := seed(t, d, "parent")
	source := seed(t, d, "source")
	leaf := seed(t, d, "leaf")
	write(t, source, "repos.yaml", fmt.Sprintf("version: 1\nrepos:\n  leaf: {url: %q}\n", leaf))
	write(t, source, ".gitignore", "/leaf/\n")
	mustGit(t, source, "add", "repos.yaml", ".gitignore")
	mustGit(t, source, "commit", "-qm", "nested manifest")
	mustGit(t, parent, "submodule", "add", "-b", "main", source, "libs/shared")
	mustGit(t, parent, "config", "--file", ".gitmodules", "submodule.libs/shared.ignore", "all")
	mustGit(t, parent, "config", "--file", ".gitmodules", "submodule.libs/shared.update", "none")
	mustGit(t, parent, "add", ".gitmodules")
	mustGit(t, parent, "commit", "-qm", "submodule")
	root := filepath.Join(d, "fresh")
	mustGit(t, d, "clone", parent, root)
	if out := run(t, root, "init"); strings.Contains(out, "shared") || exists(filepath.Join(root, "repos.yaml")) {
		t.Fatal(out)
	}
	mustGit(t, root, "config", "submodule.libs/shared.update", "checkout")
	if out := run(t, root, "tree"); !strings.Contains(out, "missing") {
		t.Fatal(out)
	}
	original := mustGit(t, root, "write-tree")
	run(t, root, "init")
	shared := filepath.Join(root, "libs/shared")
	if !exists(filepath.Join(shared, "leaf/.git")) {
		t.Fatal("missing nested manifest clone")
	}
	if mustGit(t, shared, "branch", "--show-current") != "" {
		t.Fatal("init must respect pin")
	}
	mustGit(t, shared, "branch", "-d", "main")
	latest := advance(t, source, "published")
	result := run(t, root, "sync")
	if !strings.Contains(result, "snapshot differs") || mustGit(t, shared, "rev-parse", "HEAD") != latest || mustGit(t, shared, "branch", "--show-current") != "main" {
		t.Fatal(result)
	}
	if mustGit(t, root, "write-tree") != original {
		t.Fatal("changed parent index")
	}
	// Stage the exact pin even when Git honors ignore=all during git add.
	mustGit(t, root, "update-index", "--cacheinfo", "160000", latest, "libs/shared")
	if mustGit(t, root, "rev-parse", ":libs/shared") != latest {
		t.Fatal("fixture did not stage the new pin")
	}
	w, err := discover(root, false)
	if err != nil {
		t.Fatal(err)
	}
	if !w.repos[0].Staged || w.repos[0].blocker() == "" {
		t.Fatal("hidden staged gitlink")
	}
	write(t, root, "repos.yaml", fmt.Sprintf("version: 1\nrepos:\n  libs/shared: {url: %q}\n", source))
	if _, err := discover(root, false); err == nil {
		t.Fatal("accepted duplicate sources")
	}
}

func TestUnsafeManifest(t *testing.T) {
	d := setup(t)
	root := seed(t, d, "root")
	if err := os.Symlink(d, filepath.Join(root, "outside")); err != nil {
		t.Skip(err)
	}
	for _, decl := range []string{"../escape", ".git/config", "outside/escape", "a/../b", "."} {
		write(t, root, "repos.yaml", fmt.Sprintf("version: 1\nrepos:\n  %q: {url: %q}\n", decl, root))
		if _, err := discover(root, true); err == nil {
			t.Errorf("accepted %q", decl)
		}
	}
	if exists(filepath.Join(d, "escape")) {
		t.Fatal("path escaped")
	}
	write(t, root, "repos.yaml", "version: 1\nrepoz: {}\n")
	if _, err := discover(root, false); err == nil {
		t.Fatal("accepted typo")
	}
}

func TestExistingCloneOriginMismatch(t *testing.T) {
	d := setup(t)
	root := seed(t, d, "root")
	child := seed(t, root, "child")
	mustGit(t, child, "remote", "add", "origin", "https://example.com/one")
	write(t, root, "repos.yaml", "version: 1\nrepos:\n  child: {url: https://example.com/two}\n")
	if _, err := discover(root, true); err == nil || !strings.Contains(err.Error(), "origin differs") {
		t.Fatal(err)
	}
	if exists(filepath.Join(root, ".gitignore")) {
		t.Fatal("hid another repository")
	}
}

func TestLockedSubmoduleWithoutManifestOrBranch(t *testing.T) {
	d := setup(t)
	origin := seed(t, d, "origin")
	lib := seed(t, d, "lib")
	pin := mustGit(t, lib, "rev-parse", "HEAD")
	mustGit(t, origin, "submodule", "add", lib, "vendor/lib")
	mustGit(t, origin, "commit", "-qm", "record pin")
	root := filepath.Join(d, "root")
	mustGit(t, d, "clone", origin, root)
	latest := advance(t, lib, "tip")
	run(t, root, "sync", "--locked")
	child := filepath.Join(root, "vendor/lib")
	if mustGit(t, child, "rev-parse", "HEAD") != pin || exists(filepath.Join(root, "repos.yaml")) {
		t.Fatal("did not honor pure Git layout")
	}
	run(t, root, "sync")
	if mustGit(t, child, "rev-parse", "HEAD") != pin {
		t.Fatal("guessed a branch")
	}
	mustGit(t, child, "switch", "main")
	if mustGit(t, child, "rev-parse", "HEAD") != latest {
		t.Fatal("unexpected test fixture")
	}
	write(t, child, "data", "local")
	if err := restorePins(root, 0); err == nil {
		t.Fatal("discarded edits")
	}
	mustGit(t, child, "restore", "data")
	run(t, root, "sync", "--locked")
	if mustGit(t, child, "rev-parse", "HEAD") != pin || mustGit(t, child, "rev-parse", "main") != latest {
		t.Fatal("changed the local branch")
	}
	detached := advance(t, child, "unpublished")
	if err := restorePins(root, 0); err == nil || mustGit(t, child, "rev-parse", "HEAD") != detached {
		t.Fatal("lost detached HEAD")
	}
	mustGit(t, root, "config", "-f", ".gitmodules", "submodule.vendor/lib.branch", "main")
	w, err := discover(root, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := syncRepos(w.repos[1:]); err == nil || !strings.Contains(err.Error(), "detached HEAD") {
		t.Fatalf("detached guard: %v", err)
	}
}

func TestNestedManifests(t *testing.T) {
	d := setup(t)
	app := seed(t, d, "app")
	sdk := seed(t, d, "sdk")
	write(t, app, "repos.yaml", fmt.Sprintf("version: 1\nrepos:\n  libs/sdk: {url: %q, branch: main}\ngroups:\n  deps: ['libs/*']\n", sdk))
	mustGit(t, app, "add", "repos.yaml")
	mustGit(t, app, "commit", "-qm", "manifest")
	root := seed(t, d, "root")
	write(t, root, "repos.yaml", fmt.Sprintf("version: 1\nrepos:\n  app: {url: %q}\n", app))
	run(t, root, "init")
	if out := run(t, root, "status", "@app/deps"); !strings.Contains(out, "app/libs/sdk") {
		t.Fatal(out)
	}
	if got := run(t, root, "prompt"); !strings.Contains(got, "Do not modify") || strings.Contains(got, sdk) {
		t.Fatal(got)
	}
	write(t, root, "repos.yaml", fmt.Sprintf("version: 1\nrepos:\n  app: {url: %q}\n  app/libs/sdk: {url: %q}\n", app, sdk))
	if _, err := discover(root, false); err == nil {
		t.Fatal("duplicate nested owner")
	}
}

func TestLocalSubmoduleBranchAndDetachedParent(t *testing.T) {
	d := setup(t)
	root := seed(t, d, "root")
	lib := seed(t, d, "lib")
	mustGit(t, root, "submodule", "add", "-b", "main", lib, "lib")
	mustGit(t, root, "commit", "-qm", "pin")
	mustGit(t, root, "config", "submodule.lib.branch", ".")
	w, err := discover(root, false)
	if err != nil || w.repos[1].Target != "main" {
		t.Fatalf("local branch override: %v %v", w, err)
	}
	mustGit(t, root, "switch", "--detach")
	if got := run(t, root, "sync", "--locked"); !strings.Contains(got, "parent branch required") {
		t.Fatal(got)
	}
	w, err = discover(root, false)
	if err != nil || w.repos[1].blocker() == "" {
		t.Fatalf("cannot infer a branch: %v %v", w, err)
	}
}

func TestMultiSelectorsExactAndFiles(t *testing.T) {
	d := setup(t)
	root := seed(t, d, "root")
	app := seed(t, d, "app")
	sdk := seed(t, d, "sdk")
	extra := seed(t, d, "extra")
	write(t, app, "repos.yaml", fmt.Sprintf("version: 1\nrepos:\n  libs/sdk: {url: %q, branch: main}\n", sdk))
	mustGit(t, app, "add", "repos.yaml")
	mustGit(t, app, "commit", "-qm", "manifest")
	write(t, root, "repos.yaml", fmt.Sprintf("version: 1\nrepos:\n  app: {url: %q, branch: main}\n  extra: {url: %q, branch: main}\ngroups:\n  edge: ['extra']\n", app, extra))
	run(t, root, "init")
	mustGit(t, root, "add", "repos.yaml", ".gitignore")
	mustGit(t, root, "commit", "-qm", "workspace")

	// Multi-path + group selection preserves discovery order and deduplicates.
	var repos []repository
	if err := json.Unmarshal([]byte(run(t, root, "status", "@edge", "app/libs/sdk", "extra", "--json")), &repos); err != nil {
		t.Fatal(err)
	}
	if len(repos) != 2 || repos[0].Path != "app/libs/sdk" || repos[1].Path != "extra" {
		t.Fatalf("unexpected multi-selector result: %+v", repos)
	}

	// Exact root '.' selects only root, not children.
	repos = nil
	if err := json.Unmarshal([]byte(run(t, root, "status", "--exact", ".", "--json")), &repos); err != nil {
		t.Fatal(err)
	}
	if len(repos) != 1 || repos[0].Path != "." {
		t.Fatalf("expected only root with --exact ., got %+v", repos)
	}

	// Exact intermediate parent selects only 'app', excluding 'app/libs/sdk'.
	repos = nil
	if err := json.Unmarshal([]byte(run(t, root, "status", "--exact", "app", "--json")), &repos); err != nil {
		t.Fatal(err)
	}
	if len(repos) != 1 || repos[0].Path != "app" {
		t.Fatalf("expected only app with --exact app, got %+v", repos)
	}

	// --exact with no selectors or an unmatched selector in a list fails cleanly.
	for _, bad := range [][]string{{"status", "--exact"}, {"status", "extra", "missing/repo"}} {
		cmd := command()
		cmd.SetArgs(append([]string{"-C", root}, bad...))
		if err := cmd.Execute(); err == nil {
			t.Fatalf("expected error for %v", bad)
		}
	}

	// Exact commit on '.' does not commit staged changes in child repos.
	stage(t, root, "data", "root-only")
	stage(t, filepath.Join(root, "extra"), "data", "child-staged")
	run(t, root, "commit", "--exact", ".", "-m", "root only")
	if mustGit(t, root, "show", "HEAD:data") != "root-only" {
		t.Fatal("root did not commit")
	}
	if mustGit(t, filepath.Join(root, "extra"), "show", "HEAD:data") == "child-staged" {
		t.Fatal("exact root commit leaked into child")
	}

	// Unstaged and untracked files are omitted by default and included with --files.
	write(t, root, "data", "unstaged edit")
	write(t, root, "new file.txt", "untracked")
	if got := run(t, root, "status", "--exact", ".", "--json"); strings.Contains(got, "unstagedFiles") || strings.Contains(got, "untrackedFiles") {
		t.Fatalf("default json should omit file lists: %s", got)
	}
	repos = nil
	if err := json.Unmarshal([]byte(run(t, root, "status", "--exact", ".", "--files", "--json")), &repos); err != nil {
		t.Fatal(err)
	}
	if len(repos) != 1 || len(repos[0].UnstagedFiles) != 1 || repos[0].UnstagedFiles[0] != "data" || len(repos[0].UntrackedFiles) != 1 || repos[0].UntrackedFiles[0] != "new file.txt" {
		t.Fatalf("unexpected --files output: %+v", repos)
	}
	if text := run(t, root, "--files"); !strings.Contains(text, `"new file.txt"`) || !strings.Contains(text, `"data"`) {
		t.Fatalf("missing file names in overview --files: %s", text)
	}
}
