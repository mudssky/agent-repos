# 工作区命名脚本（run）与统一动态仓库筛选（filter）

## Goal

平移 **`npm run` 脚本心智** 与 **`pnpm` monorepo 筛选/并行执行体验** 到无 `package.json`、跨语言的多 Git 仓库工作区：提供统一的排除与动态 Git 条件筛选器、在 `repos.yaml` 中支持命名脚本（默认根仓执行、`run -r` 跨仓多态受控并发），以及 `--stream` 实时流式输出。

## Confirmed Decisions

1. **脚本执行默认范围**：`agent-repos run <name>` 默认在根仓执行一次（服务无 `package.json` 的根仓）；`agent-repos run -r <name> [selectors/filters...]`（或脚本声明了 `scope`）跨仓受控并发执行，支持分仓多态（各子仓在各自 `repos.yaml` 定义同名脚本，未定义则跳过并标注，对标 `pnpm -r --if-present run`）。
2. **命令写法与安全底线**：同时支持 shell 字符串（如 `"go test ./... && go vet ./..."`，走平台默认 shell）和参数数组（如 `["go", "test", "./..."]`，无 shell 直接执行）；绝不隐式自动触发（仅显式运行 `agent-repos run` 执行），提供 `--dry-run`（含 `--json`）只读预演。
3. **统一筛选语法**：保留位置选择器（路径、glob、`@group`、`--exact`）并补齐 `!` 排除语法（`!apps/legacy`、`!@docs`、`!.`）；动态条件采用具名标志（`--since`、`--dirty`、`--staged`、`--behind`、`--ahead`、`--clean`、`--branch`、`--kind`），所有多仓命令统一复用。
4. **并行输出模式**：默认与 `--json` 保持按仓缓冲归拢输出（确定性顺序、适合 Agent 消费）；为 `exec` 与 `run` 增加可选 `--stream` 实时前缀流式输出（对标 `pnpm -r --stream`）。
5. **动态筛选 0 命中默认策略（待实施确认）**：静态选择器/分组不存在一律报错；动态条件命中 0 个仓库时，只读查询命令（`status`/`tree`/`plan`）及批量执行（`exec`/`run -r`）返回退出码 `0` 并明确输出 0 个匹配（避免 CI/定时脚本误报失败）。

## Shared Constraints

- 复用既有 `concurrency.go` 的 `runBounded` 与保守默认安全并发上限（`defaultLocalConcurrency` / `defaultExecConcurrency`），允许 `-j`/`--concurrency` 覆盖（1–32）。
- `repos.yaml` 的 `agent` 字段安全隔离不变（绝不允许在 `repos.yaml` 写自动触发的 `commitCommand`/`resolveCommand`）；`scripts` 仅由显式 `agent-repos run` 触发。
- 不做 Turborepo 式包依赖 DAG 与远程构建缓存；不改变既有 `status --json` / `plan --json` 字段向后兼容性。
- 中英文 `--help`（`language.go`）、`README.md` 与 `README.zh-CN.md` 同步更新。

## Child Tasks & Order

| 顺序 | 子任务 | 依赖 | 交付重点 |
| --- | --- | --- | --- |
| 01 | [01 统一动态仓库筛选器（排除、--since 与状态过滤）](../12-16-dynamic-repo-filters/prd.md) | 无 | `!` 排除语法、`--since`（受控并发读取最新提交时间）、Git 状态/分支/来源动态过滤标志 |
| 02 | [02 工作区脚本（run）与并行流式输出（--stream）](../12-16-workspace-run-and-stream/prd.md) | 01 | `repos.yaml` `scripts` 解析、`agent-repos run`（列脚本、根仓、`-r` 分仓多态并行、`--dry-run`）与 `exec`/`run` `--stream` |

## Integration Acceptance

- [x] 2 个子任务全部独立验收完成。
- [x] 在多语言混合工作区（根仓无 `package.json`，含 Go/Node/跳过/老旧不活跃子仓）端到端验证：`status --since 30d !@docs` 预览命中仓 → `run -r test --since 30d --dry-run --json` 预演多态命令 → `run -r test --since 30d --stream` 与默认 `--json` 并发执行 → 根仓 `run check` 正常运行。
- [x] `go test -race ./...`、`go vet ./...` 与跨平台编译通过，中英文文档与帮助同步。

## Verification

- 两个子任务均已独立验收并本地提交（`dfd5ffe`、`01c669e`）。
- 端到端混合工作区实测（`PARENT_E2E_OK`）：在无 `package.json` 的根仓 + 4 个子仓（2 天前 Go 仓、5 天前 Node 仓、60 天前老旧仓、1 天前无脚本 docs 仓）依次验证 `status --since 30d !@docs --json`、`run -r test --since 30d !@docs --dry-run --json`、`run -r test --since 30d !@docs --stream` 和根仓 `run check --json`。
- 全量 `go test -race ./...`（38.9s）、`go vet ./...` 与 `linux/amd64`、`darwin/arm64`、`windows/amd64` 交叉编译通过。
- 规范：无需新增 — 动态仓库筛选与 `repos.yaml` `scripts` 行为已记录在 `README.md` / `README.zh-CN.md` 并由 `filter_test.go` / `run_test.go` 回归约束。
