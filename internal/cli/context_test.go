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

func TestContextCLIScopedAutoDetectConfigAndTruncation(t *testing.T) {
	t.Setenv("AGENT_REPOS_CONFIG", filepath.Join(t.TempDir(), "global-config.yaml"))

	root := t.TempDir()
	manifestYAML := `version: 1
context:
  maxInstructionChars: 60
  maxSkills: 1
  maxSkillDescChars: 25
repos:
  apps/alpha:
    url: https://example.com/alpha.git
    desc: Alpha service
    tags: [go]
  apps/beta:
    url: https://example.com/beta.git
    tags: [web]
`
	if err := os.WriteFile(filepath.Join(root, "agent-repos.yaml"), []byte(manifestYAML), 0o600); err != nil {
		t.Fatalf("write manifest: %v", err)
	}

	alphaDir := filepath.Join(root, "apps", "alpha")
	betaDir := filepath.Join(root, "apps", "beta")
	for _, d := range []string{root, alphaDir, betaDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", d, err)
		}
		mustGit(t, d, "init", "-q")
	}

	alphaAgents := "# Alpha Service Guide\nLine 1: keep handlers small and testable.\nLine 2: run go test ./... before pushing.\nLine 3: avoid global mutable state.\n"
	if err := os.WriteFile(filepath.Join(alphaDir, "AGENTS.md"), []byte(alphaAgents), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(betaDir, "CLAUDE.md"), []byte("# Beta Web\nUse pnpm test.\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	writeSkill := func(path, body string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writeSkill(filepath.Join(alphaDir, ".agents", "skills", "alpha-dev", "SKILL.md"), `---
name: alpha-dev
description: Build, lint, and verify the alpha Go service end to end.
---
# Body
`)
	writeSkill(filepath.Join(alphaDir, ".agents", "skills", "alpha-release", "SKILL.md"), `---
name: alpha-release
description: Cut a release.
---
# Body
`)

	execCLI := func(dir string, args ...string) (string, error) {
		cmd := NewCommand()
		var out, errBuf bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(&errBuf)
		fullArgs := append([]string{"-C", dir, "--no-telemetry"}, args...)
		cmd.SetArgs(fullArgs)
		err := cmd.Execute()
		return out.String(), err
	}

	// 1. At workspace root without args -> returns helpful error instead of dumping everything.
	if _, err := execCLI(root, "context"); err == nil || !strings.Contains(err.Error(), "specify a repository path") {
		t.Fatalf("expected error prompting for repo path at workspace root, got %v", err)
	}

	// 2. Explicit repo path respects manifest context.* truncation config and lists truncated files.
	out, err := execCLI(root, "context", "apps/alpha", "--json")
	if err != nil {
		t.Fatalf("context apps/alpha --json failed: %v\nout=%s", err, out)
	}
	var doc ops.RepoContextDocument
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("unmarshal context json: %v\nout=%s", err, out)
	}
	if doc.Limits.MaxInstructionChars != 60 || doc.Limits.MaxSkills != 1 || doc.Limits.MaxSkillDescChars != 25 {
		t.Fatalf("expected manifest context limits, got %+v", doc.Limits)
	}
	if len(doc.Repos) != 1 || doc.Repos[0].Repo != "apps/alpha" {
		t.Fatalf("unexpected repos: %+v", doc.Repos)
	}
	alpha := doc.Repos[0]
	if alpha.Instructions == nil || !alpha.Instructions.Truncated || alpha.Instructions.Path != "apps/alpha/AGENTS.md" {
		t.Fatalf("expected truncated AGENTS.md, got %+v", alpha.Instructions)
	}
	if !alpha.SkillsTruncated || alpha.TotalSkills != 2 || alpha.ShownSkills != 1 {
		t.Fatalf("expected 1/2 skills, got %+v", alpha)
	}
	if len(doc.TruncatedFiles) != 2 {
		t.Fatalf("expected 2 truncated file notices (AGENTS.md + alpha-dev SKILL.md), got %+v", doc.TruncatedFiles)
	}

	// 3. Running inside a child repo without args automatically resolves that child repo (and ctx alias works).
	t.Chdir(betaDir)
	cmd := NewCommand()
	var childBuf, childErr bytes.Buffer
	cmd.SetOut(&childBuf)
	cmd.SetErr(&childErr)
	cmd.SetArgs([]string{"--no-telemetry", "ctx", "--json"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("ctx inside child repo failed: %v\nout=%s\nerr=%s", err, childBuf.String(), childErr.String())
	}
	var betaDoc ops.RepoContextDocument
	if err := json.Unmarshal(childBuf.Bytes(), &betaDoc); err != nil {
		t.Fatalf("unmarshal beta json: %v\nout=%s", err, childBuf.String())
	}
	if len(betaDoc.Repos) != 1 || betaDoc.Repos[0].Repo != "apps/beta" {
		t.Fatalf("expected auto-selected apps/beta, got %+v", betaDoc.Repos)
	}
	if betaDoc.Repos[0].Instructions == nil || betaDoc.Repos[0].Instructions.Path != "apps/beta/CLAUDE.md" {
		t.Fatalf("expected CLAUDE.md fallback for beta, got %+v", betaDoc.Repos[0].Instructions)
	}

	// 4. Local config and CLI flags override manifest limits; --full disables truncation.
	if _, err := execCLI(root, "config", "set", "context.maxInstructionChars", "500"); err != nil {
		t.Fatalf("config set context.maxInstructionChars failed: %v", err)
	}
	overrideOut, err := execCLI(root, "context", "apps/alpha", "--json")
	if err != nil {
		t.Fatalf("context after config set failed: %v", err)
	}
	var overrideDoc ops.RepoContextDocument
	if err := json.Unmarshal([]byte(overrideOut), &overrideDoc); err != nil {
		t.Fatalf("unmarshal override json: %v", err)
	}
	if overrideDoc.Limits.MaxInstructionChars != 500 || overrideDoc.Repos[0].Instructions.Truncated {
		t.Fatalf("expected local config override (500) to avoid truncating AGENTS.md, got %+v", overrideDoc)
	}

	fullOut, err := execCLI(root, "context", "apps/alpha", "--full", "--json")
	if err != nil {
		t.Fatalf("context --full failed: %v", err)
	}
	var fullDoc ops.RepoContextDocument
	if err := json.Unmarshal([]byte(fullOut), &fullDoc); err != nil {
		t.Fatalf("unmarshal full json: %v", err)
	}
	if fullDoc.Repos[0].Instructions.Truncated || fullDoc.Repos[0].SkillsTruncated || len(fullDoc.TruncatedFiles) != 0 {
		t.Fatalf("expected --full to disable all truncation, got %+v", fullDoc)
	}
	if fullDoc.Repos[0].ShownSkills != 2 {
		t.Fatalf("expected 2 skills in --full mode, got %d", fullDoc.Repos[0].ShownSkills)
	}
}
