package ops

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestRepoSkillsMatchEmbeddedSkillData(t *testing.T) {
	pairs := [][2]string{
		{"SKILL.md", "skilldata/SKILL.md"},
		{"SKILL.zh-CN.md", "skilldata/SKILL.zh-CN.md"},
		{"references/delivery-and-sync.md", "skilldata/references/delivery-and-sync.md"},
		{"references/maintenance.md", "skilldata/references/maintenance.md"},
		{"references-zh-CN/delivery-and-sync.md", "skilldata/references-zh-CN/delivery-and-sync.md"},
		{"references-zh-CN/maintenance.md", "skilldata/references-zh-CN/maintenance.md"},
	}
	for _, pair := range pairs {
		repoFile := filepath.Join("..", "..", "skills", "agent-repos", filepath.FromSlash(pair[0]))
		disk, err := os.ReadFile(repoFile)
		if err != nil {
			t.Fatalf("read %s: %v", repoFile, err)
		}
		embedded, err := embeddedSkills.ReadFile(pair[1])
		if err != nil {
			t.Fatalf("read embedded %s: %v", pair[1], err)
		}
		if !bytes.Equal(normalizeLF(disk), normalizeLF(embedded)) {
			t.Fatalf("%s differs from internal/ops/%s", repoFile, pair[1])
		}
	}
}

func TestMultiFileSkillInstallLanguageSwitchAndStaleCleanup(t *testing.T) {
	baseDir := t.TempDir()

	// 1. Install Chinese bundle -> creates SKILL.md + references/*.md
	rep, err := RunSkillInstall(SkillInstallOptions{Dir: baseDir, Lang: "zh-CN"})
	if err != nil {
		t.Fatalf("install zh-CN: %v", err)
	}
	if rep.Status != "installed" || len(rep.Files) != 3 {
		t.Fatalf("unexpected install report: %+v", rep)
	}
	skillDir := filepath.Join(baseDir, SkillName)
	for _, rel := range []string{"SKILL.md", "references/delivery-and-sync.md", "references/maintenance.md"} {
		if _, err := os.Stat(filepath.Join(skillDir, filepath.FromSlash(rel))); err != nil {
			t.Fatalf("expected installed file %s: %v", rel, err)
		}
	}
	if lang, upToDate := detectInstalledSkillTree(skillDir); lang != "zh-CN" || !upToDate {
		t.Fatalf("expected zh-CN upToDate=true, got lang=%q upToDate=%v", lang, upToDate)
	}

	// 2. Second install is idempotent (unchanged)
	rep2, err := RunSkillInstall(SkillInstallOptions{Dir: baseDir, Lang: "zh-CN"})
	if err != nil || rep2.Status != "unchanged" {
		t.Fatalf("expected unchanged on repeat install, got %+v err=%v", rep2, err)
	}

	// 3. Plant a stale file inside references/ -> detected as outdated, cleaned on re-install
	staleFile := filepath.Join(skillDir, "references", "obsolete.md")
	if err := os.WriteFile(staleFile, []byte("old"), 0o644); err != nil {
		t.Fatalf("write stale file: %v", err)
	}
	if _, upToDate := detectInstalledSkillTree(skillDir); upToDate {
		t.Fatal("expected upToDate=false when stale reference exists")
	}
	rep3, err := RunSkillInstall(SkillInstallOptions{Dir: baseDir, Lang: "zh-CN"})
	if err != nil || rep3.Status != "updated" {
		t.Fatalf("expected updated when cleaning stale file, got %+v err=%v", rep3, err)
	}
	if _, err := os.Stat(staleFile); !os.IsNotExist(err) {
		t.Fatalf("expected stale reference to be removed, stat err=%v", err)
	}

	// 4. Switch language to English -> updates SKILL.md + references/*.md cleanly
	rep4, err := RunSkillInstall(SkillInstallOptions{Dir: baseDir, Lang: "en"})
	if err != nil || rep4.Status != "updated" {
		t.Fatalf("expected updated on language switch, got %+v err=%v", rep4, err)
	}
	if lang, upToDate := detectInstalledSkillTree(skillDir); lang != "en" || !upToDate {
		t.Fatalf("expected en upToDate=true after switch, got lang=%q upToDate=%v", lang, upToDate)
	}
}
