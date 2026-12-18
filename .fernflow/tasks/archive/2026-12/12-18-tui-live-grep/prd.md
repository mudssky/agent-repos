# 控制塔 TUI 跨仓代码搜索（Live Grep）与编辑器跳转

## Goal

在 `agent-repos tui` 控制塔内提供类 LazyVim / Telescope Live Grep 的跨仓代码内容搜索能力：
- 复用既有 `agent-repos search`（底层并发 `rg`，天然遵守 `.gitignore` 并默认跳过 `missing` / `lazy` / `@runtime` / `scan:explicit` 仓）；
- 通过作用域智能收敛与防抖异步执行，避免数十个仓库同时匹配造成刷屏或卡顿；
- 选中命中结果后可预览代码上下文，按 `e` 直接交出终端调用 `$EDITOR`（如 `nvim +<line> <file>`）精准跳转，退出编辑器后秒回控制塔。

## Scope

1. **快捷键与作用域控制（`internal/config/tui.go`, `internal/ui/tui_keys.go`）**：
   - 新增可自定义快捷键 `liveGrep`（默认 `Ctrl+f` 或 `sg`），支持通过 `tui.keys.liveGrep` 覆盖并纳入冲突校验；
   - 智能默认作用域：
     - 存在多选勾选仓时默认仅搜**已选仓（`[batch]`）**；
     - 否则默认搜**当前聚焦仓（`[repo]`）**（若光标在分组行则搜该分组或全工作区）；
     - 弹窗内按 `Tab` 随时在「当前作用域 ↔ 全工作区（`[all]`）」间一键切换；
   - 支持切换忽略大小写（如 `Alt+i` / `Ctrl+t`）与显示命中总数/截断上限提示（如最多展示前 200 条命中，防结果爆炸）。

2. **防抖异步并发检索、逐仓流式出结果与取消（`internal/ops/search.go`, `internal/ui/tui_grep.go`）**：
   - 输入框键入后带 ~150ms 防抖触发异步搜索；新输入自动 `cancel()` 取消上一次未完成 `rg` 子进程；
   - 底层 `ops.SearchOptions` 新增向后兼容的 `OnResult func(SearchResult)` 逐仓回调，Live Grep 通过 channel 流式接收每仓命中并实时刷新标题栏进度（`搜索中 X/Y…`），避免慢仓阻塞首屏结果；
   - **全工作区 2 字符起搜**：当作用域为全工作区且多于 1 个仓库时，输入不足 2 个字符不启动 `rg`，在列表区给出清晰提示（单仓/小批量仍支持 1 字符起搜）；
   - 保持 `Esc` 一次直接关闭弹窗、`↑↓` / `Ctrl+j` / `Ctrl+k` 上下移动。

3. **Telescope 级大占比浮层 + 命中列表 + 动态上下文预览 + `$EDITOR` 跳转**：
   - 压暗背景叠加居中大号圆角浮层（Live Grep 约占 92% 宽 × 86% 高，脚本选择器同步放大至 90% 宽 × 82% 高），空状态与流式过程中弹窗外框保持稳定不跳动；
   - 上方命中列表 `<repo> · <file>:<line>`，下方按可用高度动态扩展代码上下文预览并高亮命中行 `▶`；
   - 按 `Enter` 跳回主界面并定位光标至对应仓库；按 `Ctrl+e`（因弹窗打开即处于输入模式、避免与输入字母 `e` 冲突）通过 `tea.ExecProcess` 打开 `$EDITOR`（自动识别 `nvim`/`vim`/`vi`/`nano` 的 `+<line>` 参数、`hx`/`zed`/`subl` 的 `<file>:<line>` 与 `code`/`cursor` 的 `-g <file>:<line>`），退出后返回控制塔并单仓重扫。

## Acceptance Criteria

- [x] `tui.keys.liveGrep` 配置解析、合并与冲突检测通过单测；
- [x] 防抖异步逐仓流式搜索（含 `搜索中 X/Y` 实时进度）、新查询取消旧 `rg` 进程、全工作区 2 字符起搜保护、`Tab` 切换作用域（当前仓 / 多选仓 / 全工作区）、`Esc` 一次关闭通过模型测试；
- [x] Telescope 级大占比浮层渲染、动态多行上下文预览与 `$EDITOR` 参数拼装具备单元测试覆盖；
- [x] `go test -race ./...` 与 `golangci-lint run --new-from-rev=HEAD` 全部 `0 issues` 通过。
