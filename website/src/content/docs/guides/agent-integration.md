---
title: Coding Agent Integration
description: Give Claude Code, Codex, OpenCode, and custom coding agents deterministic JSON visibility and safe workspace skills.
---

`agent-repos` is designed from the ground up so coding agents can reason accurately about multi-repo workspaces without guessing paths, triggering interactive prompts, or damaging uncommitted work.

## Install the Built-In Agent Skill

Install the official skill directly into your agent ecosystem (`~/.agents/skills/agent-repos/`):

```sh
agent-repos skill install
agent-repos skill status
```

Use `--lang en` or `--lang zh-CN` to install the English or Simplified Chinese skill instructions.

## Deterministic JSON Contract

Every inspection and planning command supports `--json` with zero interactive prompts, zero unsolicited remote fetches, and zero recursive CLI hooks:

```sh
# Machine-readable repository state array
agent-repos status --json

# Deterministic plan report with attention items & recommended actions
agent-repos plan --json

# Safe dry-run sync returning summary, attention[], and nextSteps[]
agent-repos sync --skip-blocked --dry-run --json

# Cross-repo code search as structured JSON
agent-repos search "TokenPolicy" --json
```

## Agent Safety Guarantees

1. **Read-only by default**: `status`, `list`, `plan`, `search`, and `menu --plain` never modify working trees or invoke external credential prompts.
2. **Explicit scope for mutations**: `sync`, `commit`, `push`, `exec`, and `mv` act strictly on the requested scope (never silently sweeping `@runtime` or deferred `scanExplicit` repos).
3. **Structured escalation**: When a repository is dirty, diverged, or conflicted, `--skip-blocked --json` emits `recommended: "ask_user"` so the agent hands the decision cleanly back to the human instead of force-resetting anything.
4. **Root repo independence**: The parent workspace repository remains a normal Git repo and can be committed independently via `--exact .`.
