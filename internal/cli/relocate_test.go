//go:build linux || darwin

package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mudssky/agent-repos/internal/gitx"
	"github.com/mudssky/agent-repos/internal/ops"
)

const relocationManifest = `version: 1
defaults: {remote: forge}
remotes: {forge: "https://forge.example/team"}
repos:
  apps/renamed: {repo: app}
  tools/other: {}
`

func relocationFixture(t *testing.T) (root, base, src string) {
	t.Helper()
	d := setup(t)
	root = seed(t, d, "workspace")
	write(t, root, "agent-repos.yaml", relocationManifest)
	base = filepath.Join(d, "old")
	src = seed(t, d, filepath.Join("old", "old-app"))
	mustGit(t, src, "remote", "add", "origin", "git@forge.example:team/app.git")
	return root, base, src
}

func relocateRows(t *testing.T, root string, args ...string) []ops.Relocation {
	t.Helper()
	out := run(t, root, append([]string{"relocate", "--json"}, args...)...)
	var r ops.RelocateReport
	if err := json.Unmarshal([]byte(out), &r); err != nil {
		t.Fatal(err)
	}
	return r.Entries
}

func TestRelocatePreservesCheckout(t *testing.T) {
	t.Parallel()
	root, base, src := relocationFixture(t)
	stage(t, src, "staged", "staged")
	write(t, src, "data", "dirty")
	write(t, src, ".gitignore", "ignored\n")
	write(t, src, "ignored", "keep")
	head := mustGit(t, src, "rev-parse", "HEAD")
	before := mustGit(t, src, "status", "--porcelain", "--ignored")
	rows := relocateRows(t, root, "--from", base)
	if len(rows) != 2 || rows[0].Status != "move" || rows[1].Status != "missing" || gitx.Exists(filepath.Join(root, "apps")) {
		t.Fatalf("bad preview: %+v", rows)
	}
	out := run(t, root, "relocate", "--from", base, "--apply")
	if !strings.Contains(out, "MOVED") || !strings.Contains(out, "sync --dry-run --exact") {
		t.Fatal(out)
	}
	dst := filepath.Join(root, "apps", "renamed")
	if gitx.Exists(src) || mustGit(t, dst, "rev-parse", "HEAD") != head || mustGit(t, dst, "status", "--porcelain", "--ignored") != before {
		t.Fatal("checkout changed")
	}
	data, err := os.ReadFile(filepath.Join(root, "agent-repos.yaml"))
	if err != nil || string(data) != relocationManifest || gitx.Exists(filepath.Join(root, ".gitignore")) {
		t.Fatal("workspace files changed")
	}
	if rows = relocateRows(t, root, "--from", base, "--apply"); rows[0].Status != "exists" {
		t.Fatalf("rerun: %+v", rows)
	}
}

func TestRelocateRejectsAmbiguousAndUnsafe(t *testing.T) {
	for _, test := range []string{"occupied", "duplicate", "worktree", "submodules", "nested", "alias", "target duplicate"} {
		t.Run(test, func(t *testing.T) {
			root, base, src := relocationFixture(t)
			args := []string{"--from", base, "--apply"}
			switch test {
			case "occupied":
				if err := os.MkdirAll(filepath.Join(root, "apps", "renamed"), 0o750); err != nil {
					t.Fatal(err)
				}
			case "duplicate":
				other := seed(t, filepath.Dir(root), "another")
				mustGit(t, other, "remote", "add", "origin", "https://forge.example/team/app")
				args = append(args, "--from", other)
			case "worktree":
				mustGit(t, src, "worktree", "add", "--detach", filepath.Join(filepath.Dir(root), "linked"))
			case "submodules":
				write(t, src, ".gitmodules", "")
			case "nested":
				seed(t, src, "child")
			case "alias":
				mustGit(t, src, "remote", "set-url", "origin", "https://user:private-value@old.example/team/app")
			case "target duplicate":
				write(t, root, "agent-repos.yaml", relocationManifest+"  duplicate: {repo: app}\n")
			}
			rows := relocateRows(t, root, args...)
			if !gitx.Exists(src) {
				t.Fatal("unexpected move")
			}
			if test == "alias" {
				if rows[0].Status != "unknown" || strings.Contains(run(t, root, "relocate", "--from", base, "--json"), "private-value") {
					t.Fatal("unknown origin mishandled")
				}
				t.Setenv("GIT_CONFIG_COUNT", "1")
				t.Setenv("GIT_CONFIG_KEY_0", "url.https://forge.example/.insteadOf")
				t.Setenv("GIT_CONFIG_VALUE_0", "https://user:private-value@old.example/")
				if relocateRows(t, root, "--from", base)[0].Status != "move" {
					t.Fatal("explicit Git alias ignored")
				}
			} else if rows[0].Status != "conflict" {
				t.Fatalf("wanted conflict: %+v", rows)
			}
		})
	}
}

