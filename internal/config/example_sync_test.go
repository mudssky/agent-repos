package config

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestRootExampleConfigMatchesEmbeddedTemplate(t *testing.T) {
	rootExample := filepath.Join("..", "..", "repos.local.example.yaml")
	data, err := os.ReadFile(rootExample)
	if err != nil {
		t.Fatalf("read %s: %v", rootExample, err)
	}
	if !bytes.Equal(bytes.ReplaceAll(data, []byte("\r\n"), []byte("\n")), bytes.ReplaceAll(localTemplate, []byte("\r\n"), []byte("\n"))) {
		t.Fatalf("root repos.local.example.yaml differs from internal/config/repos.local.example.yaml")
	}
}
