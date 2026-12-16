# 04 逐仓执行回执与跨调用状态防漂移

## Goal

解决跨仓写操作执行到一半失败时“不知道哪些已成功、新提交是什么、重试会不会重复提交”的问题，为 `sync`、`commit`、`push` 提供逐仓结构化回执和跨 `plan -> execute` 的状态防漂移校验。

## Scope

1. **逐仓结构化执行回执**
   - 为 `sync`、`commit`、`push` 建立逐仓执行结果记录：每个仓库明确记录状态（`succeeded` / `failed` / `skipped` / `not_run`）、操作类型、前后 `HEAD`（含新 commit SHA）以及具体错误信息。
   - `--json` 模式下，即使中途某个仓库失败，也要返回包含已完成仓库、失败仓库与未执行仓库的完整结构化结果（不再只返回单个 `{"error": "..."}` 丢掉前半段成功信息）；退出码仍为非零。
   - 文本模式下同步给出简明逐仓执行摘要，便于人快速定位恢复点。
2. **跨 `plan -> execute` 状态指纹校验与重试保护**
   - 在 `plan --json` 中为相关仓库输出轻量状态指纹（涵盖 `HEAD`、分支、暂存区 index 摘要等）。
   - 执行命令支持可选传入计划指纹/预期状态（或在重试前重读状态并对比），若期间出现新增暂存内容、分支切换、HEAD 变化或外部并发修改，立即中止并报告漂移的仓库，防止重复提交或误提交未审查改动。

## Exclusions

- 不尝试把多个独立 Git 仓库包装成“跨仓强原子事务”或自动 `git reset` 回滚已推送提交（明确记录现状交由调用方决策）。
- 不引入本地 SQLite / 持久化任务状态库。

## Acceptance Criteria

- [x] `sync`、`commit`、`push` 在全部成功与中途失败（例如子仓 commit 成功但第二个仓失败，或子仓推送成功但父仓推送被拒）场景下，均逐仓报告 `succeeded` / `failed` / `not_run` 及新 commit SHA。
- [x] `--json` 模式失败时仍保留已成功仓库记录，并返回非零退出码。
- [x] 计划生成后若目标仓库发生新增暂存、分支变化或新提交，带状态指纹校验的执行会准确拦截并说明变化仓库，不产生重复提交或意外提交。

## Verification

- `go test -race ./...` 通过（39.2s），`go vet ./...` 通过。
- 新增集成测试 `report_test.go`：`TestExecutionReportPartialPushFailure`（子仓与父仓均提交成功拿到 SHA、子仓推送成功、父仓推送被拒返回完整 JSON 回执与非零错误）、`TestExecutionReportPartialCommitFailureAndNotRun`（子仓提交成功、父仓 pre-commit 钩子拒绝）、`TestExpectStateDriftGuardAndSafeRetry`（计划后新增暂存被 `--expect-state` 按仓指纹与整组指纹拦截、重跑 `plan` 后安全重试成功、复用旧指纹防重复提交）。
- 规范：无需新增 — 逐仓执行回执结构与 `--expect-state` 防漂移契约已记录在 `README.md` / `README.zh-CN.md` 并由 `report_test.go` 回归约束。