func TestRelocateRejectsPathEscape(t *testing.T) {
	t.Parallel()
	root, base, src := relocationFixture(t)
	for _, paths := range [][]string{nil, {"--from", root}, {"--from", filepath.Dir(root)}, {"--from", base, "--from", src}} {
		if _, err := runWithErr(root, append([]string{"relocate", "--apply"}, paths...)...); err == nil {
			t.Fatalf("accepted %v", paths)
		}
	}
	if err := os.Symlink(base, filepath.Join(root, "apps")); err != nil {
		t.Fatal(err)
	}
	if _, err := runWithErr(root, "relocate", "--from", base, "--apply"); err == nil || !gitx.Exists(src) {
		t.Fatal("accepted symlink escape")
	}
}

func assertCommonDir(t *testing.T, wtDir, wantGitDir string) {
	t.Helper()
	got := mustGit(t, wtDir, "rev-parse", "--git-common-dir")
	if !filepath.IsAbs(got) {
		got = filepath.Join(wtDir, got)
	}
	gotReal, err := filepath.EvalSymlinks(got)
	if err != nil {
		t.Fatalf("eval got common dir %q: %v", got, err)
	}
	wantReal, err := filepath.EvalSymlinks(wantGitDir)
	if err != nil {
		t.Fatalf("eval want git dir %q: %v", wantGitDir, err)
	}
	if filepath.Clean(gotReal) != filepath.Clean(wantReal) {
		t.Fatalf("worktree %q common dir = %q, want %q", wtDir, gotReal, wantReal)
	}
}

func TestRelocateWithWorktreesRepairsInsideAndOutside(t *testing.T) {
	t.Parallel()
	root, base, src := relocationFixture(t)
	outsideWT := filepath.Join(filepath.Dir(root), "ext-wt")
	insideWT := filepath.Join(src, "local", "worktrees", "in-wt")

	mustGit(t, src, "worktree", "add", "-b", "feat/ext", outsideWT)
	mustGit(t, src, "worktree", "add", "-b", "feat/in", insideWT)
	write(t, outsideWT, "ext-dirty.txt", "keep-outside")
	write(t, insideWT, "in-dirty.txt", "keep-inside")

	outsideBefore := mustGit(t, outsideWT, "status", "--porcelain")
	insideBefore := mustGit(t, insideWT, "status", "--porcelain")

	// Dry-run preview reports inside/outside counts without moving files.
	preview := relocateRows(t, root, "--from", base, "--with-worktrees")
	if preview[0].Status != "move" || preview[0].InsideWorktrees != 1 || preview[0].OutsideWorktrees != 1 {
		t.Fatalf("unexpected preview: %+v", preview[0])
	}
	if !gitx.Exists(src) {
		t.Fatal("dry-run moved source")
	}

	// Apply moves source and repairs both outside and inside worktrees.
	applied := relocateRows(t, root, "--from", base, "--with-worktrees", "--apply")
	if applied[0].Status != "moved" || len(applied[0].Repaired) != 2 {
		t.Fatalf("unexpected apply result: %+v", applied[0])
	}

	dst := filepath.Join(root, "apps", "renamed")
	movedInsideWT := filepath.Join(dst, "local", "worktrees", "in-wt")
	if gitx.Exists(src) || !gitx.Exists(dst) || !gitx.Exists(movedInsideWT) {
		t.Fatal("expected relocated repo and in-tree worktree at destination")
	}

	dstGitDir := filepath.Join(dst, ".git")
	assertCommonDir(t, outsideWT, dstGitDir)
	assertCommonDir(t, movedInsideWT, dstGitDir)

	if mustGit(t, outsideWT, "status", "--porcelain") != outsideBefore {
		t.Fatal("outside worktree status changed after relocate")
	}
	if mustGit(t, movedInsideWT, "status", "--porcelain") != insideBefore {
		t.Fatal("inside worktree status changed after relocate")
	}

	// Verify both worktrees remain fully usable for new Git commits after relocation.
	mustGit(t, outsideWT, "add", "ext-dirty.txt")
	mustGit(t, outsideWT, "commit", "-q", "-m", "commit in outside wt")
	mustGit(t, movedInsideWT, "add", "in-dirty.txt")
	mustGit(t, movedInsideWT, "commit", "-q", "-m", "commit in inside wt")
}

