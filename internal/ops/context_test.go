package ops

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mudssky/agent-repos/internal/workspace"
)

func TestCollectRepoContextInstructionsAndDeduplication(t *testing.T) {
	ws := t.TempDir()

	// Repo A: AGENTS.md + symlinked CLAUDE.md -> should load AGENTS.md only, no otherInstructionFiles.
	repoA := filepath.Join(ws, "apps", "alpha")
	if err := os.MkdirAll(repoA, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoA, "AGENTS.md"), []byte("# Alpha Guide\nUse go test.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("AGENTS.md", filepath.Join(repoA, "CLAUDE.md")); err != nil {
		t.Fatalf("symlink CLAUDE.md: %v", err)
	}

	// Repo B: only CLAUDE.md -> falls back to CLAUDE.md.
	repoB := filepath.Join(ws, "apps", "beta")
	if err := os.MkdirAll(repoB, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoB, "CLAUDE.md"), []byte("# Beta Claude Guide\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Repo C: distinct AGENTS.md and CLAUDE.md -> loads AGENTS.md only, notes CLAUDE.md in OtherInstructionFiles.
	repoC := filepath.Join(ws, "apps", "gamma")
	if err := os.MkdirAll(repoC, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoC, "AGENTS.md"), []byte("# Gamma Agents\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoC, "CLAUDE.md"), []byte("# Gamma Claude\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	repos := []workspace.Repository{
		{Path: "apps/alpha", Dir: repoA, Desc: "Alpha service", Tags: []string{"go"}},
		{Path: "apps/beta", Dir: repoB},
		{Path: "apps/gamma", Dir: repoC},
	}

	doc := CollectRepoContext(ws, repos, DefaultContextOptions())
	if doc.TotalRepos != 3 || doc.ShownRepos != 3 || doc.ReposTruncated {
		t.Fatalf("unexpected repo counts: %+v", doc)
	}

	alpha := doc.Repos[0]
	if alpha.Instructions == nil || alpha.Instructions.Path != "apps/alpha/AGENTS.md" {
		t.Fatalf("expected alpha AGENTS.md, got %+v", alpha.Instructions)
	}
	if len(alpha.OtherInstructionFiles) != 0 {
		t.Fatalf("symlinked CLAUDE.md should be deduplicated, got %+v", alpha.OtherInstructionFiles)
	}

	beta := doc.Repos[1]
	if beta.Instructions == nil || beta.Instructions.Path != "apps/beta/CLAUDE.md" {
		t.Fatalf("expected beta fallback to CLAUDE.md, got %+v", beta.Instructions)
	}

	gamma := doc.Repos[2]
	if gamma.Instructions == nil || gamma.Instructions.Path != "apps/gamma/AGENTS.md" {
		t.Fatalf("expected gamma AGENTS.md, got %+v", gamma.Instructions)
	}
	if len(gamma.OtherInstructionFiles) != 1 || gamma.OtherInstructionFiles[0] != "apps/gamma/CLAUDE.md" {
		t.Fatalf("expected distinct CLAUDE.md in otherInstructionFiles, got %+v", gamma.OtherInstructionFiles)
	}
}

func TestCollectRepoContextTruncationAndNotices(t *testing.T) {
	ws := t.TempDir()
	repoDir := filepath.Join(ws, "tools", "big")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}

	// Build a multi-line Chinese instruction file exceeding 80 runes.
	lines := []string{
		"# 大型项目规范",
		"第一行：请严格遵守模块边界与错误处理规则。",
		"第二行：所有公共函数必须包含清晰的注释与单元测试。",
		"第三行：禁止在主线程执行阻塞网络调用。",
		"第四行：发布前运行完整回归验证套件。",
	}
	if err := os.WriteFile(filepath.Join(repoDir, "AGENTS.md"), []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Add 3 skills, one with a long description.
	writeSkillFile(t, filepath.Join(repoDir, ".agents", "skills", "alpha", "SKILL.md"), `---
name: alpha-skill
description: This is a deliberately verbose skill description designed to exceed the short character limit so truncation notices are triggered.
---
# Alpha
`)
	writeSkillFile(t, filepath.Join(repoDir, ".agents", "skills", "beta", "SKILL.md"), `---
name: beta-skill
description: Short description.
---
# Beta
`)
	writeSkillFile(t, filepath.Join(repoDir, ".agents", "skills", "gamma", "SKILL.md"), `---
name: gamma-skill
description: Third skill truncated by maxSkills.
---
# Gamma
`)

	repos := []workspace.Repository{{Path: "tools/big", Dir: repoDir}}
	opts := ContextOptions{
		MaxInstructionChars: 55,
		MaxSkills:           2,
		MaxSkillDescChars:   30,
		RepoLimit:           3,
	}

	doc := CollectRepoContext(ws, repos, opts)
	entry := doc.Repos[0]
	if entry.Instructions == nil || !entry.Instructions.Truncated {
		t.Fatalf("expected truncated instructions, got %+v", entry.Instructions)
	}
	if entry.Instructions.ShownChars > opts.MaxInstructionChars {
		t.Fatalf("shownChars=%d exceeds limit %d", entry.Instructions.ShownChars, opts.MaxInstructionChars)
	}
	if !strings.Contains(entry.Instructions.Content, "第一行") || strings.Contains(entry.Instructions.Content, "第四行") {
		t.Fatalf("unexpected truncated content: %q", entry.Instructions.Content)
	}
	if !entry.SkillsTruncated || entry.TotalSkills != 3 || entry.ShownSkills != 2 {
		t.Fatalf("expected 2/3 skills truncated, got total=%d shown=%d trunc=%v", entry.TotalSkills, entry.ShownSkills, entry.SkillsTruncated)
	}
	if len(doc.TruncatedFiles) != 2 {
		t.Fatalf("expected 2 truncated file notices (AGENTS.md + alpha SKILL.md), got %+v", doc.TruncatedFiles)
	}
	if doc.TruncatedFiles[0].Path != "tools/big/AGENTS.md" || doc.TruncatedFiles[0].Kind != "instructions" {
		t.Fatalf("unexpected first truncated notice: %+v", doc.TruncatedFiles[0])
	}
	if doc.TruncatedFiles[1].Path != "tools/big/.agents/skills/alpha/SKILL.md" || doc.TruncatedFiles[1].Kind != "skill_description" {
		t.Fatalf("unexpected second truncated notice: %+v", doc.TruncatedFiles[1])
	}

	// Render Chinese text and verify truncated files summary lists the files clearly.
	var zhBuf bytes.Buffer
	if err := RenderRepoContext("zh-CN", &zhBuf, doc, ContextRenderOptions{}); err != nil {
		t.Fatal(err)
	}
	zhOut := zhBuf.String()
	for _, want := range []string{
		"# Context: tools/big",
		"## Instructions (tools/big/AGENTS.md)",
		"## 已裁剪文件（按需直接读取）",
		"tools/big/AGENTS.md",
		"tools/big/.agents/skills/alpha/SKILL.md",
	} {
		if !strings.Contains(zhOut, want) {
			t.Fatalf("zh-CN output missing %q:\n%s", want, zhOut)
		}
	}

	// Render JSON and round-trip.
	var jsonBuf bytes.Buffer
	if err := RenderRepoContext("en", &jsonBuf, doc, ContextRenderOptions{AsJSON: true}); err != nil {
		t.Fatal(err)
	}
	var decoded RepoContextDocument
	if err := json.Unmarshal(jsonBuf.Bytes(), &decoded); err != nil {
		t.Fatalf("unmarshal json: %v", err)
	}
	if len(decoded.TruncatedFiles) != 2 {
		t.Fatalf("expected 2 truncated files in JSON, got %+v", decoded.TruncatedFiles)
	}

	// Full mode disables character and skill caps.
	opts.Full = true
	fullDoc := CollectRepoContext(ws, repos, opts)
	if fullDoc.Repos[0].Instructions.Truncated || fullDoc.Repos[0].SkillsTruncated || len(fullDoc.TruncatedFiles) != 0 {
		t.Fatalf("expected --full to disable truncation, got %+v", fullDoc)
	}
	if fullDoc.Repos[0].ShownSkills != 3 {
		t.Fatalf("expected all 3 skills in full mode, got %d", fullDoc.Repos[0].ShownSkills)
	}
}
