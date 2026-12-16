# 01 统一动态仓库筛选器（排除、--since 与状态过滤）

## Goal

将现有静态选仓（路径 / `@group` / `--exact`）升级为统一的仓库筛选引擎，支持 `!` 排除语法和基于 Git 活跃时间与状态的动态具名过滤条件，统一复用到 `status`、`plan`、`tree`、`sync`、`commit`、`push`、`exec`、`prompt`、`workspace` 及后续 `run`。

## Scope

1. **静态排除语法（对标 `pnpm --filter '!pkg'`）**
   - 位置选择器支持 `!` 前缀排除路径、glob 或 `@group`（如 `!apps/legacy`、`!@docs`、`!.`）。
   - 组合语义：若全为排除项（无正向选择器），默认从全工作区开始排除；否则先对全部正向选择器求并集，再剔除命中排除项的仓库，保持工作区发现顺序与去重。
   - 若某个排除项或正向选择器引用了不存在的 `@group` 或无法解析的 glob，明确报错。
2. **动态具名过滤标志（所有筛选命令共用）**
   - `--since <duration|date>`：按仓库最新提交时间（`git log -1 --format=%ct`）筛选活跃仓库，支持相对时长（`30d`、`2w`、`24h`、`3m` 等）与 ISO 日期（`2026-11-16` / RFC3339）；仅显式传入 `--since` 时通过 `runBounded` 受控并发查询，未传时零额外开销；缺失检出（`Missing`）自动不命中。
   - 状态过滤（全部直接复用 `discover` 结果，零额外 Git 调用）：
     - `--dirty`：存在未暂存、未跟踪、已暂存或冲突改动
     - `--clean`：干净工作树（无改动、无暂存、无冲突、无进行中操作，且非缺失）
     - `--staged`：存在已暂存内容
     - `--behind`（过滤意义；注意与 `sync --behind` 区分或复用一致语义，避免标志名冲突——如使用 `--only-behind` 或在 `filter` 中统一命名并在实施前核对 `sync` 标志）
     - `--ahead`：存在领先提交（`Ahead > 0`）
     - `--branch <pattern>`：按当前分支名精确或 glob 匹配（如 `main`、`feat/*`）
     - `--kind <root|clone|submodule>`：按仓库来源类型过滤
   - 多个动态条件之间取交集（`AND`）。
3. **无匹配行为与 `plan --json` 契约同步**
   - 静态选择器本身完全不匹配任何仓库时，继续保持报错。
   - 静态范围有效但动态过滤命中 0 个仓库时，只读命令（`status`/`tree`/`plan`）及 `exec` 返回退出码 `0`（JSON 输出空数组/0 项，文本给出清晰空匹配提示）。
   - `plan --json` 的 `scope` 与生成的 `cli` 命令同步带出排除项与动态筛选参数，不丢范围。

## Exclusions

- 不实现复杂的包依赖拓扑选择器（如 `pkg...` / `...pkg`）。
- 不在本任务实现 `repos.yaml` `scripts` 与 `agent-repos run`（归子任务 02）。

## Acceptance Criteria

- [x] 支持 `!path`、`!@group`、`!.` 排除语法，可单独使用（从全工作区排除）或与正向路径/`@group` 组合使用。
- [x] 支持 `--since 30d` 和 `--since YYYY-MM-DD` 筛选指定时间窗口内有提交的活跃仓库，并发查询受 `-j`/`--concurrency` 约束且不影响未传 `--since` 时的性能。
- [x] 支持 `--dirty`、`--clean`、`--staged`、`--ahead`、`--branch`、`--kind`（以及与 `sync --behind` 无冲突的落后筛选）多条件组合，复用到 `status`、`plan`、`tree`、`sync`、`commit`、`push`、`exec`。
- [x] `status --since 30d !@docs --json` 与 `exec --since 30d !@docs -- <cmd>` 命中完全一致的仓库集合且顺序稳定；动态筛选 0 命中时给出清晰空结果且退出码为 0。

## Verification

- `go test -race ./...` 通过（41.4s），`go vet ./...` 通过。
- 新增集成测试 `filter_test.go`：`TestExcludeSelectorsAndDynamicFilters`（覆盖全排除 `!./!@docs`、正排组合、`--since 30d` 区分 60 天前与 1 天前提交、过滤后接 `exec`、`--dirty`/`--staged`/`--clean`/`--branch`/`--kind` 组合、0 命中返回空 JSON 数组 `[]` 与零退出码、`plan --json` CLI 映射保留过滤参数，以及非法排除分组/无效日期/冲突标志拦截）。
- 规范：无需新增 — 排除语法与动态筛选标志已记录在 `README.md` / `README.zh-CN.md` 并由 `filter_test.go` 回归约束。
