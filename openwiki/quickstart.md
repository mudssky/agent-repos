---
type: navigation
title: 代码导航与改动入口
description: 面向编码 Agent 与开发者的 agent-repos 模块地图、任务路由、核心调用链与验证入口。
tags: [navigation, architecture, cli, go]
verified:
  - by: host-agent/openwiki-okf-0.2
    at: 2026-12-16T08:03:00.000Z
sources:
  - id: openwiki-source-main
    resource: repo://main.go
  - id: openwiki-source-workspace
    resource: repo://workspace.go
  - id: openwiki-source-filter
    resource: repo://filter.go
  - id: openwiki-source-run
    resource: repo://run.go
  - id: openwiki-source-doctor
    resource: repo://doctor.go
  - id: openwiki-source-language
    resource: repo://language.go
generated: { by: "host-agent", at: "2026-12-16T08:03:00.000Z" }
---

# 代码导航与改动入口

`agent-repos` 是一个单包（`package main`）Go CLI 工具，作为人与编程 Agent 共用的确定性多仓 Git 工作区控制面。本页按「要改什么」路由到具体源文件、测试和对应专题页。

## 先按任务选页

| 要做的改动 | 先读 | 关键落点 |
| --- | --- | --- |
| 新增子命令、短别名、Shell 补全、默认入口或交互菜单 | [CLI 控制面与受控并发](architecture/cli-and-control-plane.md) | `main.go`、`completion.go`、`menu.go`、`dashboard.go`、`concurrency.go` |
| 改自动寻根、仓库发现、清单/`scripts` 校验或动态筛选器 | [仓库发现与多选择器引擎](architecture/discovery-and-selection.md) | `workspace.go`、`manifest.go`、`filter.go`、`git.go` |
| 扩展 `plan --json`、写命令 `--dry-run` 或 `--expect-state` 防漂移 | [只读预演与状态防漂移](concepts/planning-and-drift.md) | `plan.go`、`report.go`、`menu.go` |
| 改 `sync`、`commit`、`push`、快照更新或逐仓执行回执 | [同步交付模型与执行回执](concepts/delivery-and-sync.md) | `sync.go`、`actions.go`、`report.go` |
| 调整本机/用户级全局配置、外部 Agent CLI 钩子、冲突处理或 `doctor` 体检 | [配置安全边界与外部 CLI 钩子](operations/configuration-and-hooks.md) | `config.go`、`agent.go`、`conflicts.go`、`doctor.go`、`repos.local.example.yaml` |
| 调整 `exec`、`run` 命名脚本、`--stream` 流式输出、自更新或发版链 | [跨仓并发执行与发布更新](operations/exec-and-release.md) | `exec.go`、`run.go`、`update.go`、`scripts/release.sh`、`.github/workflows/release.yml` |
| 补集成测试、更新嵌入式 YAML 语言包或检查翻译完整性门禁 | [测试体系与双语本地化](development/testing-and-i18n.md) | `language.go`、`locales/*.yaml`、`language_test.go`、`*_test.go` |

## 源码模块地图（单包 `package main`，21 个主文件）

| 文件 | 职责与核心入口 | 对应测试 |
| --- | --- | --- |
| `main.go` | Cobra 根命令与全部子命令/短别名组装、`list`、统一 `--dry-run`、防漂移与回执分发 | `workspace_test.go`、`menu_test.go` |
| `workspace.go` | `resolveWorkspaceRoot` 子目录自动寻根、`discoverWithConcurrency` 逐层并发发现、`visit` 串行初始化、`withFiles` | `workspace_test.go`、`config_test.go` |
| `filter.go` | `selectReposWithExcludes`（`!` 排除）与 `applyDynamicFilter`（`--since`/`--dirty`/`--clean`/`--staged`/`--behind`/`--ahead`/`--branch`/`--kind`） | `filter_test.go` |
| `manifest.go` | `repos.yaml` 严格解析（`KnownFields`、`scripts` 字符串/数组/对象三形态）、路径校验 `checkPath`、与 `.gitmodules` 合并 | `workspace_test.go`、`run_test.go` |
| `git.go` | 剥离 Ambient `GIT_*` 环境变量执行系统 `git`、`submodules` 解析、`inspect`（`porcelain=v2 -z` + staged/unmerged 检测） | `workspace_test.go`、`conflicts_test.go` |
| `concurrency.go` | 分级默认安全并发上限（本地 / 网络 / `exec`）、`resolveConcurrency`（1–32）、有序受控并发池 `runBounded` | `concurrency_test.go` |
| `plan.go` | `buildPlanDocument` / `buildActionPlan` / `renderPlan` / `renderDryRun`：逐仓预演、副作用标记、指针差异预测与 CLI 映射 | `plan_test.go` |
| `report.go` | `repoFingerprint` / `workspaceFingerprint` / `verifyExpectedState` 状态防漂移、`executionReport` 渲染与 `reportedError` | `report_test.go` |
| `sync.go` | `blocker`、`planContext`、`syncReposWithOptions` / `syncBehindWithOptions`（并发预检 + 串行先子后父快进）、`restorePins`、`refreshWithConcurrency` | `workspace_test.go`、`actions_test.go`、`concurrency_test.go` |
| `actions.go` | `delivery.plan` / `executeWithReport`：仅提交暂存、显式 `--snapshot` 子先父后指针记录、推送、单次执行内 `recheck` 保护 | `actions_test.go`、`report_test.go` |
| `exec.go` | `runExecInRepos` / `runExecTasks`：受控并发执行、`cleanGitEnv`、`limitedBuffer` 64KiB 截断、`prefixLineWriter`（`--stream`） | `exec_test.go`、`run_test.go` |
| `run.go` | `executeRunCommand`：`repos.yaml` 脚本列举、默认根仓单次运行、`-r` 跨仓多态并发与 `--dry-run` 预演 | `run_test.go` |
| `completion.go` | Cobra 动态补全（`completeSelectors` 补全路径/`@group`/`!` 排除，`completeRunArgs` 补全脚本名） | `completion_test.go` |
| `doctor.go` | `runDoctor`：非短路只读体检（Git 环境、清单/子模块、`.gitignore` 锚定规则、分支健康度与配置/外部 CLI） | `doctor_test.go` |
| `menu.go` | 推荐动作排序 `options` / `recommend`、只读概览 `overview`、提示词交接 `handoff`、交互入口 `menu` | `menu_test.go` |
| `dashboard.go` | BubbleTea 交互快捷看板（`agent-repos menu`）、异步刷新、帮助/设置页、样式与主题切换 | `dashboard_test.go` |
| `config.go` | `repos.local.yaml` 与用户级全局配置 `~/.config/agent-repos/config.yaml` AST 解析与保留注释原子改写、多级回退 | `config_test.go` |
| `agent.go` | 可选外部 Agent CLI 钩子（默认 `manual`，支持 `pi` 预设或 JSON 参数数组）、`config --global` 管理与标题生成 | `agent_test.go` |
| `conflicts.go` | 标准双边文本冲突块解析、模型替换校验、原子替换并仅暂存已解冲突路径 | `conflicts_test.go` |
| `language.go` + `locales/*.yaml` | `//go:embed locales/*.yaml` 语言包加载、`l.t`/`l.tf` 查表、中英文帮助与错误诊断 | `language_test.go` |
| `update.go` | GitHub Releases 稳定版检查、缓存与 `SHA256SUMS` 校验自更新（保留 `.previous` 备份） | `update_test.go` |

## 常用验证命令

```sh
go test -race ./...
go vet ./...
go mod verify
```
