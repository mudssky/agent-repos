---
name: agent-repos
description: Operate safely and efficiently inside multi-repo Git workspaces managed by agent-repos (directories containing agent-repos.yaml, .agent-repos.yaml, or .gitmodules). Use when locating repositories, searching code across repos without falling into .gitignore or --no-ignore traps, discovering runnable scripts, inspecting status/plans, running cross-repo commands, or maintaining workspace manifests.
---

# agent-repos Multi-Repo Workspace Skill

Use this workflow whenever working in a workspace that contains `agent-repos.yaml`, `.agent-repos.yaml`, or `.gitmodules`.

## 1. Orient First (Never Blind-Scan the Root)

Do **not** recursively list or search the entire workspace root to figure out what repositories exist. Query the manifest directly (zero `git status` overhead):

```bash
agent-repos list                    # Lightweight repo path list (cheapest overview on large workspaces)
agent-repos catalog [scope] --json  # Repo tree with path, desc, tags, remote, branch (pass @group/--tag on large workspaces)
agent-repos run -l <repo|@group>    # Discover test/build/install/release scripts (.agent-repos.yaml, package.json, pyproject.toml)
agent-repos list --tag <tag>        # Narrow by tag (exact or glob)
agent-repos list @<group>           # Narrow by group
agent-repos status <scope> --json   # Deferred git inspection (scans only matched repos)
```

- Prefer `agent-repos list` or scoped `agent-repos catalog <scope> --json` to locate repositories (avoid unfiltered `catalog --json` / `status --json` dumps on large workspaces unless full metadata is needed), and use **`agent-repos run` / `agent-repos run -l <scope> --json`** to discover how to test, build, install, or release any repository before hunting through CI workflows or scripts directories (reads `.agent-repos.yaml`, `package.json`, and `pyproject.toml`).
- **Context boundary & Worktree isolation**: Work at the workspace root for cross-repo lookup/search/coordination; `cd` into a specific child repository (or domain hub) for focused single-repo edits; use `agent-repos view create <name> <scope...>` when you need isolated parallel feature branches across multiple repos without polluting existing checkouts.
- **pnpm-style nearest workspace & script resolution**: Running `agent-repos` inside a nested hub (e.g. `hubs/agent-hub`) or any of its child repos resolves to that **nearest** managing workspace root (`hubs/agent-hub`). Inside a child repo, `agent-repos run [script]` prefers that repo's own scripts (falling back to the parent workspace root), `agent-repos run -w [script]` explicitly targets the workspace root, `agent-repos exec -w -- <cmd>` runs an ad-hoc command in the workspace root, `--top` jumps to the outermost workspace root, and `agent-repos root` prints the active root.
- Once inside a specific child repository or nested hub (`hubs/*`), follow that repository's own `AGENTS.md` / `CLAUDE.md` / specs.

## 2. Multi-Repo CLI Rules & Pitfalls

Child clone directories are anchored in the parent `.gitignore` (e.g. `/apps/foo/`), which changes how standard CLI tools behave from the workspace root:

