---
type: development
title: 测试体系与双语本地化
description: 说明真实临时 Git 仓库集成测试夹具、竞态与并发测试布局，以及中英文帮助与错误诊断本地化机制。
tags: [development, testing, race, i18n, localization]
verified:
  - by: host-agent/openwiki-okf-0.2
    at: 2026-12-16T06:39:00.000Z
sources:
  - id: openwiki-source-language
    resource: repo://language.go
  - id: openwiki-source-workspace-test
    resource: repo://workspace_test.go
  - id: openwiki-source-plan-test
    resource: repo://plan_test.go
  - id: openwiki-source-report-test
    resource: repo://report_test.go
  - id: openwiki-source-concurrency-test
    resource: repo://concurrency_test.go
  - id: openwiki-source-exec-test
    resource: repo://exec_test.go
generated: { by: "host-agent", at: "2026-12-16T06:39:00.000Z" }
---

# 测试体系与双语本地化

项目不 mock Git 命令，全部核心行为均在隔离的临时真实 Git 仓库与本地 bare 远端中执行集成回归，并以 `go test -race ./...` 作为 CI 必过门禁。

## 共享测试夹具与测试矩阵

基础夹具位于 `workspace_test.go`、`actions_test.go`、`agent_test.go`、`conflicts_test.go` 和 `report_test.go`：

- `setup(t)`：创建 `t.TempDir()`，隔离 `LANG`/`LC_ALL`/`AGENT_REPOS_LANG`，禁用全局和系统 Git 配置（`GIT_CONFIG_GLOBAL=/dev/null`、`GIT_CONFIG_NOSYSTEM=1`），开启 `GIT_ALLOW_PROTOCOL=file` 允许本地子模块克隆。
- `seed` / `advance` / `stage` / `run` / `runWithErr`：快速构造多仓拓扑、本地提交、暂存文件并执行 `command()` 断言 stdout 与退出错误。
- `fakeAgent(t, root, action, reply)`（`agent_test.go`）：通过复用当前测试二进制（`-test.run=^TestFakeAgent$` + 环境变量）充当外部 Agent CLI 替身，离线验证 stdin 协议、敏感路径拦截、索引并发篡改检测与冲突块替换，无需真实大模型。

| 测试文件 | 覆盖范围 |
| --- | --- |
| `workspace_test.go` | 清单初始化、`@group`、嵌套子模块、`update=none`、路径逃逸拒绝、多选择器、`--exact`、`--files` |
| `actions_test.go` | 仅提交暂存、显式 `--snapshot`、子仓推拒阻断父仓、`sync --behind`、`commit/push --sync-first` |
| `plan_test.go` | 混合嵌套工作区 `behind` vs 受阻 `sync` 对比、先子后父顺序、已有与预计新增指针差异、只读不变性、CLI 映射与无等价 CLI 标记 |
| `report_test.go` | 半途 push 失败、pre-commit 钩子拒绝、`--expect-state` 跨调用防漂移拦截与重读安全重试 |
| `concurrency_test.go` | `runBounded` 并发峰值上限与顺序保证、取消中止、分级默认上限、`--concurrency 1` vs `4` 逐字节一致 |
| `exec_test.go` | 多仓按仓归拢输出、缺失仓跳过、Ambient `GIT_DIR` 隔离、部分失败、单仓 `--timeout`、`--fail-fast`、64KiB 输出截断 |
| `menu_test.go` / `dashboard_test.go` | 无参只读概览、显式 `menu`、本地优先不自动拉远端、`plan --json` 与 `resolve` 解耦、键盘交互与异步刷新 |
| `config_test.go` / `agent_test.go` / `conflicts_test.go` | `repos.local.yaml` 安全边界、默认不绑 `pi`、自定义 CLI 配置、文本冲突与 gitlink 冲突保护 |
| `language_test.go` / `update_test.go` | 中英文帮助与输出语言优先级、JSON 语言无关性、Release 版本比较与校验和验证 |

## 中英文双语本地化（`language.go`）

- **优先级（`commandLanguage`）**：`--lang` > 环境变量 `AGENT_REPOS_LANG` > 工作区 `repos.local.yaml` 中的 `ui.language` > 系统环境变量 `LC_ALL` / `LC_MESSAGES` / `LANG`（`zh*` 前缀走 `zh-CN`，其余走 `en`）。
- **帮助定制（`installHelp`）**：在 `zh-CN` 模式下接管 Cobra 帮助输出，查表 `zhCommands` 与 `zhFlags` 渲染全中文子命令与标志说明；新增子命令或标志时必须同步补充这两张表。
- **机器输出与底层错误不变量**：
  - 所有 `--json` 输出（`status`、`plan`、写命令 `executionReport`、`execReport`）保持语言无关。
  - `diagnostic(err)` 在中文环境下为常见错误附加一行中文引导提示，但**始终保留底层 Git 原始报错**以便排错。
  - 切换 `ui.language` 不会改写或覆盖用户已配置的提示词（`commitPrompt` / `resolvePrompt` / `syncPrompt`）。

## 相关页面

- [代码导航与改动入口](../quickstart.md)
- [CLI 控制面与受控并发](../architecture/cli-and-control-plane.md)
- [跨仓并发执行与发布更新](../operations/exec-and-release.md)
