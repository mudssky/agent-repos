# 多平台快捷克隆（`clone --ref/--fork`）与默认折叠 `missing`/`clean` 可配置展示

## Goal

1. 为多平台只读参考仓与独立个人 Fork 仓提供开箱即用的统一入口 `agent-repos clone <url> [--ref | --fork] [--register]`；
2. 解决几十上百个仓库的父仓在 CLI `status` / `overview` 中默认被大量 `missing` 刷屏的问题：默认折叠 `missing`、`lazy`、`deferred` 为底部一行紧凑汇总，并支持通过 `ui.showMissing`、`ui.showClean` 灵活配置，`--json` 始终保持全量输出兼容。

## Scope

### A. CLI 默认折叠与可配置展示
- 新增配置项（支持全局与本机 `agent-repos.local.yaml`）：
  - `ui.showMissing`: `summary`（默认） | `all` | `hide`
  - `ui.showClean`: `all`（默认） | `summary` | `hide`
- `DisplayOptions` 与 `OverviewWithOptions`：
  - `status` / `overview` 默认按 `ui.showMissing=summary` 折叠未克隆的 `missing` 仓为底部一行汇总（与 `hiddenLazy` / `hiddenDeferred` 风格一致），支持 `ui.showClean=summary|hide` 折叠干净仓；
  - 传入 `--all`、`-v`、`--missing` 或显式指定路径/分组（`ExplicitScope`）时自动展开 `missing`；
  - 新增动态过滤 flag `--missing`（仅筛选未克隆仓，不触发多余 Git 子进程）；
  - `--json` 保持全量结构化输出不变（兼容 Agent 与脚本）。

### B. 统一快捷克隆 `agent-repos clone`
- 用法：`agent-repos clone <url> [--ref | --fork] [--path <rel>] [--branch <name>] [--upstream <url>] [--register] [--desc <text>] [--tag <tag>...] [--dry-run] [--json]`
- 默认模式为 `--ref`：解析任意 Git URL（HTTPS / SSH / `ssh://` / `git@host:owner/repo.git`，覆盖 GitHub、GitLab、Codeberg、Gitea/Forgejo、Bitbucket、HuggingFace 及任意自定义域名）得到规范 `<platform>/<owner>/<repo>`，默认落到 `reference/<platform>/<owner>/<repo>`；
- `--fork` 模式：默认落到 `forks/<repo>`；若指定 `--upstream <url>`，克隆后自动 `git remote add upstream <url>`；
- `--register`：将仓库显式登记进 `agent-repos.yaml`（保留注释与原有条目），并确保 `.gitignore` 覆盖目标路径；
- `--dry-run` 与 `--json`：支持无副作用预览与结构化回执。

## Acceptance Criteria

- [x] `ui.showMissing` / `ui.showClean` 配置读写、校验、CLI 生效与双语提示完备；
- [x] `status` / `overview` 默认折叠 `missing` 为底部计数，传 `--all` / `-v` / `--missing` 或显式选择器时自动展开，`--json` 全量不变；
- [x] `clone` 完整支持 `--ref`、`--fork`、`--upstream`、`--register`、`--dry-run`、`--json` 及多平台 URL 解析；
- [x] `go test -race ./...` 与 `golangci-lint run --new-from-rev=HEAD` 全部 0 issues 通过。
