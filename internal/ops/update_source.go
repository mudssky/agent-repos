package ops

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/mudssky/agent-repos/internal/gitx"
)

// InstallSource identifies how the current agent-repos executable was installed.
type InstallSource string

const (
	// InstallSourceStandalone indicates a standalone downloaded or manually installed binary.
	InstallSourceStandalone InstallSource = "standalone"
	// InstallSourceHomebrew indicates a binary managed by Homebrew inside a Cellar directory.
	InstallSourceHomebrew InstallSource = "homebrew"
	// InstallSourceScoop indicates a binary managed by Scoop on Windows.
	InstallSourceScoop InstallSource = "scoop"

	homebrewTapName     = "mudssky/tap"
	homebrewFormulaName = "mudssky/tap/agent-repos"
	scoopAppName        = "agent-repos"
)

// ResolveCurrentExecutable resolves the current executable path, following symlinks.
func ResolveCurrentExecutable() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	target, err := filepath.EvalSymlinks(exe)
	if err != nil {
		return "", err
	}
	return filepath.Clean(target), nil
}

// DetectInstallSource classifies exePath as Homebrew, Scoop, or standalone.
// Paths are normalized across OS separators and case-folded for cross-platform reliability.
func DetectInstallSource(exePath string) InstallSource {
	if strings.TrimSpace(exePath) == "" {
		return InstallSourceStandalone
	}
	resolved := exePath
	if eval, err := filepath.EvalSymlinks(exePath); err == nil {
		resolved = eval
	}
	norm := normalizePathForMatch(resolved)
	if isHomebrewCellarPath(norm) {
		return InstallSourceHomebrew
	}
	if isScoopAppPath(norm) {
		return InstallSourceScoop
	}
	return InstallSourceStandalone
}

func normalizePathForMatch(p string) string {
	// Normalize Windows backslashes too so cross-platform unit tests work on Linux/macOS.
	s := strings.ReplaceAll(strings.TrimSpace(p), "\\", "/")
	for strings.Contains(s, "//") {
		s = strings.ReplaceAll(s, "//", "/")
	}
	return strings.ToLower(strings.TrimSuffix(s, "/"))
}

func isHomebrewCellarPath(normPath string) bool {
	if strings.Contains(normPath, "/cellar/agent-repos/") {
		return true
	}
	if cellar := strings.TrimSpace(os.Getenv("HOMEBREW_CELLAR")); cellar != "" {
		prefix := normalizePathForMatch(cellar) + "/agent-repos/"
		if strings.HasPrefix(normPath, prefix) {
			return true
		}
	}
	if hbPrefix := strings.TrimSpace(os.Getenv("HOMEBREW_PREFIX")); hbPrefix != "" {
		prefix := normalizePathForMatch(hbPrefix) + "/cellar/agent-repos/"
		if strings.HasPrefix(normPath, prefix) {
			return true
		}
	}
	return false
}

func isScoopAppPath(normPath string) bool {
	if strings.Contains(normPath, "/scoop/apps/agent-repos/") {
		return true
	}
	for _, envName := range []string{"SCOOP", "SCOOP_GLOBAL"} {
		if base := strings.TrimSpace(os.Getenv(envName)); base != "" {
			prefix := normalizePathForMatch(base) + "/apps/agent-repos/"
			if strings.HasPrefix(normPath, prefix) {
				return true
			}
		}
	}
	return false
}

// ManualUpgradeCommand returns the human-readable upgrade command for source.
func ManualUpgradeCommand(source InstallSource) string {
	switch source {
	case InstallSourceHomebrew:
		return "brew update && brew upgrade " + homebrewFormulaName
	case InstallSourceScoop:
		return "scoop update && scoop update " + scoopAppName
	case InstallSourceStandalone:
		return "agent-repos update"
	default:
		return "agent-repos update"
	}
}

// ManagedUpdateOptions configures package-manager delegated upgrades.
type ManagedUpdateOptions struct {
	Source   InstallSource
	Stdout   io.Writer
	Stderr   io.Writer
	Capture  bool // true for --json mode so package manager output never corrupts JSON stdout
	LookPath func(string) (string, error)
}

// PreviewManagedUpdateCommand returns a human-readable summary of the command(s) that
// RunManagedUpdate will execute for source, without running any mutating command.
func PreviewManagedUpdateCommand(ctx context.Context, source InstallSource, lookPath func(string) (string, error)) ([]string, error) {
	if lookPath == nil {
		lookPath = exec.LookPath
	}
	switch source {
	case InstallSourceHomebrew:
		brewBin, err := lookPath("brew")
		if err != nil {
			return nil, fmt.Errorf("agent-repos is managed by Homebrew, but 'brew' was not found in PATH (upgrade manually with: %s)", ManualUpgradeCommand(source))
		}
		if tapDir := detectHomebrewTapDir(ctx, brewBin); tapDir != "" {
			return []string{
				fmt.Sprintf("git -C %s pull --ff-only", tapDir),
				"HOMEBREW_NO_AUTO_UPDATE=1 brew upgrade " + homebrewFormulaName,
			}, nil
		}
		return []string{
			"brew update",
			"brew upgrade " + homebrewFormulaName,
		}, nil
	case InstallSourceScoop:
		if _, err := lookPath("scoop"); err != nil {
			return nil, fmt.Errorf("agent-repos is managed by Scoop, but 'scoop' was not found in PATH (upgrade manually with: %s)", ManualUpgradeCommand(source))
		}
		return []string{
			"scoop update",
			"scoop update " + scoopAppName,
		}, nil
	case InstallSourceStandalone:
		return nil, nil
	default:
		return nil, fmt.Errorf("unsupported install source: %s", source)
	}
}

