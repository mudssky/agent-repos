#!/usr/bin/env bash
# Generate a completely fictional, sanitized multi-repo demo workspace for
# agent-repos TUI recordings, screenshots, and documentation.
#
# Usage:
#   ./scripts/demo-workspace.sh [target-dir]
#   ./scripts/demo-workspace.sh --clean [target-dir]
set -euo pipefail

CLEAN=0
if [[ "${1:-}" == "--clean" ]]; then
  CLEAN=1
  shift
fi

TARGET_DIR="${1:-/tmp/agent-repos-demo}"
MARKER="$TARGET_DIR/.agent-repos-demo-marker"

if [[ "$CLEAN" -eq 1 ]]; then
  if [[ -f "$MARKER" ]]; then
    rm -rf "$TARGET_DIR"
    echo "Cleaned demo workspace: $TARGET_DIR"
  else
    echo "Refusing to clean $TARGET_DIR (missing $MARKER)" >&2
    exit 1
  fi
  exit 0
fi

if [[ -e "$TARGET_DIR" ]]; then
  if [[ -f "$MARKER" ]]; then
    rm -rf "$TARGET_DIR"
  else
    echo "Target directory already exists without demo marker: $TARGET_DIR" >&2
    exit 1
  fi
fi

mkdir -p "$TARGET_DIR"
touch "$MARKER"

REMOTES="$TARGET_DIR/remotes"
FAKE_HOME="$TARGET_DIR/home"
WS="$TARGET_DIR/acme-workspace"

mkdir -p "$REMOTES/github" "$REMOTES/forge" "$FAKE_HOME/.agents/skills/workspace-review" "$FAKE_HOME/.agents/skills/release-check" "$WS"

git_cfg() {
  git -c user.name="Demo Bot" -c user.email="demo@acme.example" -c init.defaultBranch=main "$@"
}

# Create a local bare remote and clone it to a destination path.
# Usage: make_repo <group:github|forge> <repo-name> <dest-dir> <init-callback>
make_repo() {
  local group="$1"
  local name="$2"
  local dest="$3"
  local bare="$REMOTES/$group/$name.git"

  mkdir -p "$(dirname "$bare")" "$(dirname "$dest")"
  git_cfg init --bare "$bare" >/dev/null 2>&1

  local tmp_seed="$TARGET_DIR/.seed-$name"
  rm -rf "$tmp_seed"
  git_cfg init "$tmp_seed" >/dev/null 2>&1
  git -C "$tmp_seed" remote add origin "$bare"
  "$4" "$tmp_seed"
  git -C "$tmp_seed" add -A
  git_cfg -C "$tmp_seed" commit -m "feat: initial $name scaffold" >/dev/null 2>&1
  git -C "$tmp_seed" push -u origin main >/dev/null 2>&1
  rm -rf "$tmp_seed"

  if [[ "$dest" != "NONE" ]]; then
    git_cfg clone "$bare" "$dest" >/dev/null 2>&1
  fi
}

seed_beacon_api() {
  local d="$1"
  mkdir -p "$d/internal/auth" "$d/internal/router"
  cat > "$d/go.mod" <<'EOF'
module github.com/acme-labs/beacon-api

go 1.24
EOF
  cat > "$d/internal/auth/token.go" <<'EOF'
package auth

import "time"

// TokenPolicy defines workspace session token lifetimes.
type TokenPolicy struct {
	Issuer   string
	TokenTTL time.Duration
}

// ResolveTokenTTL returns a bounded session TTL for API callers.
func ResolveTokenTTL(policy TokenPolicy) time.Duration {
	if policy.TokenTTL <= 0 {
		return 15 * time.Minute
	}
	return policy.TokenTTL
}
EOF
  cat > "$d/internal/router/health.go" <<'EOF'
package router

// HealthStatus summarizes upstream readiness for beacon-api.
func HealthStatus() string {
	return "ok"
}
EOF
  cat > "$d/.agent-repos.yaml" <<'EOF'
version: 1
desc: Core HTTP API gateway for Acme services
tags: [app, go, core]
scripts:
  qa:
    desc: Run Go unit tests and static checks
    cmd: "echo '[beacon-api] qa passed (12 tests)'"
  test:
    desc: Execute API test suite
    cmd: "echo '[beacon-api] tests ok'"
  lint:
    desc: Run API linter
    cmd: "echo '[beacon-api] lint clean'"
EOF
}

