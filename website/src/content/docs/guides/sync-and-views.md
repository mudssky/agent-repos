---
title: Safe Sync & Worktree Views
description: Preview plans before mutating checkouts, fast-forward healthy repos with --skip-blocked, relocate existing clones, and create multi-repo Worktree views.
---

`agent-repos` separates **inspection & planning** from **mutation** so you never overwrite dirty files or trigger surprise rebases across dozens of repositories.

## Plan First, Then Sync

```sh
# 1. Read-only inspection and deterministic action plans
agent-repos plan

# 2. Preview fast-forward sync while skipping dirty / diverged / uncloned repos
agent-repos sync --skip-blocked --dry-run

# 3. Apply safely after reviewing the dry-run output
agent-repos sync --skip-blocked
```

With `--skip-blocked`:
- Every clean, tracking repository fast-forwards safely (children before parents).
- Dirty, diverged, conflicted, or uncloned repositories are **never forced**; instead they are classified into structured `attention` entries with recommended next actions.
- `lazy`, `scanExplicit`, and `kind: dir` entries stay untouched unless explicitly targeted.

## Scoped Selectors & Filters

Target exact slices of your workspace across `status`, `plan`, `sync`, `exec`, and `search`:

```sh
# By manifest group or tag
agent-repos status @apps
agent-repos sync --dry-run @libs

# Exclude groups or filter by recent activity / dirty state
agent-repos status --since 30d '!@archive' --dirty

# Exact paths including the root repository
agent-repos status --exact . apps/beacon-api
```

## Relocate & Archive Repositories

Move existing clones into a manifest workspace or archive retired projects while keeping `agent-repos.yaml` and `.gitignore` synchronized:

```sh
# Preview relocating existing local checkouts matched by Git origin
agent-repos relocate --from ../legacy-repos --json
agent-repos relocate --from ../legacy-repos --apply

# Also relocate repos with relative submodules / linked worktrees and keep a legacy compatibility symlink
agent-repos relocate --from ../legacy-repos --with-worktrees --leave-symlink --json
agent-repos relocate --from ../legacy-repos --with-worktrees --leave-symlink --apply

# Move or archive a managed repo and update manifest + .gitignore
agent-repos mv apps/old-service archive/apps/old-service
```

- `--with-worktrees`: safely relocates repositories with relative-path submodules and inside/outside linked worktrees, running `git worktree repair` automatically after the move (in-tree worktrees move with the repo, external worktrees stay put with repaired pointers, missing/prunable entries warn and skip, and repair failures roll back automatically).
- `--leave-symlink`: creates a compatibility symlink at each original source path after move and repair succeed so container mounts or scripts referencing legacy paths stay uninterrupted.

## Multi-Repo Worktree Views

Coordinate cross-repo features without stashing work in your primary checkouts:

```sh
# Create a linked multi-repo worktree slice on branch feat/oauth
agent-repos view create feat-oauth apps/beacon-api apps/prism-web libs/flux-sdk

# List active views
agent-repos view list

# Cleanly remove a view when merged
agent-repos view remove feat-oauth
```
