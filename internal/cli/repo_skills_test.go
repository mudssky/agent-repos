package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mudssky/agent-repos/internal/ops"
)

func TestSkillsCLIScopedCompactJSONAndBudgetGuard(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	manifestYAML := `version: 1
repos:
  apps/alpha:
    url: https://example.com/alpha.git
    tags: [go]
  infra/ops:
    url: https://example.com/ops.git
    tags: [infra]
`
	if err := os.WriteFile(filepath.Join(root, "agent-repos.yaml"), []byte(manifestYAML), 0o644); err != nil {
		t.Fatalf("write manifest: %v", err)
	}

	alphaDir := filepath.Join(root, "apps", "alpha")
	opsDir := filepath.Join(root, "infra", "ops")
	for _, d := range []string{alphaDir, opsDir} {
		if err := os.MkdirAll(filepath.Join(d, ".git"), 0o755); err != nil {
			t.Fatalf("mkdir git dir %s: %v", d, err)
		}
	}

	writeTestSkill := func(path, content string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", path, err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatalf("write %s: %v", path, err)
		}
	}

	writeTestSkill(filepath.Join(alphaDir, ".agents", "skills", "alpha-dev", "SKILL.md"), `---
name: alpha-dev
description: Build and verify the alpha Go service.
---
# Body
`)
	writeTestSkill(filepath.Join(opsDir, ".agents", "skills", "ops-deploy", "SKILL.md"), `---
name: ops-deploy
description: Deploy stacks, Traefik routes, and DNS records safely.
---
# Body
`)

	run := func(args ...string) (string, error) {
		cmd := NewCommand()
		var out, errBuf bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(&errBuf)
		fullArgs := append([]string{"-C", root, "--no-telemetry"}, args...)
		cmd.SetArgs(fullArgs)
		err := cmd.Execute()
		return out.String(), err
	}

	// 1. Scoped compact JSON discovery
	out, err := run("skills", "infra/ops", "--json", "--compact")
	if err != nil {
		t.Fatalf("skills infra/ops --json --compact failed: %v\nout=%s", err, out)
	}
	var compact ops.CompactRepoSkillsDocument
	if err := json.Unmarshal([]byte(out), &compact); err != nil {
		t.Fatalf("unmarshal compact skills: %v\nout=%s", err, out)
	}
	if compact.Total != 1 || len(compact.Skills) != 1 {
		t.Fatalf("expected 1 skill for infra/ops, got %+v", compact)
	}
	if compact.Skills[0].Name != "ops-deploy" || compact.Skills[0].Path != "infra/ops/.agents/skills/ops-deploy/SKILL.md" {
		t.Fatalf("unexpected skill entry: %+v", compact.Skills[0])
	}

	// 2. Tag filter across workspace
	outTag, err := run("skills", "--tag", "go", "--compact")
	if err != nil {
		t.Fatalf("skills --tag go --compact failed: %v", err)
	}
	if !strings.Contains(outTag, "[apps/alpha] alpha-dev") || strings.Contains(outTag, "ops-deploy") {
		t.Fatalf("unexpected tag-filtered output:\n%s", outTag)
	}

	// 3. Output token budget guardrail triggers cleanly when --max-tokens is tiny
	outBudget, err := run("skills", "--json", "--max-tokens", "5")
	if err != nil {
		t.Fatalf("skills --json --max-tokens 5 failed: %v", err)
	}
	var guard BudgetGuardReport
	if err := json.Unmarshal([]byte(outBudget), &guard); err != nil {
		t.Fatalf("unmarshal budget guard: %v\nout=%s", err, outBudget)
	}
	if !guard.BudgetExceeded || guard.Command != skillsAction || guard.TotalItems != 2 {
		t.Fatalf("unexpected budget guard report: %+v", guard)
	}
}
