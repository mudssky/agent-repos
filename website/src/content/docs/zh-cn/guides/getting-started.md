---
title: 快速开始
description: 一分钟安装 agent-repos（附带短命令 repos），快速巡检或初始化你的多仓 Git 工作区。
---

`agent-repos` 是一个单一二进制的 Go CLI 与 TUI 工具，用于管理多仓 Git 工作区——无论是传统 Git Submodule、独立嵌套克隆、只读第三方参考仓，还是本机 AI Agent 配置目录，都能在同一套视图下安全管理。

## 为什么在 Agent 时代需要多仓工作区架构？

在编程 Agent 时代，日常开发上下文早已不止单个仓库：业务应用、公共库、第三方只读参考源码、个人 Fork，以及本机 AI Agent 运行配置仓（`~/.claude`、`~/.codex`）与共享技能目录（`~/.agents`）本质上同属一个工作台。

与其把仓库散落在硬盘各处，或硬揉进巨型 Monorepo，`agent-repos` 提倡 **「一个普通 Git 根仓，一览全局」** 的推荐布局：

```text
my-workspace/                  # 普通 Git 根仓（清单、根级 AGENTS.md 与工作区 Hooks）
├── AGENTS.md                  # 统一的父仓 Agent 规范、共享 Skills 与 Hooks 配置
├── agent-repos.yaml           # 跨机共享的声明式清单（随 Git 同步）
├── agent-repos.local.yaml     # 本机专属覆盖（.gitignore 忽略，如外接盘路径特例）
├── apps/ & libs/              # 活跃开源/闭源独立克隆（无 Submodule 性能负担）
├── reference/github/*/*       # 供 Agent 查阅的第三方只读参考源码（lazy · clone --ref）
├── forks/ & archive/          # 个人 Fork（clone --fork）与默认折叠的归档仓库
└── live/                      # 通过 linkTemplates 挂载的本机运行目录（@runtime）
    ├── agent-config/*         #   kind: repo → ~/.claude、~/.codex、~/.config/opencode
    └── dot_agents/            #   kind: dir  → ~/.agents（非 Git 共享 Skills / 提示词）
```

这套架构的核心红利：
- **父仓统一 Agent 配置、Skill 与 Hook**：在根仓维护一份工作区级规约、Skills 与 Hooks，所有编程 Agent 会话天然共享上下文。
- **开源仓、闭源私仓与 Fork 统一治理**：公开项目、私有仓库、个人 Fork 与只读参考仓同台编排，各自保持独立 Git 边界。
- **彻底告别 Git Submodule 性能与指针泥潭**：独立克隆配合分层并发与扫描缓存，没有递归 submodule 卡顿与父仓指针噪音，跨仓并行操作与多仓 Worktree 视图更加流畅。

## 安装

所有官方安装方式都会同时提供 **`agent-repos`** 与短命令 **`repos`**：

```sh
# Homebrew（macOS / Linux）
brew install mudssky/tap/agent-repos

# macOS / Linux 一键 SHA-256 校验安装脚本
curl -fsSL https://raw.githubusercontent.com/mudssky/agent-repos/main/scripts/install.sh | sh

# Windows PowerShell 一键校验脚本（附带 repos.cmd 短命令）
irm https://raw.githubusercontent.com/mudssky/agent-repos/main/scripts/install.ps1 | iex

# Scoop（Windows）
scoop bucket add mudssky https://github.com/mudssky/scoop-bucket
scoop install mudssky/agent-repos
```

你也可以直接从 [GitHub Releases](https://github.com/mudssky/agent-repos/releases/latest) 下载预编译二进制，或在源码目录运行 `go build .`。

## 上手 60 秒

如果工作区只使用 Git Submodule，无需新建任何清单即可直接运行：

```sh
# 1. 只读查看全工作区状态
repos status

# 2. 启动 Neovim 风格双栏控制塔 TUI
repos tui

# 3. 落盘前先只读预演安全同步
repos sync --skip-blocked --dry-run
```

## 初始化或纳管已有仓库

如果你在根仓下管理多个独立嵌套的 Git 克隆，可以初始化 `agent-repos.yaml`：

```sh
# 在当前目录生成工作区清单模板
agent-repos init --template workspace

# 或扫描目录里已有的本地 Git 仓库（先预演再纳管）
agent-repos adopt --dry-run
agent-repos adopt
```

## 增量添加或快捷克隆

```sh
# 克隆仓库到指定路径并自动登记到 agent-repos.yaml
agent-repos add github.com/acme/beacon-api apps/beacon-api --tag app,go --desc "核心 API 网关"

# 将第三方只读参考仓规范克隆到 reference/<host>/<owner>/<repo>
agent-repos clone --ref https://github.com/org/framework

# 将个人 Fork 克隆到 forks/<host>/<owner>/<repo>
agent-repos clone --fork https://github.com/you/framework
```

## 界面语言与 Shell 自动补全

```sh
# 单次指定语言（auto | en | zh-CN）
agent-repos --lang zh-CN tui

# 持久化工作区默认语言
agent-repos config set ui.language zh-CN

# 安装动态 Shell 补全（bash | zsh | fish | powershell）
agent-repos completion zsh > ~/.zsh/completions/_agent-repos
```
