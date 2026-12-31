// Synced from modules/modules/filelock/go; edit upstream and re-sync.

package filelock

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestAcquireAndTryLock(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "state.json")

	lock, err := AcquireForFile(target)
	if err != nil {
		t.Fatalf("AcquireForFile failed: %v", err)
	}
	defer func() { _ = lock.Unlock() }()

	if runtime.GOOS == "linux" || runtime.GOOS == "darwin" {
		second, err := os.OpenFile(target+".lock", os.O_RDWR, 0o600)
		if err != nil {
			t.Fatalf("open lock file: %v", err)
		}
		defer func() { _ = second.Close() }()
		if err := TryLockFile(second); err == nil {
			t.Fatalf("expected TryLockFile to fail while exclusive lock is held")
		}
	}

	if err := lock.Unlock(); err != nil {
		t.Fatalf("Unlock failed: %v", err)
	}

	again, err := AcquireForFile(target)
	if err != nil {
		t.Fatalf("re-acquire after unlock failed: %v", err)
	}
	_ = again.Unlock()
}

func TestWriteFileAtomic(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "nested", "data.txt")

	if err := WriteFileAtomic(target, []byte("v1"), 0o600); err != nil {
		t.Fatalf("first WriteFileAtomic failed: %v", err)
	}
	if err := WriteFileAtomic(target, []byte("v2-updated"), 0o644); err != nil {
		t.Fatalf("second WriteFileAtomic failed: %v", err)
	}
	got, err := os.ReadFile(target)
	if err != nil {
		t.Fatalf("ReadFile failed: %v", err)
	}
	if string(got) != "v2-updated" {
		t.Fatalf("unexpected content: %q", string(got))
	}
}
