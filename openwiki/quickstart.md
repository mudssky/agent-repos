---
type: navigation
title: 代码导航与改动入口
description: 面向编码 Agent 与开发者的 agent-repos 模块地图、任务路由、核心调用链与验证入口。
tags: [navigation, architecture, cli, go]
verified:
  - by: host-agent/openwiki-okf-0.2
    at: 2026-12-16T06:37:00.000Z
sources:
  - id: openwiki-source-main
    resource: repo://main.go
  - id: openwiki-source-workspace
    resource: repo://workspace.go
  - id: openwiki-source-plan
    resource: repo://plan.go
  - id: openwiki-source-report
    resource: repo://report.go
  - id: openwiki-source-concurrency
    resource: repo://concurrency.go
  - id: openwiki-source-exec
    resource: repo://exec.go
generated: { by: "host-agent", at: "2026-12-16T06:37:00.000Z" }
---

# 代码导航与改动入口

`agent-repos` 是一个单包（`package main`）Go CLI 工具，作为人与编程 Agent 共用的确定性多仓 Git 工作区控制面。本页按「要改什么」路由到具体源文件、测试和对应专题页。

## 先按任务选页

| 要做的改动 | 先读 | 关键落点 |
| --- | --- | --- |
| 新增子命令、调整参数、改默认无参入口或交互菜单 | [CLI 控制面与受控并发](architecture/cli-and-control-plane.md) | `main.go`、`menu.go`、`dashboard.go`、`language.go` |
| 改仓库发现、清单校验、子模块解析或路径/分组选择器 | [仓库发现与多选择器引擎](architecture/discovery-and-selection.md) | `workspace.go`、`manifest.go`、`git.go` |
| 扩展 `plan --json` 结构化预演、指针差异预测或状态指纹 | [只读预演与状态防漂移](concepts/planning-and-drift.md) | `plan.go`、`report.go`、`menu.go` |
| 改 `sync`、`commit`、`push`、快照更新或逐仓执行回执 | [同步交付模型与执行回执](concepts/delivery-and-sync.md) | `sync.go`、`actions.go`、`report.go` |
| 调整 `repos.local.yaml`、`config`、外部 Agent CLI 钩子或文本冲突处理 | [配置安全边界与外部 CLI 钩子](operations/configuration-and-hooks.md) | `config.go`、`agent.go`、`conflicts.go`、`repos.local.example.yaml` |
| 调整并发默认上限、`agent-repos exec`、自更新或发版流程 | [跨仓并发执行与发布更新](operations/exec-and-release.md) | `concurrency.go`、`exec.go`、`update.go`、`scripts/release.sh`、`.github/workflows/release.yml` |
| 补集成测试、排查竞态或更新中英文帮助/诊断文案 | [测试体系与双语本地化](development/testing-and-i18n.md) | `workspace_test.go`、`*_test.go`、`language.go` |

## 源码模块地图（单包 `package main`）

