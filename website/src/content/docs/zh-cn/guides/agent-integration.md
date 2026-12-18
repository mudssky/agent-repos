---
title: 编程 Agent 集成
description: 为 Claude Code、Codex、OpenCode 与自研编程 Agent 提供确定性 JSON 契约与官方内置工作区 Skill。
---

`agent-repos` 从设计之初就面向人与编程 Agent 双用户群体：让 Agent 用结构化 JSON 精确理解多仓边界，绝不误扫无关仓库、绝不卡死在交互提示里。

## 一键安装内置 Agent Skill

将官方工作流 Skill 直接安装到本机 Agent 技能目录（`~/.agents/skills/agent-repos/`）：

```sh
agent-repos skill install
agent-repos skill status
```

可通过 `--lang zh-CN` 或 `--lang en` 选择安装中文或英文版 Skill 规范。

## 确定性 `--json` 契约

所有观察与预演命令均提供零交互、无隐式网络拉取的确定性 JSON 输出：

```sh
# 机器可读的仓库状态数组
agent-repos status --json

# 确定性行动计划（不递归触发外部 CLI 钩子）
agent-repos plan --json

# 安全预演同步，输出 summary、attention[] 与 nextSteps[]
agent-repos sync --skip-blocked --dry-run --json

# 结构化跨仓代码检索结果
agent-repos search "TokenPolicy" --json
```

## 为 Agent 设立的四道安全护栏

1. **默认只读无副作用**：`status`、`list`、`plan`、`search` 与 `menu --plain` 绝不改动工作区，也不触发交互式凭证弹窗。
2. **显式作用域写入**：`sync`、`commit`、`push`、`exec` 与 `mv` 严格作用于声明范围，默认不触碰 `@runtime` 或延迟参考仓。
3. **遇阻结构化上报**：遇到脏工作区、分叉或冲突时，`--skip-blocked --json` 输出 `recommended: "ask_user"`，把决策权清晰交回给人类。
4. **根仓独立可控**：父工作区本身仍是普通 Git 仓库，随时可通过 `--exact .` 独立提交与推送。
