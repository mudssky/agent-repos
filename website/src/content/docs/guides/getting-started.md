---
title: Getting Started
description: Install agent-repos (and the short repos alias) and inspect or initialize your first multi-repo workspace in under a minute.
---

`agent-repos` is a single-binary Go CLI and TUI for managing multi-repo Git workspaces — whether you coordinate submodules, independent clones, third-party reference repos, or local AI agent configuration directories.

## Why Multi-Repo Architecture in the Agent Era?

In the coding-agent era, real work rarely stays inside one isolated repository. Active applications, shared libraries, read-only upstream reference repos, personal forks, and host-local AI agent configs & shared skill directories (`~/.claude`, `~/.codex`, `~/.agents`) all belong to one daily context.

Instead of scattering clones across unrelated folders or forcing everything into a monolithic Git repo, `agent-repos` promotes a **"One Root, Panoramic Overview"** layout:

```text
my-workspace/                  # Ordinary Git root (manifest, root AGENTS.md & workspace hooks)
├── AGENTS.md                  # Unified root Agent instructions, shared skills & hooks
├── agent-repos.yaml           # Shared workspace manifest synced across machines
├── agent-repos.local.yaml     # Git-ignored per-machine overrides (e.g., external drive paths)
├── apps/ & libs/              # Active public & private independent clones (no submodule tax)
├── reference/github/*/*       # Read-only upstream source for agents (lazy · clone --ref)
├── forks/ & archive/          # Personal forks (clone --fork) & deferred archives
└── live/                      # Host-local runtime links via linkTemplates (@runtime)
    ├── agent-config/*         #   kind: repo → ~/.claude, ~/.codex, ~/.config/opencode
    └── dot_agents/            #   kind: dir  → ~/.agents (non-Git shared skills & prompts)
```

Key architectural benefits:
- **Unified root Agent config, Skills & Hooks**: maintain shared rules and hooks once at the workspace root.
- **Public + private + forks together**: manage open-source repos, private self-hosted repos, and personal forks in one view without crossing visibility boundaries.
- **Zero Git submodule performance tax**: independent clones with tiered concurrency avoid recursive submodule slowdowns, detached HEAD traps, and parent pointer churn, while enabling parallel cross-repo operations.

## Install

Every official install method installs both **`agent-repos`** and the short command **`repos`**:

```sh
# Homebrew (macOS / Linux)
brew install mudssky/tap/agent-repos

# macOS / Linux SHA-256 verified install script
curl -fsSL https://raw.githubusercontent.com/mudssky/agent-repos/main/scripts/install.sh | sh

# Windows PowerShell SHA-256 verified install script (includes repos.cmd)
irm https://raw.githubusercontent.com/mudssky/agent-repos/main/scripts/install.ps1 | iex

# Scoop (Windows)
scoop bucket add mudssky https://github.com/mudssky/scoop-bucket
scoop install mudssky/agent-repos
```

You can also download prebuilt binaries from [GitHub Releases](https://github.com/mudssky/agent-repos/releases/latest) or build from source with `go build .`.

## First 60 Seconds

Submodule-only workspaces work immediately with zero configuration:

```sh
# 1. Inspect workspace health (read-only)
repos status

# 2. Launch the interactive two-pane Control Tower TUI
repos tui

# 3. Preview safe fast-forward sync before touching any checkout
repos sync --skip-blocked --dry-run
```

## Create or Adopt a Workspace Manifest

When you manage independent nested clones alongside your root repository, create an `agent-repos.yaml` manifest:

```sh
# Scaffold a workspace manifest in the current directory
agent-repos init --template workspace

# Or scan existing local Git repositories and preview adoption
agent-repos adopt --dry-run
agent-repos adopt
```

## Add or Clone New Repositories

```sh
# Clone a repository into an explicit path and register it in agent-repos.yaml
agent-repos add github.com/acme/beacon-api apps/beacon-api --tag app,go --desc "Core API gateway"

# Clone a read-only third-party reference repo into reference/<host>/<owner>/<repo>
agent-repos clone --ref https://github.com/org/framework

# Clone a personal fork into forks/<host>/<owner>/<repo>
agent-repos clone --fork https://github.com/you/framework
```

## Interface Language & Shell Completion

```sh
# One-off language override (auto | en | zh-CN)
agent-repos --lang zh-CN tui

# Persist workspace language preference
agent-repos config set ui.language zh-CN

# Dynamic shell completion (bash | zsh | fish | powershell)
agent-repos completion zsh > ~/.zsh/completions/_agent-repos
```
