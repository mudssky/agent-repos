# Delivery, Bidirectional Sync & Worktree Views

Read this reference when executing bidirectional `sync`, `commit`, `push`, drift-guarded writes, `@runtime` inspection, or multi-repo `view` Worktrees.

## 1. Bidirectional Sync vs Pull-Only

- **Pull-only (agent default)**: `agent-repos pull --json` fast-forwards clean behind tracking repos, skips missing/blocked repos cleanly, and never pushes.
- **Bidirectional sync (explicit user push/sync authorization required)**:
  ```bash
  agent-repos sync --dry-run --json  # Preview planned pulls and children-first pushes
  agent-repos sync --json            # Fast-forward behind + push eligible ahead commits
  agent-repos sync --no-push --json  # Pull-only sync (or configure sync.push=false)
  ```
  - `sync` may push commits from a repo with uncommitted worktree edits only when committed history is strictly ahead of `origin/<branch>` with no conflicts, in-progress operations, or divergence.
- **Strict mode**: Pass `--strict` (or set `sync.mode=strict` / `sync.missing=fail`) on `pull` or `sync` when all-or-nothing preflight is required (coupled repos, CI, or single-repo exact sync). `--skip-blocked` overrides `sync.mode=strict` for one run.
- **`attention` handling**: For `conflicts`, `diverged`, `local_changes`, or `branch_or_upstream`, show the CLI's `options` and `recommended` action and wait for user direction. Never auto-`stash`, `rebase`, `merge`, `reset`, switch branches, or `init` missing repos.
- **`@runtime` runtime links**: When `nextSteps` reports excluded runtime links, mention them and inspect with `agent-repos status @runtime --json` only if relevant or requested. Never read credentials; separate runtime noise (`.gitignore`) from intentional config edits.

## 2. Deterministic Commit & Push Delivery

Always follow **read-only inspect → plan → drift-guarded scoped write**:

1. **Plan & Fingerprint**:
   ```bash
   agent-repos plan [scope...] --json
   ```
   Read `recommended`, `stateFingerprint`, `repoFingerprints`, and `plans` (`targets`, `blocked`, `sideEffects`).
2. **Prevent State Drift**:
   Pass `--expect-state <stateFingerprint>` (or `<path>=<repoFingerprint>`) from `plan --json` to `sync`, `commit`, or `push`.
3. **Dry-Run Non-Trivial Writes**:
   Use `--dry-run [--json]` on `sync`, `commit`, `push`, `mv`, `add`, `adopt`, or `run`.
4. **Explicit Staging & Authorization**:
   - Stage files explicitly per repository (`git -C <repo> add ...`), then run `agent-repos commit <scope> -m "..."`.
   - Never run `push` or `commit --push` without explicit user authorization.
   - Never call `agent-repos auto` inside another coding agent session.

## 3. Isolated Multi-Repo Worktree Views (`view`)

Use `view` when developing a feature spanning multiple repos in parallel without disturbing existing checkouts:

```bash
agent-repos view create <name> <scope...> --dry-run   # Preview isolated multi-repo worktree view
agent-repos view create <name> <scope...> --branch feat/<name>
agent-repos view list                                 # List active worktree views
agent-repos view rm <name>                            # Remove view cleanly after merge
```