// RunManagedUpdate delegates upgrading to Homebrew or Scoop so package-manager directories
// are never overwritten in place.
func RunManagedUpdate(ctx context.Context, opts ManagedUpdateOptions) ([]string, error) {
	lookPath := opts.LookPath
	if lookPath == nil {
		lookPath = exec.LookPath
	}
	switch opts.Source {
	case InstallSourceHomebrew:
		return runHomebrewUpgrade(ctx, opts, lookPath)
	case InstallSourceScoop:
		return runScoopUpgrade(ctx, opts, lookPath)
	case InstallSourceStandalone:
		return nil, errors.New("standalone installation does not use a package manager")
	default:
		return nil, fmt.Errorf("unsupported install source: %s", opts.Source)
	}
}

func runHomebrewUpgrade(ctx context.Context, opts ManagedUpdateOptions, lookPath func(string) (string, error)) ([]string, error) {
	brewBin, err := lookPath("brew")
	if err != nil {
		return nil, fmt.Errorf("agent-repos is managed by Homebrew, but 'brew' was not found in PATH (upgrade manually with: %s)", ManualUpgradeCommand(InstallSourceHomebrew))
	}

	var ran []string
	tapDir := detectHomebrewTapDir(ctx, brewBin)
	if tapDir != "" {
		ran = append(ran, fmt.Sprintf("git -C %s pull --ff-only", tapDir))
		if err := runDelegatedCommand(ctx, opts, nil, "git", "-C", tapDir, "pull", "--ff-only"); err != nil {
			return ran, fmt.Errorf("refresh Homebrew tap %s: %w", homebrewTapName, err)
		}
		ran = append(ran, "HOMEBREW_NO_AUTO_UPDATE=1 brew upgrade "+homebrewFormulaName)
		extraEnv := []string{"HOMEBREW_NO_AUTO_UPDATE=1"}
		if err := runDelegatedCommand(ctx, opts, extraEnv, brewBin, "upgrade", homebrewFormulaName); err != nil {
			return ran, fmt.Errorf("homebrew upgrade failed: %w", err)
		}
		return ran, nil
	}

	ran = append(ran, "brew update")
	if err := runDelegatedCommand(ctx, opts, nil, brewBin, "update"); err != nil {
		return ran, fmt.Errorf("homebrew update failed: %w", err)
	}
	ran = append(ran, "brew upgrade "+homebrewFormulaName)
	if err := runDelegatedCommand(ctx, opts, nil, brewBin, "upgrade", homebrewFormulaName); err != nil {
		return ran, fmt.Errorf("homebrew upgrade failed: %w", err)
	}
	return ran, nil
}

func runScoopUpgrade(ctx context.Context, opts ManagedUpdateOptions, lookPath func(string) (string, error)) ([]string, error) {
	scoopBin, err := lookPath("scoop")
	if err != nil {
		return nil, fmt.Errorf("agent-repos is managed by Scoop, but 'scoop' was not found in PATH (upgrade manually with: %s)", ManualUpgradeCommand(InstallSourceScoop))
	}
	ran := []string{"scoop update"}
	if err := runDelegatedCommand(ctx, opts, nil, scoopBin, "update"); err != nil {
		return ran, fmt.Errorf("scoop update failed: %w", err)
	}
	ran = append(ran, "scoop update "+scoopAppName)
	if err := runDelegatedCommand(ctx, opts, nil, scoopBin, "update", scoopAppName); err != nil {
		return ran, fmt.Errorf("scoop upgrade failed: %w", err)
	}
	return ran, nil
}

func detectHomebrewTapDir(ctx context.Context, brewBin string) string {
	cmd := exec.CommandContext(ctx, brewBin, "--repo", homebrewTapName)
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	tapDir := strings.TrimSpace(string(out))
	if tapDir == "" || !gitx.Exists(filepath.Join(tapDir, ".git")) {
		return ""
	}
	return tapDir
}

func runDelegatedCommand(ctx context.Context, opts ManagedUpdateOptions, extraEnv []string, name string, args ...string) error {
	cmd := exec.CommandContext(ctx, name, args...)
	if len(extraEnv) > 0 {
		cmd.Env = append(os.Environ(), extraEnv...)
	}
	var captured bytes.Buffer
	if opts.Capture {
		cmd.Stdout = &captured
		cmd.Stderr = &captured
	} else {
		cmd.Stdout = opts.Stdout
		cmd.Stderr = opts.Stderr
	}
	if err := cmd.Run(); err != nil {
		if opts.Capture {
			if msg := strings.TrimSpace(captured.String()); msg != "" {
				return fmt.Errorf("%w: %s", err, msg)
			}
		}
		return err
	}
	return nil
}
