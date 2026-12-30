---
title: CLI Commands & Aliases
description: Quick reference for all agent-repos (repos) commands, short aliases, and global flags.
---

Both `agent-repos` and the short binary alias `repos` accept identical commands and flags.

## Frequent Commands & Short Aliases

| Command | Alias | Purpose |
| --- | --- | --- |
| `agent-repos tui` | — | Open interactive two-pane Control Tower TUI |
| `agent-repos menu` | — | Open interactive quick-action menu |
| `agent-repos status` | `st` | Inspect status across workspace repos (`--sort priority\|path\|recent`, `--limit`) |
| `agent-repos list` | `ls` | Print matched repository paths (`--sort path\|recent\|priority`, `--limit`) |
| `agent-repos tree` | — | Print hierarchical workspace and submodule tree |
| `agent-repos root` | — | Print the resolved workspace root directory |
| `agent-repos plan` | `p` | Compute deterministic safe action plans |
| `agent-repos pull` | — | Fetch and fast-forward clean tracking branches without pushing |
| `agent-repos sync` | — | Bidirectional safe sync (`--dry-run`, `--skip-blocked`) |
| `agent-repos push` | — | Push ahead local commits safely (children before parents) |
| `agent-repos commit` | `ci` | Scoped multi-repo commit helper |
| `agent-repos auto` | — | Run automated safe commit/sync workflow |
| `agent-repos prompt` | — | Render workspace context prompt for external coding agents |
| `agent-repos search <query>` | — | Parallel cross-repo code search |
| `agent-repos exec -- <cmd>` | `x` | Run a command across selected repositories |
| `agent-repos run <script>` | `r` | Run a named repo script (`package.json` / manifest) |
| `agent-repos logs` | — | Inspect logs from recent `exec` / `run` batches |
| `agent-repos stats` | — | Inspect local CLI telemetry, token volume, or open `--web` localhost dashboard |
| `agent-repos init` | — | Scaffold a new workspace template or initialize missing repos (non-recursive by default; `-r` / `--no-recursive`) |
| `agent-repos get [path\|@group ...]` | — | Clone missing manifest-declared repositories on demand (non-recursive by default; `-r` / `--no-recursive`, `--include-lazy`) |
| `agent-repos clone` | — | Clone a remote URL (`--ref`, `--fork`) or manifest paths/`@group`s (non-recursive by default; `-r` / `--no-recursive`) |
| `agent-repos add <url> [path]` | — | Clone or register a single repository (`-r` / `--no-recursive`) |
| `agent-repos adopt` | — | Discover and register existing nested Git repos |
| `agent-repos relocate --from <dir>` | — | Relocate existing clones matching manifest origins (`--with-worktrees`, `--leave-symlink`) |
| `agent-repos mv <src> <dst>` | — | Move or archive a repo and update manifest + `.gitignore` |
| `agent-repos links` | — | Manage runtime links (`list`, `apply`, `doctor`) |
| `agent-repos hooks` | — | Manage worktree-safe Git hooks and workspace `hookPolicies` |
| `agent-repos view` | — | Manage coordinated multi-repo Git worktrees |
| `agent-repos workspace` | — | Export a VS Code multi-root `.code-workspace` file |
| `agent-repos config` | — | Read or update local/global configuration preferences |
| `agent-repos catalog` | — | Generate Markdown / JSON workspace catalog (`--compact`, `--sort recent`, `--limit`, `--write`) |
| `agent-repos context` | `ctx` | Load a repo's primary `AGENTS.md`/`CLAUDE.md` and L1 project-level skill index with configurable truncation, `context.byPath` ignore/parent-injection rules, and `--no-policy` |
| `agent-repos skills` | — | Discover project-level skills across selected repos (frontmatter `name` & `description`, symlink-deduped, honors `context` policy, `--compact`, `--limit`, `--no-policy`) |
| `agent-repos doctor` | — | Check Git environment, manifest & `.gitignore` health |
| `agent-repos skill` | — | Install or inspect built-in coding agent skill |
| `agent-repos update` | — | Upgrade CLI and refresh installed global skill (`--no-sync-skill` to opt out) |

## Common Global Flags

| Flag | Description |
| --- | --- |
| `-C, --directory <path>` | Workspace root directory (default `.`) |
| `--json` | Emit machine-readable JSON output |
| `--all` | Include `lazy`, deferred `scanExplicit`, and `syncExplicit` repositories |
| `--fresh` | Bypass read-only scan cache and inspect live Git state |
| `--exact` | Match listed paths strictly (e.g. `--exact . apps/api`) |
| `-j, --concurrency <n>` | Override worker concurrency (`1–32`) |
| `--lang <auto\|en\|zh-CN>` | Override interface language for one invocation |
| `--plain` | Disable TUI / ANSI styling for clean log output |