seed_prism_web() {
  local d="$1"
  mkdir -p "$d/src/lib"
  cat > "$d/package.json" <<'EOF'
{
  "name": "@acme/prism-web",
  "version": "1.4.0",
  "private": true,
  "scripts": {
    "dev": "echo '[prism-web] dev server ready on :5173'",
    "build": "echo '[prism-web] production bundle built'",
    "test": "echo '[prism-web] 28 specs passed'",
    "qa": "echo '[prism-web] typecheck + lint + test passed'"
  }
}
EOF
  cat > "$d/src/lib/session.ts" <<'EOF'
export interface SessionToken {
  accessToken: string;
  expiresAt: number;
}

export function isTokenFresh(token: SessionToken, now = Date.now()): boolean {
  return token.expiresAt > now + 30_000;
}
EOF
}

seed_flux_sdk() {
  local d="$1"
  mkdir -p "$d/client"
  cat > "$d/go.mod" <<'EOF'
module github.com/acme-labs/flux-sdk

go 1.24
EOF
  cat > "$d/client/client.go" <<'EOF'
package client

// Client manages authenticated requests with automatic token refresh.
type Client struct {
	BaseURL string
	Token   string
}

func New(baseURL, token string) *Client {
	return &Client{BaseURL: baseURL, Token: token}
}
EOF
  cat > "$d/.agent-repos.yaml" <<'EOF'
version: 1
desc: Go client SDK for Beacon and Flux streams
tags: [lib, go, sdk]
scripts:
  qa:
    desc: Verify SDK compilation and unit tests
    cmd: "echo '[flux-sdk] qa passed'"
  test:
    desc: Run SDK unit tests
    cmd: "echo '[flux-sdk] tests passed'"
EOF
}

seed_envoy_kit() {
  local d="$1"
  cat > "$d/README.md" <<'EOF'
# envoy-kit
Reusable Envoy proxy templates for Acme edge clusters.
EOF
  cat > "$d/proxy.yaml" <<'EOF'
version: 1
listener:
  port: 8443
  tls: strict
EOF
}

seed_deploy_stack() {
  local d="$1"
  cat > "$d/compose.yaml" <<'EOF'
services:
  beacon-api:
    image: ghcr.io/acme-labs/beacon-api:stable
    restart: unless-stopped
EOF
  cat > "$d/.agent-repos.yaml" <<'EOF'
version: 1
desc: Self-hosted container stack and edge proxy templates
tags: [infra, ops]
scripts:
  qa:
    desc: Validate compose manifests and proxy configs
    cmd: "echo '[deploy-stack] compose config valid'"
EOF
}

seed_nova_cli() {
  local d="$1"
  mkdir -p "$d/cmd/nova"
  cat > "$d/go.mod" <<'EOF'
module github.com/acme-labs/nova-cli

go 1.24
EOF
  cat > "$d/cmd/nova/main.go" <<'EOF'
package main

import "fmt"

// ResolveTokenSource locates the active profile token without printing secrets.
func ResolveTokenSource(profile string) string {
	if profile == "" {
		return "default"
	}
	return profile
}

func main() {
	fmt.Println("nova-cli", ResolveTokenSource("staging"))
}
EOF
  cat > "$d/.agent-repos.yaml" <<'EOF'
version: 1
desc: Developer automation CLI for releases and diagnostics
tags: [app, go, cli]
scripts:
  qa:
    desc: Run CLI tests and vet checks
    cmd: "echo '[nova-cli] qa passed'"
  build:
    desc: Compile nova binary
    cmd: "echo '[nova-cli] build complete'"
EOF
}

