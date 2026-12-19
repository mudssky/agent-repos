---
title: CLI Commands & Aliases
description: Quick reference for all agent-repos (repos) commands, short aliases, and global flags.
---

Both `agent-repos` and the short binary alias `repos` accept identical commands and flags.

## Frequent Commands & Short Aliases

| Command | Alias | Purpose |
| --- | --- | --- |
| `agent-repos tui` | — | Open interactive two-pane Control Tower TUI |
| `agent-repos status` | `st` | Inspect status across workspace repos (read-only) |
| `agent-repos list` | `ls` | Print matched repository paths |
| `agent-repos plan` | `p` | Compute deterministic safe action plans |
| `agent-repos sync` | — | Fast-forward sync (`--dry-run`, `--skip-blocked`) |
| `agent-repos search <query>` | — | Parallel cross-repo code search |
| `agent-repos exec -- <cmd>` | `x` | Run a command across selected repositories |
| `agent-repos run <script>` | `r` | Run a named repo script (`package.json` / manifest) |
| `agent-repos commit` | `ci` | Scoped multi-repo commit helper |
| `agent-repos clone` | — | Multi-platform clone (`--ref`, `--fork`) |
| `agent-repos add <url> [path]` | — | Clone or register a single repository |
| `agent-repos adopt` | — | Discover and register existing nested Git repos |
| `agent-repos relocate --from <dir>` | — | Relocate existing clones matching manifest origins (`--with-worktrees`, `--leave-symlink`) |
| `agent-repos mv <src> <dst>` | — | Move or archive a repo and update manifest + `.gitignore` |
| `agent-repos links` | — | Manage runtime links (`list`, `apply`, `doctor`) |
| `agent-repos view` | — | Manage coordinated multi-repo Git worktrees |
| `agent-repos catalog` | — | Generate Markdown / JSON workspace catalog |
| `agent-repos doctor` | — | Check Git environment, manifest & `.gitignore` health |
| `agent-repos skill` | — | Install or inspect built-in coding agent skill |
| `agent-repos update` | — | Upgrade `agent-repos` via Homebrew or release installer |

## Common Global Flags

| Flag | Description |
| --- | --- |
| `-C, --directory <path>` | Workspace root directory (default `.`) |
| `--json` | Emit machine-readable JSON output |
| `--all` | Include `lazy` and deferred `scanExplicit` repositories |
| `--fresh` | Bypass read-only scan cache and inspect live Git state |
| `--exact` | Match listed paths strictly (e.g. `--exact . apps/api`) |
| `-j, --concurrency <n>` | Override worker concurrency (`1–32`) |
| `--lang <auto\|en\|zh-CN>` | Override interface language for one invocation |
| `--plain` | Disable TUI / ANSI styling for clean log output |
