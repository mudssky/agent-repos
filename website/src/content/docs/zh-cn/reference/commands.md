---
title: CLI 命令与短别名
description: agent-repos（短命令 repos）全部常用子命令、短别名与全局参数速查表。
---

`agent-repos` 与短命令 `repos` 完全等价，支持全部子命令与参数。

## 常用命令与短别名

| 命令 | 短别名 | 用途 |
| --- | --- | --- |
| `agent-repos tui` | — | 启动交互式双栏控制塔 TUI |
| `agent-repos status` | `st` | 只读巡检工作区各仓库状态 |
| `agent-repos list` | `ls` | 输出匹配范围内的仓库路径 |
| `agent-repos plan` | `p` | 生成确定性只读执行计划 |
| `agent-repos sync` | — | 安全快进同步（支持 `--dry-run`、`--skip-blocked`） |
| `agent-repos search <query>` | — | 并行跨仓代码检索 |
| `agent-repos exec -- <cmd>` | `x` | 在指定仓库集合内并行执行命令 |
| `agent-repos run <script>` | `r` | 执行仓库脚本（`package.json` / 清单自定义） |
| `agent-repos commit` | `ci` | 多仓作用域安全提交助手 |
| `agent-repos clone` | — | 多平台规范克隆（`--ref` / `--fork`） |
| `agent-repos add <url> [path]` | — | 增量克隆或纳管单个仓库 |
| `agent-repos adopt` | — | 扫描并纳管目录中已有 Git 仓库 |
| `agent-repos relocate --from <dir>` | — | 按清单 origin 无损迁入已有外部克隆（支持 `--with-worktrees`、`--leave-symlink`） |
| `agent-repos mv <src> <dst>` | — | 移动或归档仓库，同步清单与 `.gitignore` |
| `agent-repos links` | — | 管理本机运行链接（`list` / `apply` / `doctor`） |
| `agent-repos view` | — | 管理多仓联动 Git Worktree 视图 |
| `agent-repos catalog` | — | 自动生成 Markdown / JSON 仓库目录文档 |
| `agent-repos doctor` | — | 诊断 Git 环境、清单规范与 `.gitignore` 健康度 |
| `agent-repos skill` | — | 安装或检查内置编程 Agent Skill |
| `agent-repos update` | — | 通过 Homebrew 或官方脚本升级 CLI |

## 常用全局参数

| 参数 | 说明 |
| --- | --- |
| `-C, --directory <path>` | 指定工作区根目录（默认 `.`） |
| `--json` | 输出机器可读的 JSON 结构 |
| `--all` | 包含 `lazy` 与 `scanExplicit` 延迟仓库 |
| `--fresh` | 跳过只读扫描缓存，实时检测 Git 状态 |
| `--exact` | 精确匹配传入路径（例如 `--exact . apps/api`） |
| `-j, --concurrency <n>` | 覆盖并发 worker 上限（`1–32`） |
| `--lang <auto\|en\|zh-CN>` | 单次覆盖界面与帮助语言 |
| `--plain` | 关闭 TUI / ANSI 样式，输出纯文本日志 |
