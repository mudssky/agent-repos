package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mudssky/agent-repos/internal/ops"
	"github.com/mudssky/agent-repos/internal/workspace"
)

func TestDefaultMissingAndCleanFoldingAndConfig(t *testing.T) {
	t.Parallel()
	base := setup(t)
	remotes := filepath.Join(base, "remotes")
	if err := os.MkdirAll(remotes, 0o750); err != nil {
		t.Fatal(err)
	}
	cleanRemote := seed(t, remotes, "clean")
	dirtyRemote := seed(t, remotes, "dirty")
	missingRemote := seed(t, remotes, "missing-a")

	root := seed(t, base, "ws")
	write(t, root, "agent-repos.yaml", fmt.Sprintf(`version: 1
defaults:
  remote: local
  branch: main
remotes:
  local: %s
repos:
  apps/clean:
    url: %s
  apps/dirty:
    url: %s
  apps/missing-a:
    url: %s
`, remotes, cleanRemote, dirtyRemote, missingRemote))
	mustGit(t, root, "add", "agent-repos.yaml")
	mustGit(t, root, "commit", "-qm", "manifest")
	run(t, root, "init", "apps/clean", "apps/dirty")
	mustGit(t, root, "add", ".gitignore")
	mustGit(t, root, "commit", "-qm", "gitignore")

	// Dirty apps/dirty so noteworthy + clean + missing all coexist.
	write(t, filepath.Join(root, "apps", "dirty"), "note.txt", "wip\n")

	// 1. Default status folds missing repo into footer summary line.
	stDefault := run(t, root, "--lang", "en", "status")
	if strings.Contains(stDefault, "apps/missing-a") {
		t.Fatalf("default status should fold missing repo, got:\n%s", stDefault)
	}
	if !strings.Contains(stDefault, "1 missing/uncloned repositories folded") {
		t.Fatalf("expected missing summary footer in default status, got:\n%s", stDefault)
	}
	if !strings.Contains(stDefault, "apps/dirty") || !strings.Contains(stDefault, "apps/clean") {
		t.Fatalf("expected active repos in default status, got:\n%s", stDefault)
	}

	// 2. --all and --missing expand missing repositories.
	stAll := run(t, root, "--lang", "en", "status", "--all")
	if !strings.Contains(stAll, "apps/missing-a") {
		t.Fatalf("--all should expand missing repo, got:\n%s", stAll)
	}
	stMissing := run(t, root, "--lang", "en", "status", "--missing")
	if !strings.Contains(stMissing, "apps/missing-a") || strings.Contains(stMissing, "apps/dirty") {
		t.Fatalf("--missing should show only missing repos, got:\n%s", stMissing)
	}

	// 3. Explicit selector shows the missing repository without needing --all.
	stExplicit := run(t, root, "--lang", "en", "status", "apps/missing-a")
	if !strings.Contains(stExplicit, "apps/missing-a") {
		t.Fatalf("explicit selector should display missing repo, got:\n%s", stExplicit)
	}

	// 4. --json keeps full repository list regardless of folding preferences.
	jsonOut := run(t, root, "status", "--json")
	var repos []workspace.Repository
	if err := json.Unmarshal([]byte(jsonOut), &repos); err != nil {
		t.Fatalf("unmarshal status --json: %v\n%s", err, jsonOut)
	}
	foundMissingJSON := false
	for _, r := range repos {
		if r.Path == "apps/missing-a" && r.Missing {
			foundMissingJSON = true
		}
	}
	if !foundMissingJSON {
		t.Fatalf("status --json must include missing repositories, got %+v", repos)
	}

	// 5. Configurable ui.showClean=summary and ui.showMissing=hide via config set.
	run(t, root, "config", "set", "ui.showClean", "summary")
	run(t, root, "config", "set", "ui.showMissing", "hide")
	stCfg := run(t, root, "--lang", "en", "status")
	if strings.Contains(stCfg, "apps/clean") {
		t.Fatalf("ui.showClean=summary should hide clean rows, got:\n%s", stCfg)
	}
	if !strings.Contains(stCfg, "clean repositories hidden") {
		t.Fatalf("ui.showClean=summary should print hidden clean summary, got:\n%s", stCfg)
	}
	if strings.Contains(stCfg, "missing/uncloned") || strings.Contains(stCfg, "apps/missing-a") {
		t.Fatalf("ui.showMissing=hide should suppress missing footer and rows, got:\n%s", stCfg)
	}
	if !strings.Contains(stCfg, "apps/dirty") {
		t.Fatalf("noteworthy repo must remain visible, got:\n%s", stCfg)
	}
}

