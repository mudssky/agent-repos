# 控制塔 TUI 鼠标交互支持与可开关配置（`tui.mouse`）

## Goal

为 `agent-repos tui` 提供与 `lazygit` 一致的直观鼠标交互能力，同时兼顾终端原生划选复制文本习惯与外部工具交接兼容性。

## Scope

1. **配置开关（`internal/config/tui.go`）**：
   - 新增 `tui.mouse` 布尔配置项（默认 `true`），可在全局 `~/.config/agent-repos/config.yaml` 或本机 `agent-repos.local.yaml` 关闭以保留终端默认拖选复制；
   - 启动 Bubble Tea 程序时按配置决定是否传入 `tea.WithMouseCellMotion()`；通过 `tea.ExecProcess` 交接给 `lazygit` / `$SHELL` 时由 Bubble Tea 自动暂停并在返回时恢复鼠标模式。
2. **面板与列表命中区（`internal/ui/tui_mouse.go`）**：
   - 宽屏双栏与窄屏堆叠布局统一计算并缓存面板矩形坐标（Header / Left Panel / Right Panel / Footer / Modal）；
   - **左栏（`[1]`）**：单击行选中并触发防抖预览；单击分组行或折叠图标 `▾`/`▸` 切换展开/折叠；在光标所在栏滚轮上/下平滑滚动列表；
   - **右栏（`[2]`）**：单击切换焦点至右栏；滚轮独立上下滚动预览内容；
   - **弹窗（`?` / `a` / `x` / 确认框）**：单击选项选中或直接执行，单击弹窗外部区域关闭弹窗；
   - **底栏**：支持点击常用键帽提示触发对应动作。
3. **测试验证**：
   - [x] 使用 `tea.MouseMsg` 单元测试覆盖宽屏双栏点击、滚轮独立滚动、分组点击折叠、弹窗外点击关闭、底栏点击与 `tui.mouse: false` 配置校验；
   - [x] `go test -race ./...` 与 `golangci-lint run --new-from-rev=HEAD` 全绿通过（`0 issues`）。
