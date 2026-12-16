# 06 轻量跨仓并发命令执行（exec）

## Goal

复用 `agent-repos` 的多仓发现、精确/分组选仓与受控并发池，提供极简、安全的跨仓并发命令执行能力（`agent-repos exec`），服务人和编程 Agent 在多个相关仓库批量运行测试、检查或只读诊断命令，同时通过保守默认并发上限避免打爆机器。

## Scope

1. **命令形态与选仓复用**
   - 提供 `agent-repos exec [selectors...] -- <command> [args...]`：复用子任务 02 的多路径、精确单仓（含 `.`）、递归目录与 `@group` 选仓规则；跳过缺失检出（`missing`）并在结果中明确标注。
   - 不做 shell 字符串隐式拼接（直接以参数数组执行目标命令，避免注入与跨平台转义坑），支持用户显式传入 `sh -c ...`（如需 shell 特性）。
2. **保守默认安全并发上限与控制参数**
   - 复用子任务 05 的受控并发池，默认并发采用更保守的上限：**`max(2, min(NumCPU/2, 4))`**（兼顾多核单仓命令如 `go test` / `pnpm build` 自身也会吃满多核），支持 `--concurrency N` 显式调整。
   - 支持单仓超时控制（如 `--timeout`，默认合理保护或可配）、可选 `--fail-fast`（首个失败后取消尚未开始的仓库并中止在途上下文）。
   - 隔离环境变量中的 `GIT_DIR` / `GIT_WORK_TREE` 等 Ambient Git 变量（与 `git.go` 一致），确保各仓在正确工作目录执行。
3. **输出归拢与结构化 JSON 回执**
   - 文本模式按仓库归拢缓冲日志（加仓库路径标题，避免并发 stdout/stderr 交错打乱），汇总成功/失败/跳过计数与耗时。
   - `--json` 模式输出逐仓结构化结果：仓库路径、状态（`succeeded` / `failed` / `skipped` / `canceled` / `timed_out`）、退出码、耗时以及有上限保护的 stdout/stderr 摘录，便于编程 Agent 直接消费。
   - 任一目标仓库命令失败时，`agent-repos exec` 返回非零退出码。

## Exclusions

- **明确不做 Turborepo 式重构建能力**：不做包依赖图（`^build`）、输入文件哈希、本地或远程构建缓存。
- 暂不在 `repos.yaml` 中新增复杂任务编排 DSL（若未来确有高频命名命令需求，另行评估极简静态声明）。
- 不自动修改 Git 暂存区、分支或提交。

## Acceptance Criteria

- [x] `agent-repos exec [selectors...] -- <cmd> [args...]` 可在精确选中的多仓中并发执行命令，跳过缺失仓库并明确标注。
- [x] 默认并发上限保守受控（不超过 `max(2, min(NumCPU/2, 4))`），且支持 `--concurrency N`、`--timeout` 与 `--fail-fast`。
- [x] 并发执行时不同仓库的文本输出按仓归拢、不互相穿插乱序；`--json` 准确返回逐仓退出码、状态、耗时与截断后的输出。
- [x] 任一仓库失败时返回非零退出码，同时保留其余仓库的执行结果（未开 `--fail-fast` 时）。

## Verification

- `go test -race ./...` 通过（37.6s），`go vet ./...` 通过，Linux/macOS/Windows 交叉编译通过。
- 新增集成测试 `exec_test.go`：`TestExecMultiRepoGroupedOutputAndMissingSkip`（多仓按仓归拢输出顺序、缺失仓跳过标注、Ambient `GIT_DIR` 隔离、`--exact` 选仓、保守默认并发度与缺少 `--` 报错）、`TestExecPartialFailureTimeoutAndFailFast`（部分失败非零返回与完整 JSON 回执、单仓 `--timeout` 标记 `timed_out`、`--fail-fast` 取消剩余仓）、`TestExecOutputTruncationAndSafeLimit`（输出 64KiB 上限截断保护与默认并发上限校验）。
- 规范：无需新增 — `agent-repos exec` 行为边界、安全默认并发上限和输出格式已记录在 `README.md` / `README.zh-CN.md` 并由 `exec_test.go` 回归约束。
