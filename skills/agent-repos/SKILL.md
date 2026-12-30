---
name: agent-repos
description: Operate safely and efficiently inside multi-repo Git workspaces managed by agent-repos (directories containing agent-repos.yaml, .agent-repos.yaml, or .gitmodules). Use when locating repositories, searching code across repos without falling into .gitignore or --no-ignore traps, discovering runnable scripts, inspecting status/plans, running cross-repo commands, or maintaining workspace manifests.
---

# agent-repos Multi-Repo Workspace Skill

Use this workflow whenever working in a workspace that contains `agent-repos.yaml`, `.agent-repos.yaml`, or `.gitmodules`.

## 1. Orient First (Token-Efficient, Never Blind-Scan Root)

Query manifests directly (zero `git status` overhead) and keep context tight on large workspaces:

```bash
agent-repos list --sort recent --limit 20   # Recently active repos first (cheapest overview)
agent-repos catalog --json --compact        # Compact JSON (path, desc, tags, lazy)
agent-repos catalog @<group> --json         # Full metadata scoped to a group or --tag <tag>
agent-repos context <repo>                  # One-shot child-repo entry: parent-injected context + primary AGENTS.md/CLAUDE.md + L1 skill index (honors context policy; --no-policy bypasses)
agent-repos skills <repo|@group> --compact  # Inventory project-level skills across multiple repos (L1 frontmatter; honors context policy; --no-policy bypasses)
agent-repos run -l <repo|@group>            # Discover scripts (.agent-repos.yaml, package.json, pyproject.toml)
agent-repos status --dirty --json           # Scan only dirty repos (or pass <scope> / --sort recent --limit 20)
```

- **Output token budget guardrail**: In `--json` or non-TTY mode, output defaults to a `2000`-token budget (`ui.maxTokens` / `AGENT_REPOS_MAX_TOKENS`). If exceeded, the CLI returns exit `0` with `budgetExceeded: true`, size/breakdown stats, and tailored `hints` — retry with a narrower scope, `--compact`, `--limit`, or `--max-tokens 0` to bypass.
- **Context boundary & Worktree isolation**: Stay at the workspace root for cross-repo lookup/search/coordination; `cd` into a specific child repo (or domain hub) for focused single-repo edits; use `agent-repos view create <name> <scope...>` for isolated parallel cross-repo feature branches.
- **pnpm-style nearest root**: Running `agent-repos` inside a nested hub (e.g. `hubs/agent-hub`) stops at that **nearest** managing root (`--top` jumps to the outermost root; `agent-repos root` prints the active root; `run -w` / `exec -w` target the workspace root). Before working inside a child repo or hub, run `agent-repos context <repo>` to load its instructions and project-level skill index.

## 2. Multi-Repo CLI Rules & Pitfalls

Child clone directories are anchored in the parent `.gitignore` (e.g. `/apps/foo/`):

| Task | Trap to Avoid | Correct Command |
| --- | --- | --- |
| **Cross-repo code search** | Root `rg <pat>` skips ignored child repos; `rg --no-ignore` scans `node_modules/` and all repos | `agent-repos search [scope...] -- <rg-args>` (alias `grep`; honors each repo's `.gitignore`, deduplicates nested repos, exit 1 = `no_match`) |
| **Single-repo search / find** | Running `rg` or `fd` from root without a repo path | Pass exact repo path (`rg <pat> apps/foo`, `fd <pat> apps/foo`) or run inside `apps/foo` |
| **Root blind walkers** | `find .` or `grep -r` from root scans `.git` and `node_modules` | Always scope to target repo or use `agent-repos list` / `agent-repos search` |
| **Generic multi-repo commands** | `grep`/`diff` returning exit 1 looks like failure in `exec` | `agent-repos exec --allow-exit 1 <scope> -- <cmd>` or `agent-repos run -r <script>` |
| **Single-repo Git / `gh`** | Bare `git` hits parent repo; `gh` infers remote from CWD | Use `git -C <repo> ...`; run `gh` inside the target repo or pass `-R owner/repo` |
| **Build / test / lint** | Running `go test`/`pnpm`/`pytest` at workspace root | Run inside target repo, or `agent-repos exec` / `agent-repos run -r <script>` |
| **Cloning hubs / submodules** | Assuming `clone`/`get`/`init`/`add` auto-recurses into nested repos/submodules | Aligned with `git clone`: recursion defaults to **off** (`clone.recursive: false`); pass `--recursive` (`-r`) or inspect `skippedNested` hints before assuming nested children exist |

- **`.ignore` pattern**: Keep `.ignore` absent on large top-level workspaces (use `agent-repos search` or exact paths). Cohesive domain hubs (e.g. `hubs/agent-hub`) may add `!/<child>/` to `.ignore` so `rg`/`fd` traverse hub children while keeping each child's `.gitignore`.

## 3. Default Safe Sync & Core Redlines

```bash
agent-repos pull --json              # Safe default: fast-forward clean behind repos; never pushes
agent-repos pull --dry-run --json    # Preview without mutating any repository
agent-repos plan [scope...] --json   # Read-only plan + stateFingerprint before any write
```

- **Safety redlines**:
  - For `attention` items (`conflicts`, `diverged`, `local_changes`, `branch_or_upstream`), present the CLI's `options` and `recommended` action to the user — never auto-`stash`, `rebase`, `merge`, `reset`, switch branches, or `init` missing repos.
  - Never run `push`, `commit --push`, or bidirectional `sync` without explicit user authorization.
  - Never invoke `agent-repos auto` from inside a coding agent session.

## 4. On-Demand References (Read Only When Needed)

- **Bidirectional `sync`, `commit`, `push`, `--expect-state`, `--strict`, `@runtime`, or `view` Worktrees**: read `references/delivery-and-sync.md`.
- **Workspace setup, `add`/`clone`/`mv`/`relocate`/`adopt`, `hooks`, `links`, `logs`, `stats`, `update`, or `scan.*` tuning**: read `references/maintenance.md`.