func TestRelocateWithWorktreesSubmodulesAndMissing(t *testing.T) {
	t.Parallel()
	root, base, src := relocationFixture(t)
	subOrigin := seed(t, filepath.Dir(root), "sub-origin")

	// Add a real relative-path submodule using local file protocol.
	mustGit(t, src, "-c", "protocol.file.allow=always", "submodule", "add", "-q", subOrigin, "submod")
	mustGit(t, src, "commit", "-q", "-m", "add submodule")

	subDir := filepath.Join(src, "submod")
	subOutsideWT := filepath.Join(filepath.Dir(root), "sub-ext-wt")
	subInsideWT := filepath.Join(src, "local", "worktrees", "sub-in-wt")
	subMissingWT := filepath.Join(filepath.Dir(root), "sub-gone-wt")

	mustGit(t, subDir, "worktree", "add", "-b", "sub/ext", subOutsideWT)
	mustGit(t, subDir, "worktree", "add", "-b", "sub/in", subInsideWT)
	mustGit(t, subDir, "worktree", "add", "-b", "sub/gone", subMissingWT)
	if err := os.RemoveAll(subMissingWT); err != nil {
		t.Fatal(err)
	}
	// Also place a self-contained nested Git cache repo inside src.
	cacheDir := filepath.Join(src, ".cache-verify")
	if err := os.MkdirAll(cacheDir, 0o750); err != nil {
		t.Fatal(err)
	}
	seed(t, cacheDir, "nested-ok")

	applied := relocateRows(t, root, "--from", base, "--with-worktrees", "--apply")
	if applied[0].Status != "moved" || applied[0].Submodules != 1 || applied[0].InsideWorktrees != 1 || applied[0].OutsideWorktrees != 1 || len(applied[0].Repaired) != 2 {
		t.Fatalf("unexpected submodule relocate result: %+v", applied[0])
	}
	if len(applied[0].Warnings) < 2 {
		t.Fatalf("expected warnings for missing worktree and nested repo, got: %+v", applied[0].Warnings)
	}

	dst := filepath.Join(root, "apps", "renamed")
	dstSubModGitDir := filepath.Join(dst, ".git", "modules", "submod")
	movedSubInsideWT := filepath.Join(dst, "local", "worktrees", "sub-in-wt")

	assertCommonDir(t, subOutsideWT, dstSubModGitDir)
	assertCommonDir(t, movedSubInsideWT, dstSubModGitDir)
	if out := mustGit(t, filepath.Join(dst, "submod"), "status", "--porcelain"); out != "" {
		t.Fatalf("unexpected dirty submodule after relocate: %q", out)
	}
}

