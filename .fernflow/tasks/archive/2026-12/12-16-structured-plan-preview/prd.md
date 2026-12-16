# 03 逐仓只读预演（plan --json 结构化明细）

## Goal

让人类看只读预览、编程 Agent 读 `plan --json` 时，都能在执行前一眼看清每个候选动作会动哪些仓库、按什么顺序动、为什么跳过或受阻、有哪些副作用，以及对应的精确 CLI 命令。

## Scope

1. **结构化动作计划（向后兼容扩展）**
   - 保留 `plan --json` 现有顶层字段（`source`、`recommended`、`actions`、`repositories`、`syncBlockers`、`skipped`）不变。
   - 新增结构化字段（如 `plans` / `actionPlans`），为每个候选动作列出：
     - 目标仓库列表与执行顺序（明确体现“先子后父”及顺序原因）；
     - 逐仓预计影响、跳过原因（如 `update=none`、固定版本、不落后）与受阻原因；
     - 副作用标记：是否联网（`network`）、是否修改工作树/引用（`writesWorktree` / `writesRefs`）、是否调用外部命令（`invokesCommand`）、是否更新子模块指针（`updatesSnapshots`）、是否推送（`pushes`）；
     - 对应的可执行 CLI 命令（带出当前选择范围），对确无等价 CLI 的动作显式标注，防止 Agent 把菜单 ID 当命令或扩大选择范围。
2. **指针差异预测与来源标注**
   - 明确标注本地跟踪记录来源（`source: "local"`，不保证远端仍可快进），全过程只读、不联网、不调用模型、不改动仓库。
   - 区分“已有子模块指针差异”与“子仓快进后预计新产生的指针差异”，均单独标出、不隐式暂存。
3. **文本只读预览同步**
   - `agent-repos plan`（非 JSON 文本输出）同步清晰展示推荐动作的目标仓库、顺序、受阻/跳过原因，与 JSON 信息保持一致。

## Exclusions

- 不在本任务改动实际写命令的执行回执格式（留给子任务 04）。
- 预演阶段不发起任何网络 `fetch`。

## Acceptance Criteria

- [x] 在临时混合工作区（模拟 18 仓形态：父仓本地改动、两个嵌套子仓落后且已有/将产生指针差异、两路径跳过）中，只读比较“同步全部”与“仅快进落后仓库”的计划。
- [x] 人看文本输出、Agent 读 `plan --json`，都能准确指出哪两个子仓会移动、为何子仓优先、父仓为何受阻、哪些路径被跳过。
- [x] 预演明确标注本地数据来源，不联网、不调用外部命令、不修改工作树/暂存区/引用。
- [x] 已有指针差异与快进后预计新增指针差异均单独展示、不隐式暂存；未授权不提交或推送。
- [x] 每个动作均给出精确等价 CLI 命令或明确标记无等价 CLI；既有 `plan --json` 字段保持兼容。

## Verification

- `go test -race ./...` 通过（29.4s），`go vet ./...` 通过。
- 新增集成测试 `plan_test.go`：`TestStructuredPlanMixedWorkspaceComparison`（验证嵌套子模块混合工作区中 `behind` 与受阻 `sync` 的只读对比、先子后父目标顺序、已有 vs 预计新增指针差异、`update=none` 跳过项、语言无关 JSON、中文文本预览和只读不变性）和 `TestPlanCLIMappingWithScopeAndUnsupportedAction`（验证带 `--exact .` 的精确 CLI 映射以及无等价 CLI 动作显式标记）。
- 规范：无需新增 — 结构化 `plan --json` 字段与行为约束已维护在 `README.md` / `README.zh-CN.md` 并由 `plan_test.go` 回归约束。