seed_ui_tokens() {
  local d="$1"
  mkdir -p "$d/tokens"
  cat > "$d/package.json" <<'EOF'
{
  "name": "@acme/ui-tokens",
  "version": "2.1.0",
  "private": true,
  "scripts": {
    "build": "echo '[ui-tokens] css variables generated'",
    "qa": "echo '[ui-tokens] token schema verified'"
  }
}
EOF
  cat > "$d/tokens/palette.json" <<'EOF'
{
  "accent": "#7AA2F7",
  "surface": "#1A1B26",
  "tokenBorder": "#414868"
}
EOF
}

seed_py_metrics() {
  local d="$1"
  mkdir -p "$d/py_metrics"
  cat > "$d/pyproject.toml" <<'EOF'
[project]
name = "py-metrics"
version = "0.5.0"

[project.scripts]
metrics-check = "py_metrics.cli:main"
EOF
  cat > "$d/py_metrics/cli.py" <<'EOF'
def main() -> None:
    print("metrics ok")
EOF
}

seed_dev_scripts() {
  local d="$1"
  cat > "$d/README.md" <<'EOF'
# dev-scripts
Shared workspace lint and changelog helpers.
EOF
}

seed_mobile_companion() {
  local d="$1"
  cat > "$d/README.md" <<'EOF'
# mobile-companion
Optional mobile client repository.
EOF
}

seed_legacy_portal() {
  local d="$1"
  cat > "$d/README.md" <<'EOF'
# legacy-portal
Archived legacy admin portal kept lazy by default.
EOF
}

seed_v1_monolith() {
  local d="$1"
  cat > "$d/README.md" <<'EOF'
# v1-monolith
Historical monolith kept deferred via scanExplicit.
EOF
}

seed_ref_bubbletea() {
  local d="$1"
  cat > "$d/README.md" <<'EOF'
# bubbletea-notes
Read-only reference notes for terminal UI patterns and token rendering.
EOF
}

seed_codex_config() {
  local d="$1"
  cat > "$d/config.toml" <<'EOF'
model = "demo-coder-pro"
approval_policy = "on-request"
EOF
  cat > "$d/README.md" <<'EOF'
# codex-config
Machine-local coding agent configuration repository.
EOF
}

# 1. Initialize parent workspace repo
git_cfg init "$WS" >/dev/null 2>&1

# 2. Seed all sub-repositories with realistic states
make_repo github beacon-api "$WS/apps/beacon-api" seed_beacon_api
make_repo github prism-web "$WS/apps/prism-web" seed_prism_web
make_repo github flux-sdk "$WS/libs/flux-sdk" seed_flux_sdk
make_repo forge  envoy-kit NONE seed_envoy_kit
make_repo forge  deploy-stack "$WS/infra/deploy-stack" seed_deploy_stack
make_repo github nova-cli "$WS/apps/nova-cli" seed_nova_cli
make_repo github ui-tokens "$WS/libs/ui-tokens" seed_ui_tokens
make_repo github py-metrics "$WS/libs/py-metrics" seed_py_metrics
make_repo forge  dev-scripts "$WS/tools/dev-scripts" seed_dev_scripts
make_repo github mobile-companion NONE seed_mobile_companion
make_repo github legacy-portal NONE seed_legacy_portal
make_repo forge  v1-monolith "$WS/archive/v1-monolith" seed_v1_monolith
make_repo github bubbletea-notes "$WS/reference/github/demo-org/bubbletea-notes" seed_ref_bubbletea
make_repo forge  codex-config "$FAKE_HOME/.codex" seed_codex_config

# 2a. Attach envoy-kit as a real submodule inside infra/deploy-stack, then advance it by 1 commit for a clean pointer diff
git_cfg -C "$WS/infra/deploy-stack" -c protocol.file.allow=always submodule add "$REMOTES/forge/envoy-kit.git" vendor/envoy-kit >/dev/null 2>&1
git_cfg -C "$WS/infra/deploy-stack" commit -m "chore: add envoy-kit submodule" >/dev/null 2>&1
git -C "$WS/infra/deploy-stack" push origin main >/dev/null 2>&1

cat >> "$WS/infra/deploy-stack/vendor/envoy-kit/proxy.yaml" <<'EOF'
  http2: true
