package gitx

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/mudssky/agent-repos/internal/diag"
)

// Exists reports whether a filesystem entry (including a broken symlink) exists.
func Exists(name string) bool {
	_, err := os.Lstat(name)
	return !errors.Is(err, os.ErrNotExist)
}

// CleanGitEnv returns os.Environ() with ambient Git repository variables removed
// so child processes cannot be redirected to a different worktree.
func CleanGitEnv() []string {
	var env []string
	for _, v := range os.Environ() {
		k, _, _ := strings.Cut(v, "=")
		switch strings.ToUpper(k) {
		case "GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_COMMON_DIR", "GIT_PREFIX", "GIT_OBJECT_DIRECTORY":
			continue
		}
		env = append(env, v)
	}
	return env
}

// Git executes a git command in dir with ambient Git environment variables stripped.
func Git(dir string, args ...string) (string, error) {
	return GitContext(context.Background(), dir, args...)
}

// GitContext executes a git command in dir honoring ctx cancellation/deadlines.
func GitContext(ctx context.Context, dir string, args ...string) (string, error) {
	debugEnabled := diag.Enabled(slog.LevelDebug)
	var started time.Time
	if debugEnabled {
		started = time.Now()
	}
	cmd := exec.CommandContext(ctx, "git", append([]string{"--literal-pathspecs", "-c", "submodule.recurse=false", "-c", "fetch.recurseSubmodules=false"}, args...)...)
	cmd.Dir = dir
	cmd.Env = CleanGitEnv()
	if _, limited := ctx.Deadline(); limited {
		cmd.Env = append(cmd.Env, "GIT_TERMINAL_PROMPT=0")
		cmd.WaitDelay = time.Second
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	b, err := cmd.Output()
	if debugEnabled {
		attrs := []slog.Attr{
			slog.String("dir", dir),
			slog.String("args", strings.Join(diag.SanitizeArgs(args), " ")),
			slog.Int64("duration_ms", time.Since(started).Milliseconds()),
		}
		if err != nil {
			attrs = append(attrs, slog.String("error", diag.SanitizeString(err.Error())))
		}
		diag.Logger().LogAttrs(ctx, slog.LevelDebug, "git_command", attrs...)
	}
	if err != nil {
		return "", fmt.Errorf("%s: git %s: %w %s", dir, args[0], err, strings.TrimSpace(stderr.String()))
	}
	return strings.TrimSuffix(string(b), "\n"), nil
}

// NoMatch reports whether err is a Git exit code 1 (commonly "not found / no match").
func NoMatch(err error) bool {
	var exit *exec.ExitError
	return errors.As(err, &exit) && exit.ExitCode() == 1
}

// Checkout verifies that dir is a Git worktree root.
func Checkout(dir string) error {
	top, err := Git(dir, "rev-parse", "--show-toplevel")
	if err != nil {
		return err
	}
	actual, err := os.Stat(top)
	if err != nil {
		return err
	}
	expected, err := os.Stat(dir)
	if err != nil || !os.SameFile(actual, expected) {
		return fmt.Errorf("%s is not a Git worktree root", dir)
	}
	return nil
}

// CheckOrigin verifies that dir is a Git worktree root and, when url is non-empty,
// that remote.origin.url matches url (ignoring optional trailing .git).
func CheckOrigin(dir, url string) error {
	if err := Checkout(dir); err != nil {
		return err
	}
	if url != "" {
		origin, err := Git(dir, "config", "--get", "remote.origin.url")
		if err != nil || strings.TrimSuffix(origin, ".git") != strings.TrimSuffix(url, ".git") {
			return fmt.Errorf("%s: origin differs from manifest; refusing to use this checkout", dir)
		}
	}
	return nil
}

// AtomicWriteFile writes data to a temporary file in file's directory and renames it atomically.
func AtomicWriteFile(file string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(file)
	tmp, err := os.CreateTemp(dir, ".agent-repos-tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, file)
}
