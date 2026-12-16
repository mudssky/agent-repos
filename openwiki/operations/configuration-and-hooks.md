---
type: operation
title: 配置安全边界与外部 CLI 钩子
description: 说明 repos.yaml 与 repos.local.yaml 信任边界、AST 保留注释改写、外部 Agent CLI 钩子与文本冲突安全处理。
tags: [operations, config, security, agent-cli, conflicts]
verified:
  - by: host-agent/openwiki-okf-0.2
    at: 2026-12-16T06:39:00.000Z
sources:
  - id: openwiki-source-config
    resource: repo://config.go
  - id: openwiki-source-agent
    resource: repo://agent.go
  - id: openwiki-source-conflicts
    resource: repo://conflicts.go
  - id: openwiki-source-local-example
    resource: repo://repos.local.example.yaml
generated: { by: "host-agent", at: "2026-12-16T06:39:00.000Z" }
---

# 配置安全边界与外部 CLI 钩子

`agent-repos` 将「仓库共享配置」与「本机可执行命令/个人偏好」严格物理隔离，避免克隆未知仓库时通过清单执行任意本地程序。

## 信任边界与配置合并（`config.go`）

- **共享清单 `repos.yaml`（可入库）**：`manifest.go` 的 `loadManifest` 仅允许 `agent` 下出现 `commitPrompt`、`resolvePrompt`、`syncPrompt` 三个纯文本提示词字段；任何把可执行命令或模型写进 `repos.yaml` 的尝试都会被直接拒绝。
- **本机配置 `repos.local.yaml`（严禁入库）**：`localConfig(root)` 强制校验该文件必须位于根仓、是普通文件（非符号链接、上限 1 MiB）且**未被 Git 跟踪**（`git ls-files --stage` 必须为空）。`editConfig` 写盘前通过 `ignoreLocalConfig` 将 `/repos.local.yaml` 写入 `.git/info/exclude`，并以临时文件 + `os.Rename` 原子替换；同时基于 `yaml.Node` AST 原地修改节点，保留用户注释。
- **继承优先级（`settings(root)`）**：`repos.local.yaml` > 根仓历史本机 Git 配置 `repos.*` > `repos.yaml` 的 `agent.*` 共享提示词 > 内置默认值（界面偏好取 `preferences[key][0]`，外部命令默认未启用）。
- **支持的键集合（`keys`）**：`model`、`commitCommand`、`resolveCommand`、`commitPrompt`、`resolvePrompt`、`syncPrompt`、`sync.fetchOnStart`、`ui.language`、`ui.style`、`ui.theme`。

## 可选外部 Agent CLI 钩子（`agent.go`）

核心只读与确定性写命令完全不依赖外部模型 CLI。当人类用户在 `menu`、`commit --agent` 或 `auto` 中需要自动草拟提交标题或辅助合并文本冲突时，可通过 `repos.local.yaml` 显式配置外部命令钩子：

- **默认不绑定 `pi`**：`makeAgent` 将空值与 `"manual"` 统一解析为禁用态（`label: "manual"`, `args: nil`）。
- **通用命令数组与预设**：支持任意可信外部 CLI 的 YAML/JSON 参数数组（如 `["claude", "-p"]`、`["codex", "exec", "-"]`），不经 shell 直接执行；同时保留 `"pi"` 可选预设（附加 `--no-tools --no-extensions --no-mcp --no-skills --offline` 等隔离参数）。`config` / `config --json` 展示时隐藏自定义命令参数细节（只显示 `<basename> (custom)`）。
- **提交标题安全校验 `agentConfig.title(r, note)`**：
  - 通过正则 `sensitive` 拦截常见敏感文件（`.env*`、`auth.json`、`repos.local.yaml`、`id_rsa`/`id_ed25519`、`.db`/`.pem`/`.key`/`.p12`/`.pfx`）。
  - 限制暂存差异为非空、有效 UTF-8 且不超过 `maxInput`（120,000 字节）。
  - 调用外部命令前与返回后各执行一次 `r.recheck()`；要求输出为单行无控制字符、长度不超过 200 rune 的标题。

## 文本冲突安全处理（`conflicts.go`）

当 `auto` 或 `menu` 触发 `resolveConflicts(root, repos, note)` 时，必须已显式配置 `resolveCommand`：

- `readConflict` 仅接受普通文件的标准双边文本冲突（存在 stage 2/3、非二进制、非符号链接、非 `.gitmodules`、非 gitlink、非敏感路径、大小不超过 `maxInput`）。
- `conflictEdit.resolve` 仅提取标准 `<<<<<<< / ======= / >>>>>>>` 冲突块数组发给外部命令，要求返回等长 JSON 字符串数组且不含残留冲突标记；模型无法指定文件路径或改动冲突块之外的任意文本。
- `conflictEdit.apply` 写回前复核 `HEAD`、unmerged index stages、原文件内容与权限模式均未变化，用临时文件原子替换后 `git add` 暂存该路径并核实 unmerged 条目已清空，不自动继续 `merge`/`rebase`、提交或推送。

## 相关页面

- [CLI 控制面与受控并发](../architecture/cli-and-control-plane.md)
- [同步交付模型与执行回执](../concepts/delivery-and-sync.md)
- [测试体系与双语本地化](../development/testing-and-i18n.md)
