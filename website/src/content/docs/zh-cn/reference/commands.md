---
title: CLI 命令与短别名
description: agent-repos（短命令 repos）全部常用子命令、短别名与全局参数速查表。
---

`agent-repos` 与短命令 `repos` 完全等价，支持全部子命令与参数。

## 常用命令与短别名

| 命令 | 短别名 | 用途 |
| --- | --- | --- |
| `agent-repos tui` | — | 启动交互式双栏控制塔 TUI |
| `agent-repos menu` | — | 打开交互式快捷操作菜单 |
| `agent-repos status` | `st` | 只读巡检工作区各仓库状态（支持 `--sort priority\|path\|recent`、`--limit`） |
| `agent-repos list` | `ls` | 输出匹配范围内的仓库路径（支持 `--sort path\|recent\|priority`、`--limit`） |
| `agent-repos tree` | — | 以树形层级展示工作区与子仓拓扑 |
| `agent-repos root` | — | 输出当前解析到的工作区根目录 |
| `agent-repos plan` | `p` | 生成确定性只读执行计划 |
| `agent-repos pull` | — | 仅拉取并快进干净的跟踪分支（不推送） |
| `agent-repos sync` | — | 安全双向同步（支持 `--dry-run`、`--skip-blocked`） |
| `agent-repos push` | — | 按先子后父顺序安全推送领先的本地提交 |
| `agent-repos commit` | `ci` | 多仓作用域安全提交助手 |
| `agent-repos auto` | — | 按安全策略执行全自动多仓提交/同步流程 |
| `agent-repos prompt` | — | 生成面向外部编程 Agent 的上下文提示词 |
| `agent-repos search <query>` | — | 并行跨仓代码检索 |
| `agent-repos exec -- <cmd>` | `x` | 在指定仓库集合内并行执行命令 |
| `agent-repos run <script>` | `r` | 执行仓库脚本（`package.json` / 清单自定义） |
| `agent-repos logs` | — | 查看最近 `exec` / `run` 批量执行日志 |
| `agent-repos stats` | — | 查看本地 CLI 操作遥测与 Token 统计（`--web` 打开本地可视化看板） |
| `agent-repos init` | — | 初始化新工作区模板或克隆缺失的非懒加载仓库（默认不递归，支持 `-r` / `--no-recursive`） |
| `agent-repos get [path\|@group ...]` | — | 按清单拉取/检出缺失仓库（默认不递归，支持 `-r` / `--no-recursive`、`--include-lazy`） |
| `agent-repos clone` | — | 多平台规范克隆远程 URL（`--ref` / `--fork`）或按清单路径/`@分组`拉取（默认不递归，支持 `-r` / `--no-recursive`） |
| `agent-repos add <url> [path]` | — | 增量克隆或纳管单个仓库（支持 `-r` / `--no-recursive`） |
| `agent-repos adopt` | — | 扫描并纳管目录中已有 Git 仓库 |
| `agent-repos relocate --from <dir>` | — | 按清单 origin 无损迁入已有外部克隆（支持 `--with-worktrees`、`--leave-symlink`） |
| `agent-repos mv <src> <dst>` | — | 移动或归档仓库，同步清单与 `.gitignore` |
| `agent-repos links` | — | 管理本机运行链接（`list` / `apply` / `doctor`） |
| `agent-repos hooks` | — | 管理 worktree 友好的 Git Hook 与父仓 `hookPolicies` |
| `agent-repos view` | — | 管理多仓联动 Git Worktree 视图 |
| `agent-repos workspace` | — | 导出 VS Code 多根 `.code-workspace` 文件 |
| `agent-repos config` | — | 查看或设置本机/全局偏好配置 |
| `agent-repos catalog` | — | 自动生成 Markdown / JSON 仓库目录文档（支持 `--compact`、`--sort recent`、`--limit`、`--write`） |
| `agent-repos context` | `ctx` | 一次获取子仓主指令文档（`AGENTS.md`/`CLAUDE.md`）与项目级 Skill 索引，支持字符裁剪、`context.byPath` 按仓屏蔽/父仓上下文注入与 `--no-policy` |
| `agent-repos skills` | — | 渐进式发现所选子仓的项目级 Skill（仅解析 frontmatter `name` 与 `description`，软链去重，遵循 `context` 策略，支持 `--compact`、`--limit`、`--no-policy`） |
| `agent-repos doctor` | — | 诊断 Git 环境、清单规范与 `.gitignore` 健康度 |
| `agent-repos skill` | — | 安装或检查内置编程 Agent Skill |
| `agent-repos update` | — | 升级 CLI 并自动刷新已安装的本机全局 Skill（`--no-sync-skill` 可跳过） |

## 常用全局参数

| 参数 | 说明 |
| --- | --- |
| `-C, --directory <path>` | 指定工作区根目录（默认 `.`） |
| `--json` | 输出机器可读的 JSON 结构 |
| `--all` | 包含 `lazy`、`scanExplicit` 延迟仓与 `syncExplicit` 按需同步仓 |
| `--fresh` | 跳过只读扫描缓存，实时检测 Git 状态 |
| `--exact` | 精确匹配传入路径（例如 `--exact . apps/api`） |
| `-j, --concurrency <n>` | 覆盖并发 worker 上限（`1–32`） |
| `--lang <auto\|en\|zh-CN>` | 单次覆盖界面与帮助语言 |
| `--plain` | 关闭 TUI / ANSI 样式，输出纯文本日志 |
