package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/mudssky/agent-repos/internal/i18n"
	"github.com/mudssky/agent-repos/internal/ops"
)

func newTestUpdateCmd(jsonMode bool) (*cobra.Command, *bytes.Buffer) {
	sub := &cobra.Command{Use: "update"}
	sub.Flags().String("lang", "en", "")
	sub.Flags().Bool("json", jsonMode, "")
	var out, errBuf bytes.Buffer
	sub.SetOut(&out)
	sub.SetErr(&errBuf)
	return sub, &out
}

func TestExecuteUpdateHomebrewDelegationDryRunAndCheck(t *testing.T) {
	oldVer := ops.Version
	ops.Version = "v0.8.0"
	defer func() { ops.Version = oldVer }()

	cellarExe := "/opt/homebrew/Cellar/agent-repos/0.8.0/bin/agent-repos"
	installBinaryCalled := false
	managedCalled := false
	managedCapture := false

	deps := updateDeps{
		latestRelease: func(context.Context) (ops.Release, error) {
			return ops.Release{Tag: "v0.9.0"}, nil
		},
		resolveExe: func() (string, error) {
			return cellarExe, nil
		},
		detectSource: ops.DetectInstallSource,
		installBinary: func(context.Context, ops.Release, string) error {
			installBinaryCalled = true
			return nil
		},
		previewManaged: func(context.Context, ops.InstallSource) ([]string, error) {
			return []string{
				"git -C /opt/homebrew/Library/Taps/mudssky/homebrew-tap pull --ff-only",
				"HOMEBREW_NO_AUTO_UPDATE=1 brew upgrade mudssky/tap/agent-repos",
			}, nil
		},
		runManaged: func(_ context.Context, opts ops.ManagedUpdateOptions) ([]string, error) {
			managedCalled = true
			managedCapture = opts.Capture
			return []string{"HOMEBREW_NO_AUTO_UPDATE=1 brew upgrade mudssky/tap/agent-repos"}, nil
		},
	}

	l := i18n.Resolve("en")

	// 1. --check must be read-only and surface homebrew installSource in JSON.
	cmd, out := newTestUpdateCmd(true)
	if err := executeUpdate(context.Background(), cmd, l, true, false, deps); err != nil {
		t.Fatalf("update --check --json: %v", err)
	}
	if managedCalled || installBinaryCalled {
		t.Fatalf("--check must not invoke package manager or binary install")
	}
	var checkDoc updateJSONOutput
	if err := json.Unmarshal(out.Bytes(), &checkDoc); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, out.String())
	}
	if checkDoc.InstallSource != "homebrew" || !checkDoc.Available || checkDoc.Updated {
		t.Fatalf("unexpected check JSON: %+v", checkDoc)
	}

	// 2. --dry-run previews Homebrew commands without running them.
	cmd, out = newTestUpdateCmd(false)
	if err := executeUpdate(context.Background(), cmd, l, false, true, deps); err != nil {
		t.Fatalf("update --dry-run: %v", err)
	}
	if managedCalled || installBinaryCalled {
		t.Fatalf("--dry-run must not invoke package manager or binary install")
	}
	if !strings.Contains(out.String(), "Dry run") || !strings.Contains(out.String(), "brew upgrade mudssky/tap/agent-repos") {
		t.Fatalf("expected dry-run homebrew preview, got:\n%s", out.String())
	}

	// 3. Real update on Homebrew delegates to brew, captures output in --json mode, and NEVER overwrites Cellar binary.
	cmd, out = newTestUpdateCmd(true)
	if err := executeUpdate(context.Background(), cmd, l, false, false, deps); err != nil {
		t.Fatalf("update --json on homebrew: %v", err)
	}
	if !managedCalled || !managedCapture || installBinaryCalled {
		t.Fatalf("expected managed delegation with Capture=true and no binary overwrite: managed=%v capture=%v binary=%v",
			managedCalled, managedCapture, installBinaryCalled)
	}
	var updDoc updateJSONOutput
	if err := json.Unmarshal(out.Bytes(), &updDoc); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, out.String())
	}
	if !updDoc.Updated || updDoc.Available || updDoc.InstallSource != "homebrew" || len(updDoc.Commands) != 1 {
		t.Fatalf("unexpected updated JSON: %+v", updDoc)
	}

	// 4. Up-to-date Homebrew install does not invoke brew at all.
	managedCalled = false
	deps.latestRelease = func(context.Context) (ops.Release, error) {
		return ops.Release{Tag: "v0.8.0"}, nil
	}
	cmd, out = newTestUpdateCmd(false)
	if err := executeUpdate(context.Background(), cmd, l, false, false, deps); err != nil {
		t.Fatalf("up-to-date update: %v", err)
	}
	if managedCalled || !strings.Contains(out.String(), "is up to date") {
		t.Fatalf("expected up-to-date without calling brew, managed=%v out=%q", managedCalled, out.String())
	}
}
