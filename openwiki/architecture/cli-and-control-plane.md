---
type: architecture
title: CLI 控制面与受控并发
description: 说明 Cobra 命令路由、只读默认入口、短别名与动态补全、分级安全并发上限、受控并发池与 menu 交互看板边界。
tags: [architecture, cli, concurrency, completion, menu]
verified:
  - by: host-agent/openwiki-okf-0.2
    at: 2026-12-16T08:03:00.000Z
sources:
  - id: openwiki-source-main
    resource: repo://main.go
  - id: openwiki-source-concurrency
    resource: repo://concurrency.go
  - id: openwiki-source-completion
    resource: repo://completion.go
  - id: openwiki-source-menu
    resource: repo://menu.go
  - id: openwiki-source-dashboard
    resource: repo://dashboard.go
generated: { by: "host-agent", at: "2026-12-16T08:03:00.000Z" }
---

# CLI 控制面与受控并发

`agent-repos` 采用「核心确定性控制面 + 可选人类交互菜单」双层结构。所有入口集中在 `main.go` 的 `command()`，底层并发统一收敛到 `concurrency.go`。

## 命令路由、短别名与安全默认入口

`main.go` 的 `main()` 执行 `command().Execute()`；若出错，在 `--json` 模式下先通过 `isReportedError(err)`（`report.go`）判断是否已向 stdout 写出结构化回执，避免在 stderr 重复输出孤立的 `{"error": ...}`，但进程始终以退出码 `1` 退出。

全局持久标志注册在 `cli.PersistentFlags()`：`-C`/`--directory`、`--json`、`-v`/`--verbose`、`--plain`、`--lang`、`-j`/`--concurrency`（`1`–`32`；`0` 使用分级默认安全上限）。

核心入口行为分层：

1. **无子命令 `agent-repos`**：始终直接调用 `l.overview(out, w, verbose)` 输出本地只读概览并立即退出；不进入 AltScreen、不发起 `git fetch`、不检查更新。
2. **显式交互菜单 `agent-repos menu`**：承载 BubbleTea 交互快捷看板（`--style`、`--theme`、`--no-fetch`），非交互终端或 `--plain` 回退只读预览。
3. **非交互控制面子命令与短别名**：`status`（`st`）、`list`（`ls`，一行一路径，支持 `--abs`/`--json`）、`plan`（`p`）、`tree`、`init`、`sync`、`commit`（`ci`）、`push`、`exec`（`x`）、`run`（`r`）、`doctor`、`workspace`、`prompt`、`config`、`auto`、`update`、`completion`。

## Shell 动态补全（`completion.go`）

`main.go` 启用 Cobra 默认 `completion` 子命令（`bash`/`zsh`/`fish`/`powershell`）并挂载动态 `ValidArgsFunction`：

- `completeSelectors`：静默通过 `resolveWorkspaceRoot` 找工作区根并扫描仓库路径与 `@group`；当输入以 `!` 开头时自动补全 `!` 前缀排除候选。
- `completeRunArgs`：第一个参数补全 `repos.yaml` 中声明的脚本名（含 `-r` 跨仓脚本与描述），后续参数委托 `completeSelectors`。

## 分级默认安全并发上限与 `runBounded`

`concurrency.go` 按负载特性定义三档默认安全上限（硬上限 `maxExplicitWorkers = 32`）：

| 负载类型 | 默认上限函数 | 计算规则 | 使用方 |
| --- | --- | --- | --- |
| 本地 Git 只读扫描 | `defaultLocalConcurrency()` | `max(1, min(runtime.NumCPU(), 6))` | `discoverWithConcurrency`、`applyDynamicFilter`（`--since`）、`listScriptsInRepos` |
| 远端 Git 拉取/预检 | `defaultNetworkConcurrency()` | 固定 `4` | `refreshWithConcurrency`、`syncReposWithOptions` |
| 跨仓命令执行 | `defaultExecConcurrency()` | 单核 `1`，多核 `max(2, min(NumCPU/2, 4))` | `runExecInRepos`、`runExecTasks` |

`runBounded[T](ctx, count, limit, fn)` 按原始输入下标回填独立槽位，保证输出顺序与串行执行逐字节一致，且在每次领取任务前检查 `ctx.Err()` 以支持及时取消。

## 交互快捷菜单边界（`menu.go` / `dashboard.go`）

- `menu.go` 的 `recommend(root, w, includeResolve)` 将人类交互菜单（`includeResolve = true`）与外部编程 Agent 计划（`includeResolve = false`）显式解耦。
- `menu` 读取界面偏好走 `settings(root)`，自动继承用户级全局配置回退；所有写操作均在退出 AltScreen 恢复终端后再派发执行。

## 相关页面

- [仓库发现与多选择器引擎](discovery-and-selection.md)
- [只读预演与状态防漂移](../concepts/planning-and-drift.md)
- [跨仓并发执行与发布更新](../operations/exec-and-release.md)