EOF
git_cfg -C "$WS/infra/deploy-stack/vendor/envoy-kit" add proxy.yaml
git_cfg -C "$WS/infra/deploy-stack/vendor/envoy-kit" commit -m "feat(proxy): enable HTTP/2 listener defaults" >/dev/null 2>&1
git -C "$WS/infra/deploy-stack/vendor/envoy-kit" push origin main >/dev/null 2>&1

# 2b. Make apps/beacon-api dirty (2 modified + 1 untracked = 3 changes)
cat >> "$WS/apps/beacon-api/internal/auth/token.go" <<'EOF'

// DefaultIssuer returns the demo token issuer label.
func DefaultIssuer() string {
	return "acme-labs"
}
EOF
cat >> "$WS/apps/beacon-api/internal/router/health.go" <<'EOF'

// Ready reports whether dependencies finished warm-up.
func Ready() bool { return true }
EOF
cat > "$WS/apps/beacon-api/internal/auth/token_test.go" <<'EOF'
package auth

import "testing"

func TestResolveTokenTTL(t *testing.T) {
	if ResolveTokenTTL(TokenPolicy{}) <= 0 {
		t.Fatal("expected positive default token TTL")
	}
}
EOF

# 2c. Make apps/prism-web ahead by 2 commits
cat >> "$WS/apps/prism-web/src/lib/session.ts" <<'EOF'

export function formatTokenBadge(fresh: boolean): string {
  return fresh ? "active" : "expired";
}
EOF
git_cfg -C "$WS/apps/prism-web" add src/lib/session.ts
git_cfg -C "$WS/apps/prism-web" commit -m "feat(ui): add session token status badge" >/dev/null 2>&1

cat >> "$WS/apps/prism-web/src/lib/session.ts" <<'EOF'

export const DEFAULT_REFRESH_WINDOW_MS = 60_000;
EOF
git_cfg -C "$WS/apps/prism-web" add src/lib/session.ts
git_cfg -C "$WS/apps/prism-web" commit -m "chore(ui): export refresh window constant" >/dev/null 2>&1

# 2d. Make libs/flux-sdk behind by 1 commit (advance remote via temporary clone, then fetch in workspace)
TMP_UPSTREAM="$TARGET_DIR/.upstream-flux"
git_cfg clone "$REMOTES/github/flux-sdk.git" "$TMP_UPSTREAM" >/dev/null 2>&1
cat >> "$TMP_UPSTREAM/client/client.go" <<'EOF'

// WithToken clones the client with an updated bearer token.
func (c *Client) WithToken(token string) *Client {
	return &Client{BaseURL: c.BaseURL, Token: token}
}
EOF
git_cfg -C "$TMP_UPSTREAM" add client/client.go
git_cfg -C "$TMP_UPSTREAM" commit -m "feat(client): add WithToken helper" >/dev/null 2>&1
git -C "$TMP_UPSTREAM" push origin main >/dev/null 2>&1
rm -rf "$TMP_UPSTREAM"
git -C "$WS/libs/flux-sdk" fetch origin >/dev/null 2>&1

# 3. Populate fake non-Git shared skills directory (~/.agents -> live/dot_agents, kind: dir)
cat > "$FAKE_HOME/.agents/.skill-lock.json" <<'EOF'
{
  "version": 1,
  "skills": [
    "workspace-review",
    "release-check"
  ]
}
EOF
cat > "$FAKE_HOME/.agents/skills/workspace-review/SKILL.md" <<'EOF'
# workspace-review
Inspect multi-repo status, token hygiene, and cross-repo diffs before release.
EOF
cat > "$FAKE_HOME/.agents/skills/release-check/SKILL.md" <<'EOF'
# release-check
Verify QA gates, changelog entries, and tagged binaries across repositories.
EOF

# 4. Write parent workspace manifest, .gitignore, and README
cat > "$WS/agent-repos.yaml" <<EOF
version: 1
desc: Acme Labs multi-repository demo workspace
tags: [workspace]

defaults:
  remote: github
  branch: main

remotes:
  github: $REMOTES/github
  forge: $REMOTES/forge

lazy:
  - "archive/**"
  - "reference/**"

scanExplicit:
  - "archive/**"

discover:
  - "reference/*/*/*"

