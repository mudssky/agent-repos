package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/mudssky/agent-repos/internal/gitx"
	"github.com/mudssky/agent-repos/internal/workspace"
)

func setup(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("LANG", "C")
	t.Setenv("LC_ALL", "C")
	t.Setenv("AGENT_REPOS_LANG", "")
	t.Setenv("AGENT_REPOS_CONFIG", filepath.Join(dir, "global-config.yaml"))
	t.Setenv("AGENT_REPOS_STATE_DIR", filepath.Join(dir, "state"))
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_AUTHOR_NAME", "Test")
	t.Setenv("GIT_AUTHOR_EMAIL", "test@example.com")
	t.Setenv("GIT_COMMITTER_NAME", "Test")
	t.Setenv("GIT_COMMITTER_EMAIL", "test@example.com")
	t.Setenv("GIT_ALLOW_PROTOCOL", "file")
	return dir
}

func mustGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := gitx.Git(dir, args...)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func write(t *testing.T, dir, name, data string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
}

func seed(t *testing.T, base, name string) string {
	t.Helper()
	d := filepath.Join(base, name)
	mustGit(t, base, "init", "-q", "-b", "main", d)
	advance(t, d, "start")
	return d
}

func advance(t *testing.T, dir, content string) string {
	t.Helper()
	write(t, dir, "data", content)
	mustGit(t, dir, "add", "data")
	mustGit(t, dir, "commit", "-qm", content)
	return mustGit(t, dir, "rev-parse", "HEAD")
}

func stage(t *testing.T, dir, name, data string) {
	t.Helper()
	write(t, dir, name, data)
	mustGit(t, dir, "add", "--", name)
}

func run(t *testing.T, dir string, args ...string) string {
	t.Helper()
	c := NewCommand()
	c.SetArgs(append([]string{"-C", dir}, args...))
	var buf bytes.Buffer
	c.SetOut(&buf)
	if err := c.Execute(); err != nil {
		t.Fatal(err)
	}
	return buf.String()
}

func runWithErr(dir string, args ...string) (string, error) {
	c := NewCommand()
	c.SetArgs(append([]string{"-C", dir}, args...))
	var buf bytes.Buffer
	c.SetOut(&buf)
	c.SetErr(&buf)
	err := c.Execute()
	return buf.String(), err
}

func mustDiscover(t *testing.T, root string) []workspace.Repository {
	t.Helper()
	w, err := workspace.Discover(root, false)
	if err != nil {
		t.Fatal(err)
	}
	return w.Repos
}

func fakeAgent(t *testing.T, root, action, reply string) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	args, _ := json.Marshal([]string{exe, "-test.run=^TestFakeAgent$"})
	mustGit(t, root, "config", "repos."+action+"Command", string(args))
	t.Setenv("AGENT_REPOS_TEST_HELPER", "1")
	t.Setenv("AGENT_REPLY", reply)
}

func conflictRepo(t *testing.T) string {
	t.Helper()
	root := seed(t, setup(t), "root")
	advance(t, root, "keep\nbase\nend\n")
	mustGit(t, root, "switch", "-c", "other")
	advance(t, root, "keep\ntheirs\nend\n")
	mustGit(t, root, "switch", "main")
	advance(t, root, "keep\nours\nend\n")
	if _, err := gitx.Git(root, "merge", "other"); err == nil {
		t.Fatal("missing conflict")
	}
	stage(t, root, "extra", "existing")
	return root
}

func commitWithDate(t *testing.T, dir, content string, when time.Time) string {
	t.Helper()
	write(t, dir, "data", content)
	mustGit(t, dir, "add", "data")
	iso := when.UTC().Format(time.RFC3339)
	cmd := exec.Command("git", "commit", "-qm", content)
	cmd.Dir = dir
	cmd.Env = append(gitx.CleanGitEnv(),
		"GIT_AUTHOR_DATE="+iso,
		"GIT_COMMITTER_DATE="+iso,
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git commit with date: %v\n%s", err, out)
	}
	return mustGit(t, dir, "rev-parse", "HEAD")
}
