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
	return runGitContext(ctx, false, dir, args...)
}

// GitRead executes a read-only git query in dir with GIT_OPTIONAL_LOCKS=0.
func GitRead(dir string, args ...string) (string, error) {
	return GitReadContext(context.Background(), dir, args...)
}

// GitReadContext executes a read-only git query in dir honoring ctx cancellation/deadlines
// and setting GIT_OPTIONAL_LOCKS=0 so concurrent editors or index locks do not stall inspection.
func GitReadContext(ctx context.Context, dir string, args ...string) (string, error) {
	return runGitContext(ctx, true, dir, args...)
}

func runGitContext(ctx context.Context, readOnly bool, dir string, args ...string) (string, error) {
	debugEnabled := diag.Enabled(slog.LevelDebug)
	var started time.Time
	if debugEnabled {
		started = time.Now()
	}
	fullArgs := append([]string{"--literal-pathspecs", "-c", "submodule.recurse=false", "-c", "fetch.recurseSubmodules=false"}, args...)
	cmd := exec.CommandContext(ctx, "git", fullArgs...)
	cmd.Dir = dir
	cmd.Env = CleanGitEnv()
	if readOnly {
		cmd.Env = append(cmd.Env, "GIT_OPTIONAL_LOCKS=0", "GIT_TERMINAL_PROMPT=0")
	} else if _, limited := ctx.Deadline(); limited {
		cmd.Env = append(cmd.Env, "GIT_TERMINAL_PROMPT=0")
	}
	ConfigureProcessGroup(cmd)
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
		subcmd := ""
		if len(args) > 0 {
			subcmd = args[0]
		}
		errMsg := strings.TrimSpace(stderr.String())
		if ctxErr := ctx.Err(); ctxErr != nil {
			if errMsg != "" {
				return "", fmt.Errorf("%s: git %s: %w (%s)", dir, subcmd, ctxErr, errMsg)
			}
			return "", fmt.Errorf("%s: git %s: %w", dir, subcmd, ctxErr)
		}
		if errMsg != "" {
			return "", fmt.Errorf("%s: git %s: %w %s", dir, subcmd, err, errMsg)
		}
		return "", fmt.Errorf("%s: git %s: %w", dir, subcmd, err)
	}
	return strings.TrimSuffix(string(b), "\n"), nil
}

// NoMatch reports whether err is a Git exit code 1 (commonly "not found / no match").
func NoMatch(err error) bool {
	var exit *exec.ExitError
	return errors.As(err, &exit) && exit.ExitCode() == 1
}

// WorktreeIdentity holds canonical worktree root and git-dir paths resolved in a single rev-parse call.
type WorktreeIdentity struct {
	TopLevel string
	GitDir   string
	IsBare   bool
}

func classifyInspectWorktreeErr(ctx context.Context, dir string, err error) (WorktreeIdentity, error) {
	if ctx.Err() != nil {
		return WorktreeIdentity{}, err
	}
	lowerErr := strings.ToLower(err.Error())
	if strings.Contains(lowerErr, "not a git repository") {
		return WorktreeIdentity{}, fmt.Errorf("not a git repository: %s", dir)
	}
	if strings.Contains(lowerErr, "must be run in a work tree") {
		if bare, berr := GitReadContext(ctx, dir, "rev-parse", "--is-bare-repository"); berr == nil && strings.TrimSpace(bare) == "true" {
			return WorktreeIdentity{IsBare: true}, fmt.Errorf("bare Git repository is not supported: %s", dir)
		}
	}
	return WorktreeIdentity{}, err
}

// InspectWorktreeContext verifies that dir is a non-bare Git worktree root and returns its
// top-level and absolute git-dir paths in a single Git invocation.
func InspectWorktreeContext(ctx context.Context, dir string) (WorktreeIdentity, error) {
	out, err := GitReadContext(ctx, dir, "rev-parse", "--is-bare-repository", "--show-toplevel", "--absolute-git-dir")
	if err != nil {
		return classifyInspectWorktreeErr(ctx, dir, err)
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) < 3 {
		return WorktreeIdentity{}, fmt.Errorf("%s: unexpected rev-parse output", dir)
	}
	isBare := strings.TrimSpace(lines[0]) == "true"
	if isBare {
		return WorktreeIdentity{IsBare: true}, fmt.Errorf("bare Git repository is not supported: %s", dir)
	}
	top := strings.TrimSpace(lines[1])
	gitDir := strings.TrimSpace(lines[2])
	actual, err := os.Stat(top)
	if err != nil {
		return WorktreeIdentity{}, err
	}
	expected, err := os.Stat(dir)
	if err != nil || !os.SameFile(actual, expected) {
		return WorktreeIdentity{}, fmt.Errorf("%s is not a Git worktree root", dir)
	}
	return WorktreeIdentity{
		TopLevel: top,
		GitDir:   gitDir,
		IsBare:   false,
	}, nil
}

// Checkout verifies that dir is a Git worktree root.
func Checkout(dir string) error {
	return CheckoutContext(context.Background(), dir)
}

// CheckoutContext verifies that dir is a Git worktree root honoring ctx.
func CheckoutContext(ctx context.Context, dir string) error {
	_, err := InspectWorktreeContext(ctx, dir)
	return err
}

// CheckOrigin verifies that dir is a Git worktree root and, when url is non-empty,
// that remote.origin.url matches url (ignoring optional trailing .git).
func CheckOrigin(dir, url string) error {
	return CheckOriginContext(context.Background(), dir, url)
}

// CheckOriginContext verifies that dir is a Git worktree root and optional origin URL honoring ctx.
func CheckOriginContext(ctx context.Context, dir, url string) error {
	_, _, err := VerifyWorktreeAndOriginContext(ctx, dir, url)
	return err
}

// VerifyWorktreeAndOriginContext checks worktree root identity and origin URL (reading origin once),
// returning the resolved WorktreeIdentity and local remote.origin.url.
func VerifyWorktreeAndOriginContext(ctx context.Context, dir, expectedURL string) (WorktreeIdentity, string, error) {
	id, err := InspectWorktreeContext(ctx, dir)
	if err != nil {
		return WorktreeIdentity{}, "", err
	}
	origin, err := GitReadContext(ctx, dir, "config", "--get", "remote.origin.url")
	if err != nil {
		if ctx.Err() != nil {
			return id, "", err
		}
		if expectedURL != "" {
			return id, "", fmt.Errorf("%s: origin differs from manifest; refusing to use this checkout", dir)
		}
		return id, "", nil
	}
	origin = strings.TrimSpace(origin)
	if expectedURL != "" && strings.TrimSuffix(origin, ".git") != strings.TrimSuffix(expectedURL, ".git") {
		return id, "", fmt.Errorf("%s: origin differs from manifest; refusing to use this checkout", dir)
	}
	return id, origin, nil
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
