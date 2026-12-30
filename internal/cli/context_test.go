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

func TestContextAndSkillsCLIPolicyInjectionNoPolicyAndNestedIsolation(t *testing.T) {
	t.Setenv("AGENT_REPOS_CONFIG", filepath.Join(t.TempDir(), "global-config.yaml"))

	root := t.TempDir()
	mustGit(t, root, "init", "-q")
	manifestYAML := `version: 1
context:
  excludeSkills:
    - "fern-flow"
  byPath:
    "reference/**":
      instructions: false
      skills: false
    "apps/*":
      inject: "Shared apps guideline from root."
    "apps/askify":
      excludeSkills:
        - "ui-ux-*"
        - "!ui-ux-keep"
      injectFiles:
        - ".agent-repos/context/askify.md"
repos:
  apps/askify:
    url: https://example.com/askify.git
  reference/github/org/lib:
    url: https://example.com/lib.git
`
	if err := os.WriteFile(filepath.Join(root, "agent-repos.yaml"), []byte(manifestYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, ".agent-repos", "context"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".agent-repos", "context", "askify.md"), []byte("# Askify Private\nUse parent scripts/publish.sh.\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	askifyDir := filepath.Join(root, "apps", "askify")
	refDir := filepath.Join(root, "reference", "github", "org", "lib")
	for _, d := range []string{askifyDir, refDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		mustGit(t, d, "init", "-q")
	}

	// Child repo tries to re-enable itself via its own agent-repos.yaml — parent policy must still win!
	nestedManifest := `version: 1
context:
  byPath:
    "reference/github/org/lib":
      instructions: true
      skills: true
repos: {}
`
	if err := os.WriteFile(filepath.Join(refDir, "agent-repos.yaml"), []byte(nestedManifest), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(refDir, "AGENTS.md"), []byte("# Upstream Guide\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(askifyDir, "AGENTS.md"), []byte("# Askify Public\n"), 0o600); err != nil {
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
	writeSkill(filepath.Join(refDir, ".agents", "skills", "ref-skill", "SKILL.md"), "---\nname: ref-skill\ndescription: Upstream skill.\n---\n")
	writeSkill(filepath.Join(askifyDir, ".agents", "skills", "fern-flow", "SKILL.md"), "---\nname: fern-flow\ndescription: Dup.\n---\n")
	writeSkill(filepath.Join(askifyDir, ".agents", "skills", "ui-ux-drop", "SKILL.md"), "---\nname: ui-ux-drop\ndescription: Drop.\n---\n")
	writeSkill(filepath.Join(askifyDir, ".agents", "skills", "ui-ux-keep", "SKILL.md"), "---\nname: ui-ux-keep\ndescription: Keep.\n---\n")

	execCLI := func(args ...string) (string, error) {
		cmd := NewCommand()
		var out, errBuf bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(&errBuf)
		fullArgs := append([]string{"-C", root, "--no-telemetry"}, args...)
		cmd.SetArgs(fullArgs)
		err := cmd.Execute()
		return out.String(), err
	}

	// 1. Reference repo stays disabled despite nested child manifest.
	refOut, err := execCLI("context", "--exact", "reference/github/org/lib", "--json")
	if err != nil {
		t.Fatalf("context reference failed: %v\nout=%s", err, refOut)
	}
	var refDoc ops.RepoContextDocument
	if err := json.Unmarshal([]byte(refOut), &refDoc); err != nil {
		t.Fatalf("unmarshal refDoc: %v", err)
	}
	if !refDoc.Repos[0].InstructionsSkipped || !refDoc.Repos[0].SkillsSkipped {
		t.Fatalf("expected parent policy to disable reference repo context, got %+v", refDoc.Repos[0])
	}

	// 2. --no-policy bypasses parent ignore policy on context.
	refRawOut, err := execCLI("context", "--exact", "reference/github/org/lib", "--no-policy", "--json")
	if err != nil {
		t.Fatalf("context reference --no-policy failed: %v", err)
	}
	var refRawDoc ops.RepoContextDocument
	if err := json.Unmarshal([]byte(refRawOut), &refRawDoc); err != nil {
		t.Fatalf("unmarshal refRawDoc: %v", err)
	}
	if refRawDoc.Repos[0].InstructionsSkipped || refRawDoc.Repos[0].Instructions == nil || refRawDoc.Repos[0].TotalSkills != 1 {
		t.Fatalf("expected --no-policy to read raw reference instructions and skill, got %+v", refRawDoc.Repos[0])
	}

	// 3. apps/askify gets stacked injections + filtered skills (ui-ux-keep preserved via !negation).
	askOut, err := execCLI("context", "apps/askify", "--json")
	if err != nil {
		t.Fatalf("context apps/askify failed: %v", err)
	}
	var askDoc ops.RepoContextDocument
	if err := json.Unmarshal([]byte(askOut), &askDoc); err != nil {
		t.Fatalf("unmarshal askDoc: %v", err)
	}
	ask := askDoc.Repos[0]
	if len(ask.Injected) != 2 || ask.Injected[0].Content != "Shared apps guideline from root." || ask.Injected[1].Path != ".agent-repos/context/askify.md" {
		t.Fatalf("expected stacked root+file injections, got %+v", ask.Injected)
	}
	if len(ask.Skills) != 1 || ask.Skills[0].Name != "ui-ux-keep" || len(ask.SkippedSkills) != 2 {
		t.Fatalf("expected only ui-ux-keep visible and 2 skipped, got skills=%+v skipped=%+v", ask.Skills, ask.SkippedSkills)
	}

	// 4. `agent-repos skills` honors the same policy and supports --no-policy.
	skillsOut, err := execCLI("skills", "--json", "--compact")
	if err != nil {
		t.Fatalf("skills --json --compact failed: %v", err)
	}
	var skillsCompact ops.CompactRepoSkillsDocument
	if err := json.Unmarshal([]byte(skillsOut), &skillsCompact); err != nil {
		t.Fatalf("unmarshal skillsCompact: %v", err)
	}
	if skillsCompact.Total != 1 || len(skillsCompact.Skills) != 1 || skillsCompact.Skills[0].Name != "ui-ux-keep" {
		t.Fatalf("expected only ui-ux-keep in policy-filtered skills, got %+v", skillsCompact)
	}
	if skillsCompact.SkippedByPolicy != 2 || len(skillsCompact.SkippedRepos) != 1 {
		t.Fatalf("expected 2 skipped skills and 1 skipped repo, got %+v", skillsCompact)
	}

	skillsRawOut, err := execCLI("skills", "--no-policy", "--json", "--compact")
	if err != nil {
		t.Fatalf("skills --no-policy failed: %v", err)
	}
	var skillsRaw ops.CompactRepoSkillsDocument
	if err := json.Unmarshal([]byte(skillsRawOut), &skillsRaw); err != nil {
		t.Fatalf("unmarshal skillsRaw: %v", err)
	}
	if skillsRaw.Total != 4 {
		t.Fatalf("expected all 4 raw skills with --no-policy, got %+v", skillsRaw)
	}
}
