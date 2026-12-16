---
type: concept
title: 同步交付模型与执行回执
description: 解释 sync、commit、push、--snapshot 的先子后父约束、并发预检与逐仓结构化回执。
tags: [concepts, sync, commit, push, snapshot, report]
verified:
  - by: host-agent/openwiki-okf-0.2
    at: 2026-12-16T06:38:00.000Z
sources:
  - id: openwiki-source-sync
    resource: repo://sync.go
  - id: openwiki-source-actions
    resource: repo://actions.go
  - id: openwiki-source-report
    resource: repo://report.go
generated: { by: "host-agent", at: "2026-12-16T06:38:00.000Z" }
---

# 同步交付模型与执行回执

跨多个独立 Git 仓库的写操作天然不具备强原子事务。`sync.go`、`actions.go` 与 `report.go` 通过「全量预检 → 先子后父串行写入 → 逐仓结构化回执」把失败面收窄到最小并保证可准确恢复。

## 同步模型（`sync.go`）

1. **本地阻塞判定 `repository.blocker()`**：缺失检出、未解冲突、进行中 Git 操作、本地未提交或已暂存修改、分离头父仓无法继承分支、非配置分支、非 `origin/<branch>` 同名上游、或已分叉历史均会返回明确的阻塞原因。未配置目标分支的子模块默认固定版本（跳过快进）；已配置分支但处于 detached HEAD 的子模块走 `detachedModule()` 安全恢复检查。
2. **并发预检 + 串行写阶段 `syncReposWithOptions`**：
   - 预检阶段使用 `runBounded(ctx, ..., netLimit)` 并发执行每个待同步仓库的 `planContext(ctx)`（精确 `git fetch origin refs/heads/<branch>:refs/remotes/origin/<branch>` + `merge-base` 确认仅快进且无未发布 detached 提交）。
   - 若任一仓库预检失败，立刻中止，所有失败仓记 `failed`，其余待同步仓记 `not_run`，不移动任何分支。
   - 写阶段严格按仓库数组逆序（**先子后父**）串行执行：合并前再次 `inspect()` 复核，随后 `git merge --ff-only --no-autostash --no-overwrite-ignore <exact-sha>`，直接合并预检时锁定的精确 commit 对象而非可变 ref。
3. **仅快进落后仓 `syncBehindWithOptions`**：`sync --behind` 只对 `r.Behind > 0` 且可跟踪的仓库进入预检与快进，未落后的脏父仓标记为 `skipped` 而不阻塞子仓。
4. **锁定版本恢复 `restorePins`**：`sync --locked` 按父仓 index 中的 gitlink 递归恢复子模块，跳过 manifest clone 与 `update=none`，且拒绝覆盖脏工作树或无引用保护的 detached HEAD。

## 提交、快照与推送模型（`actions.go`）

`delivery` 结构统一承载 `commit`、`push` 与 `auto` 的交付流程：

- **规划 `delivery.plan(repos)`**：逆序（先子后父）遍历所选仓库。默认仅提交各仓已暂存内容（`r.Staged`），绝不自动 `git add`。仅当显式开启 `--snapshot` 时，才把有指针变化或本次新提交的子模块加入其直接父仓的 `links`，并拒绝覆盖父仓中已经手动暂存的子模块指针；同时禁止 `--sync-first` 与 `--snapshot` 组合（要求先同步复核新子版本再记快照）。
- **两阶段执行 `delivery.executeWithReport(repos)`**：
  1. 执行前对全部计划仓做一次 `recheck()`（校验 `Head`、`Branch`、`Upstream`、`index`、无冲突且未落后）。
  2. 若开启 `--sync-first`，先跑 `syncBehindWithOptions`，失败则把后续提交/推送全部记为 `not_run`。
  3. **Commit 阶段（先子后父）**：逐仓复核后，若有 `--snapshot` 则校验子仓 `HEAD` 未变并用 `git update-index --cacheinfo 160000 <head> <rel>` 精确写入子仓指针；随后执行 `git commit -m`，记录新提交 SHA。
  4. **Push 阶段（先子后父）**：逐仓复核后执行 `git push --no-follow-tags --recurse-submodules=check origin <head>:refs/heads/<branch>`。子仓推送失败立刻停止，绝不发布依赖它的父仓。

## 逐仓执行回执（`report.go`）

`executionReport` 为每次 `sync`、`commit`、`push` 记录完整过程：

- 每步一条 `repoResult`：`path`、`operation`（`fast-forward` / `commit` / `snapshot+commit` / `push`）、`status`（`succeeded` / `failed` / `skipped` / `not_run`）、`beforeHead`、`afterHead`、`commit`（新提交 SHA）与 `error`。
- 在组合命令（如 `commit --push`）中，提交与推送分步骤记录，确保“子仓与父仓均提交成功、子仓推送成功、父仓推送被拒”等半失败场景下不丢失任何新 SHA。
- `--json` 模式失败时仍向 stdout 输出完整 `executionReport`（含重扫后的 `repositories` 快照）并通过 `reportedError` 保持进程退出码为 `1`；文本模式则先打印逐仓符号摘要（`✓`/`✗`/`-` 与短 SHA）再返回错误。

## 相关页面

- [只读预演与状态防漂移](planning-and-drift.md)
- [配置安全边界与外部 CLI 钩子](../operations/configuration-and-hooks.md)
- [测试体系与双语本地化](../development/testing-and-i18n.md)
