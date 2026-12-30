# agent-repos

**English** | [简体中文](README.zh-CN.md) · [Website & Docs](https://mudssky.github.io/agent-repos/) · [Interactive Demo](https://mudssky.github.io/agent-repos/#video-tour) · [FAQ & Context Boundaries](https://mudssky.github.io/agent-repos/#faq)

In the AI coding era, repos pile up by the dozens—daily momentum stays in 3–5 active projects, and deep work only fits one at a time. `agent-repos` is a deterministic Go CLI & Neovim-style Control Tower TUI for developers and coding agents working across Git repositories: keep long-tail repos quietly organized while you focus on what's in front of you, and inspect workspace scope, search code across repos, preview read-only plans, and safely sync, commit, or push explicit changes whenever you look up.

![agent-repos Control Tower TUI demo](docs/assets/tui-demo.gif)

> **Bilingual Product Video (2 min)**: [Watch Online (English)](https://mudssky.github.io/agent-repos/#video-tour) · [在线观看（中文版）](https://mudssky.github.io/agent-repos/zh-cn/#video-tour) · [Download MP4 (720p EN, 6.3 MB)](https://github.com/mudssky/agent-repos/releases/download/v0.12.0/agent-repos-intro-en-720p.mp4) · [下载中文 MP4 (720p, 6.1 MB)](https://github.com/mudssky/agent-repos/releases/download/v0.12.0/agent-repos-intro-zh-720p.mp4)

Keep your workspace root as an ordinary Git repository. Declare independent
clones in `agent-repos.yaml`, keep existing submodules in `.gitmodules`, attach
host-local runtime repos or directories via `linkTemplates`, and let each
child own its direct dependencies. There is no shared repository pool or
required lock file.

## Why Multi-Repo Workspace Architecture in the Agent Era?

In the coding-agent era, real engineering context rarely lives inside one isolated repository. Your active apps, shared libraries, upstream third-party reference code, personal forks, and even your own AI agent configs & shared skill directories (`~/.claude`, `~/.codex`, `~/.agents`) all belong to one daily workspace context.

- **Scattered clones break visibility**: leaving dozens of repos across unrelated directories forces both humans and coding agents into endless `cd` loops and blind edits.
- **Forced monorepos break boundaries**: cramming unrelated projects, third-party upstream code, and machine-local configs into one Git history creates unnecessary coupling.
- **One root, panoramic overview**: keep your workspace root as a plain Git repo with one `agent-repos.yaml` manifest, so every repo keeps independent Git history while humans (`agent-repos tui`) and coding agents (`--json` + Live Grep) see the entire ecosystem in one place.

### Recommended Layout ("One Workspace Root, Panoramic Overview")

```text
my-workspace/                  # Ordinary Git root (tracks manifest, root AGENTS.md & workspace hooks)
├── AGENTS.md                  # Unified workspace agent instructions, shared skills & hooks
├── agent-repos.yaml           # Shared workspace manifest synced via Git across machines
├── agent-repos.local.yaml     # Git-ignored per-machine overrides (e.g., external drive paths)
├── apps/                      # Active public & private application repos (independent Git clones)
├── libs/                      # Shared libraries & internal packages
├── reference/                 # Read-only third-party source for agents (lazy + scanExplicit)
│   └── github/<owner>/<repo>  #   populated via `agent-repos clone --ref <url>`
├── forks/                     # Personal forks (`agent-repos clone --fork <url>`)
├── archive/                   # Archived repositories (folded / deferred by default)
└── live/                      # Host-local runtime links via `linkTemplates` (@runtime)
    ├── agent-config/          #   kind: repo → ~/.claude, ~/.codex, ~/.config/opencode ...
    └── dot_agents/            #   kind: dir  → ~/.agents (non-Git shared skills & prompts)
```

**Why this pattern scales so well:**

- **Unified root Agent config, Skills & Hooks**: maintain workspace-wide `AGENTS.md`, skills, and governance hooks once at the root so every coding agent starts with full cross-repo context.
- **Public + private + forks in one place**: orchestrate open-source GitHub repos, private self-hosted repos, personal `forks/`, and read-only `reference/` checkouts together without leaking history across visibility boundaries.
- **No Git submodule performance or pointer tax**: independent clones with tiered concurrency and scan caching avoid recursive submodule slowdowns, detached HEAD traps, and noisy parent pointer commits—while existing `.gitmodules` repos still work out of the box.
- **Parallel cross-repo operations**: run concurrent status/fetch/sync/exec/scripts across explicit scopes (`@group`, `--dirty`, `--since 30d`) or spin up coordinated multi-repo Worktree views (`agent-repos view`).
- **Signal over noise & portable overrides**: `reference/`, `archive/`, and `@runtime` stay folded by default; shared paths live in `agent-repos.yaml` while single-machine path exceptions stay in git-ignored `agent-repos.local.yaml`.

### When It Clicks & FAQ (Context Boundaries)

**When `agent-repos` pays off immediately:**

- **Dozens on disk, focus on a few**: AI makes spinning up apps, CLIs, docs, and tools effortless while daily focus stays in 3–5 active repos — fold the long tail away, hydrate a new machine in one command, and spot dirty or behind repos the moment you look up.
- **Parallel cross-repo delivery**: coordinate API, web, and SDK repos together with synchronized Worktree views (`agent-repos view`) instead of juggling stashes and half-switched branches.
- **Escaping Git submodule drag**: keep the ergonomic grouped layout of a parent repo without recursive submodule slowdowns, detached HEAD traps, or noisy pointer commits.
- **Mixed visibility boundaries**: browse open-source repos, private services, read-only `reference/` checkouts, and `~/.claude` / `~/.agents` in one place while keeping every repo independent.

**Common questions & architecture boundaries:**

- **Does putting dozens of repos under one parent root pollute AI Agent context?**
  **No.** Modern coding agents retrieve files on demand via targeted search (`glob` / `grep` / targeted reads) rather than loading the entire tree into the prompt. Every child stays an independent Git repo: stay at the root for cross-repo coordination, `cd` into a single repo for focused edits, or spin up isolated Worktrees via `agent-repos view create` — while root `AGENTS.md`, skills, and `scanExplicit` keep noisy repos out of sight.
- **Do I have to put every repository into one giant mega-workspace?**
  **Not at all.** Choose the granularity that matches your workflow: maintain smaller domain workspaces (e.g., core services, frontend apps, or personal tools), or run one unified personal control tower with `groups`, `@tag` filters, and `scanExplicit` folding archived and reference repos away by default.
- **How is this different from a monolithic Monorepo or Git Submodules?**
  **Unified orchestration without merging Git history.** A Monorepo cannot cleanly mix public repos, private company repos, personal forks, and non-Git `~/.agents` directories; Git Submodules add detached HEAD friction and parent pointer-commit churn. `agent-repos` declares topology in one lightweight YAML over plain Git clones.
- **I only work on 2–3 repos today — is this overkill?**
  **If plain `git` already feels effortless, stick with it.** `agent-repos` shines once you cross ~5+ active repos, run multiple agents in parallel, or keep reference codebases and agent configs alongside your code. Because it is a single zero-dependency binary that never rewrites child repo history, you can adopt or drop it at any time.

## Quick start

Keep Git on your PATH. Install via Homebrew (macOS/Linux), Scoop (Windows), one-line verified installer scripts (installs both `agent-repos` and the short `repos` alias), or download a binary from [GitHub Releases](https://github.com/mudssky/agent-repos/releases/latest):

```sh
# Homebrew (macOS / Linux) — installs both `agent-repos` and `repos`
brew install mudssky/tap/agent-repos

# Linux / macOS one-line installer (SHA-256 verified)
curl -fsSL https://raw.githubusercontent.com/mudssky/agent-repos/main/scripts/install.sh | sh

# Windows PowerShell installer (SHA-256 verified, adds `repos.cmd` shim)
irm https://raw.githubusercontent.com/mudssky/agent-repos/main/scripts/install.ps1 | iex

# Windows Scoop
scoop bucket add mudssky https://github.com/mudssky/scoop-bucket
scoop install agent-repos
```

Alternatively, install with Go 1.24 or newer.

```sh
go install github.com/mudssky/agent-repos@latest
# Or build from this checkout
go build .
```

Run from anywhere inside a managed workspace—when `-C` is omitted, `agent-repos`
walks upward to locate the nearest enclosing managing workspace root (`agent-repos.yaml` or
`.gitmodules`, matching `pnpm` workspace resolution). Pass `--top` to jump to the
outermost workspace root, `-C <directory>` to target an explicit directory, `agent-repos root`
to print the resolved root, or `agent-repos exec -w -- <cmd>` to run a command in the workspace root only. For an
existing submodule project, use these commands directly. No manifest is required.

```sh
agent-repos                 # print a local, read-only workspace overview
agent-repos tui             # open the Neovim-style two-pane Control Tower TUI
agent-repos menu            # open the interactive quick-action menu
agent-repos status          # table overview (alias: st; supports --all, --missing, --fresh, --sort recent, --limit)
agent-repos list            # print matching repository paths (alias: ls; supports --abs, --sort recent, --limit)
agent-repos doctor          # run read-only diagnostics on Git, manifests, ignore rules & config
agent-repos tree -v         # show upstreams and skipped paths
agent-repos init            # scaffold workspace manifest or populate non-lazy checkouts (--template, --git-init, --scan, -r/--no-recursive)
agent-repos get [path]      # clone missing manifest-declared repositories on demand (@group, --include-lazy, -r/--no-recursive)
agent-repos adopt --dry-run # scan unmanaged local Git repos into agent-repos.yaml and .gitignore
agent-repos add <url> [dir] # clone or adopt a single repository (--remote, --branch, --desc, --tag, --lazy, -r/--no-recursive)
agent-repos clone <url>     # quick-clone to reference/<platform>/<owner>/<repo> (--ref) or forks/<repo> (--fork), or clone manifest paths/@groups (-r/--no-recursive)
agent-repos relocate --from ../forgejo --json # preview moves to existing manifest paths
agent-repos mv <src> <dst>  # move or archive a manifest clone and sync agent-repos.yaml & .gitignore (optional --drop)
agent-repos catalog         # generate a Markdown or JSON catalog (supports --compact, --sort recent, --limit, --write README.md)
agent-repos context <repo>  # load a repo's primary AGENTS.md/CLAUDE.md + L1 skill index (supports char truncation, context.byPath ignore/inject & --no-policy; alias: ctx)
agent-repos skills [scope]  # discover project-level skills across sub-repos (frontmatter name & description, respects context policy, supports --compact, --limit, --no-policy)
agent-repos search <pat>    # search code concurrently across selected repos via ripgrep (alias: grep)
agent-repos run -l          # list runnable scripts from .agent-repos.yaml, package.json, or pyproject.toml
agent-repos skill install --global --lang en # install the bundled agent skill (en / zh-CN)
agent-repos links list      # inspect host-local runtime links (`apply`, `doctor`, `remove`)
agent-repos hooks status    # inspect or install worktree-safe Git hooks & workspace hookPolicies
agent-repos logs            # inspect structured execution logs from recent `exec` / `run` runs
agent-repos stats           # inspect local CLI operation telemetry & token volume (`--web` for localhost dashboard)
agent-repos pull --dry-run  # preview fetch + fast-forward pull without pushing
agent-repos sync --dry-run  # preview bidirectional sync without modifying repositories
agent-repos sync --skip-blocked # sync clean tracking repos and report structured options for blocked ones
agent-repos sync            # fetch, fast-forward, and push clean tracking branches
agent-repos update          # upgrade CLI and auto-refresh installed global skill (--no-sync-skill to skip)
```

**Quick-cloning references, forks, and nested hubs (`clone` / `get` / `init` / `add`):** Run `agent-repos clone <url>` to clone a third-party repository into `reference/<platform>/<owner>/<repo>` (`--ref`, default) or a personal fork into `forks/<repo>` (`--fork`, with optional `--upstream <url>`), or pass manifest paths/`@group`s (`agent-repos clone hubs/eternity-kingdom`, `agent-repos clone @vaults`). Aligned with `git clone`, all clone/get/init/add entries default to **non-recursive** (`clone.recursive: false`): they only check out the directly selected layer and print an explicit hint (plus JSON `skippedNested`) when uninitialized nested manifests or submodules remain. Pass `--recursive` (`-r`) / `--no-recursive` per invocation, or configure shared workspace defaults in the active root `agent-repos.yaml` (preconfigured in the `workspace` / `monorepo-hub` / `hybrid-submodules` init templates with `clone.recursive: true`, `recursiveByPlatform: { github: false }`, and `recursiveByPath: { "reference/**": false }`; nested/cloned child manifests never escalate recursion) as well as user/machine overrides in `~/.config/agent-repos/config.yaml` and `agent-repos.local.yaml`. Cross-level `@group` or deep nested paths automatically bootstrap only the required uncloned ancestor repositories without pulling unselected siblings. Supports GitHub, GitLab, Codeberg, Gitea/Forgejo, Bitbucket, and custom SSH/HTTPS hosts; pass `--register` (with optional `--desc` and `--tag`) to also add a cloned URL to `agent-repos.yaml` and `.gitignore`, or `--dry-run` to preview the target path first.

**Relocating checkouts (Linux/macOS):** Run `agent-repos relocate --from ../forgejo` in the destination workspace. Repeat `--from` for more sources or pass a single checkout (relative to the current directory). Matching uses the effective Git origin, including `insteadOf`, against direct manifest entries. Review branches, local changes and old path dependencies first. Add `--apply` to rescan and move all MOVE rows intact, without overwrites, fetches or manifest edits. By default, ambiguous matches, cross-device moves, submodules, nested repositories and linked worktrees stay put. Pass `--with-worktrees` to also relocate repositories with relative-path submodules and inside/outside linked worktrees: after the move, `agent-repos` automatically runs `git worktree repair` across the root and submodules (in-tree worktrees move with the repo and re-link both sides, external worktrees stay in place with updated pointers, missing/prunable worktrees warn and skip, and repair failures roll back automatically). Pass `--leave-symlink` to leave a compatibility symlink at each original source path pointing to the relocated checkout after move and worktree repair succeed (safe for container bind mounts or scripts referencing the legacy path; rerunning `--from <parent>` skips the symlink cleanly). Execution stops on error; keep the `--json` moved entries for manual rollback in reverse order. Preview sync separately with `agent-repos sync --dry-run --exact apps/api` for moved paths, then remove `--dry-run` when approved.

Short aliases are available for frequent commands: `st` (`status`), `ls` (`list`),
`p` (`plan`), `x` (`exec`), `r` (`run`), and `ci` (`commit`). Run
`agent-repos completion bash|zsh|fish|powershell` to install dynamic shell
autocompletion for repository paths, `@groups`, and `agent-repos.yaml` script names.
Use `--dry-run` on `sync`, `commit`, `push`, and `run` (with optional `--json`)
for a read-only preview of the exact action before writing.

Running `agent-repos` with no subcommand prints a local, read-only overview and
exits immediately—it never enters fullscreen mode, fetches remotes, checks for
updates, or modifies repositories. Use `agent-repos menu` when you want the
interactive quick-action menu.

`menu` opens on local data. Choose refresh to fetch tracking branches
in parallel and recompute the recommendations. To fetch on menu startup use
`agent-repos config set sync.fetchOnStart true`. Use ↑↓ to choose, Enter to run,
or Ctrl+C to cancel. Use `agent-repos menu --no-fetch` to skip remote checks.
`status` stays local unless you request `status --fetch`. A fetch updates
remote-tracking refs without moving a checkout.
With redirected input or output `menu` falls back to a read-only preview. Use
`status` for a table, `-v` for diagnostics, and `--json` for automation.

Choose `sync --init` to initialize missing repositories before a full
fast-forward sync of a trusted workspace. If initialization adds ignore
rules, review and commit them before syncing the dirty parent.

To reproduce the parent's recorded submodule versions, use
`agent-repos sync --locked` instead of branch sync. This follows the Git
index recursively through submodules, including staged pins. It skips
manifest clones and their descendants, and accepts no selector.

## Interactive Control Tower TUI (`agent-repos tui`)

Run `agent-repos tui` (or press `Tab` / `b` inside `agent-repos menu`) to open the full-screen Neovim-style two-pane Control Tower. The left pane groups repositories by status (**Attention**, **Clean**, **Missing / uncloned**, **Archive / deferred**, and **Runtime / `@runtime`**), while the right pane renders a live, asynchronous preview of changed files, recent commits, runnable scripts, or directory contents (for `kind: dir` links).

```sh
agent-repos tui                  # open Control Tower on local workspace state
agent-repos tui --all            # include lazy and deferred scanExplicit repos
agent-repos tui --theme dark --lang en
```

| Category | Default keys | Action |
| --- | --- | --- |
| Navigation & folding | `j`/`k`, `gg`/`G`, `Ctrl+d`/`Ctrl+u`, `h`/`l`, `za`, `zR`/`zM`, `Tab`/`1`/`2` | Move cursor, jump top/bottom, half-page scroll, collapse/expand groups, switch pane focus |
| Filter & batch select | `/`, `d`, `m`, `Space`, `V`, `Esc` | Instant repo filter, toggle dirty-only / missing, multi-select repos or whole group |
| Actions & Git tool | `a`, `g`, `i` | Open single/batch action modal, launch `lazygit` (or configured `tui.gitTool`) in repo, clone missing repo |
| Script picker | `x` / `X` (`Tab` scope, `↑`/`↓`/`Ctrl+j`/`Ctrl+k`, `Enter`) | Searchable script modal for current repo (`x`) or entire workspace (`X`), discovering `.agent-repos.yaml`, `package.json`, `pyproject.toml`, and `Makefile` |
| Symmetric refresh & sync | `r`/`R`, `f`/`F`, `s`/`S`, `Ctrl+x` | Local rescan (repo / all), async streaming `git fetch` (repo / all), safe fast-forward sync (`--skip-blocked` on `S`), cancel active background task |
| Cross-repo Live Grep | `Ctrl+f` (`Tab` scope, `Ctrl+t` case, `Enter` jump repo, `Ctrl+e` `$EDITOR`) | Telescope-style streaming ripgrep modal with context preview (current repo, selected repos, or whole workspace with 2-char minimum) |
| Help & quit | `?`, `q` | Toggle keybinding cheat sheet, quit |

![Cross-repo streaming Live Grep modal](docs/assets/tui-live-grep-en.png)

Mouse click, double-click, and wheel scrolling work out of the box (`tui.mouse: true`). Customize the external Git tool, startup view, mouse toggle, or any keybinding in `~/.config/agent-repos/config.yaml` or workspace-local `agent-repos.local.yaml`:

```yaml
tui:
  gitTool: ["lazygit"]       # or ["tig"] / "gitui"; falls back to built-in diff/log if unavailable
  startView: browser         # "dashboard" (default) or "browser" for `agent-repos menu`
  mouse: true                # set false to disable mouse capture and use terminal text selection directly
  keys:
    openGitTool: ["g", "o"]
    liveGrep: ["ctrl+f"]
```

> Want to try the Control Tower safely without touching your own repositories? Generate a sanitized sandbox workspace in `/tmp` with `./scripts/demo-workspace.sh /tmp/agent-repos-demo` (and tear it down with `--clean`).

## Menu styles

With `agent-repos menu`, choose `--style dashboard` for a workspace summary with
repository rows, `--style compact` for totals and actions, or `--style plain`
for a read-only preview. Use `--theme auto|light|dark|mono`. Auto uses the
terminal palette. `NO_COLOR` disables color. Save preferences with
`agent-repos config set ui.style compact`, `agent-repos config set ui.theme dark`,
`agent-repos config set ui.icons nerdfont` (`auto|nerdfont|unicode|ascii`), and
`agent-repos config set ui.columns path,remote,branch,status,desc` (`auto` or any comma-separated subset of `path,remote,source,branch,status,desc`).
Use j/k or arrows to move, Tab or b to browse all repositories with instant `/` search and full wrapped descriptions, PgUp/PgDn to scroll rows, d to print full
diagnostics and Esc to cancel. The selected action wraps on narrow screens.
Press ? for help, s for settings or r to refresh remote-tracking branches.
In settings, use ↑↓ to pick a row, ←→ to change its value and Enter to save
that row in `agent-repos.local.yaml`. Command-line overrides stay in effect.
After cancelling a refresh, review local state as some refs may have updated.

## Non-interactive use

Use `agent-repos plan --json` for a local, read-only decision. Pass one or more
paths or groups (plus optional `--exact`) to limit the scope, e.g.
`agent-repos plan @product --json`.
The result preserves `source`, `repositories`, `syncBlockers` by path,
`skipped` (whole workspace only), ordered `actions` and `recommended`
(the first action or an empty string), and adds `sourceNote`, `scope`,
`pointerDifferences`, and structured `plans`. Each entry in `plans` lists
`available`, execution `order` / `orderReason` (children first), exact `cli`
arguments (or `cliSupported: false` with `cliGap`), `sideEffects`, per-repo
`targets`, `blocked`, `skipped`, and existing vs. predicted `pointerDifferences`.
When full `sync` is blocked by local edits, `plans` includes it alongside
`behind` with `available: false` so callers can compare both without fetching.
`plan --json` stays purely deterministic and does not recommend external command
hooks such as `resolve`, so coding agents do not recursively invoke another CLI.

`status --json` and bare `--json` keep the repository array format.
`agent-repos menu --plain` gives a text preview even on a pseudo-terminal.
These previews never launch external commands, fetch, check for updates or
prompt. Explicit write commands still perform their requested actions.

## Language

The default `ui.language: auto` detects the terminal locale (`LC_ALL`, `LC_MESSAGES`, `LANG`) and selects Simplified Chinese for `zh*` locales or English otherwise. Switch languages explicitly at any time:

```sh
# One-off invocation (applies to help, status, TUI, and errors)
agent-repos --lang en tui
agent-repos --lang zh-CN status

# Environment variable override
AGENT_REPOS_LANG=zh-CN agent-repos status

# Persist globally across all workspaces (or drop --global for current workspace only)
agent-repos config --global set ui.language en
agent-repos config --global set ui.language zh-CN
agent-repos config --global set ui.language auto

# Install or switch the bundled coding-agent skill language
agent-repos skill install --global --lang en --force
agent-repos skill install --global --lang zh-CN --force
```

Priority order: `--lang` → `AGENT_REPOS_LANG` → workspace `agent-repos.local.yaml` → shared `agent-repos.yaml` → global `~/.config/agent-repos/config.yaml` → `auto`. JSON fields and underlying Git diagnostics keep their original format, and UI language never rewrites commit prompt instructions.

## Layered preferences

From low to high, per key: defaults → global `~/.config/agent-repos/config.yaml` (XDG or `AGENT_REPOS_CONFIG`) → shared `agent-repos.yaml` → untracked `agent-repos.local.yaml` → environment → explicit flags. A partial local file no longer masks unrelated global preferences. Empty/unset inherits; explicit false and auto count, including defaults written by older templates.

Share `ui: {theme: dark, showMissing: summary, showClean: all}` or `exec: {concurrency: 3}`, not automatic fetching, log retention or executables. Agent fields retain their legacy order: shared prompts → global → Git-local `repos.*` → workspace-local. Repository declarations, hooks, groups and local links are not merged as preferences.

`config set/unset` edits workspace-local settings by default. Use `--global` for global settings and built-in defaults only, even outside Git. Queries are read-only and redact command arguments and custom prompts. The last layer wins in explain.

```sh
repos config --global set exec.concurrency 2
repos config --global set ui.showMissing summary   # summary (default) | all | hide
repos config --global set ui.showClean all         # all (default) | summary | hide
repos config --global set scan.cacheTTL 2m         # optional read-only scan cache (--fresh bypasses)
repos config set ui.theme dark
repos config list --json
repos config get exec.concurrency
AGENT_REPOS_EXEC_CONCURRENCY=4 repos config explain exec.concurrency -j 6 --json
repos config unset ui.theme
```

`AGENT_REPOS_LANG`, `AGENT_REPOS_ICONS`, `AGENT_REPOS_UI_STYLE`, `AGENT_REPOS_UI_THEME`, `AGENT_REPOS_UI_COLUMNS`, `AGENT_REPOS_UI_SHOW_MISSING`, `AGENT_REPOS_UI_SHOW_CLEAN`, `AGENT_REPOS_SCAN_TIMEOUT`, `AGENT_REPOS_SCAN_CONCURRENCY`, `AGENT_REPOS_SCAN_CACHE_TTL`, `AGENT_REPOS_EXEC_CONCURRENCY`, `AGENT_REPOS_SYNC_FETCH_ON_START`, `AGENT_REPOS_LOGS_KEEP`, `AGENT_REPOS_LOGS_MAX_AGE`.

## Multi-repository worktree views

Run management commands from the source workspace. Select checked-out independent leaf repositories (including nested leaves) via paths, groups, exclusions, `--exact` and filters. Missing repositories, submodules, external links and overlapping parent/child selections are not projected. Each checkout starts a new branch at its current HEAD, preserving the directory layout without copying dirty changes or installing dependencies.

```sh
repos view create site-ui apps/sitehub libs/ui-kit --exact --dry-run --json
repos view create site-ui apps/sitehub libs/ui-kit --exact
repos view list --json
repos view path site-ui
repos view run site-ui -- repos status --json
repos view rm site-ui --dry-run
repos view rm site-ui
```

The default `directory` parent has a generated subset manifest. To inherit tracked files like AGENTS.md, add `--parent-mode worktree` to both creation commands. This creates an additional parent worktree **without rewriting its full manifest**. Only an explicit `--exact .` selects this parent. Filter source branches with `--source-branch`; use `--branch` for a new branch name (existing branches are never reset).

View preferences follow the same file layers, env overrides and creation flags. Example defaults below; the base directory honors `$XDG_DATA_HOME/agent-repos/views` first.

```yaml
view:
  baseDir: ~/.local/share/agent-repos/views
  parentMode: directory
  branchTemplate: "view/{name}"
```

Use `AGENT_REPOS_VIEW_BASE_DIR`, `AGENT_REPOS_VIEW_PARENT_MODE`, `AGENT_REPOS_VIEW_BRANCH_TEMPLATE`, or pass an absolute external `--base-dir`. Locations are `<baseDir>/arv1-<source digest>/<name>`; the registry under the user state directory’s `views/` keeps existing views addressable after defaults change. Do not move views or remove registrations manually.

Inside a view, discovery, completion and selection are limited to registered members. Upward resolution, escaping `-C` and unsupported actions (including init, hooks, logs, menu and script run) are refused. Launch arbitrary commands with `view run NAME -- COMMAND ...`. Outside views, `--no-parent` or `AGENT_REPOS_NO_UPWARD=1` stops at the nearest Git root and conflicts with `--top`. **Not a security sandbox**: processes can still access host files; Git refs, configuration and common hooks can be shared.

Removal checks all members first. Dirty, untracked or ignored files, unpublished commits (based on local upstream refs), changed branches or identity mismatches block removal. Children are removed before the parent; branches are retained. No automatic merge, push or force removal. After interruption, inspect `view list` and `view rm NAME --dry-run` before retrying.

## Runtime repository & directory links

Map active host-local Git repositories (such as tool configuration repos outside the workspace) or explicit non-Git shared directories (such as `~/.agents`) into stable workspace-relative keys (for example `live/example-config` or `live/dot_agents`) without duplicating files or committing machine-specific paths.

Declare shared cross-platform candidates under `linkTemplates` in `agent-repos.yaml`, and keep machine-local overrides or disables in untracked `agent-repos.local.yaml` under `linkOverrides` (legacy local-only `links:` remains supported; conflicting keys between `links` and `linkTemplates`/`linkOverrides` report an error instead of shadowing):

```yaml
# agent-repos.yaml (shared)
linkTemplates:
  live/example-config:
    kind: repo         # default "repo" (requires exact Git root)
    path:
      default: "${XDG_CONFIG_HOME}/example"
      linux: "~/.example"
      darwin: "~/Library/Application Support/example"
      windows: "${APPDATA}/example"
    desc: Live tool configuration repository
    tags: [runtime]
    mount: true        # default true; set false for CLI-only virtual link
    policy: explicit   # default explicit; set default to join unscoped commands
  live/dot_agents:
    kind: dir          # explicit non-Git directory mapping (disallows branch/remote)
    path:
      default: "~/.agents"
    desc: Shared global agent skills directory (non-Git)
    tags: [runtime, skills]
groups:
  runtime: [live/*]
```

```yaml
# agent-repos.local.yaml (untracked, per-machine)
linkOverrides:
  live/example-config:
    path: /custom/path/to/example
    # enabled: false
```

- **Priority, `kind` contract & safe variable expansion**: `enabled: false` → `linkOverrides.path` → current platform (`linux`, `darwin`, `windows`; WSL Linux CLI follows `linux`) → `default`. Only the winning path expands `~` and allowlisted `${VAR}` tokens (`HOME`, `XDG_CONFIG_HOME`, `XDG_DATA_HOME`, `XDG_STATE_HOME`, `USERPROFILE`, `APPDATA`, `LOCALAPPDATA`); no shell execution. Missing `XDG_*` variables fall back to standard defaults (`~/.config`, `~/.local/share`, `~/.local/state`). `kind: repo` (default) strictly requires an exact Git repository root, while `kind: dir` explicitly maps a plain non-Git directory (shown with `dir` status and directory tree preview in `agent-repos tui`, searchable via `search` / `Ctrl+f`, and excluded from Git write ops like `sync`/`commit`/`push`). Invalid overrides, disallowed variables, UNC network paths, or duplicate real paths fail without falling back to another target.
- **Explicit opt-in & on-demand caching**: Shared templates never auto-activate. Discovery probes and active bindings are cached per workspace under `<stateDir>/links/<digest>.json` without modifying Git state. Active mounts use directory symlinks on Linux/macOS and NTFS directory junctions on Windows, and are ignored via a managed block in local `.git/info/exclude` (never modifying tracked `.gitignore`).
- **`explicit` isolation boundary**: Activated `explicit` links appear in read-only inventory (`list`, `status`, `tree`, default overview), while unscoped operational commands (`sync`, `commit`, `push`, `auto`, `exec`, `run`, `search`, `plan`, `menu`, `hooks`, `catalog`, `workspace`, `view`), pure `!` exclusions, pure dynamic flags (`--dirty`, `--behind`), and `hookPolicies` with `match: { all: true }` skip them. Target them explicitly via `@runtime`, `live/...`, or `--kind linked`. Empty runtime groups fail instead of falling back to the whole workspace. Unscoped `search` excludes mounted link directories; explicit runtime searches honor the target repo's `.gitignore`.
- **Upward root & security note**: Running `agent-repos` inside a mounted runtime link stays at that repository's root rather than bubbling up to the parent workspace. Directory links do **not** control IDE indexing or OS sandbox permissions, and `links apply` never runs installers, config generators, or target-repo mutations.

```sh
repos links list --all              # Inspect cached statuses without probing missing paths
repos links scan                    # Probe declared paths on demand (does not activate)
repos links apply --dry-run --json  # Preview resolved targets, layers, mounts, and conflicts
repos links apply                   # Explicitly activate bindings, mounts, and .git/info/exclude
repos links scan live/example-config && repos links apply live/example-config # Refresh one key after installing
repos links doctor --json           # Verify active bindings, mounts, overrides, and exclude sync
repos links remove live/example-config --dry-run
repos links rm live/example-config  # Safely remove verified mount & binding without touching target files
```

## Workspace layout

```text
workspace/
├── .git/
├── .gitignore
├── agent-repos.yaml
├── apps/
│   ├── api/           # independent clone
│   └── web/           # independent clone
└── shared/            # existing submodule
    └── agent-repos.yaml     # paths relative to shared/
```

Example `agent-repos.yaml` for the root:

```yaml
version: 1
defaults:
  remote: team
  branch: main
remotes:
  team: https://github.com/example
lazy:
  - archive/*
scanExplicit:
  - archive/**
  - reference/**
syncExplicit:
  - archive/**
  - reference/**
repos:
  apps/api: {repo: backend}
  apps/web: {}
  archive/old: {}
groups:
  product: [apps/*, shared]
  archive: [archive/*]
```

Entries matching `lazy` path patterns (or `lazy: true` per repo) are skipped by default during `init`/`get`/`sync` and folded in `status` without triggering `missing` warnings; pass `get <path>` (or `clone <path>`, `get --include-lazy`) to clone on demand, and `status --all` to inspect them. Entries matching `scanExplicit` (in the root or nested manifests scoped to their subtree, or per-repo `scan: explicit`) defer routine `git status` checks in large workspaces until explicitly selected (`status <path>`, `status --all`, `tui --all`) or automatically woken when their `.git` state stamp changes. Entries matching `syncExplicit` (in the root or nested manifests scoped to their subtree, per-repo `sync: explicit`, or machine-local `sync.explicit` in `agent-repos.local.yaml`) skip unscoped network `sync`/`pull`/`fetch` runs even when local edits exist — only syncing when explicitly targeted (`sync <path|@group>`) or when `--all` is passed (use per-repo `sync: default` to opt a specific repo back in). Uncloned non-lazy repositories are folded into a single summary footer by default (`ui.showMissing: summary`; pass `--missing` or `--all` to expand). Cross-directory local repositories outside the workspace root can be attached via untracked `agent-repos.local.yaml` under `links:` (`kind: "linked"`), without touching shared `agent-repos.yaml` or `.gitignore`.

The key is the checkout path. For example, `apps/api` maps to
`https://github.com/example/backend.git`. A checkout without an explicit
repository name uses the last component of its path. Keep independent clones
out of the parent index with anchored entries such as `/apps/api/` in
`.gitignore`. A submodule remains owned by Git, including its recorded commit.

Use `url` instead of `remote` and `repo` to specify an exact clone URL.
An entry can override `branch` or the default remote alias. Without a
manifest branch, a new clone uses the remote default branch. Keep
credentials out of manifests and use Git's credential helpers.

Each repository declares only its direct children. A path cannot be both
a submodule and a manifest entry. Run `init` only on trusted workspaces.
It reads nested declarations too, checks existing manifest clones against
their configured origin and appends missing ignore entries to the direct
parent. Review and commit these files yourself. If neither configuration
file exists, `init` creates an empty `agent-repos.yaml`.

## Focus on a subset

```sh
agent-repos status apps                        # all checkouts under apps/
agent-repos status --exact .                   # root repository only, without children
agent-repos status apps/api libs/core          # combine multiple paths or @groups
agent-repos status '!.' '!@docs'               # exclude root or a group from the workspace
agent-repos status --since 30d --dirty         # repos updated in the last 30 days with local changes
agent-repos status @product --files --json     # include unstaged and untracked file paths
agent-repos sync --behind                      # fast-forward only clean checkouts that are behind
agent-repos sync --skip-blocked                # fast-forward all clean tracking repos; report blocked repos with options & recommendations
agent-repos sync apps/api                      # only this subtree
agent-repos push --sync-first @product         # fast-forward other clean behind checkouts, then push
agent-repos exec --since 30d '!@docs' -- go test ./... # run across recently active repos
agent-repos prompt @product                    # read-only handoff for an agent
agent-repos workspace @product > product.code-workspace
```

Prefix any path, glob, or `@group` with `!` to exclude it (`!.` excludes only the root repository). Combine selectors with dynamic Git filter flags shared across commands: `--since <30d|2w|24h|YYYY-MM-DD>`, `--dirty`, `--clean`, `--staged`, `--behind` (on non-`sync` commands), `--ahead`, `--branch <pattern>`, and `--kind <root|clone|submodule>`. `--since` queries latest commit timestamps concurrently only when specified.

`agent-repos exec [selectors...] -- <command> [args...]` runs a command directly
(without implicit shell string concatenation) across selected repositories using
a conservative default worker limit (`max(2, min(NumCPU/2, 4))`, overridable
with `-j`/`--concurrency N`). Output is grouped per repository so logs never
interleave; add `--stream` for real-time `[repo]`-prefixed line streaming
(mutually exclusive with `--json`). Missing checkouts are skipped and reported.
Use `--timeout` (default `5m`, `0` disables), `--fail-fast`, and `--json` for
per-repo exit codes, durations, and bounded stdout/stderr excerpts. Ambient
`GIT_*` variables are stripped so commands execute cleanly inside each
repository.

### Workspace scripts (`run`)

Declare named scripts in `agent-repos.yaml` (ideal when a workspace root has no
`package.json`), using a shell string, an argument array, or an object with
`desc`, `cmd`, `scope`, `timeout`, and `failFast`:

```yaml
version: 1
scripts:
  check: "go test -race ./... && go vet ./..."
  lint:
    desc: "Run lint across product repos"
    scope: ["@product"]
    cmd: ["make", "lint"]
```

```sh
agent-repos run                              # list root scripts (add -r to list across repos)
agent-repos run check                        # run in the workspace root by default
agent-repos run -r test --since 30d '!@docs' # run each repo's own 'test' script concurrently
agent-repos run -r test --dry-run --json     # preview matched repos and commands without running
agent-repos run -r test --stream             # stream prefixed lines in real time
```

Scripts never run implicitly during read-only or Git commands—only when you
explicitly invoke `agent-repos run`. With `-r`, each selected repository runs
its own `scripts.<name>` declaration if present (skipping repos that do not
define it, like `pnpm -r --if-present run`). Pass extra arguments after `--`.

Group patterns use slash-separated paths relative to their manifest.
`*` matches within one path component. Select a child manifest's group
with `@child/group`. Save workspace output in the root directory using a
new filename. It includes the root and selected checkouts and disables
automatic Git discovery in VS Code.

## Reading status and syncing safely

- `↑` and `↓` count commits ahead of and behind the last known upstream.
  `snapshot differs` means the submodule HEAD differs from the parent
  index. This alone does not require a parent commit.
- `sync` checks all selected repositories before moving branches. Missing
  checkouts, local edits, staged changes, conflicts, divergent histories
  and unexpected tracking branches block the operation. Tracking branches
  must follow the same branch name on `origin`. A full sync includes the
  workspace root.
- Submodules with a configured branch can resume tracking from a detached
  checkout if it is safe. Local Git branch and update overrides take
  precedence. Modules without a branch are left alone by normal sync.
  Modules marked `update=none` are skipped.
- Updates across repositories are not atomic. After a failure, inspect
  `status -v` before retrying. Inspect and sync commands never stage,
  commit or push. No database or MCP server is needed.
- Read-only workspace discovery and remote preflight fetches run in bounded
  worker pools with tiered safe defaults (up to `min(NumCPU, 6)` for local
  inspection, configurable via `scan.concurrency`, and `4` for remote fetches),
  while keeping deterministic output order and strict children-first write
  execution. Use `-j`/`--concurrency N` (1–32) to override (e.g.
  `--concurrency 1` for serial troubleshooting). On slow disks or huge
  workspaces, set `scan.cacheTTL` (e.g. `2m`) to cache read-only Git snapshots
  keyed by `.git` state stamps and pass `--fresh` whenever you want to bypass
  the cache.
- Local scan queries pass `GIT_OPTIONAL_LOCKS=0` on read-only Git checks, show
  transient progress (completed count, slowest active repo, step, and elapsed
  time) on interactive TTY `stderr` (never on `--plain`, `--json`, or pipes),
  and enforce a per-repository `--scan-timeout` (default `15s`, `0` to disable;
  also configurable via `AGENT_REPOS_SCAN_TIMEOUT` or `scan.timeout`). A timed-out
  repository is never treated as clean: read-only views finish inspecting other
  repositories and exit non-zero, `menu` opens in read-only mode with a warning
  banner, and write/plan/exec commands refuse to proceed until resolved.

## Deliver staged changes

```sh
agent-repos commit apps/api -m "fix: validate parameters"
agent-repos commit -m "feat: update clients" --sync-first --push
agent-repos push @product
agent-repos commit --snapshot -m "chore: record submodule revisions"
```

A commit uses the index in each selected repository. Unstaged edits stay
untouched. Manually staged gitlinks are part of that index. Only `--snapshot`
also records changed submodule revisions in selected parents, working
from the leaves up. It refuses to overwrite a different staged pointer.

`--sync-first` refreshes upstream status and fast-forwards other clean checkouts that are behind.
Review newly synced revisions separately before using `--snapshot`.
`--push` includes all selected ahead commits, even those made earlier.
A failed push stops later pushes. Local commits and successful pushes
remain in place. With `--json`, `sync`, `commit`, and `push` emit a per-repo
execution report (`results` with `succeeded`, `failed`, `skipped`, `not_run`,
and new `commit` SHAs) even on partial failure while exiting non-zero.
Pass `--expect-state <stateFingerprint>` or `--expect-state <path>=<repoFingerprint>`
(from `plan --json`) to abort before writing if any branch, `HEAD`, or staged
index drifted since planning. Inspect status before retrying with `push`.

## Optional agent CLI assistance

```sh
agent-repos config
agent-repos prompt --note "Review the API change"
agent-repos auto apps/api
agent-repos commit --agent --push
```

When driving `agent-repos` from a coding agent (such as Claude Code or Codex),
prefer explicit `commit -m "..."` directly using the agent's own context.
For human terminal workflows (`agent-repos menu`, `commit --agent`, `auto`),
you can optionally configure an external agent CLI command hook (`claude`,
`codex`, `pi`, or any trusted local command) to draft commit titles or assist
with standard text conflicts. `prompt` prints a read-only handoff. `auto` never
pushes. Only request `--push` to publish commits.

Both `commitCommand` and `resolveCommand` default to `manual` (disabled) until
explicitly configured in the workspace root. A configured command receives the
prompt and staged diff (or conflict blocks) on stdin and returns the result on
stdout. Arguments are passed directly without a shell.

### Configuration files

Run `agent-repos config init` at the workspace root to create
[`agent-repos.local.yaml`](agent-repos.local.example.yaml). The CLI adds it to Git's
local exclude file. Edit it in your editor or use the commands below.
This works with a submodule-only workspace too.

```yaml
# agent-repos.local.yaml — personal settings
commitCommand: ["claude", "-p"]
# Or use Codex / Pi preset:
# commitCommand: ["codex", "exec", "-"]
# commitCommand: pi
# model: local/glm-5.3-flash
resolveCommand: manual
commitPrompt: "Preserve package names"
syncPrompt: "Explain the order of updates"
```

Use [`agent-repos.yaml`](agent-repos.yaml) for shared project instructions. Its
`agent` mapping accepts only `commitPrompt`, `resolvePrompt` and
`syncPrompt`. Only the root workspace supplies agent settings. A tracked
or symlinked `agent-repos.local.yaml` is rejected. Keep credentials outside both
files. A local command can be `manual`, `pi` (optional preset), or a YAML/JSON
argument array.

```sh
agent-repos config init
agent-repos config --global set ui.language zh-CN
agent-repos config set commitCommand '["claude","-p"]'
agent-repos config set resolveCommand '["codex","exec","-"]'
agent-repos config set commitPrompt "Use English"
agent-repos config set syncPrompt "Explain divergence before proposing a merge"
agent-repos config set commitCommand manual
agent-repos config unset commitCommand
```

`config set` and `config unset` edit `agent-repos.local.yaml`; add `--global` to manage
user-level defaults at `~/.config/agent-repos/config.yaml` (or `$XDG_CONFIG_HOME/agent-repos/config.yaml`,
overridable with `AGENT_REPOS_CONFIG`). Empty keys inherit, in order, workspace
`agent-repos.local.yaml`, legacy local Git `repos.*` settings, user-level global config,
shared project prompts, and built-in defaults (`manual` for commands). Use `config` or
`config --json` to inspect the file location and effective settings. Custom command arguments are
hidden. `prompt` prioritizes conflict instructions, then synchronization,
then commit review. Saved instructions supplement the built-in prompt.
Use `--note` for one-off instructions.

Review staged content and conflict blocks before using an external CLI command.
These are sent to the configured provider. Common sensitive paths and oversized diffs are rejected, but
filename checks cannot detect secrets in ordinary files. Use `commit -m`
to keep the diff local. Only configure commands you trust.

## Conflicts take priority

When the selection contains unresolved conflicts, `auto` only handles
conflicts. It sends standard two-sided text blocks to the configured
`resolveCommand`. The command returns a JSON array with one string per block. The CLI
preserves surrounding text, checks the source and unmerged index entries
again and stages only the resolved paths. Review `git diff --cached` and
continue your Git operation yourself. Other staged files stay staged.

```sh
agent-repos config set resolveCommand '["claude","-p"]'
agent-repos config set resolvePrompt "Preserve public API compatibility"
agent-repos auto --note "Keep both supported formats"
```

Leave `resolveCommand` unset or set it to `manual` to keep conflict resolution
manual. Setting `commitCommand` does not implicitly enable `resolveCommand`.
Binary files, symlinks, gitlinks and nonstandard conflict markers require
manual review. Use `prompt` for a read-only handoff.


## Updates and releases

```sh
agent-repos --version
agent-repos update --check
agent-repos update --dry-run
agent-repos update
```

For standalone installs, a successful `update` restores a missing sibling `repos` (Windows: `repos.cmd`) even when already current. Existing entries are never replaced. Use `--dry-run` to preview; `--check` only checks versions. Homebrew and Scoop manage their own aliases.

The interactive menu checks GitHub for a stable release in the background
after a successful remote refresh, caching the result for one day.
Set `AGENT_REPOS_UPDATE_CHECK=0` to disable automatic checks. Scripts and
development builds skip automatic checks. Nothing is installed until you
run `update`. Release checks authenticate with `GITHUB_TOKEN`/`GH_TOKEN`
when set and automatically fall back to the public web redirect plus
`SHA256SUMS` verification if unauthenticated GitHub API rate limits return
`403`/`429`. When installed via Homebrew or Scoop, `agent-repos update`
automatically delegates to the package manager (refreshing `mudssky/tap`
before `brew upgrade` or running `scoop update`) without overwriting
package-managed directories; for standalone binaries, it verifies SHA-256
before replacing the running executable and keeps a single `.previous` backup.

Pull requests and pushes to main run the test suite. Pushing a stable
`vMAJOR.MINOR.PATCH` tag runs the same checks and publishes all six
binaries plus `SHA256SUMS` to GitHub Releases. The release job runs the
previous Linux amd64 binary's updater and compares both the installed
binary and its backup byte for byte with the expected versions.