scripts:
  doctor:
    desc: Run read-only workspace health checks
    cmd: "agent-repos doctor"
  qa-all:
    desc: Run qa script across all active repositories
    cmd: "agent-repos run -r qa"

repos:
  apps/beacon-api:
    desc: Core HTTP API gateway for Acme services
    tags: [app, go, core]
  apps/prism-web:
    desc: Web dashboard and operator console
    tags: [app, ts, web]
  apps/nova-cli:
    desc: Developer automation CLI for releases and diagnostics
    tags: [app, go, cli]
  apps/mobile-companion:
    desc: Optional mobile companion app (uncloned)
    tags: [app, mobile]
  apps/legacy-portal:
    desc: Legacy admin portal (lazy)
    tags: [app, legacy]
    lazy: true
  libs/flux-sdk:
    desc: Go client SDK for Beacon and Flux streams
    tags: [lib, go, sdk]
  libs/ui-tokens:
    desc: Shared design system tokens and palettes
    tags: [lib, ts, design]
  libs/py-metrics:
    desc: Python telemetry and metrics helpers
    tags: [lib, python]
  infra/deploy-stack:
    remote: forge
    desc: Self-hosted container stack and edge proxy templates
    tags: [infra, ops]
  tools/dev-scripts:
    remote: forge
    desc: Shared workspace lint and changelog helpers
    tags: [tools]
  archive/v1-monolith:
    remote: forge
    desc: Historical monolith kept deferred via scanExplicit
    tags: [archive]

linkTemplates:
  live/agent-config/codex-config:
    path:
      default: "~/.codex"
    desc: Machine-local coding agent configuration repo
    tags: [runtime, agent]
  live/dot_agents:
    kind: dir
    path:
      default: "~/.agents"
    desc: Shared cross-agent global skills directory (non-Git)
    tags: [runtime, skills]

groups:
  apps: [apps/*]
  libs: [libs/*]
  infra: [infra/*]
  runtime: [live/dot_agents, live/agent-config/*]
  reference: [reference/*/*/*]
EOF

cat > "$WS/.gitignore" <<'EOF'
/agent-repos.local.yaml
/apps/beacon-api/
/apps/prism-web/
/apps/nova-cli/
/apps/mobile-companion/
/apps/legacy-portal/
/libs/flux-sdk/
/libs/ui-tokens/
/libs/py-metrics/
/infra/deploy-stack/
/tools/dev-scripts/
/archive/v1-monolith/
/reference/
EOF

cat > "$WS/README.md" <<'EOF'
# acme-workspace

Fictional demo workspace generated by `scripts/demo-workspace.sh`.
EOF

git_cfg -C "$WS" add agent-repos.yaml .gitignore README.md
git_cfg -C "$WS" commit -m "chore: initialize acme demo workspace" >/dev/null 2>&1
git_cfg init --bare "$REMOTES/github/acme-workspace.git" >/dev/null 2>&1
git -C "$WS" remote add origin "$REMOTES/github/acme-workspace.git"
git -C "$WS" push -u origin main >/dev/null 2>&1

# 5. Activate runtime links under isolated HOME/XDG state so the demo never touches user host state
DEMO_XDG_STATE="$TARGET_DIR/xdg-state"
DEMO_XDG_CONFIG="$TARGET_DIR/xdg-config"
mkdir -p "$DEMO_XDG_STATE" "$DEMO_XDG_CONFIG"

HOME="$FAKE_HOME" XDG_STATE_HOME="$DEMO_XDG_STATE" XDG_CONFIG_HOME="$DEMO_XDG_CONFIG" \
  agent-repos -C "$WS" links apply >/dev/null

cat <<EOF
Demo workspace ready!
  Workspace : $WS
  Fake HOME : $FAKE_HOME
  XDG State : $DEMO_XDG_STATE
  XDG Config: $DEMO_XDG_CONFIG

Try running:
  HOME="$FAKE_HOME" XDG_STATE_HOME="$DEMO_XDG_STATE" XDG_CONFIG_HOME="$DEMO_XDG_CONFIG" \\
    agent-repos -C "$WS" tui --lang en
EOF
