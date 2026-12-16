# 05 Git 扫描与预检的受控并发

## Goal

消除大工作区下 `discover` 本地状态检查和 `sync` 预检 fetch 的串行瓶颈，引入统一的分级默认安全并发上限与 worker pool，在加速多仓操作的同时避免打爆本机资源或远端 Git 服务。

## Scope

1. **统一受控并发池与默认安全上限**
   - 抽象轻量可复用的受控并发执行原语（供本地 Git 检查、远端 fetch 及后续 `exec` 共用），支持 `context.Context` 取消、错误聚合与按输入索引回填结果（保证输出顺序确定）。
   - 分级默认安全上限：
     - 本地 Git 只读检查（`inspect` / `discover`）：`min(runtime.NumCPU(), 6)`（且至少为 `1`）；
     - 远端网络拉取（`refreshContext` / `sync` 预检 `r.plan()`）：默认 `4`。
   - 提供显式 `--concurrency N`（或 `-j`）参数（校验 `>= 1` 并设防误配上限提示或硬保护）覆盖默认并发度；支持 `--concurrency 1` 退回严格串行以便排错。
2. **`discover` 并发检查**
   - 保持递归发现的树形顺序、递归深度限制（16 层 / 1024 仓）、`init` 初始化顺序与 `.gitignore` 写入安全性不变；对只读扫描阶段各仓库的 `inspect()`（`checkOrigin` + `git status` + `git diff --cached` + git-dir 检测）使用受控并发加速。
3. **`syncRepos` 预检并发化**
   - 将 `syncRepos` 预检阶段逐仓 `r.plan()`（远端 `fetch` + `merge-base` 检查）改为受控并发执行，结果按原仓库顺序汇总所有错误与目标 SHA。
   - 实际写操作（`checkout` / `merge --ff-only`）继续严格按“先子后父”串行执行，不引入父子竞态。

## Exclusions

- 不改变 `commit`、`push`、快照更新和 `init` 的父子串行写语义。
- 不在本任务实现跨仓执行任意用户命令（留给子任务 06 `exec`）。

## Acceptance Criteria

- [x] `discover`（只读路径）与 `sync` 预检均通过受控 worker pool 并发执行，默认并发严格受限于分级安全上限（本地 `min(NumCPU, 6)`、远端 `4`）。
- [x] 支持显式指定 `--concurrency N`（含 `--concurrency 1` 串行模式），非法值（`<= 0`）明确报错。
- [x] 无论并发度为 `1` 还是 `N`，`status`、`tree`、`plan` 的仓库排序、`skipped` 列表、指针差异计算与错误汇总均完全一致且稳定。
- [x] `go test -race ./...` 无数据竞争，`sync` 写阶段仍严格遵守“先子后父”。

## Verification

- `go test -race ./...` 通过（33.2s），`go vet ./...` 通过。
- 新增测试 `concurrency_test.go`：`TestRunBoundedRespectsLimitAndOrder`（断言并发峰值不超过设定上限且结果按输入索引有序）、`TestRunBoundedCancellationAndValidation`（断言 `context` 取消及时中止、分级默认上限与非法 `--concurrency` 拒绝）、`TestConcurrentDiscoveryAndSyncMatchesSerial`（6 仓 + 跳过子模块混合工作区验证 `--concurrency 1` 与 `--concurrency 4` 下 `status --json` / `tree -v` / `plan --json` 逐字节一致，并发预检 + 串行先子后父同步通过）。
- 规范：无需新增 — 分级默认安全并发上限与 `-j`/`--concurrency` 行为已记录在 `README.md` / `README.zh-CN.md` 并由 `concurrency_test.go` 回归约束。
