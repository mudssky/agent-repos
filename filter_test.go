package main

import (
	"encoding/json"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func commitWithDate(t *testing.T, dir, content string, when time.Time) string {
	t.Helper()
	write(t, dir, "data", content)
	mustGit(t, dir, "add", "data")
	iso := when.UTC().Format(time.RFC3339)
	cmd := exec.Command("git", "commit", "-qm", content)
	cmd.Dir = dir
	cmd.Env = append(cleanGitEnv(),
		"GIT_AUTHOR_DATE="+iso,
		"GIT_COMMITTER_DATE="+iso,
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git commit with date: %v\n%s", err, out)
	}
	return mustGit(t, dir, "rev-parse", "HEAD")
}

func TestExcludeSelectorsAndDynamicFilters(t *testing.T) {
	d := setup(t)
	root := seed(t, d, "root")
	activeSrc := seed(t, d, "active")
	staleSrc := seed(t, d, "stale")
	docsSrc := seed(t, d, "docs")
	subSrc := seed(t, d, "sub")

	now := time.Now()
	// Make root, staleSrc, and docsSrc old (60 days ago), while activeSrc and subSrc are recent (1 day ago).
	commitWithDate(t, root, "old-root", now.AddDate(0, 0, -60))
	commitWithDate(t, staleSrc, "old-stale", now.AddDate(0, 0, -60))
	commitWithDate(t, docsSrc, "old-docs", now.AddDate(0, 0, -60))
	commitWithDate(t, activeSrc, "recent-active", now.AddDate(0, 0, -1))
	commitWithDate(t, subSrc, "recent-sub", now.AddDate(0, 0, -1))

	mustGit(t, root, "submodule", "add", "-b", "main", subSrc, "libs/sub")
	write(t, root, "repos.yaml", fmt.Sprintf(`version: 1
repos:
  apps/active: {url: %q, branch: main}
  apps/stale: {url: %q, branch: main}
  docs/site: {url: %q, branch: main}
groups:
  apps: ["apps/*"]
  docs: ["docs/*"]
`, activeSrc, staleSrc, docsSrc))
	run(t, root, "init")
	mustGit(t, root, "add", ".gitmodules", ".gitignore", "repos.yaml")
	commitWithDate(t, root, "setup-old", now.AddDate(0, 0, -60))

	// 1. Exclude-only selectors start from the whole workspace.
	var repos []repository
	if err := json.Unmarshal([]byte(run(t, root, "status", "!.", "!@docs", "--json")), &repos); err != nil {
		t.Fatal(err)
	}
	gotPaths := make([]string, len(repos))
	for i, r := range repos {
		gotPaths[i] = r.Path
	}
	if strings.Join(gotPaths, ",") != "apps/active,apps/stale,libs/sub" {
		t.Fatalf("unexpected exclude-only paths: %v", gotPaths)
	}

	// 2. Include + exclude combination.
	repos = nil
	if err := json.Unmarshal([]byte(run(t, root, "status", "@apps", "!apps/stale", "--json")), &repos); err != nil {
		t.Fatal(err)
	}
	if len(repos) != 1 || repos[0].Path != "apps/active" {
		t.Fatalf("expected only apps/active, got %+v", repos)
	}

	// 3. --since 30d selects only repos with commits within the last 30 days.
	repos = nil
	if err := json.Unmarshal([]byte(run(t, root, "status", "--since", "30d", "--json")), &repos); err != nil {
		t.Fatal(err)
	}
	gotPaths = nil
	for _, r := range repos {
		gotPaths = append(gotPaths, r.Path)
	}
	if strings.Join(gotPaths, ",") != "apps/active,libs/sub" {
		t.Fatalf("expected [apps/active libs/sub] for --since 30d, got %v", gotPaths)
	}

	// 4. --since combined with exec runs only on recently updated repos.
	rawExec := run(t, root, "exec", "--since", "30d", "!libs/sub", "--json", "--", "git", "rev-parse", "--short", "HEAD")
	var exRep execReport
	if err := json.Unmarshal([]byte(rawExec), &exRep); err != nil {
		t.Fatal(err)
	}
	if !exRep.Success || exRep.Succeeded != 1 || len(exRep.Results) != 1 || exRep.Results[0].Path != "apps/active" {
		t.Fatalf("unexpected filtered exec report: %+v", exRep)
	}

	// 5. --dirty / --staged / --clean / --branch / --kind combinations.
	activeDir := filepath.Join(root, "apps/active")
	staleDir := filepath.Join(root, "apps/stale")
	stage(t, activeDir, "data", "staged-edit")
	write(t, staleDir, "scratch.txt", "dirty-only")
	mustGit(t, staleDir, "switch", "-c", "feat/filter")

	repos = nil
	if err := json.Unmarshal([]byte(run(t, root, "status", "--dirty", "--json")), &repos); err != nil {
		t.Fatal(err)
	}
	if len(repos) != 2 || repos[0].Path != "apps/active" || repos[1].Path != "apps/stale" {
		t.Fatalf("unexpected --dirty result: %+v", repos)
	}

	repos = nil
	if err := json.Unmarshal([]byte(run(t, root, "status", "--staged", "--kind", "clone", "--json")), &repos); err != nil {
		t.Fatal(err)
	}
	if len(repos) != 1 || repos[0].Path != "apps/active" {
		t.Fatalf("unexpected --staged --kind clone result: %+v", repos)
	}

	repos = nil
	if err := json.Unmarshal([]byte(run(t, root, "status", "--branch", "feat/*", "--json")), &repos); err != nil {
		t.Fatal(err)
	}
	if len(repos) != 1 || repos[0].Path != "apps/stale" {
		t.Fatalf("unexpected --branch feat/* result: %+v", repos)
	}

	repos = nil
	if err := json.Unmarshal([]byte(run(t, root, "status", "--clean", "--kind", "submodule", "--json")), &repos); err != nil {
		t.Fatal(err)
	}
	if len(repos) != 1 || repos[0].Path != "libs/sub" {
		t.Fatalf("unexpected --clean --kind submodule result: %+v", repos)
	}

	// 6. Zero matches from dynamic filter returns exit 0 and empty array/text notice.
	emptyJSON := run(t, root, "status", "--since", "1h", "--json")
	if strings.TrimSpace(emptyJSON) != "[]" {
		t.Fatalf("expected [] for 0 dynamic matches, got %q", emptyJSON)
	}
	if text := run(t, root, "status", "--since", "1h"); !strings.Contains(text, "No matching") {
		t.Fatalf("expected zero-match message, got %q", text)
	}

	// 7. plan --json preserves dynamic filter flags and exclude selectors in generated CLI.
	var doc planDocument
	if err := json.Unmarshal([]byte(run(t, root, "plan", "--since", "30d", "--staged", "!@docs", "--json")), &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Scope.Since != "30d" || !doc.Scope.Staged || len(doc.Scope.Selectors) != 1 || doc.Scope.Selectors[0] != "!@docs" {
		t.Fatalf("unexpected plan scope: %+v", doc.Scope)
	}
	foundCommit := false
	for _, p := range doc.Plans {
		if p.Action == "commit" {
			foundCommit = true
			cli := strings.Join(p.CLI, " ")
			if !strings.Contains(cli, "--since 30d") || !strings.Contains(cli, "--staged") || !strings.Contains(cli, "!@docs") {
				t.Fatalf("plan CLI lost filter flags: %s", cli)
			}
		}
	}
	if !foundCommit {
		t.Fatalf("expected commit plan for staged active repo: %+v", doc.Plans)
	}

	// 8. Validation errors: unknown exclude group, invalid --since, conflicting --dirty --clean.
	for _, bad := range [][]string{
		{"status", "!@no-such-group"},
		{"status", "--since", "not-a-date"},
		{"status", "--dirty", "--clean"},
		{"status", "--kind", "bogus"},
	} {
		if _, err := runWithErr(root, bad...); err == nil {
			t.Fatalf("expected validation error for %v", bad)
		}
	}
}
