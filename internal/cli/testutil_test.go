package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mudssky/agent-repos/internal/gitx"
	"github.com/mudssky/agent-repos/internal/workspace"
)

type seedEntry struct {
	rel   string
	data  []byte
	isDir bool
}

var (
	seedTemplateOnce    sync.Once
	seedTemplateEntries []seedEntry
	errSeedTemplate     error
)

func loadSeedTemplate() ([]seedEntry, error) {
	seedTemplateOnce.Do(func() {
		tmp, err := os.MkdirTemp("", "agent-repos-seed-tpl-*")
		if err != nil {
			errSeedTemplate = err
			return
		}
		defer os.RemoveAll(tmp)

		repo := filepath.Join(tmp, "repo")
		env := append(gitx.CleanGitEnv(),
			"LANG=C",
			"LC_ALL=C",
			"GIT_CONFIG_GLOBAL="+os.DevNull,
			"GIT_CONFIG_NOSYSTEM=1",
			"GIT_AUTHOR_NAME=Test",
			"GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=Test",
			"GIT_COMMITTER_EMAIL=test@example.com",
		)
		runGit := func(dir string, args ...string) error {
			cmd := exec.Command("git", args...)
			cmd.Dir = dir
			cmd.Env = env
			if out, runErr := cmd.CombinedOutput(); runErr != nil {
				return fmt.Errorf("git %v: %w\n%s", args, runErr, out)
			}
			return nil
		}
		if err := runGit(tmp, "init", "-q", "--template=", "-b", "main", repo); err != nil {
			errSeedTemplate = err
			return
		}
		if err := os.WriteFile(filepath.Join(repo, "data"), []byte("start"), 0o644); err != nil {
			errSeedTemplate = err
			return
		}
		if err := runGit(repo, "add", "data"); err != nil {
			errSeedTemplate = err
			return
		}
		if err := runGit(repo, "commit", "-qm", "start"); err != nil {
			errSeedTemplate = err
			return
		}

		var entries []seedEntry
		walkErr := filepath.WalkDir(repo, func(path string, d fs.DirEntry, werr error) error {
			if werr != nil {
				return werr
			}
			rel, err := filepath.Rel(repo, path)
			if err != nil {
				return err
			}
			if rel == "." {
				return nil
			}
			if d.IsDir() {
				entries = append(entries, seedEntry{rel: rel, isDir: true})
				return nil
			}
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			entries = append(entries, seedEntry{rel: rel, data: data})
			return nil
		})
		if walkErr != nil {
			errSeedTemplate = walkErr
			return
		}
		seedTemplateEntries = entries
	})
	return seedTemplateEntries, errSeedTemplate
}

// TestMain sets deterministic locale, Git identity, and isolated default config/state
// environment variables once per test binary so isolated CLI tests can safely use t.Parallel().
// Sequential tests that mutate global config or inspect global state directories use setupIsolated.
func TestMain(m *testing.M) {
	if os.Getenv("AGENT_REPOS_TEST_HELPER") == "1" {
		os.Exit(m.Run())
	}
	base, err := os.MkdirTemp("", "agent-repos-cli-test-*")
	if err != nil {
		panic(err)
	}
	for _, kv := range os.Environ() {
		if k, _, ok := strings.Cut(kv, "="); ok && strings.HasPrefix(k, "AGENT_REPOS_") {
			_ = os.Unsetenv(k)
		}
	}
	for k, v := range map[string]string{
		"LANG":                  "C",
		"LC_ALL":                "C",
		"AGENT_REPOS_LANG":      "",
		"AGENT_REPOS_CONFIG":    filepath.Join(base, "global-config.yaml"),
		"AGENT_REPOS_STATE_DIR": filepath.Join(base, "state"),
		"GIT_CONFIG_GLOBAL":     os.DevNull,
		"GIT_CONFIG_NOSYSTEM":   "1",
		"GIT_AUTHOR_NAME":       "Test",
		"GIT_AUTHOR_EMAIL":      "test@example.com",
		"GIT_COMMITTER_NAME":    "Test",
		"GIT_COMMITTER_EMAIL":   "test@example.com",
		"GIT_ALLOW_PROTOCOL":    "file",
	} {
		_ = os.Setenv(k, v)
	}
	code := m.Run()
	_ = os.RemoveAll(base)
	os.Exit(code)
}

func setup(t *testing.T) string {
	t.Helper()
	return t.TempDir()
}

func setupIsolated(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("AGENT_REPOS_CONFIG", filepath.Join(dir, "global-config.yaml"))
	t.Setenv("AGENT_REPOS_STATE_DIR", filepath.Join(dir, "state"))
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
	entries, err := loadSeedTemplate()
	if err != nil {
		t.Fatalf("load seed template: %v", err)
	}
	d := filepath.Join(base, name)
	if err := os.MkdirAll(d, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		target := filepath.Join(d, entry.rel)
		if entry.isDir {
			if err := os.MkdirAll(target, 0o755); err != nil {
				t.Fatal(err)
			}
			continue
		}
		if err := os.WriteFile(target, entry.data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return d
}

func advance(t *testing.T, dir, content string) string {
	t.Helper()
	write(t, dir, "data", content)
	mustGit(t, dir, "add", "data")
	mustGit(t, dir, "commit", "-qm", content)
	if st, ok := gitx.ReadGitStateStamp(dir); ok && st.HeadOID != "" {
		return st.HeadOID
	}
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
	var args []byte
	if runtime.GOOS == "windows" {
		exe, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		args, _ = json.Marshal([]string{exe, "-test.run=^TestFakeAgent$"})
		t.Setenv("AGENT_REPOS_TEST_HELPER", "1")
	} else {
		scriptPath := filepath.Join(t.TempDir(), "fake-agent.sh")
		const script = `#!/bin/sh
input=$(cat)
case "$input" in
  *"${WANT_INPUT:-}"*) ;;
  *) exit 2 ;;
esac
if [ "${REPLACE_INDEX:-}" = "1" ]; then
  unset GIT_DIR GIT_WORK_TREE GIT_INDEX_FILE GIT_COMMON_DIR GIT_PREFIX GIT_OBJECT_DIRECTORY
  printf '%s' "changed" > data || exit 3
  git add data || exit 4
fi
printf '%s\n' "${AGENT_REPLY:-}"
`
		if err := os.WriteFile(scriptPath, []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
		args, _ = json.Marshal([]string{scriptPath})
	}
	mustGit(t, root, "config", "repos."+action+"Command", string(args))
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

func commitWithDate(t *testing.T, dir, content string, when time.Time) {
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
}
