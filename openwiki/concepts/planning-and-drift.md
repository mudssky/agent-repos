---
type: concept
title: 只读预演与状态防漂移
description: 说明 plan --json 结构化动作计划、指针差异预测、状态指纹计算与 --expect-state 防漂移拦截。
tags: [concepts, plan, json, drift-guard, fingerprint]
verified:
  - by: host-agent/openwiki-okf-0.2
    at: 2026-12-16T06:38:00.000Z
sources:
  - id: openwiki-source-plan
    resource: repo://plan.go
  - id: openwiki-source-report
    resource: repo://report.go
  - id: openwiki-source-menu
    resource: repo://menu.go
generated: { by: "host-agent", at: "2026-12-16T06:38:00.000Z" }
---

# 只读预演与状态防漂移

为了让人和编程 Agent 在执行任何写操作前看清精确影响范围、并防止「计划生成后、执行前」仓库状态发生变化，`plan.go` 与 `report.go` 组成了只读预演与跨调用防漂移闭环。

## `plan --json` 结构化契约（`plan.go`）

`buildPlanDocument(w, choices, scope)` 产出的 `planDocument` 严格保持语言无关（`--lang zh-CN` 与 `--lang en` 的 JSON 逐字节相同），向后兼容既有顶层字段并补充逐仓明细：

- **兼容字段**：`source`（固定 `"local"`）、`recommended`、`actions`、`repositories`、`syncBlockers`、`skipped`（仅全工作区）。
- **新增顶层字段**：
  - `sourceNote`：明确标注基于本地跟踪记录，不保证远端仍可快进。
  - `scope`：`selectors`、`exact`、`wholeWorkspace`。
  - `stateFingerprint` 与 `repoFingerprints`：供写命令 `--expect-state` 校验的状态指纹。
  - `pointerDifferences`：工作区已有子模块指针差异。
  - `plans`：`[]actionPlan`，逐个候选动作的详细只读预演。

当全量 `sync` 因脏改动或分叉受阻而未进入可执行 `actions` 时，`buildPlanDocument` 仍会在 `plans` 中附带 `action: "sync"` 且 `available: false` 的评估条目，使调用方能直接只读对比「同步全部（`sync`）」与「仅快进落后仓库（`behind`）」。

## 逐仓 `actionPlan` 字段语义

`buildActionPlan` 复用 `sync.go` 的 `blocker()` 与 `actions.go` 的 `delivery.plan()`，确保预演判断与真实执行一致：

- **执行顺序**：写操作统一标注 `order: "children-first"` 及 `orderReason`，`targets` 按实际执行序号 `order: 1, 2, ...` 排列并附带目标仓库的 `fingerprint`。
- **副作用标记（`sideEffects`）**：6 个布尔维度——`network`、`writesWorktree`、`writesRefs`、`invokesCommand`、`updatesSnapshots`、`pushes`。
- **等价 CLI 映射**：`cliSupported: true` 时输出完整参数数组 `cli`（自动携带当前 `scope` 的 `--exact` 与选择器）；对无直接等价 CLI 的交互动作（如 `resolve`），显式标记 `cliSupported: false` 并填充 `cliGap`。
- **指针差异预测（`pointerDifferences`）**：
  - `existing`：当前 `r.PointerChanged == true` 的子模块路径。
  - `predicted`：当前 `!r.PointerChanged`、但本次快进目标包含该子模块（快进后预计在父仓新产生快照差异）的路径。
  - 两者均单独展示，从不隐式暂存。

文本模式 `renderPlan`（非 JSON）与 `menu --plain` 共享同一套 `planDocument`，将 CLI 映射、影响摘要、先子后父目标链、受阻原因与预计新增快照差异直接输出给终端读者。

## 状态指纹与跨调用防漂移（`report.go`）

`actions.go` 的 `recheck()` 只能防护单次命令执行期间的并发修改，无法防护 `plan` 与后续 `commit`/`sync`/`push` 之间的跨调用漂移。为此 `report.go` 引入轻量无状态指纹：

- **单仓指纹 `repoFingerprint(r)`**：对 `Path`、`Kind`、`Missing`、`Branch`、`Head`、`Upstream`、`Ahead`、`Behind`、`Operation`、`Conflicts`、`PointerChanged` 以及原始暂存索引快照 `r.index` 求 SHA-256，截断为 `rfp1:<16hex>`。
- **范围指纹 `workspaceFingerprint(repos)`**：按选中仓库顺序拼接 `path=rfp1:...` 求 SHA-256，截断为 `fp1:<16hex>`。
- **执行前校验 `verifyExpectedState(repos, expectState)`**：在 `main.go` 中位于 `refresh` 和任何写操作之前触发，支持 `--expect-state` 传入整组 `fp1:<hash>` 或单个/多个 `<path>=rfp1:<hash>`。一旦检测到新增暂存、切换分支、新提交或范围不匹配，立即中止并输出带 `drift` 明细的 `executionReport`，所有仓库均不执行写入。

## 相关页面

- [同步交付模型与执行回执](delivery-and-sync.md)
- [仓库发现与多选择器引擎](../architecture/discovery-and-selection.md)
- [CLI 控制面与受控并发](../architecture/cli-and-control-plane.md)
