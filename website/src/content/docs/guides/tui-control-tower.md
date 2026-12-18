---
title: Control Tower TUI
description: Master the Neovim-style two-pane Control Tower TUI — folded groups, mouse support, streaming Live Grep, script picker, and lazygit handoff.
---

Launch the interactive Control Tower from anywhere inside your workspace:

```sh
repos tui
# Optional flags: --all, --no-fetch, --theme dark|light|mono|auto, --lang en|zh-CN
```

## Two-Pane Layout & Folded Groups

The left pane organizes your entire workspace into collapsible status sections so noisy clean repos stay out of your way while dirty, ahead/behind, or diverged repos surface immediately:

- **Attention**: dirty working trees, uncommitted changes, ahead/behind, diverged, or conflicted repos
- **Clean**: healthy up-to-date repositories (auto-folded when Attention repos exist)
- **Missing / uncloned**: declared repositories without a local checkout yet
- **Archive / deferred**: `lazy` or `scanExplicit` repositories skipped during default scans
- **Runtime / `@runtime`**: local runtime config links (`kind: repo` and `kind: dir`)

The right pane updates live as you move, showing current branch, upstream tracking, tags, modified files, recent commits, and discovered scripts (or directory summary for `kind: dir` entries).

## Core Keybindings

| Key | Action |
| --- | --- |
| `j` / `k` or `↑` / `↓` | Move cursor through repositories and group headers |
| `h` / `l` or `Enter` | Collapse / expand status sections |
| `Space` | Toggle repository into multi-repo batch selection |
| `/` | Filter repository list by path, tag, group, or status |
| `Ctrl+f` | Open Telescope-scale **streaming Live Grep** across repos |
| `x` / `X` | Open script picker for current repo (`x`) or entire workspace (`X`) |
| `a` | Open contextual Actions modal (sync, pull, refresh, open in `$EDITOR`) |
| `g` | Launch `lazygit` (or configured `tui.gitTool`) in the focused repo |
| `r` / `R` | Refresh local status (`r`) or fetch remotes in background (`R`) |
| `?` | Toggle full keybinding cheat sheet |
| `q` | Quit Control Tower |

## Streaming Cross-Repo Live Grep (`Ctrl+f`)

Press `Ctrl+f` to search source code across your workspace with real-time per-repo streaming and syntax-highlighted context preview:

- `Tab` cycles search scope between **Current Repo**, **Selected Repos**, and **All Workspace Repos** (including `kind: dir` runtime directories).
- `Ctrl+t` toggles case sensitivity.
- `↑` / `↓` or `Ctrl+j` / `Ctrl+k` navigates results while updating the code context pane live.
- `Enter` jumps directly to the matching repository; `Ctrl+e` opens the file and line in `$EDITOR`.

## Mouse Support & Customization

Full mouse support (click to focus, double-click to expand/open, scroll wheel in lists & previews) is enabled by default and configurable in `agent-repos.local.yaml` or global config:

```yaml
tui:
  mouse: true
  startView: browser # dashboard | browser
  gitTool: lazygit
  keys:
    openGitTool: ["g"]
```
