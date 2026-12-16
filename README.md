# agent-repos

A Go CLI for developers and coding agents working across Git repositories.

Keep your workspace root as an ordinary Git repository. Declare independent
clones in `repos.yaml`, keep existing submodules in `.gitmodules`, and let each
child own its direct dependencies. There is no shared repository pool or
required lock file.

## Quick start

Install with Go 1.24 or newer and keep Git on your PATH.

```sh
go install github.com/mudssky/agent-repos@latest
# Or build from this checkout
go build .
```

Run from a Git worktree root or pass `-C <directory>`. For an existing
submodule project, use these commands directly. No manifest is required.

```sh
agent-repos                 # review local status and choose an action
agent-repos tree -v         # show upstreams and skipped paths
agent-repos init            # populate missing checkouts
agent-repos sync            # fetch and fast-forward tracking branches
```

In a terminal, use ↑↓ to choose, Enter to run, or Ctrl+C to cancel.
With redirected input or output the menu is a read-only preview. Use
`status` for a table, `-v` for diagnostics, and `--json` for automation.

To reproduce the parent's recorded submodule versions, use
`agent-repos sync --locked` instead of branch sync. This follows the Git
index recursively through submodules, including staged pins. It skips
manifest clones and their descendants, and accepts no selector.

## Workspace layout

```text
workspace/
├── .git/
├── .gitignore
├── repos.yaml
├── apps/
│   ├── api/           # independent clone
│   └── web/           # independent clone
└── shared/            # existing submodule
    └── repos.yaml     # paths relative to shared/
```

Example `repos.yaml` for the root:

```yaml
version: 1
defaults:
  remote: team
  branch: main
remotes:
  team: https://github.com/example
repos:
  apps/api: {repo: backend}
  apps/web: {}
groups:
  product: [apps/*, shared]
```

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
file exists, `init` creates an empty `repos.yaml`.

## Focus on a subset

```sh
agent-repos status apps             # all checkouts under apps/
agent-repos status @product --json  # structured local status
agent-repos sync apps/api           # only this subtree
agent-repos prompt @product         # read-only handoff for an agent
agent-repos workspace @product > product.code-workspace
```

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
  `status -v` before retrying. Inspect and sync commands never stage, commit or push. No database or MCP server is needed.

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

`--sync-first` fast-forwards other checkouts already known to be behind.
Review newly synced revisions separately before using `--snapshot`.
`--push` includes all selected ahead commits, even those made earlier.
A failed push stops later pushes. Local commits and successful pushes
remain in place. Inspect status before retrying with `push`.
