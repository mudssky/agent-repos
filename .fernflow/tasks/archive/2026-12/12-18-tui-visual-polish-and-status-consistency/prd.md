# 控制塔 TUI 视觉精装修（对标 `lazygit` 面板质感）与状态标签一致性修复

## Background & Problem

1. **状态分类与状态标签不一致 Bug（实测复现）**：
   - `RepoPriority`（`internal/ui/style.go`）将 `PointerChanged`（子模块快照差异）、`noUpstream`、`wrongTarget`、`Blocker()`、`HasInspectProblem()`、`HasLinkProblem()` 归入 `Attention`（`< priorityClean`）；
   - 但 `repoBriefState`（`internal/ui/dashboard.go`）未渲染上述状态，导致如 `infra/self-hosted-compose/reference/bifrost`（`PointerChanged == true`）进了 `Attention` 分组，行尾状态却显示为 `clean`，造成明显误导。
2. **视觉精致度不足**：
   - 当前 `agent-repos tui` 仅使用单根竖线 `│` 与缩进文本，缺少 `lazygit` 式的独立边框面板、焦点高亮边框、整行背景选中条、结构化右栏卡片与着色、以及居中浮动 `which-key` 弹窗和 Toast 反馈。

## Goal

1. **彻底统一分组与状态语义**：任何被归入 `Attention` 的仓库，其行尾状态和右栏预览必须明确展示触发关注的原因（绝不再出现 `Attention` 组内显示 `clean`）。
2. **对标 `lazygit` / LazyVim 面板质感**：用 Lipgloss 将 `agent-repos tui` 升级为精致的现代化终端控制塔，同时严格保证窄终端与 `mono`/无色环境下的可读性和宽度不溢出。

## Scope

### A. 状态一致性 Bug 修复（P0）
- 统一 `repoBriefState` 与 `RepoPriority` / `formatRepoStatusText` 的状态覆盖：
  - 补齐 `IsScanDeferred()`（`deferred` / `按需扫描`）、`HasInspectProblem()`（`timed out` / `scan error`）、`HasLinkProblem()`（`link <status>`）；
  - 补齐 `PointerChanged`（`snapshot` / `快照差异`）；
  - 补齐 `noUpstream`（`no upstream` / `无上游`）、`wrongTarget`（`branch!=<target>`）与其余 `Blocker()` 原因；
  - 在右栏预览的元信息区，明确高亮显示该仓进入 `Attention` 的原因（如父仓子模块快照指针差异说明与推荐操作提示）。
- 补充回归测试断言：**任何 `classifyBrowserGroup(r) == browserGroupAttention` 的仓库，`repoBriefState(l, r)` 绝不允许返回 `clean` / `干净`**。

### B. `lazygit` 风格面板与布局精装修
1. **双栏独立圆角边框面板（Focused vs Unfocused）**：
   - 左栏 `[1] 仓库目录 / Repositories` 与右栏 `[2] 实时预览 / Preview` 均使用圆角边框（`╭─ … ─╮`），标题与项数直接嵌在顶边框线上；
   - 当前焦点面板使用高亮主色边框 + 粗体标题，非焦点面板使用柔和暗灰边框；
   - 支持数字键 `1` / `2`（以及既有 `Tab` / `Ctrl+h` / `Ctrl+l`）直切面板焦点。
2. **顶部工作区状态条（Header Bar）与底部按键胶囊（Footer Bar）**：
   - 顶栏一行展示工作区徽章 + 分组计数胶囊（如 `!4 attention`、`36 clean`、`28 missing`、`1 deferred`、`7 @runtime`），搜索态内嵌高亮搜索输入框；
   - 底栏使用紧凑的按键胶囊（高对比键帽 + 暗灰说明）+ 右侧实时状态 Toast（如同步/克隆/重扫完成反馈）。
3. **左栏树列表精致化**：
   - 选中行采用**整行背景高亮条**（非 `mono` 主题下铺满左栏宽度，避免文字截断参差不齐）；
   - 树形引导线（`▾` / `▸` 折叠图标 + 语义色点/徽章）+ 右对齐状态胶囊；
   - 滚动条指示（如顶边框右侧显示 `3/12` 滚动位置）。
4. **右栏多区块结构化预览与语法着色**：
   - **元信息区**：仓库名、类型徽章（`root`/`clone`/`submodule`/`linked`/`discovered`）、分支 `branch → upstream`、`↑`/`↓` 彩色徽章、远端平台图标与 URL、Tag 彩色标签胶囊、完整描述；
   - **变更文件区**：按 Git porcelain 状态码分色着色（`M` 黄、`A` 绿、`D` 红、`??` 灰蓝、`UU` 红底冲突），支持右栏内选中并查看单仓状态摘要；
   - **最近提交区**：commit SHA 着暗黄色、提交标题高亮白，带清晰小节分隔线；
   - **脚本与快捷操作提示区**：展示声明的 `scripts:` 以及针对当前状态的一句话动作建议（如 `missing` 提示按 `i` 克隆，`dirty` 提示按 `g` 进 `lazygit`）。
5. **居中浮动 `?` `which-key` 快捷键弹窗**：
   - 按 `?` 在屏幕中央叠加圆角边框弹窗（双列分栏排布、高对比键帽），动态反映 `tui.keys` 自定义配置与 `tui.gitTool`。
6. **主题配色层次增强**：
   - 扩展 `uiPalette` 的语义色（面板激活边框、非激活边框、选中行底色、键帽色、Badge 底色），同时兼容 `dark`、`light`、`auto`、`mono` 四种模式，且保证 `mono`/无色模式下依然清晰美观。

## Out of Scope

- 不在 TUI 内重造 hunk 级暂存、交互式 rebase 或文本冲突编辑器（继续通过 `g` 键交接 `lazygit` / `gitui`）。
- 不改动 CLI 非交互表格与 `--json` 协议。

## Acceptance Criteria

- [x] `Attention` 分组内任意仓库绝不再显示 `clean`（`PointerChanged` / `noUpstream` / `wrongTarget` / `Blocker` / `InspectProblem` 均有准确状态标签与右栏说明，带回归单测）；
- [x] 宽屏（`>= 88` 列）呈现双栏独立圆角边框面板、标题嵌框、焦点边框高亮切换、整行选中高亮条、右栏分色变更文件与提交日志；
- [x] 窄屏（`< 88` 列，如 `68×24`）优雅降级为上下堆叠圆角面板，且所有行宽严格 `<= termWidth` 不折行错乱；
- [x] `?` 弹出居中圆角 `which-key` 速查框并动态展示自定义键位与外部工具名（压暗背景叠加渲染，不清空主界面）；
- [x] 修复真机启动时 `WindowSizeMsg` 早于 `textinput.New()` 导致的 `/` 搜索 panic，并补充真机顺序回归单测；
- [x] 上下文感知底栏（分组行隐藏 `g`/`s`/`i`，`missing` 仓隐藏 `g`/`s`，`@runtime` 隐藏 `s`/`i`）；
- [x] 新增单仓动作菜单弹窗（`a` 键，叠画在压暗背景上：打开 `lazygit`、安全快进同步、`fetch`、`push`、子 Shell 打开目录、重扫、克隆、全工作区同步），`g` 键支持 `lazygit` → `gitui` → `tig` → `$SHELL` 优雅降级；
- [x] `go test -race ./...` 与 `golangci-lint run --new-from-rev=HEAD` 全部 `0 issues` 通过，编译 `reposdev` 在真实 `dev-workspace` 实测验收。
