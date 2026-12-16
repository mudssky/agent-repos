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
	}
	for _, pair := range pairs {
		repoFile := filepath.Join("..", "..", "skills", "agent-repos", pair[0])
		disk, err := os.ReadFile(repoFile)
		if err != nil {
			t.Fatalf("read %s: %v", repoFile, err)
		}
		embedded, err := embeddedSkills.ReadFile(pair[1])
		if err != nil {
			t.Fatalf("read embedded %s: %v", pair[1], err)
		}
		if !bytes.Equal(bytes.ReplaceAll(disk, []byte("\r\n"), []byte("\n")), bytes.ReplaceAll(embedded, []byte("\r\n"), []byte("\n"))) {
			t.Fatalf("%s differs from internal/ops/%s", repoFile, pair[1])
		}
	}
}
