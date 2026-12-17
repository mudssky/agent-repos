package gitx

import (
	"os"
	"path/filepath"
	"testing"
)

func TestResolveGitDirAndIndexFileSize(t *testing.T) {
	base := t.TempDir()

	// 1. Standard repository with .git directory and index file.
	stdRepo := filepath.Join(base, "std")
	if err := os.MkdirAll(filepath.Join(stdRepo, ".git"), 0o750); err != nil {
		t.Fatal(err)
	}
	stdPayload := make([]byte, 4096)
	if err := os.WriteFile(filepath.Join(stdRepo, ".git", "index"), stdPayload, 0o600); err != nil {
		t.Fatal(err)
	}
	if got := ResolveGitDir(stdRepo); got != filepath.Join(stdRepo, ".git") {
		t.Fatalf("ResolveGitDir(std) = %q", got)
	}
	if got := IndexFileSize(stdRepo); got != int64(len(stdPayload)) {
		t.Fatalf("IndexFileSize(std) = %d, want %d", got, len(stdPayload))
	}

	// 2. Submodule / worktree with relative "gitdir: ..." text file.
	realGitDir := filepath.Join(base, "modules", "sub")
	if err := os.MkdirAll(realGitDir, 0o750); err != nil {
		t.Fatal(err)
	}
	subPayload := make([]byte, 12345)
	if err := os.WriteFile(filepath.Join(realGitDir, "index"), subPayload, 0o600); err != nil {
		t.Fatal(err)
	}
	subRepo := filepath.Join(base, "ws", "sub")
	if err := os.MkdirAll(subRepo, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(subRepo, ".git"), []byte("gitdir: ../../modules/sub\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := ResolveGitDir(subRepo); got != realGitDir {
		t.Fatalf("ResolveGitDir(sub) = %q, want %q", got, realGitDir)
	}
	if got := IndexFileSize(subRepo); got != int64(len(subPayload)) {
		t.Fatalf("IndexFileSize(sub) = %d, want %d", got, len(subPayload))
	}

	// 3. Missing / non-git directory returns 0 without error.
	if got := IndexFileSize(filepath.Join(base, "missing")); got != 0 {
		t.Fatalf("IndexFileSize(missing) = %d, want 0", got)
	}
}
