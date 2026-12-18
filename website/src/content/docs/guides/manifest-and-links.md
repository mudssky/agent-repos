---
title: Manifest & Runtime Links
description: Configure agent-repos.yaml, machine-local overrides, scanExplicit deferral, and linkTemplates for both Git repos and plain directories (kind dir).
---

`agent-repos.yaml` defines your workspace's shared structure while `agent-repos.local.yaml` (git-ignored) stores machine-specific paths, concurrency limits, and cache tuning.

## Example `agent-repos.yaml`

```yaml
version: 1

remotes:
  gh:
    url: https://github.com/acme/{name}.git
    badge: ◆GH

groups:
  apps: [apps/beacon-api, apps/prism-web]
  runtime: [live/agent-config/claude-config, live/dot_agents]

repos:
  apps/beacon-api:
    remote: gh
    name: beacon-api
    branch: main
    tags: [app, go]
    desc: Core HTTP API gateway

  reference/github/org/framework:
    url: https://github.com/org/framework.git
    lazy: true
    tags: [reference]
    desc: Read-only third-party reference repo

linkTemplates:
  live/agent-config/claude-config:
    kind: repo
    default: ~/.claude
    tags: [runtime]
    desc: Local Claude Code configuration repository

  live/dot_agents:
    kind: dir
    default: ~/.agents
    tags: [runtime]
    desc: Shared non-Git agent skills directory
```

## Runtime Links: `kind: repo` vs `kind: dir` (v0.12.0+)

`linkTemplates` let you symlink local machine configurations cleanly inside your workspace:

- **`kind: repo`** (default): target is a Git repository (such as `~/.claude` or `~/.codex`). Participates in explicit `@runtime` status, sync, and Live Grep.
- **`kind: dir`**: target is a plain non-Git directory (such as `~/.agents`).
  - Automatically skips all Git operations (`sync`, `pull`, `fetch`, `commit`, `push`).
  - Appears as `linked:dir` in `status @runtime`, `links list`, and the Control Tower TUI with directory file previews.
  - Fully searchable via `agent-repos search` and TUI `Ctrl+f` Live Grep.

Manage links cleanly with:

```sh
agent-repos links list
agent-repos links apply --dry-run live/dot_agents
agent-repos links apply live/dot_agents
agent-repos links doctor
```

## Machine-Local Overrides (`agent-repos.local.yaml`)

Keep machine-specific overrides out of Git in `agent-repos.local.yaml`:

```yaml
linkOverrides:
  live/agent-config/hermes-config:
    path: /Volumes/Data/agents/hermes

scan:
  concurrency: 4
  cacheTTL: 2m
  explicit:
    - "reference/**"
    - "archive/**"
```

Repositories matching `scan.explicit` stay folded and are skipped by default `status` and `sync` unless you explicitly pass their path, tag (`@reference`), or `--all`.
