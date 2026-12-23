package config

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mudssky/agent-repos/internal/gitx"
)

func TestCloneRecursivePolicyPrecedence(t *testing.T) {
	tmp := t.TempDir()
	globalCfg := filepath.Join(tmp, "global-config.yaml")
	t.Setenv("AGENT_REPOS_CONFIG", globalCfg)
	t.Setenv(EnvCloneRecursive, "")

	wsRoot := filepath.Join(tmp, "ws")
	if err := os.MkdirAll(wsRoot, 0o750); err != nil {
		t.Fatal(err)
	}
	if _, err := gitx.Git(wsRoot, "init", "-q"); err != nil {
		t.Fatalf("git init: %v", err)
	}

	// 1. Built-in default is false when nothing is configured.
	pol, err := LoadCloneRecursivePolicyContext(context.Background(), wsRoot)
	if err != nil {
		t.Fatalf("LoadCloneRecursivePolicyContext empty: %v", err)
	}
	if enabled, src := pol.Resolve(CloneRecursiveTarget{Path: "hubs/ek", Remote: "gitea", URL: "ssh://git@git.internal:32222/u/ek.git"}); enabled || src != "default" {
		t.Fatalf("expected built-in false/default, got (%v, %q)", enabled, src)
	}

	// 2. Global default=true + platform github=false.
	globalYAML := `clone:
  recursive: true
  recursiveByPlatform:
    github: false
    codeberg: false
`
	if err := os.WriteFile(globalCfg, []byte(globalYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	pol, err = LoadCloneRecursivePolicyContext(context.Background(), wsRoot)
	if err != nil {
		t.Fatalf("LoadCloneRecursivePolicyContext global: %v", err)
	}
	if enabled, src := pol.Resolve(CloneRecursiveTarget{Path: "hubs/ek", Remote: "gitea", URL: "ssh://git@git.internal:32222/u/ek.git"}); !enabled || src != "global.default" {
		t.Fatalf("expected gitea -> true/global.default, got (%v, %q)", enabled, src)
	}
	if enabled, src := pol.Resolve(CloneRecursiveTarget{Path: "reference/github/a/b", URL: "https://github.com/a/b.git"}); enabled || src != "global.platform:github" {
		t.Fatalf("expected github -> false/global.platform:github, got (%v, %q)", enabled, src)
	}
	if enabled, src := pol.Resolve(CloneRecursiveTarget{Path: "reference/codeberg/a/b", URL: "https://codeberg.org/a/b.git"}); enabled || src != "global.platform:codeberg" {
		t.Fatalf("expected codeberg -> false/global.platform:codeberg, got (%v, %q)", enabled, src)
	}

	// 3. Workspace local overrides: path > local platform (host > alias > platform) > env > local default > global.
	localYAML := `clone:
  recursive: false
  recursiveByPlatform:
    github.com: true
    gitea: true
  recursiveByPath:
    "reference/**": false
    "reference/github/org/special": true
`
	if err := os.WriteFile(filepath.Join(wsRoot, LocalName), []byte(localYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	pol, err = LoadCloneRecursivePolicyContext(context.Background(), wsRoot)
	if err != nil {
		t.Fatalf("LoadCloneRecursivePolicyContext local: %v", err)
	}
	// Specific path wins over broader glob.
	if enabled, src := pol.Resolve(CloneRecursiveTarget{Path: "reference/github/org/special", URL: "https://github.com/org/special.git"}); !enabled || src != "local.path:reference/github/org/special" {
		t.Fatalf("expected exact path override true, got (%v, %q)", enabled, src)
	}
	// Broader path wins over local platform.
	if enabled, src := pol.Resolve(CloneRecursiveTarget{Path: "reference/github/org/other", URL: "https://github.com/org/other.git"}); enabled || src != "local.path:reference/**" {
		t.Fatalf("expected reference/** false, got (%v, %q)", enabled, src)
	}
	// Host match beats global platform match.
	if enabled, src := pol.Resolve(CloneRecursiveTarget{Path: "forks/mine", URL: "https://github.com/me/mine.git"}); !enabled || src != "local.platform:github.com" {
		t.Fatalf("expected local host github.com true, got (%v, %q)", enabled, src)
	}
	// Local default beats global default.
	if enabled, src := pol.Resolve(CloneRecursiveTarget{Path: "apps/x", URL: "https://gitlab.com/me/x.git"}); enabled || src != "local.default" {
		t.Fatalf("expected local default false, got (%v, %q)", enabled, src)
	}

	// 4. Env overrides local/global scalar default, while local path/platform stay more specific.
	t.Setenv(EnvCloneRecursive, "true")
	pol, err = LoadCloneRecursivePolicyContext(context.Background(), wsRoot)
	if err != nil {
		t.Fatalf("LoadCloneRecursivePolicyContext env: %v", err)
	}
	if enabled, src := pol.Resolve(CloneRecursiveTarget{Path: "apps/x", URL: "https://gitlab.com/me/x.git"}); !enabled || src != "env:"+EnvCloneRecursive {
		t.Fatalf("expected env true, got (%v, %q)", enabled, src)
	}

	// 5. CLI flags override everything.
	if enabled, src := pol.WithCLIOverride(true, false).Resolve(CloneRecursiveTarget{Path: "reference/github/org/other", URL: "https://github.com/org/other.git"}); !enabled || src != "flag:--recursive" {
		t.Fatalf("expected flag --recursive true, got (%v, %q)", enabled, src)
	}
	if enabled, src := pol.WithCLIOverride(false, true).Resolve(CloneRecursiveTarget{Path: "reference/github/org/special", URL: "https://github.com/org/special.git"}); enabled || src != "flag:--no-recursive" {
		t.Fatalf("expected flag --no-recursive false, got (%v, %q)", enabled, src)
	}
}

func TestCloneRecursivePolicyValidationRejectsGlobalPathRules(t *testing.T) {
	tmp := t.TempDir()
	globalCfg := filepath.Join(tmp, "global-config.yaml")
	t.Setenv("AGENT_REPOS_CONFIG", globalCfg)
	if err := os.WriteFile(globalCfg, []byte("clone:\n  recursiveByPath:\n    \"hubs/**\": true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadCloneRecursivePolicyContext(context.Background(), ""); err == nil || !strings.Contains(err.Error(), "clone.recursiveByPath is only supported in workspace") {
		t.Fatalf("expected global clone.recursiveByPath to be rejected, got err=%v", err)
	}
}
