---
type: development
title: 测试体系与双语本地化
description: 说明真实临时 Git 仓库集成测试夹具、竞态与并发测试布局，以及基于 go:embed YAML 语言包的双语本地化与完整性门禁。
tags: [development, testing, race, i18n, locales]
verified:
  - by: host-agent/openwiki-okf-0.2
    at: 2026-12-16T08:03:00.000Z
sources:
  - id: openwiki-source-language
    resource: repo://language.go
  - id: openwiki-source-locales-en
    resource: repo://locales/en.yaml
  - id: openwiki-source-locales-zh
    resource: repo://locales/zh-CN.yaml
  - id: openwiki-source-language-test
    resource: repo://language_test.go
  - id: openwiki-source-workspace-test
    resource: repo://workspace_test.go
generated: { by: "host-agent", at: "2026-12-16T08:03:00.000Z" }
---

# 测试体系与双语本地化

项目不 mock Git 命令，全部核心行为均在隔离的临时真实 Git 仓库与本地 bare 远端中执行集成回归，并以 `go test -race ./...` 作为 CI 必过门禁。

## 共享测试夹具与测试矩阵（15 个测试文件）

- `setup(t)`（`workspace_test.go`）：创建 `t.TempDir()`，隔离 `LANG`/`LC_ALL`/`AGENT_REPOS_LANG`/`AGENT_REPOS_CONFIG`，禁用全局和系统 Git 配置并允许 `file` 协议。
- `fakeAgent`（`agent_test.go`）：复用当前测试二进制离线验证外部 Agent CLI 协议与安全拒绝。

| 测试文件 | 覆盖范围 |
| --- | --- |
| `workspace_test.go` / `filter_test.go` | 清单初始化、嵌套子模块、多选择器、`--exact`、`--files`、`!` 排除、`--since` 与状态/分支/来源动态筛选 |
| `actions_test.go` / `report_test.go` | 仅提交暂存、`--snapshot`、`sync --behind`、`push --sync-first`、半途失败回执与 `--expect-state` 防漂移 |
| `plan_test.go` | 混合工作区 `behind` vs `sync` 对比、指针差异预测、CLI 映射与统一写命令 `--dry-run` |
| `concurrency_test.go` / `exec_test.go` / `run_test.go` | `runBounded` 峰值上限与保序、`exec` 并发归拢/超时/`--fail-fast`/截断、`run` 根仓与 `-r` 多态脚本及 `--stream` |
| `completion_test.go` / `doctor_test.go` | `completion` 动态补全、短别名、`list` 路径输出与 `doctor` 非短路多问题体检 |
| `menu_test.go` / `dashboard_test.go` | 无参只读概览、显式 `menu`、本地优先、异步刷新与 `plan --json` 解耦 |
| `config_test.go` / `agent_test.go` / `conflicts_test.go` | 自动寻根、全局配置回退、`repos.local.yaml` 安全边界、默认不绑 `pi` 与文本冲突处理 |
| `language_test.go` / `update_test.go` | 嵌入式语言包完整性门禁、Cobra 全覆盖检测、语言优先级与 Release 校验 |

## 嵌入式 YAML 语言包与完整性门禁（`language.go` + `locales/*.yaml`）

- **配置与代码分离**：全部界面文案、命令与标志帮助、阻塞原因与错误诊断均维护在 `locales/en.yaml` 与 `locales/zh-CN.yaml`，通过 `//go:embed locales/*.yaml` 编译进单二进制（零新增依赖、零外部文件依赖）。
- **语言解析优先级（`commandLanguage`）**：`--lang` > `AGENT_REPOS_LANG` > 工作区 `repos.local.yaml` > 用户级全局配置 `~/.config/agent-repos/config.yaml` > 系统 locale（`zh*` 走 `zh-CN`，其余走 `en`）。
- **自动化门禁（`TestLocaleCompletenessAndCobraCoverage`）**：
  1. 校验 `en.yaml` 与 `zh-CN.yaml` 的 `commands`/`flags`/`reasons`/`messages` key 集合完全一致且无空值；
  2. 校验成对文案的 `fmt` 占位符序列完全一致；
  3. 反射遍历 `command()` 注册的全部可见子命令与非隐藏 flag，防止新增命令/参数漏翻译；
  4. 静态扫描所有非测试 `.go` 文件，断言零残留硬编码 `.text(` 且所有 `l.t`/`l.tf` 引用的 key 真实存在。

## 相关页面

- [代码导航与改动入口](../quickstart.md)
- [CLI 控制面与受控并发](../architecture/cli-and-control-plane.md)
- [配置安全边界与外部 CLI 钩子](../operations/configuration-and-hooks.md)
