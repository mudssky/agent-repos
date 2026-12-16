# agent-repos

A Go CLI for developers and coding agents working across Git repositories.

Keep your workspace root as an ordinary Git repository. Declare independent
clones in `repos.yaml`, keep existing submodules in `.gitmodules`, and let each
child own its direct dependencies. There is no shared repository pool or
required lock file.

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