func TestCloneCommandRefForkUpstreamAndRegister(t *testing.T) {
	t.Parallel()
	base := setup(t)
	remotes := filepath.Join(base, "remotes")
	orgDir := filepath.Join(remotes, "acme")
	if err := os.MkdirAll(orgDir, 0o750); err != nil {
		t.Fatal(err)
	}
	refRemote := seed(t, orgDir, "widget")
	forkRemote := seed(t, orgDir, "myfork")
	upstreamRemote := seed(t, orgDir, "upstream-src")

	root := seed(t, base, "ws")
	write(t, root, "agent-repos.yaml", `version: 1
lazy:
  - "reference/**"
scanExplicit:
  - "reference/**"
discover:
  - "reference/*/*/*"
  - "forks/*"
groups:
  reference: ["reference"]
  forks: ["forks"]
repos: {}
`)
	write(t, root, ".gitignore", "/reference/\n/forks/\n")
	mustGit(t, root, "add", "agent-repos.yaml", ".gitignore")
	mustGit(t, root, "commit", "-qm", "init workspace layout")

	// 1. Dry-run preview for --ref (default mode) without mutating disk.
	dryOut := run(t, root, "clone", refRemote, "--dry-run", "--json")
	var dryRep ops.CloneReport
	if err := json.Unmarshal([]byte(dryOut), &dryRep); err != nil {
		t.Fatalf("unmarshal clone dry-run: %v\n%s", err, dryOut)
	}
	if !dryRep.DryRun || dryRep.Mode != ops.CloneModeRef || dryRep.Path != "reference/local/acme/widget" {
		t.Fatalf("unexpected dry-run report: %+v", dryRep)
	}
	if _, err := os.Stat(filepath.Join(root, "reference", "local", "acme", "widget")); !os.IsNotExist(err) {
		t.Fatalf("dry-run must not clone directory")
	}

	// 2. Real clone --ref (default, unregistered) -> auto-discovered under reference/local/acme/widget.
	refOut := run(t, root, "clone", refRemote, "--json")
	var refRep ops.CloneReport
	if err := json.Unmarshal([]byte(refOut), &refRep); err != nil {
		t.Fatalf("unmarshal clone ref: %v\n%s", err, refOut)
	}
	if !refRep.Cloned || refRep.Registered || !refRep.Discovered || !refRep.IgnoredByGit {
		t.Fatalf("unexpected ref clone report: %+v", refRep)
	}
	listedRefs := run(t, root, "list", "@reference")
	if strings.TrimSpace(listedRefs) != "reference/local/acme/widget" {
		t.Fatalf("expected auto-discovered reference repo in @reference, got:\n%s", listedRefs)
	}

	// 3. Real clone --fork --upstream --register -> forks/myfork with upstream remote and manifest entry.
	forkOut := run(t, root, "clone", forkRemote, "--fork", "--upstream", upstreamRemote, "--register", "--desc", "Personal fork", "--tag", "fork,tool", "--json")
	var forkRep ops.CloneReport
	if err := json.Unmarshal([]byte(forkOut), &forkRep); err != nil {
		t.Fatalf("unmarshal clone fork: %v\n%s", err, forkOut)
	}
	if !forkRep.Cloned || !forkRep.Registered || forkRep.Path != "forks/myfork" {
		t.Fatalf("unexpected fork clone report: %+v", forkRep)
	}
	gotUpstream := mustGit(t, filepath.Join(root, "forks", "myfork"), "remote", "get-url", "upstream")
	if gotUpstream != upstreamRemote {
		t.Fatalf("upstream remote = %q, want %q", gotUpstream, upstreamRemote)
	}
	manifestData, err := os.ReadFile(filepath.Join(root, "agent-repos.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(manifestData), "forks/myfork:") || !strings.Contains(string(manifestData), "Personal fork") {
		t.Fatalf("expected forks/myfork registered in agent-repos.yaml, got:\n%s", manifestData)
	}
}
