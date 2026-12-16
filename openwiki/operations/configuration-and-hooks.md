---
type: operation
title: 配置安全边界与外部 CLI 钩子
description: 说明 repos.yaml、repos.local.yaml 与用户级全局配置的分层优先级、外部 Agent CLI 钩子、冲突处理与 doctor 只读体检。
tags: [operations, config, security, agent-cli, doctor]
verified:
  - by: host-agent/openwiki-okf-0.2
    at: 2026-12-16T08:03:00.000Z
sources:
  - id: openwiki-source-config
    resource: repo://config.go
  - id: openwiki-source-agent
    resource: repo://agent.go
  - id: openwiki-source-conflicts
    resource: repo://conflicts.go
  - id: openwiki-source-doctor
    resource: repo://doctor.go
generated: { by: "host-agent", at: "2026-12-16T08:03:00.000Z" }
---

# 配置安全边界与外部 CLI 钩子

`agent-repos` 将「仓库共享清单」与「本机/用户级个人配置」严格隔离，并提供只读体检命令 `doctor` 一次性验证全部配置与工作区健康状态。

## 多层配置与信任边界（`config.go`）

- **共享清单 `repos.yaml`（可入库）**：`agent` 仅允许 `commitPrompt`/`resolvePrompt`/`syncPrompt`；`scripts` 仅由显式 `agent-repos run` 触发，绝不隐式执行。
- **工作区本机配置 `repos.local.yaml`（严禁入库）**：`readConfigFile` 校验普通文件、<= 1 MiB、非符号链接且未被 Git 跟踪；`editConfig` 自动写入 `.git/info/exclude` 并基于 `yaml.Node` AST 保留注释原子改写。
- **用户级全局配置（`config --global`）**：路径按 `AGENT_REPOS_CONFIG` > `$XDG_CONFIG_HOME/agent-repos/config.yaml` > `os.UserConfigDir()/agent-repos/config.yaml` 解析，允许在非 Git 目录下直接通过 `agent-repos config --global init|set|unset` 管理。
- **合并优先级（`settings(root)`）**：`CLI 标志` > `环境变量` > `repos.local.yaml` > `历史本机 git config repos.*` > `用户级全局配置` > `repos.yaml 共享提示词` > `内置默认`。

## 可选外部 Agent CLI 钩子与文本冲突处理（`agent.go` / `conflicts.go`）

- **默认不绑 `pi`**：`commitCommand` / `resolveCommand` 未配置时默认为 `manual`（禁用）；显式配置可设为 `"pi"` 预设或任意可信 CLI 参数数组（如 `["claude", "-p"]`、`["codex", "exec", "-"]`）。
- **提交标题与冲突块安全校验**：`agentConfig.title` 拦截常见敏感文件、超限/非 UTF-8 差异与并发索引变化；`conflicts.go` 仅提取标准双边文本冲突块并在写回前复核 `HEAD`、unmerged stages 与原文件未变，原子替换后仅暂存该路径，不自动继续合并或推送。

## 工作区与环境只读体检（`doctor.go`）

`runDoctor(ctx, root, localLimit)` 执行非短路只读检查（支持文本与 `--json` 输出 `doctorReport`）：

1. 系统 `git --version` 与工作区根 `checkout(root)`；
2. 用户级全局配置与工作区 `repos.local.yaml` 的合法性与未跟踪状态；
3. 已配置 `commitCommand`/`resolveCommand` 的可执行文件是否在 `PATH` 中存在（`exec.LookPath`）；
4. 工作区发现、`repos.yaml` 中独立 clone 在直接父仓 `.gitignore` 是否存在锚定规则 `/<rel>/`（`hasAnchoredIgnoreLine`），以及各仓库的缺失、冲突、进行中操作、分叉、游离 HEAD、上游缺失与分支偏离。

存在 `error` 级项时返回非零退出码（`--json` 走 `reportedError`），仅 `ok`/`warn` 返回 `0`。

## 相关页面

- [CLI 控制面与受控并发](../architecture/cli-and-control-plane.md)
- [同步交付模型与执行回执](../concepts/delivery-and-sync.md)
- [测试体系与双语本地化](../development/testing-and-i18n.md)