| 文件 | 职责与核心入口 | 对应测试 |
| --- | --- | --- |
| `main.go` | Cobra 根命令与 13 个子命令组装、参数校验、只读默认入口、写命令防漂移与回执分发 | `workspace_test.go`、`menu_test.go` |
| `workspace.go` | `discoverWithConcurrency` 逐层并发只读发现、`visit` 串行初始化、`selectRepos` 多选择器与 `--exact`、`withFiles` | `workspace_test.go` |
| `manifest.go` | `repos.yaml` 严格解析（`KnownFields`）、路径安全检查 `checkPath`、与 `.gitmodules` 合并去重 | `workspace_test.go` |
| `git.go` | 剥离 Ambient `GIT_*` 环境变量执行系统 `git`、`submodules` 解析、`inspect`（`porcelain=v2 -z` + staged/unmerged 检测） | `workspace_test.go`、`conflicts_test.go` |
| `concurrency.go` | 分级默认安全并发上限（本地 / 网络 / `exec`）、`resolveConcurrency`（1–32）、有序受控并发池 `runBounded` | `concurrency_test.go` |
| `plan.go` | `buildPlanDocument` / `buildActionPlan` / `renderPlan`：逐仓只读预演、副作用标记、指针差异预测与等价 CLI 映射 | `plan_test.go` |
| `report.go` | `repoFingerprint` / `workspaceFingerprint` / `verifyExpectedState` 状态防漂移、`executionReport` 渲染与 `reportedError` | `report_test.go` |
| `sync.go` | `blocker` 规则、`planContext` 远端预检、`syncReposWithOptions` / `syncBehindWithOptions`（并发预检 + 串行先子后父快进）、`restorePins`、`refreshWithConcurrency` | `workspace_test.go`、`actions_test.go`、`concurrency_test.go` |
| `actions.go` | `delivery.plan` / `executeWithReport`：仅提交暂存、显式 `--snapshot` 子先父后指针记录、推送、单次执行内 `recheck` 保护 | `actions_test.go`、`report_test.go` |
| `exec.go` | `runExecInRepos`：受控并发跨仓执行、`cleanGitEnv`、`limitedBuffer` 64KiB 截断、`--timeout`/`--fail-fast`、按仓归拢输出 | `exec_test.go` |
| `menu.go` | 推荐动作排序 `options` / `recommend`、只读工作区概览 `overview`、提示词交接 `handoff`、交互入口 `menu` | `menu_test.go` |
| `dashboard.go` | BubbleTea 交互快捷看板（`agent-repos menu`）、异步刷新、帮助/设置页、样式与主题切换 | `dashboard_test.go` |
| `config.go` | `repos.local.yaml` AST 解析与保留注释原子改写、未跟踪/非符号链接安全检查、`.git/info/exclude` 注入、多级配置回退 | `config_test.go` |
| `agent.go` | 可选外部 Agent CLI 钩子（默认 `manual`，支持 `pi` 预设或 JSON 参数数组）、敏感路径过滤与标题生成 | `agent_test.go` |
| `conflicts.go` | 标准双边文本冲突块解析、模型替换校验、原子替换并仅暂存已解冲突路径 | `conflicts_test.go` |
| `language.go` | 语言解析优先级（`--lang` > `AGENT_REPOS_LANG` > `ui.language` > locale）、中英文帮助和诊断映射 | `language_test.go` |
| `update.go` | GitHub Releases 稳定版检查、缓存与 `SHA256SUMS` 校验自更新（保留 `.previous` 备份） | `update_test.go` |

## 四条主调用链

1. **只读检视链**：`main.go` → `discoverWithConcurrency`（`workspace.go` + `manifest.go` + `git.go`）→ `selectRepos` → `withFiles`（若 `--files`）→ `overview` / `display` / `renderPlan`（`menu.go` / `plan.go`）。绝不联网、不改工作树、不调外部命令。
2. **预演到安全写入链**：`plan --json` 生成 `stateFingerprint` / `repoFingerprints` 与逐仓 `plans` → 调用方带 `--expect-state` 调用 `sync`/`commit`/`push` → `verifyExpectedState`（`report.go`）校验未漂移 → `syncReposWithOptions`（`sync.go`）或 `delivery.executeWithReport`（`actions.go`）先子后父执行 → 输出 `executionReport`（失败仍保留已完成项与新 SHA 并返回非零退出码）。
3. **跨仓并发执行链**：`exec [selectors...] -- <cmd>` → `cmd.ArgsLenAtDash()` 分离选择器与命令数组 → `discoverWithConcurrency` + `selectRepos` → `runExecInRepos`（`exec.go` + `concurrency.go`）以保守默认上限并发执行，剥离 `GIT_*`、截断单仓日志并按仓库顺序归拢输出。
4. **人类交互快捷菜单链**：`agent-repos menu` → 非交互或 `--plain` 回退只读预览；交互终端启动 `dashboard`（`dashboard.go`）支持异步刷新、保存 `repos.local.yaml` 偏好，以及按需调用已配置的外部 Agent CLI 辅助（`agent.go` / `conflicts.go`）。

## 常用验证命令

```sh
go test -race ./...
go vet ./...
go mod verify
```
