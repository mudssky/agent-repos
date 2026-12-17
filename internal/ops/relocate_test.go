package ops

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestRemoteIdentity(t *testing.T) {
	id := remoteIdentity("git@Forge.example:team/App.git")
	if id == "" || id != remoteIdentity("https://forge.example/team/App") || id != remoteIdentity("ssh://git@forge.example:22/team/App.git") {
		t.Fatal("default protocols should match")
	}
	for _, other := range []string{"ssh://git@forge.example:32222/team/App", "https://forge.example/team/app", "https://forge.example/other/App", "https://example.org/team/App", "/team/App", "file:///team/App"} {
		if remoteIdentity(other) == id {
			t.Fatalf("false match: %q", other)
		}
	}
}

func TestRenameExclusiveRejectsEmptyDestination(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		t.Skip("unsupported platform")
	}
	base := t.TempDir()
	src, dst := filepath.Join(base, "src"), filepath.Join(base, "dst")
	for _, p := range []string{src, dst} {
		if err := os.Mkdir(p, 0o750); err != nil {
			t.Fatal(err)
		}
	}
	if err := renameExclusive(src, dst); err == nil {
		t.Fatal("replaced an existing empty directory")
	}
}

func TestRelocationStopsOnStalePlan(t *testing.T) {
	root := t.TempDir()
	r := RelocateReport{Root: root, Entries: []Relocation{
		{Status: relocationMoved, Destination: "done"},
		{Status: relocationMove, Source: filepath.Join(root, "gone"), Destination: "second"},
		{Status: relocationMove, Destination: "third"},
	}}
	if err := r.apply(); err == nil || r.Entries[0].Status != relocationMoved || r.Entries[1].Status != relocationFailed || r.Entries[2].Status != relocationMove {
		t.Fatalf("bad partial result: %+v", r)
	}
}