func TestRelocateWithWorktreesRejectsUnsafeCases(t *testing.T) {
	t.Parallel()
	t.Run("external linked worktree inside source", func(t *testing.T) {
		root, base, src := relocationFixture(t)
		extRepo := seed(t, filepath.Dir(root), "ext-owner")
		mustGit(t, extRepo, "worktree", "add", "--detach", filepath.Join(src, "borrowed-wt"))
		rows := relocateRows(t, root, "--from", base, "--with-worktrees", "--apply")
		if rows[0].Status != "conflict" || !gitx.Exists(src) {
			t.Fatalf("expected conflict for foreign worktree inside src: %+v", rows[0])
		}
	})

	t.Run("active worktree index lock", func(t *testing.T) {
		root, base, src := relocationFixture(t)
		extWT := filepath.Join(filepath.Dir(root), "locked-wt")
		mustGit(t, src, "worktree", "add", "--detach", extWT)
		write(t, src, filepath.Join(".git", "worktrees", "locked-wt", "index.lock"), "")
		rows := relocateRows(t, root, "--from", base, "--with-worktrees", "--apply")
		if rows[0].Status != "conflict" || !gitx.Exists(src) {
			t.Fatalf("expected conflict for locked worktree: %+v", rows[0])
		}
	})

	t.Run("submodule with absolute gitdir", func(t *testing.T) {
		root, base, src := relocationFixture(t)
		subOrigin := seed(t, filepath.Dir(root), "sub-abs")
		mustGit(t, src, "-c", "protocol.file.allow=always", "submodule", "add", "-q", subOrigin, "submod")
		mustGit(t, src, "commit", "-q", "-m", "add submodule")
		absTarget := filepath.Join(src, ".git", "modules", "submod")
		write(t, src, filepath.Join("submod", ".git"), "gitdir: "+absTarget+"\n")
		rows := relocateRows(t, root, "--from", base, "--with-worktrees", "--apply")
		if rows[0].Status != "conflict" || !gitx.Exists(src) {
			t.Fatalf("expected conflict for absolute submodule gitdir: %+v", rows[0])
		}
	})
}

func TestRelocateLeaveSymlinkWithWorktrees(t *testing.T) {
	t.Parallel()
	root, base, src := relocationFixture(t)
	outsideWT := filepath.Join(filepath.Dir(root), "ext-link-wt")
	mustGit(t, src, "worktree", "add", "-b", "feat/link", outsideWT)

	// Dry-run preview marks compatSymlink without modifying source.
	preview := relocateRows(t, root, "--from", base, "--with-worktrees", "--leave-symlink")
	if preview[0].Status != "move" || preview[0].CompatSymlink != src {
		t.Fatalf("unexpected leave-symlink preview: %+v", preview[0])
	}
	if info, err := os.Lstat(src); err != nil || info.Mode()&os.ModeSymlink != 0 {
		t.Fatalf("dry-run should keep source as directory, err=%v", err)
	}

	// Apply relocates checkout, repairs worktree to real destination, then leaves compat symlink.
	applied := relocateRows(t, root, "--from", base, "--with-worktrees", "--leave-symlink", "--apply")
	if applied[0].Status != "moved" || applied[0].CompatSymlink != src || len(applied[0].Repaired) != 1 {
		t.Fatalf("unexpected leave-symlink apply result: %+v", applied[0])
	}

	dst := filepath.Join(root, "apps", "renamed")
	linkTarget, err := os.Readlink(src)
	if err != nil {
		t.Fatalf("expected compat symlink at %q: %v", src, err)
	}
	if filepath.Clean(linkTarget) != filepath.Clean(dst) {
		t.Fatalf("compat symlink target = %q, want %q", linkTarget, dst)
	}

	// Worktree must point directly to dst/.git, not through the legacy symlink.
	assertCommonDir(t, outsideWT, filepath.Join(dst, ".git"))
	rawWTGit, err := os.ReadFile(filepath.Join(outsideWT, ".git"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(rawWTGit), dst) {
		t.Fatalf("worktree .git should reference real dst %q, got %q", dst, string(rawWTGit))
	}

	// Rerunning relocate against parent --from skips the compat symlink and reports exists.
	rerun := relocateRows(t, root, "--from", base, "--with-worktrees", "--leave-symlink")
	if len(rerun) != 2 || rerun[0].Status != "exists" {
		t.Fatalf("unexpected rerun result with compat symlink present: %+v", rerun)
	}
}
