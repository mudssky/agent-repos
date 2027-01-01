package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
)

func TestCompletionAliasesAndList(t *testing.T) {
	t.Parallel()
	d := setup(t)
	root := seed(t, d, "root")
	api := seed(t, d, "api")
	web := seed(t, d, "web")
	write(t, root, "agent-repos.yaml", fmt.Sprintf(`version: 1
repos:
  apps/api: {url: %q, branch: main}
  apps/web: {url: %q, branch: main}
groups:
  product: ["apps/*"]
scripts:
  check:
    desc: "Run checks"
    cmd: "echo ok"
`, api, web))
	run(t, root, "init")

	// 1. completion subcommand is enabled and generates a bash completion script.
	cli := NewCommand()
	compCmd, _, err := cli.Find([]string{"completion", "bash"})
	if err != nil || compCmd == nil || compCmd.Name() != "bash" {
		t.Fatalf("completion bash subcommand missing: %v", err)
	}
	var compBuf bytes.Buffer
	if err := cli.GenBashCompletionV2(&compBuf, true); err != nil || !strings.Contains(compBuf.String(), "__start_agent-repos") {
		t.Fatalf("unexpected bash completion script: %v", err)
	}

	// 2. Dynamic __complete suggests @group and repo paths for status, and script names for run.
	compStatus := run(t, root, "__complete", "status", "")
	for _, want := range []string{"@product", "apps/api", "apps/web"} {
		if !strings.Contains(compStatus, want) {
			t.Fatalf("missing %q in status completion:\n%s", want, compStatus)
		}
	}
	compExclude := run(t, root, "__complete", "status", "!")
	if !strings.Contains(compExclude, "!@product") || !strings.Contains(compExclude, "!apps/api") {
		t.Fatalf("missing exclude completions:\n%s", compExclude)
	}
	compRun := run(t, root, "__complete", "run", "")
	if !strings.Contains(compRun, "check\tRun checks") {
		t.Fatalf("missing script completion:\n%s", compRun)
	}

	// 3. Aliases st, ls, r, x work identically to full subcommands.
	if got := run(t, root, "st", "--exact", "."); !strings.Contains(got, "root") {
		t.Fatalf("st alias failed: %s", got)
	}
	if got := run(t, root, "r", "check"); !strings.Contains(got, "ok") {
		t.Fatalf("r alias failed: %s", got)
	}
	if got := run(t, root, "x", "--exact", ".", "--", "echo", "hi-x"); !strings.Contains(got, "hi-x") {
		t.Fatalf("x alias failed: %s", got)
	}

	// 4. list outputs one path per line, supports --abs, --json, and filters.
	lines := strings.Fields(run(t, root, "ls", "@product"))
	if strings.Join(lines, ",") != "apps/api,apps/web" {
		t.Fatalf("unexpected list output: %v", lines)
	}
	absLines := strings.Fields(run(t, root, "list", "--abs", "--exact", "apps/api"))
	if len(absLines) != 1 || absLines[0] != filepath.Join(root, "apps", "api") {
		t.Fatalf("unexpected list --abs output: %v", absLines)
	}
	var jsonPaths []string
	if err := json.Unmarshal([]byte(run(t, root, "list", "!.", "--json")), &jsonPaths); err != nil {
		t.Fatal(err)
	}
	if strings.Join(jsonPaths, ",") != "apps/api,apps/web" {
		t.Fatalf("unexpected list --json output: %v", jsonPaths)
	}
}
