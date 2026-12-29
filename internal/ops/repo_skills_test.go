package ops

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mudssky/agent-repos/internal/i18n"
	"github.com/mudssky/agent-repos/internal/workspace"
)

func writeSkillFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", path, err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func TestDiscoverRepoSkillsDedupFrontmatterAndLimit(t *testing.T) {
	root := t.TempDir()
	repoDir := filepath.Join(root, "infra", "self-hosted-compose")

	// Canonical skill under .agents/skills
	canonicalDir := filepath.Join(repoDir, ".agents", "skills", "ops-guide")
	writeSkillFile(t, filepath.Join(canonicalDir, "SKILL.md"), `---
name: ops-guide
description: >
  Manage deployment,
  reverse proxy, and DNS safely.
---

# Long body that must not affect L1 output
`)

	// Symlink mirror under .claude/skills -> should deduplicate in favor of .agents/skills
	claudeSkillsDir := filepath.Join(repoDir, ".claude", "skills")
	if err := os.MkdirAll(claudeSkillsDir, 0o755); err != nil {
		t.Fatalf("mkdir .claude/skills: %v", err)
	}
	if err := os.Symlink(filepath.Join("..", "..", ".agents", "skills", "ops-guide"), filepath.Join(claudeSkillsDir, "ops-guide")); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}

	// Independent Claude-only skill with unquoted colon in description (triggers fallback parser)
	writeSkillFile(t, filepath.Join(claudeSkillsDir, "fallback-skill", "SKILL.md"), `---
name: fallback-skill
description: Use when: user asks about quick checks
---
body
`)

	// Skill without frontmatter name -> falls back to directory name
	writeSkillFile(t, filepath.Join(repoDir, ".codex", "skills", "dir-named", "SKILL.md"), "# No frontmatter\n")

	repos := []workspace.Repository{
		{Path: "infra/self-hosted-compose", Dir: repoDir},
		{Path: "apps/missing-repo", Dir: filepath.Join(root, "apps", "missing-repo"), Missing: true},
	}

	doc := DiscoverRepoSkills(root, repos, 0)
	if doc.Total != 3 {
		t.Fatalf("expected 3 deduplicated skills, got %d (%+v)", doc.Total, doc)
	}
	if len(doc.Repos) != 1 || len(doc.Repos[0].Skills) != 3 {
		t.Fatalf("unexpected groups: %+v", doc.Repos)
	}

	byName := map[string]RepoSkillEntry{}
	for _, sk := range doc.Repos[0].Skills {
		byName[sk.Name] = sk
	}
	opsSkill, ok := byName["ops-guide"]
	if !ok {
		t.Fatalf("missing ops-guide: %+v", byName)
	}
	if opsSkill.Path != "infra/self-hosted-compose/.agents/skills/ops-guide/SKILL.md" {
		t.Fatalf("expected canonical .agents/skills path, got %q", opsSkill.Path)
	}
	if opsSkill.Description != "Manage deployment, reverse proxy, and DNS safely." {
		t.Fatalf("unexpected normalized description: %q", opsSkill.Description)
	}
	if byName["fallback-skill"].Description != "Use when: user asks about quick checks" {
		t.Fatalf("unexpected fallback description: %q", byName["fallback-skill"].Description)
	}
	if byName["dir-named"].Name != "dir-named" {
		t.Fatalf("expected dir-named fallback: %+v", byName["dir-named"])
	}

	// Verify --limit truncation
	limited := DiscoverRepoSkills(root, repos, 2)
	if !limited.Truncated || limited.Total != 3 || limited.Shown != 2 || len(limited.Repos[0].Skills) != 2 {
		t.Fatalf("unexpected limited doc: %+v", limited)
	}

	// Verify compact JSON rendering
	var buf bytes.Buffer
	if err := RenderRepoSkills(i18n.Language("en"), &buf, limited, RepoSkillsRenderOptions{AsJSON: true, Compact: true}); err != nil {
		t.Fatalf("render compact json: %v", err)
	}
	var compact CompactRepoSkillsDocument
	if err := json.Unmarshal(buf.Bytes(), &compact); err != nil {
		t.Fatalf("unmarshal compact json: %v\nraw=%s", err, buf.String())
	}
	if compact.Total != 3 || compact.Shown != 2 || len(compact.Skills) != 2 {
		t.Fatalf("unexpected compact json payload: %+v", compact)
	}

	// Verify compact text rendering
	buf.Reset()
	if err := RenderRepoSkills(i18n.Language("zh-CN"), &buf, doc, RepoSkillsRenderOptions{Compact: true}); err != nil {
		t.Fatalf("render compact text: %v", err)
	}
	if !strings.Contains(buf.String(), "[infra/self-hosted-compose] ops-guide — Manage deployment") {
		t.Fatalf("unexpected compact text output:\n%s", buf.String())
	}
}
