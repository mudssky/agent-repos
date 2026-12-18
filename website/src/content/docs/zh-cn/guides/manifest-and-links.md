---
title: 清单与运行链接
description: 配置 agent-repos.yaml、本机专属 agent-repos.local.yaml、scanExplicit 延迟扫描，以及支持 Git 仓与普通目录（kind dir）的 linkTemplates。
---

`agent-repos.yaml` 描述团队或跨机器共享的工作区拓扑，而 `agent-repos.local.yaml`（加入 `.gitignore`）保存每台机器各自的路径覆盖、并发度与缓存策略。

## `agent-repos.yaml` 示例

```yaml
version: 1

remotes:
  gh:
    url: https://github.com/acme/{name}.git
    badge: ◆GH

groups:
  apps: [apps/beacon-api, apps/prism-web]
  runtime: [live/agent-config/claude-config, live/dot_agents]

repos:
  apps/beacon-api:
    remote: gh
    name: beacon-api
    branch: main
    tags: [app, go]
    desc: 核心 HTTP API 网关

  reference/github/org/framework:
    url: https://github.com/org/framework.git
    lazy: true
    tags: [reference]
    desc: 第三方只读参考仓

linkTemplates:
  live/agent-config/claude-config:
    kind: repo
    default: ~/.claude
    tags: [runtime]
    desc: 本机 Claude Code 运行配置仓

  live/dot_agents:
    kind: dir
    default: ~/.agents
    tags: [runtime]
    desc: 本机共享 Agent Skills 非 Git 目录
```

## 运行链接：`kind: repo` 与 `kind: dir`（v0.12.0+）

通过 `linkTemplates` 可把本机分散在 `$HOME` 下的配置统一软链进工作区：

- **`kind: repo`**（默认值）：目标是一个 Git 仓库（如 `~/.claude`、`~/.codex`），在显式指定 `@runtime` 时参与状态巡检、同步与跨仓搜索。
- **`kind: dir`**：目标是一个普通非 Git 目录（如 `~/.agents`）。
  - 自动跳过所有 Git 写操作与拉取操作（`sync`、`pull`、`fetch`、`commit`、`push`）；
  - 在 `status @runtime`、`links list` 与控制塔 TUI 中标识为 `linked:dir`，并支持右栏目录文件预览；
  - 完整接入 `agent-repos search` 与 TUI `Ctrl+f` Live Grep 跨仓搜代码。

常用管理命令：

```sh
agent-repos links list
agent-repos links apply --dry-run live/dot_agents
agent-repos links apply live/dot_agents
agent-repos links doctor
```

## 本机覆盖文件（`agent-repos.local.yaml`）

将不同机器的差异配置保留在 `agent-repos.local.yaml` 中（不提交入库）：

```yaml
linkOverrides:
  live/agent-config/hermes-config:
    path: /Volumes/Data/agents/hermes

scan:
  concurrency: 4
  cacheTTL: 2m
  explicit:
    - "reference/**"
    - "archive/**"
```

命中 `scan.explicit` 的仓库在默认 `status` 与 `sync` 中会被优雅折叠并跳过，只有在显式传入路径、标签（如 `@reference`）或 `--all` 时才展开扫描。
