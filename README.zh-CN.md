# agent-repos 中文指南

[English](README.md) | **简体中文** · [官网与文档](https://mudssky.github.io/agent-repos/zh-cn/) · [在线演示](https://mudssky.github.io/agent-repos/zh-cn/#video-tour) · [适用场景与 FAQ](https://mudssky.github.io/agent-repos/zh-cn/#faq)

AI 时代，手里很容易攒出几十个仓库，日常高频推进的不过 3–5 个，而深度思考一次只容得下眼前这一个。`agent-repos` 是面向开发者与编程 Agent 的多仓 Git 确定性控制面与 Neovim 风格多仓控制塔 TUI：把其余长尾安静收在后台，让你专心做手头这一件事，抬头时又能一眼看清跨仓状态与任务范围、跨仓流式搜代码、只读预演影响，再按显式范围安全同步、提交与推送。根仓仍然可以单独开发和提交；只使用子模块的项目可直接运行，无需新增仓库清单。

![agent-repos 多仓控制塔 TUI 演示](docs/assets/tui-demo-zh.gif)

> **中英双语产品介绍片（约 2 分钟）**：[在线观看（中文版）](https://mudssky.github.io/agent-repos/zh-cn/#video-tour) · [Watch Online (English)](https://mudssky.github.io/agent-repos/#video-tour) · [下载中文 MP4（720p，6.1 MB）](https://github.com/mudssky/agent-repos/releases/download/v0.12.0/agent-repos-intro-zh-720p.mp4) · [Download EN MP4 (720p, 6.3 MB)](https://github.com/mudssky/agent-repos/releases/download/v0.12.0/agent-repos-intro-en-720p.mp4)

## 为什么在 Agent 时代需要多仓工作区架构？

在编程 Agent 时代，日常开发上下文早已不止单个独立仓库：活跃业务应用、公共基础库、供 Agent 查阅的第三方上游源码、个人 Fork，乃至本机的 AI Agent 运行配置仓（`~/.claude`、`~/.codex` 等）与共享技能目录（`~/.agents`），本质上都同属一个工作台。

- **散落目录让视野碎片化**：几十个仓库分散在硬盘各处，人类与编程 Agent 都要反复 `cd`、排查脏状态，很难跨仓搜代码或统一执行脚本。
- **强行合并 Monorepo 破坏边界**：把无关业务、第三方参考源码和本机运行配置硬塞进同一个 Git 历史，会带来沉重的历史与权限耦合。
- **一个根仓，一览全局**：用一座普通 Git 根仓配合 `agent-repos.yaml` 清单统揽全局——每个子仓保留独立 Git 边界，同时人类（`agent-repos tui`）与编程 Agent（`--json` 与跨仓 Live Grep）都能在一个入口看清整个工作区。

### 推荐目录布局（「一个根仓，一览全局」）

```text
my-workspace/                  # 普通 Git 根仓（托管清单、根级 AGENTS.md 与工作区 Hooks）
├── AGENTS.md                  # 统一的工作区 Agent 规范、父仓共享 Skills 与 Hooks 配置
├── agent-repos.yaml           # 跨机器共享的声明式工作区清单（随 Git 同步）
├── agent-repos.local.yaml     # 本机专属覆盖（.gitignore 忽略，如外接盘路径特例）
├── apps/                      # 日常活跃的开源/闭源业务应用仓库（独立 Git 克隆）
├── libs/                      # 公共库与复用组件仓库
├── reference/                 # 供人/Agent 查阅的第三方只读参考源码（默认 lazy + scanExplicit）
│   └── github/<owner>/<repo>  #   通过 `agent-repos clone --ref <url>` 自动归位
├── forks/                     # 个人 Fork 仓库（`agent-repos clone --fork <url>`）
├── archive/                   # 归档仓库（默认折叠 / 延迟扫描，不打扰日常视线）
└── live/                      # 通过 `linkTemplates` 挂载的本机运行目录（@runtime）
    ├── agent-config/          #   kind: repo → ~/.claude、~/.codex、~/.config/opencode 等
    └── dot_agents/            #   kind: dir  → ~/.agents（非 Git 共享 Skills / 提示词目录）
```

**这套架构带来的核心红利：**

- **父仓统一 Agent 配置、Skill 与 Hook**：在根仓统一维护 `AGENTS.md`、工作区级 Skills 与校验 Hooks，让所有编程 Agent 会话天然共享全局规约与跨仓导航能力。
- **开源仓、闭源私仓与 Fork 统一编排**：GitHub 开源项目、自托管闭源私仓、个人 `forks/` 与只读 `reference/` 在同一套视图下协同管理，互不污染提交历史与可见性边界。
- **彻底避开 Git Submodule 的性能与指针负担**：子仓全部保持独立克隆，结合分层并发与两级扫描缓存，没有递归 submodule 卡顿、Detached HEAD 陷阱与频繁父仓指针噪音（已有 `.gitmodules` 项目仍可零配置兼容）。
- **跨仓并行操作与联动视图**：按显式范围（`@分组`、`--dirty`、`--since 30d`）并发执行巡检、拉取、脚本与同步，或一键拉起多仓联动 Worktree 视图（`agent-repos view`）。
- **高信噪比默认折叠 + 跨机可覆盖**：`reference/`、`archive/` 与 `@runtime` 默认折叠不打扰视线；通用路径写进 `agent-repos.yaml` 随 Git 同步，单机特例留在未跟踪的 `agent-repos.local.yaml`。

### 适用场景与常见疑问（上下文边界）

**这 4 种时刻，`agent-repos` 会立刻派上用场：**

- **长尾几十仓，日常盯少数**：AI 让起新应用、工具、站点与技能库越来越快，但精力只够盯住手头 3–5 个活跃仓；平时安静折叠其余长尾，换新机一键拉齐，抬头一眼看清哪几个仓有未提交或落后远端。
- **跨仓并行交付**：后端、前端、SDK 分属不同仓库时，用 `agent-repos view` 一键拉起多仓联动 Worktree，彻底告别反复 `stash` 切分支。
- **摆脱 Submodule 泥潭**：习惯把相关业务仓放进同一个父仓里查看，但受够了 Git Submodule 的递归卡顿、Detached HEAD 与父仓指针噪音。
- **多边界混管**：把 GitHub 开源仓、公司私仓、第三方只读参考仓和本机 `~/.claude` / `~/.agents` 放进同一视图，各自守住独立边界。

**常见疑问与设计边界：**

- **把几十个仓库放进同一个父仓，会不会污染 AI Agent 的上下文？**
  **不会。** 现代编程 Agent 依赖按需检索（`glob` / `grep` / 定点读文件），并非把整个目录全量塞进 Prompt。所有子仓都保持独立 Git 边界：**跨仓联调站父仓，单仓精修直接 `cd` 进子仓会话，需要强并发隔离时用 `agent-repos view create` 开独立 Worktree**；配合父仓 `AGENTS.md`、Skill 约束与 `scanExplicit`，反而比让 Agent 盲找路径更精准。
- **是不是必须把所有仓库都塞进同一个“大一统”总父仓？**
  **完全不必。** 父仓粒度完全由你决定：你可以按业务域或分类建多个中小型父仓（同类仓库聚合在一起，打开 IDE 或终端很顺手），也可以把全部活跃仓统一收进个人总控台，用 `groups`、`@分组` 和 `scanExplicit` 把归档仓与参考仓默认折叠隐藏。
- **这和巨型 Monorepo 或 Git Submodule 有什么区别？**
  **统一编排目录，但不强行合并 Git 历史。** Monorepo 很难混装开源仓、私仓、个人 Fork 和非 Git 的 `~/.agents` 目录；Submodule 则在仓数上来后带来递归慢、Detached HEAD 和父仓频繁提交指针的问题。`agent-repos` 只在普通根仓放一份轻量 YAML 清单，子仓全是标准独立克隆。
- **如果我平时只维护 2–3 个仓库，现在用会不会太重？**
  **平时只开两三个仓，原生 `git` 就已经够轻快了。** 当你开始跨 5 个以上仓库、同时开多个 Agent 干活，或希望把参考源码和本机 Agent 配置纳入统一搜索时，它的收益会立刻放大。单一 Go 二进制零侵入，绝不改写子仓历史，随时启用、随时可退。

## 快速开始

支持通过 Homebrew（macOS/Linux）、Scoop（Windows）、一键 SHA-256 校验安装脚本（同时提供 `agent-repos` 与短命令 `repos`）或 [GitHub Releases](https://github.com/mudssky/agent-repos/releases/latest) 安装，也可在源码目录运行 `go build .`：

```sh
# Homebrew（macOS / Linux，同时安装 agent-repos 与短名 repos）
brew install mudssky/tap/agent-repos

# Linux / macOS 一键校验安装脚本
curl -fsSL https://raw.githubusercontent.com/mudssky/agent-repos/main/scripts/install.sh | sh

# Windows PowerShell 一键校验安装脚本（附带 repos.cmd 短命令）
irm https://raw.githubusercontent.com/mudssky/agent-repos/main/scripts/install.ps1 | iex

# Windows Scoop
scoop bucket add mudssky https://github.com/mudssky/scoop-bucket
scoop install agent-repos
```

```sh
agent-repos                       # 本地只读工作区概览
agent-repos tui                   # 打开 Neovim 风格双栏多仓控制塔 TUI
agent-repos menu                  # 打开交互快捷操作菜单
agent-repos status                # 本地状态表（支持 --all、--missing、--fresh）
agent-repos clone <url>           # 多平台快捷克隆到 reference/<平台>/<属主>/<仓> 或 forks/<仓>
agent-repos tree -v               # 查看目录层级、上游与跳过路径
agent-repos sync --skip-blocked   # 安全分流同步（干净仓快进，受阻仓输出选项与建议）
agent-repos --lang zh-CN --help   # 单次显式指定语言
```

在受管子仓目录内不传 `-C` 运行时，默认像 `pnpm` 一样向上定位最近一层工作区父仓（加 `--top` 跳至最外层总工作区；显式 `-C` 始终严格以指定目录为准；可用 `agent-repos root` 输出当前工作区根、`agent-repos exec -w -- <命令>` 或 `agent-repos run -w <脚本>` 直接在父仓根执行）。高频命令支持短别名：`st`（`status`）、`ls`（`list`）、`p`（`plan`）、`x`（`exec`）、`r`（`run`）、`ci`（`commit`）。

## 交互式多仓控制塔（`agent-repos tui`）

运行 `agent-repos tui`（或在 `agent-repos menu` 内按 `Tab` / `b`）进入全屏 Neovim 风格双栏控制塔。左侧按状态自动分组（**待处理**、**干净**、**未克隆 / missing**、**归档 / 延迟参考**、**运行仓 / `@runtime`**），右侧异步实时预览选中仓库的变更文件、最近提交、可运行脚本，或 `kind: dir` 映射目录的文件树与文件列表。

```sh
agent-repos tui                  # 基于本地状态打开双栏控制塔
agent-repos tui --all            # 展开懒加载与 scanExplicit 延迟参考仓
agent-repos tui --theme dark --lang zh-CN
```

| 类别 | 默认键位 | 功能说明 |
| --- | --- | --- |
| 导航与折叠 | `j`/`k`、`gg`/`G`、`Ctrl+d`/`Ctrl+u`、`h`/`l`、`za`、`zR`/`zM`、`Tab`/`1`/`2` | 移动光标、首尾跳转、半页滚动、折叠/展开分组、切换左右焦点面板 |
| 筛仓与批量勾选 | `/`、`d`、`m`、`Space`、`V`、`Esc` | 即时筛选仓库、切换仅脏仓 / 未克隆显示、多选单仓或整组勾选 |
| 动作与外部 Git 工具 | `a`、`g`、`i` | 打开单仓/批量动作弹窗、拉起 `lazygit`（或自定义 `tui.gitTool`）、按需克隆未检出仓 |
| 脚本搜索大弹窗 | `x` / `X`（`Tab` 切范围、`↑`/`↓`/`Ctrl+j`/`Ctrl+k`、`Enter`） | 搜索当前仓（`x`）或全工作区（`X`）脚本，兼容 `.agent-repos.yaml`、`package.json`、`pyproject.toml` 与 `Makefile` |
| 对称刷新与同步 | `r`/`R`、`f`/`F`、`s`/`S`、`Ctrl+x` | 本地重扫（单仓/全部）、后台流式 `git fetch`（单仓/全部）、安全快进同步（`S` 走 `--skip-blocked`）、取消后台任务 |
| 跨仓流式搜代码 | `Ctrl+f`（`Tab` 切范围、`Ctrl+t` 大小写、`Enter` 定位仓、`Ctrl+e` 打开 `$EDITOR`） | Telescope 风格跨仓 Live Grep 弹窗与上下文预览（支持单仓、多选仓与全工作区，全工作区默认 2 字符起搜） |
| 帮助与退出 | `?`、`q` | 开关快捷键速查表、退出 |

![跨仓流式代码搜索 Live Grep 弹窗](docs/assets/tui-live-grep-zh.png)

开箱即用支持鼠标点击、双击与滚轮滚动（`tui.mouse: true`）。可在用户全局 `~/.config/agent-repos/config.yaml` 或工作区 `agent-repos.local.yaml` 中定制外部 Git 工具、启动视图、鼠标开关与任意动作键位：

```yaml
tui:
  gitTool: ["lazygit"]       # 也可改为 ["tig"] / "gitui"；不可用时自动降级为内置 diff/log 视图
  startView: browser         # "dashboard"（默认）或 "browser"（控制 `agent-repos menu` 初始视图）
  mouse: true                # 设为 false 可关闭鼠标捕获，便于直接用终端原生划词复制
  keys:
    openGitTool: ["g", "o"]
    liveGrep: ["ctrl+f"]
```

> 想在不触碰真实仓库的前提下体验控制塔？可在仓库根目录运行 `./scripts/demo-workspace.sh /tmp/agent-repos-demo` 生成全虚构脱敏演示工作区（用完加 `--clean` 一键清理）。

## 语言切换

默认 `ui.language: auto` 按终端区域环境变量（`LC_ALL` → `LC_MESSAGES` → `LANG`）自动判断：中文区域显示简体中文，其他区域显示英文。可随时通过命令行、环境变量或配置显式切换：

```sh
# 单次指定语言（覆盖 help、status、TUI 与错误提示）
agent-repos --lang zh-CN tui
agent-repos --lang en status

# 通过环境变量指定
AGENT_REPOS_LANG=en agent-repos status

# 全局持久化设置（去掉 --global 则仅写入当前工作区 agent-repos.local.yaml）
agent-repos config --global set ui.language zh-CN
agent-repos config --global set ui.language en
agent-repos config --global set ui.language auto

# 安装或切换内置编程 Agent Skill 语言
agent-repos skill install --global --lang zh-CN --force
agent-repos skill install --global --lang en --force
```

优先级：`--lang` → `AGENT_REPOS_LANG` → 工作区 `agent-repos.local.yaml` → 项目共享 `agent-repos.yaml` → 用户全局 `~/.config/agent-repos/config.yaml` → `auto`。JSON 输出字段与底层 Git 报错保留原文便于排错，切换界面语言不会重写已有提示词或提交规范。

## 分层配置

普通偏好逐键覆盖（后者优先）：内置默认 → 全局 `~/.config/agent-repos/config.yaml`（支持 XDG 和 `AGENT_REPOS_CONFIG`）→ 项目 `agent-repos.yaml` → 未跟踪的 `agent-repos.local.yaml` → 环境变量 → 显式参数。现在只有本地文件、不含对应键时也会继承上层值。空值或 unset 恢复继承；显式 false 和 auto 保留。旧模板已写入的默认值仍算显式设置。

共享清单可声明 `ui: {theme: dark, showMissing: summary, showClean: all}` 和 `exec: {concurrency: 3}`；自动拉取、日志保留和外部命令不能由共享偏好开启。Agent 字段沿用共享提示词 → 全局 → Git 本地 `repos.*` → 项目本地的例外顺序。仓库、钩子、分组和本机 links 不参与偏好合并。

`config set/unset` 默认只编辑本机项目文件；`--global` 仅针对全局层及内置默认，可在仓外使用。下列查询不写文件，命令参数和自定义提示词会脱敏，explain 最后一项生效。

```sh
repos config --global set exec.concurrency 2
repos config --global set ui.showMissing summary   # summary（默认折叠脚注）| all | hide
repos config --global set ui.showClean all         # all（默认分隔线展示）| summary | hide
repos config --global set scan.cacheTTL 2m         # 可选只读扫描缓存（--fresh 强制绕过）
repos config set ui.theme dark
repos config list --json
repos config get exec.concurrency
AGENT_REPOS_EXEC_CONCURRENCY=4 repos config explain exec.concurrency -j 6 --json
repos config unset ui.theme
```

`AGENT_REPOS_LANG`, `AGENT_REPOS_ICONS`, `AGENT_REPOS_UI_STYLE`, `AGENT_REPOS_UI_THEME`, `AGENT_REPOS_UI_COLUMNS`, `AGENT_REPOS_UI_SHOW_MISSING`, `AGENT_REPOS_UI_SHOW_CLEAN`, `AGENT_REPOS_SCAN_TIMEOUT`, `AGENT_REPOS_SCAN_CONCURRENCY`, `AGENT_REPOS_SCAN_CACHE_TTL`, `AGENT_REPOS_EXEC_CONCURRENCY`, `AGENT_REPOS_SYNC_FETCH_ON_START`, `AGENT_REPOS_LOGS_KEEP`, `AGENT_REPOS_LOGS_MAX_AGE`.

## 多仓 Worktree 视图

在源工作区执行下面的管理命令。选择已检出的独立叶子仓（包括嵌套叶子仓），沿用路径、分组、排除项、`--exact` 和筛选条件。未检出仓、子模块、外挂仓和重叠的父子仓不会被自动拉取或展开。每仓从当前 HEAD 创建新分支，保留相对目录，不复制未提交改动，不自动安装依赖。

```sh
repos view create site-ui apps/sitehub libs/ui-kit --exact --dry-run --json
repos view create site-ui apps/sitehub libs/ui-kit --exact
repos view list --json
repos view path site-ui
repos view run site-ui -- repos status --json
repos view rm site-ui --dry-run
repos view rm site-ui
```

父目录默认是普通目录（`directory`），带精简清单。需要继承父仓跟踪的 AGENTS.md 等文件时，在两条创建命令中都加 `--parent-mode worktree`；这会额外创建父仓 worktree，**不改写完整清单**。父仓不在默认操作目标中，单独指定 `--exact .` 才选中它。源仓分支筛选用 `--source-branch`，新分支名用 `--branch`（不可覆盖已有分支）。

视图偏好支持前述三层文件配置、环境变量及创建参数。以下为默认值示例，目录优先采用 `$XDG_DATA_HOME/agent-repos/views`。

```yaml
view:
  baseDir: ~/.local/share/agent-repos/views
  parentMode: directory
  branchTemplate: "view/{name}"
```

环境变量为 `AGENT_REPOS_VIEW_BASE_DIR`、`AGENT_REPOS_VIEW_PARENT_MODE`、`AGENT_REPOS_VIEW_BRANCH_TEMPLATE`。可用 `--base-dir` 指定仓外绝对路径。视图路径为 `<baseDir>/arv1-<源仓摘要>/<名称>`，登记存放在用户状态目录的 `views/` 下。调整默认目录不会移动旧视图。不要手动移动视图或删除登记。

从视图内运行时，以登记成员限制发现、补全和目标选择；拒绝向上查找、越界 `-C` 和不支持的操作（如 init、hooks、logs、menu 和脚本 run）。可用 `view run NAME -- COMMAND ...` 直接执行命令。普通工作区加 `--no-parent` 或 `AGENT_REPOS_NO_UPWARD=1` 停在最近 Git 根，不能与 `--top` 合用。**不是安全沙箱**：进程仍能访问宿主文件，Git 引用、配置和公共钩子仍共享。

清理前检查全部成员；有未提交改动、未跟踪或忽略文件、未推送提交、分支切换或身份不符时停止。未推送判断使用本地上游记录。先子后父移除，保留分支，不自动合并、推送或强删。中断后先查看 `view list` 和 `view rm NAME --dry-run`，核对剩余路径后重试。

## 运行仓与共享目录跨平台映射（`links`）

将工作区外正在运行的本机 Git 仓库（如工具配置仓）或显式声明的非 Git 共享目录（如 `~/.agents`）以统一相对路径键（如 `live/example-config`、`live/dot_agents`）接入工作区，不复制文件、不提交本机绝对路径或软链接。

在共享 `agent-repos.yaml` 中通过 `linkTemplates` 声明跨平台候选路径，在未跟踪的 `agent-repos.local.yaml` 中通过 `linkOverrides` 覆盖本机路径或禁用（旧版仅本机 `links:` 保持兼容；与 `linkTemplates`/`linkOverrides` 同键冲突时直接报错，不静默接管）：

```yaml
# agent-repos.yaml（共享）
linkTemplates:
  live/example-config:
    kind: repo         # 默认 "repo"（严格校验为精确 Git 仓库根）
    path:
      default: "${XDG_CONFIG_HOME}/example"
      linux: "~/.example"
      darwin: "~/Library/Application Support/example"
      windows: "${APPDATA}/example"
    desc: 本机运行配置仓
    tags: [runtime]
    mount: true        # 默认 true；设为 false 可仅做 CLI 虚拟挂载
    policy: explicit   # 默认 explicit；设为 default 则参与普通无范围命令
  live/dot_agents:
    kind: dir          # 显式非 Git 共享目录映射（禁止配置 branch/remote）
    path:
      default: "~/.agents"
    desc: 跨 Agent 共享全局 Skill 目录（非 Git 目录）
    tags: [runtime, skills]
groups:
  runtime: [live/*]
```

```yaml
# agent-repos.local.yaml（未跟踪，按机器隔离）
linkOverrides:
  live/example-config:
    path: /custom/path/to/example
    # enabled: false
```

- **路径优先级、`kind` 契约与安全展开**：本机禁用（`enabled: false`）→ 本机 `linkOverrides.path` → 当前平台（`linux`/`darwin`/`windows`，WSL 的 Linux CLI 按 `linux`）→ `default`。仅对最终命中的路径展开 `~` 与白名单 `${VAR}`（`HOME`、`XDG_CONFIG_HOME`、`XDG_DATA_HOME`、`XDG_STATE_HOME`、`USERPROFILE`、`APPDATA`、`LOCALAPPDATA`），不执行 shell；未设置的 `XDG_*` 回退至标准默认目录。`kind: repo`（默认）严格要求目标为精确 Git 仓库根；`kind: dir` 显式映射普通非 Git 目录（在 `agent-repos tui` 中以 `dir` 状态展示并提供目录树预览，支持 `search` / `Ctrl+f` 跨仓检索，自动排除 `sync`/`commit`/`push` 等 Git 写操作）。失效覆盖、未授权变量、UNC 网络路径或重复真实路径都会报错，绝不回退到另一份目标。
- **按需探测与零污染本机忽略**：共享声明不会自动授予外部目录访问权；探测结果与已激活绑定按工作区缓存在 `<stateDir>/links/<digest>.json`。Linux/macOS 使用目录软链接，Windows 使用 NTFS 目录 Junction，并通过本机 `.git/info/exclude` 托管块自动忽略（不改动受跟踪 `.gitignore`）。
- **`explicit` 批量操作边界**：已激活的 `explicit` 运行仓在 `list`/`status`/`tree`/概览中可见；无范围 `sync`/`commit`/`push`/`auto`/`exec`/`run`/`search`/`plan`/`menu`/`hooks`/`catalog`/`workspace`/`view`、纯 `!` 排除、纯状态筛选（`--dirty`/`--behind`）及 `hookPolicies` 的 `match: { all: true }` 默认跳过它们。需显式传入 `@runtime`、`live/...` 或 `--kind linked` 选择；空分组直接报错，不退回全工作区。无范围 `search` 不会穿透已挂载目录，显式选中后遵守目标仓 `.gitignore`。
- **寻根与权限边界**：进入运行仓目录链接后寻根停留在当前运行仓边界，不向上冒泡至总工作区。目录链接**不控制**编辑器索引或系统沙箱权限；`links apply` 不运行安装器、配置生成脚本，也不修改目标仓内容；`links remove` 校验归属和目标一致后才移除入口，不影响目标仓及未提交改动。

```sh
repos links list --all              # 读取缓存状态，不重新探测已知缺失路径
repos links scan                    # 按需探测候选路径，不自动激活
repos links apply --dry-run --json  # 预演命中层、真实 Git 根、挂载方式与冲突
repos links apply                   # 显式激活绑定、目录链接与 .git/info/exclude
repos links scan live/example-config && repos links apply live/example-config # 后装工具定向刷新并激活
repos links doctor --json           # 体检绑定、目录链接、本机覆盖与 exclude 一致性
repos links remove live/example-config --dry-run
repos links rm live/example-config  # 安全解绑并清理验证过的入口，不动目标仓文件
```

## 检查与同步

无参数运行 `agent-repos` 直接输出本地只读工作区概览并退出，不抢占全屏、不联网、不触发写操作。需要交互快捷操作菜单时显式运行 `agent-repos menu`。

`menu` 默认展示本地跟踪记录。↑ 表示领先，↓ 表示落后。方向键移动，回车确认。选择刷新后重新计算推荐。可用 `agent-repos config set sync.fetchOnStart true` 开启启动刷新，`agent-repos menu --no-fetch` 单次跳过。

| 操作 | 命令 |
| --- | --- |
| 本地只读工作区概览 | `agent-repos` |
| 打开 Neovim 风格双栏多仓控制塔 TUI | `agent-repos tui` / `agent-repos tui --all` |
| 打开交互快捷操作菜单 | `agent-repos menu` |
| 仅查看本地状态表（别名 `st`，支持 `--all`/`--missing`/`--fresh`/`--sort recent`/`--limit`） | `agent-repos status` |
| 输出匹配仓库路径列表（别名 `ls`，支持 `--sort recent` / `--limit`） | `agent-repos list --sort recent --limit 20` / `agent-repos list --abs` |
| 只读体检工作区、清单与本机配置 | `agent-repos doctor` / `agent-repos doctor --json` |
| 生成 Shell 动态补全脚本 | `agent-repos completion bash\|zsh\|fish` |
| 按需列出未暂存与未跟踪文件 | `agent-repos status --files --json` |
| 精确选中根仓或多个路径 | `agent-repos status --exact . apps/api` |
| 排除与动态筛选（如近 30 天活跃仓） | `agent-repos status --since 30d '!@docs' --dirty` |
| 刷新远端跟踪引用，不移动工作区 | `agent-repos status --fetch` |
| 初始化受信任的工作区（支持模板、扫描与 `-r`/`--no-recursive`） | `agent-repos init --template workspace --git-init` / `agent-repos init [-r]` |
| 按清单拉取/检出本地缺失仓库（默认不递归，支持路径、`@分组`、`-r`/`--no-recursive`、`--include-lazy`） | `agent-repos get apps/api` / `agent-repos get hubs/ek -r` / `agent-repos get` |
| 扫描纳管已有本地仓库（支持 `--dry-run`） | `agent-repos adopt --dry-run` / `agent-repos init --scan` |
| 增量克隆或纳管单个仓库 | `agent-repos add <url\|repo> [path] [--remote alias] [--desc "..."] [--tag a,b] [--lazy] [-r\|--no-recursive]` |
| 多平台快捷克隆远程参考仓/Fork，或按清单路径/`@分组`拉取（跨层分组/深层路径自动按需拉祖先） | `agent-repos clone <url> [--ref\|--fork] [--register] [-r]` / `agent-repos clone hubs/ek -r` |
| 按现有清单迁入外部克隆（默认预演） | `agent-repos relocate --from ../forgejo --json` |
| 移动或归档受管仓库（同步清单与 `.gitignore`） | `agent-repos mv apps/old archive/old [--drop]` |
| 从清单自动生成 Markdown/JSON 目录文档（支持 `--compact` / `--sort recent` / `--limit` / `--write`） | `agent-repos catalog --json --compact` / `agent-repos catalog --write README.md` |
| 一次获取子仓主指令文档（`AGENTS.md`/`CLAUDE.md`）与项目级 Skill 索引（支持字符裁剪、`context.byPath` 按仓屏蔽/父仓注入与 `--no-policy`，别名 `ctx`） | `agent-repos context apps/sitehub` / `agent-repos context --exact hubs/agent-hub --json` |
| 渐进式发现子仓项目级 Skill（仅解析 frontmatter 名称与描述，软链去重，遵循 `context` 屏蔽策略，`--no-policy` 可绕过） | `agent-repos skills infra/self-hosted-compose --compact` / `agent-repos skills @apps --json --compact` |
| 预演写命令影响（不改仓库不联网） | `agent-repos pull --dry-run` / `sync --dry-run` / `commit --dry-run` / `push --dry-run` |
| 仅拉取并快进干净的跟踪分支（不推送） | `agent-repos pull` / `agent-repos pull --behind` |
| 双向同步干净的同名跟踪分支（先拉后推） | `agent-repos sync` |
| 仅同步已落后的干净仓库 | `agent-repos sync --behind` |
| 安全分流同步（同步干净仓并跳过受阻仓给出选项与推荐方案） | `agent-repos sync --skip-blocked` |
| 先初始化，再同步 | `agent-repos sync --init` |
| 按父仓索引恢复子模块 | `agent-repos sync --locked` |
| 管理本机运行态链接（`list` / `scan` / `apply` / `doctor` / `remove`） | `agent-repos links list` / `agent-repos links apply` |
| 管理 worktree 友好的 Git Hook 与父仓 `hookPolicies` | `agent-repos hooks status` / `agent-repos hooks install` |
| 查看最近 `exec` / `run` 批量执行日志 | `agent-repos logs` |
| 查看本地 CLI 操作遥测与上下文 Token 统计（加 `--web` 启动本地看板） | `agent-repos stats` / `agent-repos stats --web` |
| 在选中仓库受控并发执行命令（支持 `--allow-exit`） | `agent-repos exec --allow-exit 1 --since 30d '!@docs' -- rg -l TODO` |
| 跨选中仓库并发 `rg` 代码搜索（别名 `grep`，无命中不报错） | `agent-repos search --tag go "ResolveColumns"` / `agent-repos search @apps -- -i "sitehub"` |
| 列出或运行脚本（兼容 `.agent-repos.yaml` / `package.json` / `pyproject.toml`） | `agent-repos run` / `agent-repos run -l --tag go` / `agent-repos run -r test` |
| 查看或安装内置的多仓 Agent Skill（支持 `zh-CN` / `en`） | `agent-repos skill install --global --lang zh-CN` / `agent-repos skill status` |
| 升级 CLI 并自动刷新已安装的本机全局 Skill（可用 `--no-sync-skill` 跳过） | `agent-repos update` / `agent-repos update --dry-run` |
| 导出 VS Code 多根工作区 | `agent-repos workspace > product.code-workspace` |

`agent-repos exec [路径|@分组 ...] -- <命令> [参数...]` 直接以参数数组在选中仓库并发执行命令（不做隐式 shell 拼接，并隔离环境变量中的 `GIT_*` 变量），默认并发上限更保守（`max(2, min(NumCPU/2, 4))`，可用 `-j` / `--concurrency N` 覆盖），支持 `--timeout`（默认 `5m`）、`--fail-fast`、`--stream`（按 `[仓库]` 前缀实时流式输出）和 `--json` 逐仓退出码/耗时/截断日志回执；默认文本模式按仓归拢输出避免日志穿插，缺失检出自动跳过并标注。

在 `agent-repos.yaml` 中可通过 `scripts` 声明命名脚本（支持 shell 字符串、参数数组或 `{desc, cmd, scope, timeout, failFast}` 对象），解决根仓无 `package.json` 的场景：`agent-repos run <脚本>` 默认在根仓执行一次，`agent-repos run -r <脚本> [选择器/筛选标志]` 跨选中仓库受控并发执行（子仓各自 `agent-repos.yaml` 定义的同名脚本多态生效，未定义仓自动跳过，类似 `pnpm -r --if-present run`），支持 `--dry-run [--json]` 预演与 `-- <额外参数>` 透传；脚本仅在显式运行 `run` 时执行，只读与常规 Git 命令绝不隐式触发。

**迁入旧克隆（Linux / macOS）**：在目标工作区执行 `agent-repos relocate --from ../forgejo`，按 Git 实际使用的 origin（含 `insteadOf`）匹配直属清单。可重复传入相对当前目录的来源，也可只指定一个克隆。先核对分支、本地修改和旧路径依赖，确认后加 `--apply`，重新扫描并整目录移动所有 MOVE 项。不会覆盖目标、修改清单、拉取或清理本地改动。默认模式下重复匹配、跨卷、子模块、嵌套仓及关联 worktree 会留在原地；对包含相对路径子模块或仓内/仓外关联 worktree 的仓库，可显式加上 `--with-worktrees` 预演并迁入——搬迁后自动对主仓与各子模块执行 `git worktree repair`（仓内 worktree 随仓同搬并同步双向指针，仓外 worktree 原地不动仅修指针，缺失/prunable 项跳过并告警，修复失败自动回滚）。如旧路径仍被容器挂载、脚本或终端引用，可叠加 `--leave-symlink` 在搬迁与 worktree 修复成功后于原源路径保留指向新目录的兼容软链（重跑 `--from <父目录>` 会自动跳过兼容软链）。执行出错即停止；保存 `--json` 的 moved 记录以便手动逆序回退。迁移后用 `agent-repos sync --dry-run --exact apps/api` 预演已迁入路径的同步，确认后再去掉 `--dry-run`。

所有多仓命令共用同一套筛选器：支持 `!` 前缀排除（如 `!.`、`!@docs`、`!apps/legacy`）与动态标志 `--since 30d` / `--since 2026-11-16`（按最近提交时间筛选活跃仓）、`--dirty`、`--clean`、`--staged`、`--ahead`、`--behind`（非 `sync` 命令）、`--branch <模式>`、`--kind <root|clone|submodule|linked|discovered>`、`--remote <别名或平台>`、`--tag <标签或通配符>`。定向选择器与静态筛选会自动启用延迟检查，跳过无关仓库的 `git status`。

`status` 与 `menu` TUI 支持按需定制展示列（`agent-repos config set ui.columns path,remote,branch,status,desc`）以及远端平台图标模式（`ui.icons`: `auto`、`nerdfont`、`unicode`、`ascii`，也支持 `AGENT_REPOS_ICONS` / `NERD_FONT=0|1` / `NO_COLOR` 降级）。`desc` 列按终端宽字符显示宽度自动截断并在窄屏自动折叠；在 `menu` TUI 中按 `Tab` 或 `b` 可切入全量仓库浏览视图（支持 `/` 即时搜索及底部完整换行详情区）。

子模块未配置分支时默认固定版本，`update=none` 会跳过。“快照差异”表示子模块当前提交与父仓索引中的指针不同，日常开发可以保留这种差异。本地只读扫描（默认上限 `min(NumCPU, 6)`，可通过 `scan.concurrency` 调整）与远端拉取/同步预检（默认上限 `4`）均使用受控并发池并保持确定性顺序，实际写操作严格按先子后父串行执行；可用 `-j` / `--concurrency N`（1–32）显式覆盖（如 `--concurrency 1` 退回串行排错）。在大型工作区或慢盘场景下，可设置 `scan.cacheTTL`（如 `2m`）开启基于 `.git` 状态戳的只读扫描缓存，随时通过 `--fresh` 强制绕过缓存实时重扫。只读 Git 探测默认隔离 `GIT_OPTIONAL_LOCKS=0`，并在交互 TTY 的 `stderr` 上实时展示扫描进度与当前最慢仓库（`--plain`/`--json`/管道零输出）；单仓扫描超时默认 `15s`（`0` 禁用，支持 `--scan-timeout`、`AGENT_REPOS_SCAN_TIMEOUT` 与本机/全局 `scan.timeout`）。超时仓绝不视为干净：其余仓照常完成且只读命令以非 0 退出，`menu` 锁定写操作并以横幅提示，写/规划/执行命令拒绝继续。

## 交互快捷菜单（`menu`）

运行 `agent-repos menu` 时，可用 `--style dashboard` 查看分仓明细和推荐操作，`--style compact` 只看汇总和操作，`--style plain` 输出只读预览。`--theme` 支持 `auto`（终端配色）、`light`、`dark` 和 `mono`。设置 `NO_COLOR` 可关闭颜色。方向键或 j/k 移动，PgUp/PgDn 滚动仓库列表，d 输出完整诊断，Esc 取消。

菜单里按 ? 打开帮助，s 打开设置，r 异步刷新。设置页用 ↑↓ 选择一行，←→ 切换值，回车将当前项保存到 `agent-repos.local.yaml`。本次命令行参数仍优先。按 Esc 中止刷新后会重新扫描本地状态，已更新的跟踪引用会保留。

可通过 `agent-repos config set ui.style compact` 和 `agent-repos config set ui.theme dark` 保存偏好。

## Agent 非交互操作

用 `agent-repos plan --json` 读取本地计划。可传入多个路径或分组（可加 `--exact` 精确单仓）缩小范围，例如 `agent-repos plan @product --json`。输出保留既有字段 `source`、`repositories`、`syncBlockers`、`skipped`（仅全工作区）、`actions` 和 `recommended`，并新增 `sourceNote`、`scope`、`pointerDifferences` 与逐仓结构化明细 `plans`：列出每个动作是否可执行（`available`）、目标仓库与执行顺序（`order`/`orderReason`，先子后父）、受阻与跳过原因、副作用标记（`sideEffects`）、已有及预计新增的子模块指针差异，以及精确的等价 CLI 参数（无等价命令时显式标记 `cliSupported: false` 与 `cliGap`）。当全量 `sync` 因父仓改动受阻时，`plans` 仍会附带 `available: false` 的 `sync` 项便于与 `behind` 只读对比。`plan --json` 走纯确定性控制面，不会推荐调用外部命令钩子（如 `resolve`），避免编程 Agent 会话里套娃调用另一个 CLI。

动作 ID 仅作建议。遇到 `refresh`，可显式执行 `status --fetch` 后重新查看计划。遇到 `commit-push`，先核对暂存内容并确认推送授权，再执行 `commit -m "..." --push`。每次执行都需带上相同的选择范围。

`status --json` 和单独的 `--json` 仍返回仓库数组。`agent-repos menu --plain` 在伪终端里强制纯文本预览。无参概览与只读预览都不会等待输入、调用外部命令、刷新远端或检查更新。显式指定写命令时仍然执行相应操作。

## 仓库清单

每个仓库只声明自己的直接子仓。示例 `agent-repos.yaml` 如下。

```yaml
version: 1
desc: 个人多仓总工作区
defaults: {remote: team, branch: main}
remotes: {team: https://github.com/example}
lazy: ["archive/*"]
scanExplicit: ["archive/**", "reference/**"]
syncExplicit: ["archive/**", "reference/**"]
discover: ["labs/*", "!labs/scratch"]
repos:
  apps/api: {repo: backend, desc: 核心后端 API, tags: [go, core]}
  apps/web: {desc: 前端主站, tags: [ts, web]}
  archive/old: {desc: 已归档旧服务}
groups:
  product: ["apps/*"]
  archive: ["archive/*"]
```

键是相对检出路径，也可通过 `url` 指定完整地址。已由 `.gitmodules` 管理的路径无需重复声明；也支持通过 `discover` 通配模式（类似 `pnpm-workspace.yaml`，支持 `!` 排除）自动纳管本地已有 Git 仓库（`kind: "discovered"`）。子仓自身也可放 `agent-repos.yaml` 或隐藏文件 `.agent-repos.yaml` 声明 `desc` 与 `tags`（子仓 `desc` 覆盖父仓，`tags` 父子合并去重）。初始化会核对已有 clone 的 origin，并为独立子仓写入直接父仓的忽略规则。通过顶层 `lazy` 路径模式或单仓 `lazy: true` 声明的归档/低频仓默认不被 `init`/`get`/`sync` 拉取，也不在 `status`/`doctor` 中报 `missing`（可用 `status --all` 查看、`get <path>`、`clone <path>` 或 `get --include-lazy` 按需拉取）。通过 `scanExplicit` 模式（支持根仓或嵌套父仓清单声明并自动限定在对应子树，或单仓 `scan: explicit`）声明的归档/参考仓默认跳过常规 `git status` 以显著加速大型工作区启动，显式选中（`status <path>`、`status --all`、`tui --all`）或其 `.git` 状态戳发生变化时会自动唤醒。通过 `syncExplicit` 模式（支持根仓或嵌套父仓清单声明并自动限定在对应子树，单仓 `sync: explicit`，或本机 `agent-repos.local.yaml` 中的 `sync.explicit`）声明的仓库在无范围 `sync`/`pull`/`status --fetch` 及 TUI 全量拉取时**始终跳过网络同步**（即使存在本地改动也不连网 fetch），仅在显式指定路径/分组（`sync <path|@group>`）或传入 `--all` 时同步（单仓可设 `sync: default` 显式回退为参与默认同步）。拉取类命令（`clone`、`get`、`init`、`add`、`sync --init`）对标 `git clone` **默认不递归**拉取嵌套 `agent-repos.yaml` 子仓或 `.gitmodules` 子模块，并在跳过时打印清晰补拉提示与 JSON `skippedNested`；可通过 `--recursive`（`-r`）/`--no-recursive` 按次覆写，或在当前根工作区 `agent-repos.yaml` 声明共享策略（`init --template workspace / monorepo-hub / hybrid-submodules` 模板已内置 `clone.recursive: true` + `recursiveByPlatform: { github: false }`；仅根清单生效，嵌套子仓清单不可提权），也可在工作区 `agent-repos.local.yaml` 与全局 `~/.config/agent-repos/config.yaml` 分层覆写；父仓未检出时直接拉取跨层 `@分组` 或深层路径（如 `clone @vaults`）会自动按需仅拉取必需祖先父仓而不拉无关兄弟仓。`sync --locked` 同样会穿过已检出的 manifest clone 父仓恢复其内部子模块 pin。未克隆的非懒加载仓默认折叠为底栏汇总（`ui.showMissing: summary`，传入 `--missing` 或 `--all` 展开）。跨父目录的本机外部仓库可在未跟踪的 `agent-repos.local.yaml` 中通过 `links` 外挂（`kind: "linked"`），不写入共享 `agent-repos.yaml` 或 `.gitignore`。按目录、标签或分组选取仓库，例如 `agent-repos status apps`、`agent-repos status @product`、`agent-repos list --tag go`。

## 提交与可选外部 Agent CLI 辅助

```sh
agent-repos commit -m "fix: 修复输入校验"
agent-repos push
agent-repos prompt
agent-repos config init
agent-repos config set commitCommand '["claude","-p"]'
agent-repos config set resolveCommand '["codex","exec","-"]'
agent-repos config set commitPrompt "标题保留包名"
agent-repos config
agent-repos auto apps/api
agent-repos commit --agent --sync-first --push
```

在 Claude Code / Codex 等编程 Agent 中操作时，推荐直接用 `commit -m "..."` 提交。人直接在终端使用 `menu`、`commit --agent` 或 `auto` 时，可按需在根目录 [agent-repos.local.yaml](agent-repos.local.example.yaml) 配置任意可信外部 CLI 命令数组（如 `claude`、`codex`）或 `pi` 预设；未配置时 `commitCommand` 与 `resolveCommand` 均默认为 `manual`（不隐式绑定 `pi`）。不要提交 `agent-repos.local.yaml`。项目共享提示词写在 [agent-repos.yaml](agent-repos.yaml) 的 `agent` 下。`config init` 仅在第一次需要生成模板时使用。

`prompt` 只输出交接说明。`auto` 优先使用已配置的 `resolveCommand` 处理普通文本冲突，只暂存解决后的文件，留给人复核；没有冲突时，使用已配置的 `commitCommand` 根据暂存差异生成提交说明。差异和冲突块会发送给所配置的命令服务，请先检查内容。它不会自动推送。

提交只包含暂存内容。仅在明确选择 `--snapshot` 时额外记录变化的子仓指针。`--push` 会推送所选仓库中已有和新增的领先提交，先子后父。跨仓操作无法保证原子性；`sync`、`commit`、`push` 在 `--json` 模式下无论全部成功还是中途失败都会返回逐仓执行回执（含 `succeeded`、`failed`、`skipped`、`not_run` 与新提交 SHA，失败仍返回非零退出码）。可传入 `plan --json` 给出的 `--expect-state <stateFingerprint>` 或 `--expect-state <path>=<repoFingerprint>`，在计划后发生新增暂存、分支变化或新提交时立即拦截，防止重复提交。失败后先用 `status -v` 复查。

## 更新

正式版交互菜单成功刷新远端后会在后台检查更新，结果缓存一天。设置 `AGENT_REPOS_UPDATE_CHECK=0` 可关闭自动检查。

独立安装执行 `agent-repos update` 成功后，即使已是最新版，也会补齐同目录缺失的 `repos`（Windows 为 `repos.cmd`），不覆盖已有路径。用 `--dry-run` 预览；`--check` 仅检查版本。Homebrew 和 Scoop 的短命令由包管理器维护。

`agent-repos --version` 显示版本，`agent-repos update --check` 只检查更新，`agent-repos update --dry-run` 预演安装来源和升级命令。版本检查会优先使用 `GITHUB_TOKEN`/`GH_TOKEN`，若匿名触发 GitHub API `403`/`429` 限流会自动降级到公开页面重定向并拉取 `SHA256SUMS` 严格校验。通过 Homebrew 或 Scoop 安装时，`agent-repos update` 会自动识别并委托原包管理器升级（Homebrew 优先定向刷新 `mudssky/tap` 后再 `brew upgrade`），绝不覆盖 Cellar/Scoop 目录；独立二进制安装则校验 SHA-256 后原子替换并在同目录保留单份 `.previous` 备份。
