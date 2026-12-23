# Workspace Maintenance, Operations & Tuning

Read this reference for infrequent or structural workspace operations, hooks, runtime links, run logs, telemetry stats, CLI upgrades, or local scan tuning.

## 1. Maintenance Command Quick Reference

```bash
agent-repos init --template workspace --git-init          # Scaffold a new workspace
agent-repos get [path|@group ...] [-r|--no-recursive]     # Clone missing manifest repos (non-recursive by default, like git clone; supports --include-lazy)
agent-repos add <url|repo> <path> [-r|--no-recursive]     # Register & clone a repo (--desc "...", --tag a,b, --lazy)
agent-repos clone <url|path|@group> [-r|--no-recursive]   # Clone remote URL (--ref/--fork) or manifest paths/@groups (cross-level @group/deep paths bootstrap required ancestors only)
agent-repos mv <src> archive/<name> --drop                # Archive repo & drop clean checkout
agent-repos relocate --from ../forgejo --json             # Preview moves; add --with-worktrees for submodules/worktrees, --leave-symlink for legacy paths, --apply after approval
agent-repos adopt --dry-run                               # Discover & register unmanaged local repos
agent-repos catalog --write README.md                     # Refresh Markdown catalog block (always full; ignores --limit & --max-tokens)
agent-repos doctor --json                                 # Read-only health check (including large-repo untrackedCache hints)
agent-repos status --fresh / --all                        # Bypass scan.cacheTTL / inspect deferred scan:explicit repos
agent-repos hooks status / install / export <repo>        # Manage worktree-safe hooks (.githooks, hookPolicies via LEFTHOOK_CONFIG, or export standalone lefthook.yml)
agent-repos links list --all / scan / apply --dry-run     # Inspect, probe on demand, and preview cross-platform runtime linkTemplates
agent-repos links apply / doctor / rm <key>               # Activate mounts (.git/info/exclude), diagnose drift, or safely unbind without touching targets
agent-repos run -r qa --resume                            # Resume interrupted/failed multi-repo run (auto re-runs changed repos)
agent-repos logs last --failed                            # Inspect complete logs for failed repositories (also logs last <repo> / prune)
agent-repos stats [--days 30] [--web] [--all-apps]        # Inspect local CLI operation telemetry, token volume, or open localhost WebUI
agent-repos update --dry-run / update                     # Package-manager-aware update (Homebrew / Scoop / standalone) + auto-refresh global skill (--no-sync-skill to skip)
agent-repos skill install --global --lang en              # Install or refresh this skill (en / zh-CN)
```

## 2. Leaf Repository Metadata & Scripts

Leaf repositories can declare `desc`, `tags`, and `scripts` in:
- `.agent-repos.yaml`
- `package.json` (`"agentRepos"` + native `"scripts"`)
- `pyproject.toml` (`[tool.agent-repos]` + `[project].description` + `[tool.poe.tasks]`)

Child `desc` overrides parent; `tags` merge and deduplicate.

## 3. Local-Only Scan, Output Budget & Telemetry Tuning

Configure machine-local overrides in untracked `agent-repos.local.yaml` or `~/.config/agent-repos/config.yaml` (never commit):

- **Clone recursion policy** (aligned with `git clone` not recursing submodules by default):
  - `clone`, `get`, `init`, `add`, and `sync --init` all default to **non-recursive** (`clone.recursive: false`) unless overridden via `--recursive` (`-r`), `--no-recursive`, `AGENT_REPOS_CLONE_RECURSIVE`, root workspace `agent-repos.yaml`, `agent-repos.local.yaml`, or global `~/.config/agent-repos/config.yaml`.
  - Root workspace `agent-repos.yaml` (and scaffold templates `workspace` / `monorepo-hub` / `hybrid-submodules`) can declare shared `clone:` defaults (`recursive: true`, `recursiveByPlatform: { github: false }`, `recursiveByPath: { "reference/**": false }`); nested or external cloned child manifests never participate and cannot escalate recursion.
  - Policy is evaluated per repository level (so a `gitea` hub can clone a direct `github` submodule without recursing inside that `github` submodule). Skipped nested repos/submodules are never silently dropped — check CLI hints or JSON `skippedNested` and re-run `agent-repos get --recursive <path>` to populate idempotently.
  - Cross-level `@group` or deep nested paths (e.g. `agent-repos clone @vaults` or `clone hubs/ek/career`) automatically bootstrap only the required uncloned ancestors without pulling unselected siblings.
- **Scan tuning**:
  - `scan.timeout` (default `15s`, `--scan-timeout`)
  - `scan.concurrency` (`auto` or `1–32`)
  - `scan.cacheTTL` (default `0` disabled; read-only views label `cached`, `--fresh` bypasses; write/plan commands always inspect live state)
  - `scan.explicit` / shared `scanExplicit` (including nested manifests scoped to their own subtree): defers untouched reference repos unless explicitly targeted, `--all`, or `.git`/submodule pin changed
  - `sync.explicit` / shared `syncExplicit` (including nested manifests scoped to their own subtree, or per-repo `sync: explicit` / `sync: default`): skips unscoped network `sync`/`pull`/`status --fetch` even with local edits unless explicitly targeted or `--all` is passed
- **Output budget**: `ui.maxTokens` / `AGENT_REPOS_MAX_TOKENS` / `--max-tokens` (default `2000` in `--json`/non-TTY; `0` disables).
- **Local telemetry**: `telemetry.enabled` (or `DO_NOT_TRACK=1` / `AGENT_REPOS_TELEMETRY=off` / `--no-telemetry`), `telemetry.dir` (`AGENT_REPOS_TELEMETRY_DIR`; custom dirs auto-register for `cli-telemetry serve`).

## 4. Runtime `linkTemplates` & `linkOverrides`

- Shared runtime candidates live in `agent-repos.yaml` under `linkTemplates` (default `policy: explicit`; supports Git repos and `kind: dir` non-Git directories such as `~/.agents`, searchable via `search` and skipped by Git commands).
- Per-machine overrides/disables live in untracked `agent-repos.local.yaml` under `linkOverrides` (and legacy local-only `links`).
- `explicit` links stay visible in `list`/`status` but require explicit selectors (`@runtime`, `live/...`, or `--kind linked`) for `sync`/`commit`/`push`/`exec`/`run`/`search`/`hooks`/`plan`. Directory mounts do not alter OS sandbox permissions or editor indexing.
