package cli

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mudssky/agent-repos/internal/gitx"
	"github.com/mudssky/agent-repos/internal/manifest"
	"github.com/mudssky/agent-repos/internal/ops"
)

func TestRunRootAndPolymorphicScriptsWithFilters(t *testing.T) {
	t.Parallel()
	d := setup(t)
	root := seed(t, d, "root")
	goSvc := seed(t, d, "go-svc")
	nodeSvc := seed(t, d, "node-svc")
	docsSvc := seed(t, d, "docs-svc")

	now := time.Now()
	// Child manifests define polymorphic "test" scripts (shell string vs argv array).
	write(t, goSvc, "agent-repos.yaml", "version: 1\nscripts:\n  test: [\"echo\", \"go-test-ok\"]\n")
	mustGit(t, goSvc, "add", "agent-repos.yaml")
	commitWithDate(t, goSvc, "go-recent", now.AddDate(0, 0, -2))

	write(t, nodeSvc, "agent-repos.yaml", "version: 1\nscripts:\n  test: \"echo node-test-ok\"\n")
	mustGit(t, nodeSvc, "add", "agent-repos.yaml")
	commitWithDate(t, nodeSvc, "node-old", now.AddDate(0, 0, -50))

	// docsSvc intentionally defines no "test" script.
	commitWithDate(t, docsSvc, "docs-recent", now.AddDate(0, 0, -1))

	write(t, root, "agent-repos.yaml", fmt.Sprintf(`version: 1
repos:
  apps/go: {url: %q, branch: main}
  apps/node: {url: %q, branch: main}
  docs/site: {url: %q, branch: main}
groups:
  apps: ["apps/*"]
  docs: ["docs/*"]
scripts:
  hello: "printf 'root-hello'"
  args: ["echo", "prefix"]
  scoped-check:
    desc: "Run across apps group"
    scope: ["@apps"]
    cmd: "echo scoped-ok"
    timeout: "1m"
`, goSvc, nodeSvc, docsSvc))
	run(t, root, "init")
	mustGit(t, root, "add", ".gitignore", "agent-repos.yaml")
	commitWithDate(t, root, "root-old", now.AddDate(0, 0, -45))

	// 1. Bare "run" lists root scripts; "run -r --json" lists scripts across all repos.
	listText := run(t, root, "run")
	for _, want := range []string{"hello", "args", "scoped-check", "@apps"} {
		if !strings.Contains(listText, want) {
			t.Fatalf("missing %q in script list:\n%s", want, listText)
		}
	}
	var entries []ops.ScriptEntry
	if err := json.Unmarshal([]byte(run(t, root, "run", "-r", "--json")), &entries); err != nil {
		t.Fatal(err)
	}
	if len(entries) != 5 {
		t.Fatalf("expected 5 scripts across root+children, got %+v", entries)
	}

	// 2. Default "run <name>" executes only in root, supporting both shell string and argv + extra args.
	var rep ops.ExecReport
	if err := json.Unmarshal([]byte(run(t, root, "run", "hello", "--json")), &rep); err != nil {
		t.Fatal(err)
	}
	if !rep.Success || rep.Script != "hello" || len(rep.Results) != 1 || rep.Results[0].Path != "." || rep.Results[0].Stdout != "root-hello" {
		t.Fatalf("unexpected root shell run report: %+v", rep)
	}
	rep = ops.ExecReport{}
	if err := json.Unmarshal([]byte(run(t, root, "run", "args", "--json", "--", "extra1", "extra 2")), &rep); err != nil {
		t.Fatal(err)
	}
	if !rep.Success || !strings.Contains(rep.Results[0].Stdout, "prefix extra1 extra 2") {
		t.Fatalf("unexpected argv extra-args report: %+v", rep)
	}

	// 3. Root-defined scoped script runs across @apps automatically.
	rep = ops.ExecReport{}
	if err := json.Unmarshal([]byte(run(t, root, "run", "scoped-check", "--json")), &rep); err != nil {
		t.Fatal(err)
	}
	if !rep.Success || rep.Succeeded != 2 || len(rep.Results) != 2 || rep.Results[0].Path != "apps/go" || rep.Results[1].Path != "apps/node" {
		t.Fatalf("unexpected scoped-check report: %+v", rep)
	}

	// 4. Polymorphic "run -r test": runs each repo's own script and skips repos without "test".
	rep = ops.ExecReport{}
	if err := json.Unmarshal([]byte(run(t, root, "run", "-r", "test", "--json")), &rep); err != nil {
		t.Fatal(err)
	}
	if !rep.Success || rep.Succeeded != 2 || rep.Skipped != 2 {
		t.Fatalf("expected 2 succeeded and 2 skipped, got %+v", rep)
	}
	byPath := map[string]ops.ExecResult{}
	for _, r := range rep.Results {
		byPath[r.Path] = r
	}
	if !strings.Contains(byPath["apps/go"].Stdout, "go-test-ok") ||
		!strings.Contains(byPath["apps/node"].Stdout, "node-test-ok") ||
		byPath["."].Status != "skipped" || byPath["docs/site"].Status != "skipped" {
		t.Fatalf("unexpected polymorphic results: %+v", rep.Results)
	}

	// 5. Combine "run -r test" with dynamic --since 30d and !@docs -> only apps/go runs.
	var dry ops.RunDryRunPlan
	if err := json.Unmarshal([]byte(run(t, root, "run", "-r", "test", "--since", "30d", "!@docs", "--dry-run", "--json")), &dry); err != nil {
		t.Fatal(err)
	}
	if dry.Script != "test" || !dry.Recursive || len(dry.Targets) != 1 || dry.Targets[0].Path != "apps/go" || dry.Targets[0].Status != "planned" || dry.Targets[0].Mode != "argv" {
		t.Fatalf("unexpected dry-run plan: %+v", dry)
	}

	// 6. Verify --dry-run never executes commands.
	marker := filepath.Join(root, "should-not-exist")
	write(t, root, "agent-repos.yaml", fmt.Sprintf("version: 1\nscripts:\n  touch-file: [\"touch\", %q]\n", marker))
	run(t, root, "run", "touch-file", "--dry-run")
	if gitx.Exists(marker) {
		t.Fatal("--dry-run executed command")
	}

	// 7. Unknown script errors clearly.
	if _, err := runWithErr(root, "run", "does-not-exist"); err == nil {
		t.Fatal("expected error for unknown root script")
	}
	if _, err := runWithErr(root, "run", "-r", "does-not-exist"); err == nil {
		t.Fatal("expected error for unknown recursive script")
	}
}