| Task | Trap to Avoid | Correct Command |
| --- | --- | --- |
| **Cross-repo code search** | Root `rg <pat>` or `rg <pat> apps/` silently skips ignored child repos; `rg --no-ignore` blasts into `node_modules/` and all repos | `agent-repos search [scope...] -- <rg-args>` (alias `grep`; honors each repo's `.gitignore`, deduplicates nested repos, treats exit 1 as `no_match`) |
| **Single-repo search / file find** | Running `rg` or `fd` from workspace root without a repo path | Pass the exact repo path (`rg <pat> apps/foo`, `fd <pat> apps/foo`) or run inside `apps/foo` |
| **Never use root blind walkers** | `find .` or `grep -r` from workspace root scans every repo, `.git`, and `node_modules` | Always scope to a target repo or use `agent-repos list` / `agent-repos search` |
| **Generic multi-repo commands** | Commands like `grep`/`diff` returning exit 1 look like failures in `exec` | `agent-repos exec --allow-exit 1 <scope> -- <cmd>` (or `agent-repos run -r <script>`) |
| **Single-repo Git operations** | Bare `git status`/`diff`/`add` from workspace root only sees the parent repo | Use `git -C <repo-path> ...` or work inside `<repo-path>` |
| **GitHub CLI (`gh`)** | `gh` infers the repo from CWD's Git remote (fails if parent is Gitea) | Run `gh` inside the target GitHub repo or pass `-R owner/repo` |
| **Build / test / lint** | Running `go test`, `pnpm`, `pytest`, `biome` at workspace root | Run inside the target repo, or use `agent-repos exec <scope> -- <cmd>` / `agent-repos run -r <script>` |

### `.ignore` Configuration Pattern
- **Large top-level workspaces** (dozens of unrelated repos): leave `.ignore` absent so accidental root `rg`/`fd` calls never scan unrelated repos; use `agent-repos search` or exact repo paths.
- **Cohesive domain hubs** (e.g. `hubs/agent-hub`, `hubs/eternity-kingdom`): add `!/<child>/` entries in the hub's `.ignore` so `rg`/`fd` traverse all hub children naturally while each child's own `.gitignore` remains enforced.

## 3. Safe Sync & Deterministic Delivery Workflow

### Routine Workspace Sync (Pull vs Bidirectional Sync)
- **Safe pull-only (default for agents)**: `agent-repos pull` fetches and fast-forwards clean behind tracking repos without ever pushing, skipping uncloned `missing` and blocked repos cleanly:
  ```bash
  agent-repos pull --json           # Pull-only: fast-forward clean behind repos; never pushes
  agent-repos pull --dry-run --json # Preview without mutating any repository
  ```
- **Bidirectional sync (pull + push, only with explicit user push/sync authorization)**: `agent-repos sync` pulls clean behind repos AND pushes eligible ahead commits children-first (including repos with uncommitted worktree edits when their committed history is strictly ahead of `origin/<branch>` without conflicts or divergence). Use `--no-push` or `sync.push=false` to restrict `sync` to pull-only.
  ```bash
  agent-repos sync --json           # Bidirectional: fast-forward behind + push ahead commits
  agent-repos sync --dry-run --json # Preview planned pulls and pushes without mutating
  ```
- **Strict mode**: Use `--strict` (or configure `sync.mode=strict` / `sync.missing=fail`) on `pull` or `sync` when strict all-or-nothing preflight is desired (coupled repos, CI, or explicit single-repo sync). `--skip-blocked` remains accepted as an explicit override.
- **Follow CLI guidance to ask the user**: For `attention` items (`conflicts`, `diverged`, `local_changes`, `branch_or_upstream`), present the CLI's `options` and `recommended` action to the user — never auto-`stash`, `rebase`, `merge`, `reset`, switch branches, or `init` missing repos.
- **`@runtime` runtime links**: When `nextSteps` notes excluded runtime link repos, mention them and only inspect via `agent-repos status @runtime --json` if relevant/requested. Never read credentials; distinguish runtime noise (`.gitignore`) from real config edits before acting.

### Commit & Push Delivery
Always follow **read-only inspect → plan → explicit scoped write**:

1. **Inspect & Plan**:
   ```bash
   agent-repos plan [scope...] --json
   ```
   Read `recommended`, `stateFingerprint`, `repoFingerprints`, and `plans` (with `targets`, `blocked`, `sideEffects`).
2. **Prevent Drift on Writes**:
   Pass `--expect-state <stateFingerprint>` (or `<path>=<repoFingerprint>`) from `plan --json` to `sync`, `commit`, or `push`.
3. **Preview Before Mutating**:
   Use `--dry-run [--json]` on `sync`, `commit`, `push`, `mv`, `add`, `adopt`, or `run` when scope is non-trivial.
4. **Commit & Push Discipline**:
   - Stage files explicitly per repository (`git -C <repo> add ...`), then `agent-repos commit <scope> -m "..."`.
   - Never run `push` (or `commit --push`) without explicit user authorization.
   - Never use `agent-repos auto` from inside another coding agent session (avoid nested agent invocation).

## 4. Workspace Maintenance Quick Reference

```bash
agent-repos init --template workspace --git-init          # Scaffold a new workspace
agent-repos add <url|repo> <path> --desc "..." --tag a,b  # Register & clone a repo
agent-repos clone <url> [--ref | --fork]                  # Clone read-only third-party reference (reference/..., default --ref) or personal fork (forks/...)
agent-repos view create <name> <scope...> --dry-run       # Preview an isolated multi-repo Worktree view (use view list / rm <name> to inspect/remove)
agent-repos mv <src> archive/<name> --drop                # Archive repo & drop clean checkout
agent-repos relocate --from ../forgejo --json             # Preview external moves; add --with-worktrees for submodules/worktrees, --leave-symlink for legacy path compatibility, --apply after approval.
agent-repos adopt --dry-run                               # Discover & register unmanaged local repos
agent-repos catalog --write README.md                     # Refresh Markdown catalog block
agent-repos doctor --json                                 # Full read-only health check (including large-repo untrackedCache hints)
agent-repos status --fresh / --all                        # Bypass optional scan.cacheTTL / inspect deferred scan:explicit repos
agent-repos hooks status / install / export <repo>        # Manage worktree-safe hooks (.githooks, workspace hookPolicies via LEFTHOOK_CONFIG, or export standalone lefthook.yml)
agent-repos links list --all / scan / apply --dry-run     # Inspect, probe on demand, and preview cross-platform runtime linkTemplates
agent-repos links apply / doctor / rm <key>               # Explicitly activate mounts (.git/info/exclude), diagnose drift, or safely unbind without touching target files
agent-repos run -r qa --resume                            # Resume an interrupted/failed multi-repo run (auto re-runs changed repos)
agent-repos logs last --failed                            # Inspect complete untruncated logs for failed repositories
agent-repos update --dry-run / update                     # Package-manager-aware update (Homebrew / Scoop / standalone) and auto-refresh installed global skill (--no-sync-skill to skip)
agent-repos skill install --global --lang en              # Install or update this skill (en / zh-CN)
```

- Leaf repositories can declare `desc`, `tags`, and `scripts` in `.agent-repos.yaml`, `package.json` (`"agentRepos"` + native `"scripts"`), or `pyproject.toml` (`[tool.agent-repos]` + `[project].description` + `[tool.poe.tasks]`). Child `desc` overrides parent; `tags` merge and deduplicate.
- Per-machine scan tuning (in untracked `agent-repos.local.yaml`, never shared manifests): `scan.timeout` (default `15s`, `--scan-timeout`), `scan.concurrency` (`auto` or `1–32`), `scan.cacheTTL` (default `0` disabled; read-only views label `cached`, `--fresh` bypasses, write/plan commands always inspect live state), and `scan.explicit` / shared `scanExplicit` (defers untouched reference repos unless explicitly targeted, `--all`, or `.git`/submodule pin changed).
- Shared runtime candidates live in `agent-repos.yaml` under `linkTemplates` (default `policy: explicit`; supports both Git repos and `kind: dir` non-Git directories such as `~/.agents`, which are searchable via `search` and automatically skipped by Git operations), with per-machine overrides/disables in untracked `agent-repos.local.yaml` under `linkOverrides` (and legacy local-only `links`). `explicit` runtime links stay visible in `list`/`status` but require explicit selectors (`@runtime`, `live/...`, or `--kind linked`) for `sync`/`commit`/`push`/`exec`/`run`/`search`/`hooks`/`plan`. Directory mounts do not expand OS sandbox permissions or control editor indexing.
