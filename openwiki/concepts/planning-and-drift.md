---
type: concept
title: 只读预演与状态防漂移
description: 说明 plan --json、统一写命令 --dry-run、指针差异预测、状态指纹计算与 --expect-state 防漂移拦截。
tags: [concepts, plan, dry-run, json, drift-guard]
verified:
  - by: host-agent/openwiki-okf-0.2
    at: 2026-12-16T08:03:00.000Z
sources:
  - id: openwiki-source-plan
    resource: repo://plan.go
  - id: openwiki-source-report
    resource: repo://report.go
  - id: openwiki-source-menu
    resource: repo://menu.go
generated: { by: "host-agent", at: "2026-12-16T08:03:00.000Z" }
---

# 只读预演与状态防漂移

`plan.go` 与 `report.go` 组成只读预演与跨调用防漂移闭环，同时支撑 `agent-repos plan` 和写命令统一的 `--dry-run`。

## `plan --json` 与写命令统一 `--dry-run`（`plan.go`）

- **全工作区/范围计划 `buildPlanDocument`**：保持语言无关与向后兼容（`source`、`recommended`、`actions`、`repositories`、`syncBlockers`、`skipped`），扩展 `sourceNote`、`scope`（含全部动态筛选标志与排除项）、`stateFingerprint`、`repoFingerprints`、`pointerDifferences` 及逐仓明细 `plans`。全量 `sync` 受阻时仍附带 `available: false` 的评估条目便于与 `behind` 对比。
- **统一写命令 `--dry-run`（`renderDryRun`）**：`sync`（含 `--behind`/`--init`/`--locked`）、`commit`（含 `--push`/`--snapshot`/`--sync-first`）与 `push`（含 `--sync-first`）均支持 `--dry-run`（文本与 `--json` 输出 `dryRunDocument`），在 `main.go` 入口于任何 `restorePins`/`init`/`fetch` 之前早返回，严格不联网、不修改仓库。
- **逐仓 `actionPlan`**：复用 `blocker()` 与 `delivery.plan()`，给出先子后父执行顺序、6 维 `sideEffects`、带完整筛选参数的精确 `cli`（或 `cliSupported: false` + `cliGap`），以及区分 `existing` 与 `predicted` 的子模块指针差异（均不隐式暂存）。

## 状态指纹与跨调用防漂移（`report.go`）

- `repoFingerprint(r)` 对单仓元数据及原始暂存索引快照 `r.index` 求 SHA-256（`rfp1:<16hex>`）；`workspaceFingerprint(repos)` 对整个范围求摘要（`fp1:<16hex>`）。
- `verifyExpectedState(repos, expectState)` 在 `sync`/`commit`/`push`/`auto` 任何刷新或写操作之前校验传入的 `fp1:` 或 `<path>=rfp1:`；一旦检测到计划后新增暂存、分支切换或新提交，立即中止并输出含 `drift` 的 `executionReport`。

## 相关页面

- [同步交付模型与执行回执](delivery-and-sync.md)
- [仓库发现与多选择器引擎](../architecture/discovery-and-selection.md)
- [CLI 控制面与受控并发](../architecture/cli-and-control-plane.md)