func TestStreamOutputAndInvalidScriptSchema(t *testing.T) {
	t.Parallel()
	d := setup(t)
	root := seed(t, d, "root")
	a := seed(t, d, "a")
	b := seed(t, d, "b")
	write(t, root, "agent-repos.yaml", fmt.Sprintf(`version: 1
repos:
  apps/a: {url: %q, branch: main}
  apps/b: {url: %q, branch: main}
scripts:
  multi:
    scope: ["apps/*"]
    cmd: "echo line1 && echo line2"
`, a, b))
	run(t, root, "init")

	// --stream prints prefixed complete lines without interleaving mid-line.
	out := run(t, root, "run", "multi", "--stream", "--concurrency", "2")
	for _, want := range []string{"[apps/a] line1", "[apps/a] line2", "[apps/b] line1", "[apps/b] line2", "Summary: 2 succeeded"} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in streamed output:\n%s", want, out)
		}
	}

	// exec --stream also works, and --stream + --json is rejected.
	execOut := run(t, root, "exec", "apps", "--stream", "--", "echo", "streamed-exec")
	if !strings.Contains(execOut, "[apps/a] streamed-exec") || !strings.Contains(execOut, "[apps/b] streamed-exec") {
		t.Fatalf("unexpected exec --stream output:\n%s", execOut)
	}
	if _, err := runWithErr(root, "exec", "apps", "--stream", "--json", "--", "echo", "bad"); err == nil {
		t.Fatal("expected --stream --json conflict error")
	}

	// Invalid script declarations are rejected by loadManifest.
	for _, badYAML := range []string{
		"version: 1\nscripts:\n  bad: \"\"\n",
		"version: 1\nscripts:\n  bad: []\n",
		"version: 1\nscripts:\n  bad: {unknown: 1, cmd: echo}\n",
		"version: 1\nscripts:\n  bad: {cmd: echo, timeout: invalid}\n",
		"version: 1\nscripts:\n  \"bad name\": \"echo hi\"\n",
	} {
		write(t, root, "agent-repos.yaml", badYAML)
		if _, err := manifest.Load(root); err == nil {
			t.Fatalf("expected loadManifest to reject:\n%s", badYAML)
		}
	}
}
