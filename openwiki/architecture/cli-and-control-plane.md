---
type: architecture
title: CLI 控制面与受控并发
description: 说明 Cobra 命令路由、只读默认入口、分级安全并发上限、受控并发池与 menu 交互看板边界。
tags: [architecture, cli, concurrency, menu]
verified:
  - by: host-agent/openwiki-okf-0.2
    at: 2026-12-16T06:38:00.000Z
sources:
  - id: openwiki-source-main
    resource: repo://main.go
  - id: openwiki-source-concurrency
    resource: repo://concurrency.go
  - id: openwiki-source-menu
    resource: repo://menu.go
  - id: openwiki-source-dashboard
    resource: repo://dashboard.go
generated: { by: "host-agent", at: "2026-12-16T06:38:00.000Z" }
---

# CLI 控制面与受控并发

`agent-repos` 采用「核心确定性控制面 + 可选人类交互菜单」双层结构。所有入口集中在 `main.go` 的 `command()`，底层并发统一收敛到 `concurrency.go`。

## 命令路由与安全默认入口

`main.go` 的 `main()` 执行 `command().Execute()`；若出错，在 `--json` 模式下会先通过 `isReportedError(err)`（`report.go`）判断是否已向 stdout 写出结构化回执，避免在 stderr 重复输出孤立的 `{"error": ...}`，但进程始终以退出码 `1` 退出。

全局持久标志注册在 `cli.PersistentFlags()`：

- `-C, --directory`：工作区根目录（默认 `.`）。
- `--json`：输出机器可读 JSON（裸 `--json` 与 `status --json` 保持返回 `[]repository` 数组兼容）。
- `-v, --verbose`：展示上游分支与被跳过（`update=none`）的仓库。
- `--plain`：禁用交互菜单及自动检查。
- `--lang`：覆盖语言（`auto` / `zh-CN` / `en`），在 `PersistentPreRunE` 校验。
- `-j, --concurrency`：覆盖并发上限（`1`–`32`；`0` 表示按操作类型自动使用分级默认安全上限）。

核心入口行为分层：

1. **无子命令 `agent-repos`**：始终直接调用 `l.overview(out, w, verbose)` 输出本地只读概览并立即退出；不进入 AltScreen、不发起 `git fetch`、不检查更新，确保 TTY、PTY 与编程 Agent 行为完全一致。
2. **显式交互菜单 `agent-repos menu`**：承载原全屏交互快捷看板（`--style`、`--theme`、`--no-fetch`）。在非交互终端、管道或指定 `--plain` / `--style plain` 时，经 `menu.go` 的 `interactive(cmd)` 检查后回退为只读预览 `l.preview(...)`。
3. **非交互控制面子命令**：`status`、`plan`、`tree`、`init`、`sync`、`commit`、`push`、`exec`、`workspace`、`prompt`、`config`、`auto`、`update`。

## 分级默认安全并发上限与 `runBounded`

为避免多仓操作压垮本机或触发远端 Git 限流，`concurrency.go` 按负载特性定义三档默认安全上限，并设硬上限 `maxExplicitWorkers = 32`：

| 负载类型 | 默认上限函数 | 计算规则 | 使用方 |
| --- | --- | --- | --- |
| 本地 Git 只读扫描 | `defaultLocalConcurrency()` | `max(1, min(runtime.NumCPU(), 6))` | `discoverWithConcurrency`（`workspace.go`） |
| 远端 Git 拉取/预检 | `defaultNetworkConcurrency()` | 固定 `4` | `refreshWithConcurrency`、`syncReposWithOptions`（`sync.go`） |
| 跨仓命令执行 | `defaultExecConcurrency()` | 单核 `1`，多核 `max(2, min(NumCPU/2, 4))` | `runExecInRepos`（`exec.go`） |

`runBounded[T](ctx, count, limit, fn)` 是全项目唯一并发原语：

- `limit <= 1` 或 `count == 1` 时退化为直接串行循环，无 goroutine 开销。
- 并发路径启动 `min(limit, count)` 个 worker，每个任务按原始输入下标写入独立的 `results[idx]` 与 `errs[idx]` 槽位，避免共享切片写竞争并保证输出顺序与串行执行逐字节一致。
- 每次领取任务前检查 `ctx.Err()`，确保超时或 `--fail-fast` 取消后未开始的任务立刻中止。

## 交互快捷菜单边界（`menu.go` / `dashboard.go`）

- `menu.go` 的 `recommend(root, w, includeResolve)` 将「人类交互菜单」与「外部编程 Agent 计划」显式解耦：`menu` 传入 `includeResolve = true`（仅当本地已配置 `resolveCommand` 时展示冲突辅助），而 `plan` 固定传入 `includeResolve = false`。
- `dashboard.go` 基于 BubbleTea 实现键盘导航、异步刷新（`startRefresh` + `Esc` 取消并重扫本地状态）、内联设置页（保存至 `repos.local.yaml`）与更新提示。所有写操作均在退出 AltScreen 恢复终端后再于 `menu.go` 中派发执行。

## 相关页面

- [仓库发现与多选择器引擎](discovery-and-selection.md)
- [只读预演与状态防漂移](../concepts/planning-and-drift.md)
- [跨仓并发执行与发布更新](../operations/exec-and-release.md)
