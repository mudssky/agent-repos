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
