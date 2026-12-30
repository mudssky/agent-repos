package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mudssky/agent-repos/internal/gitx"
)

func initTestGitDir(t *testing.T, dir string) {
	t.Helper()
	if _, err := gitx.Git(dir, "init", "-q"); err != nil {
		t.Fatalf("git init %s: %v", dir, err)
	}
}

func TestContextPolicyPrecedenceExcludeNegationAndInjectionStacking(t *testing.T) {
	globalPath := filepath.Join(t.TempDir(), "config.yaml")
	t.Setenv("AGENT_REPOS_CONFIG", globalPath)

	globalYAML := `context:
  excludeSkills:
    - "fern-flow"
    - "global-*"
`
	if err := os.WriteFile(globalPath, []byte(globalYAML), 0o600); err != nil {
		t.Fatal(err)
	}

	root := t.TempDir()
	initTestGitDir(t, root)
	manifestYAML := `version: 1
context:
  maxInstructionChars: 4000
  excludeSkills:
    - "shared-dup"
  byPath:
    "reference/**":
      instructions: false
      skills: false
    "apps/*":
      inject: "Shared apps rule"
      injectFiles:
        - ".context/apps.md"
      excludeSkills:
        - "ui-ux-*"
    "apps/askify":
      excludeSkills:
        - "!ui-ux-local"
        - "!fern-flow"
      inject: "Askify private release note"
      injectFiles:
        - ".context/apps.md"
        - ".context/askify.md"
repos: {}
`
	if err := os.WriteFile(filepath.Join(root, "agent-repos.yaml"), []byte(manifestYAML), 0o600); err != nil {
		t.Fatal(err)
	}

	localYAML := `context:
  byPath:
    "reference/github/org/special":
      instructions: true
      inject: "Local note for special ref"
    "apps/askify":
      excludeSkills:
        - "local-skip"
      inject: "Local machine override"
`
	if err := os.WriteFile(filepath.Join(root, LocalName), []byte(localYAML), 0o600); err != nil {
		t.Fatal(err)
	}

	pol, err := LoadContextPolicy(root)
	if err != nil {
		t.Fatalf("LoadContextPolicy failed: %v", err)
	}

	// 1. Reference repo inherits disabled instructions and skills from shared byPath.
	refNormal := pol.ResolveRepo("reference/github/org/other")
	if refNormal.InstructionsEnabled || refNormal.InstructionsSource != "project.path:reference/**" {
		t.Fatalf("expected reference instructions disabled by project.path:reference/**, got %+v", refNormal)
	}
	if refNormal.SkillsEnabled || refNormal.SkillsSource != "project.path:reference/**" {
		t.Fatalf("expected reference skills disabled by project.path:reference/**, got %+v", refNormal)
	}

	// 2. Local byPath overrides instructions back to true while keeping skills disabled from shared.
	refSpecial := pol.ResolveRepo("reference/github/org/special")
	if !refSpecial.InstructionsEnabled || refSpecial.InstructionsSource != "local.path:reference/github/org/special" {
		t.Fatalf("expected local override to re-enable instructions, got %+v", refSpecial)
	}
	if refSpecial.SkillsEnabled || refSpecial.SkillsSource != "project.path:reference/**" {
		t.Fatalf("expected skills to remain disabled from shared rule, got %+v", refSpecial)
	}

	// 3. apps/askify stacks broad -> specific shared injections then local injections, deduplicating files.
	askify := pol.ResolveRepo("apps/askify")
	if !askify.InstructionsEnabled || !askify.SkillsEnabled {
		t.Fatalf("expected apps/askify enabled by default, got %+v", askify)
	}
	if len(askify.Injections) != 5 {
		t.Fatalf("expected 5 stacked injections (2 shared apps/* + 2 shared apps/askify deduped + 1 local), got %+v", askify.Injections)
	}
	wantOrder := []string{
		"text:project.path:apps/*:Shared apps rule",
		"file:project.path:apps/*:.context/apps.md",
		"text:project.path:apps/askify:Askify private release note",
		"file:project.path:apps/askify:.context/askify.md",
		"text:local.path:apps/askify:Local machine override",
	}
	for i, want := range wantOrder {
		inj := askify.Injections[i]
		got := "file:" + inj.Source + ":" + inj.File
		if inj.File == "" {
			got = "text:" + inj.Source + ":" + inj.Text
		}
		if got != want {
			t.Fatalf("injection[%d] = %q, want %q", i, got, want)
		}
	}

	// 4. Skill exclusion order + "!" re-inclusion checks.
	for _, tc := range []struct {
		skill   string
		exclude bool
	}{
		{"fern-flow", false},   // excluded globally, re-included by !fern-flow in apps/askify
		{"global-foo", true},   // excluded globally
		{"shared-dup", true},   // excluded at workspace root
		{"ui-ux-pro", true},    // excluded by apps/*
		{"ui-ux-local", false}, // re-included by !ui-ux-local in apps/askify
		{"local-skip", true},   // excluded by local apps/askify
		{"custom-dev", false},  // untouched
	} {
		got, _ := askify.ShouldExcludeSkill(tc.skill)
		if got != tc.exclude {
			t.Fatalf("ShouldExcludeSkill(%q) = %v, want %v", tc.skill, got, tc.exclude)
		}
	}

	// 5. Existing scalar preferences still resolve cleanly through config.Resolve.
	resolved, err := Resolve(root, nil)
	if err != nil {
		t.Fatalf("Resolve failed: %v", err)
	}
	if resolved.Context.MaxInstructionChars != 4000 {
		t.Fatalf("expected resolved MaxInstructionChars=4000, got %d", resolved.Context.MaxInstructionChars)
	}
}

func TestContextPolicyValidationRejectsGlobalByPathAndUnsafeInjectFiles(t *testing.T) {
	// 1. Global config must reject context.byPath.
	globalPath := filepath.Join(t.TempDir(), "config.yaml")
	t.Setenv("AGENT_REPOS_CONFIG", globalPath)
	if err := os.WriteFile(globalPath, []byte("context:\n  byPath:\n    apps/a:\n      instructions: false\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadContextPolicy(t.TempDir()); err == nil || !strings.Contains(err.Error(), "context.byPath is only supported") {
		t.Fatalf("expected global context.byPath rejection, got %v", err)
	}

	// Reset valid empty global config.
	if err := os.WriteFile(globalPath, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// 2. Shared manifest rejects parent traversal & absolute paths in injectFiles.
	for _, bad := range []string{"../secret.md", "/etc/passwd", "a\\b.md", "."} {
		root := t.TempDir()
		yamlText := "version: 1\ncontext:\n  byPath:\n    apps/a:\n      injectFiles:\n        - \"" + bad + "\"\nrepos: {}\n"
		if err := os.WriteFile(filepath.Join(root, "agent-repos.yaml"), []byte(yamlText), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadContextPolicy(root); err == nil || !strings.Contains(err.Error(), "unsafe injectFiles path") {
			t.Fatalf("expected unsafe injectFiles error for %q, got %v", bad, err)
		}
	}

	// 3. Local config rejects unknown fields under byPath rule.
	root := t.TempDir()
	initTestGitDir(t, root)
	if err := os.WriteFile(filepath.Join(root, "agent-repos.yaml"), []byte("version: 1\nrepos: {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, LocalName), []byte("context:\n  byPath:\n    apps/a:\n      bogus: true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadContextPolicy(root); err == nil || !strings.Contains(err.Error(), "unknown field") {
		t.Fatalf("expected unknown field error in local context.byPath, got %v", err)
	}
}
