# Neovim / LazyVim 风格双栏可交互控制塔 TUI 与自定义快捷键

## Goal

将 `agent-repos` 交互式 TUI（`agent-repos` / `agent-repos menu`）升级为面向人类的多仓控制塔：
- 左栏为可折叠分组树（默认折叠干净、未克隆 `missing`、归档/延迟参考、运行仓 `@runtime`，首屏聚焦待处理仓）；
- 右栏为防抖异步实时预览（元信息、变更文件列表、最近提交记录）；
- 全套快捷键向 Neovim / LazyVim 文件浏览器看齐（`h/←` 折叠与回父组、`l/→` 展开、`j/k/gg/G/Ctrl+d/u` 移动、`za/zR/zM` 折叠、`Tab/Ctrl+h/l` 切栏、`/` 搜索、`?` 动态 `which-key` 速查浮层）；
- `g` 键通过 `tea.ExecProcess` 无缝交接给 `lazygit`（可配置 `tui.gitTool`），退出后秒回原位并仅单仓重扫刷新；
- 所有快捷键支持通过 `tui.keys`（全局或本机 `agent-repos.local.yaml`）自定义并自动校验冲突。

## Scope

1. **配置层（`internal/config`）**：
   - 新增 `tui.gitTool`（默认 `lazygit`）与 `tui.keys`（纯本机/全局配置，支持覆盖任意动作键位列表）；
   - 启动加载时与默认 Neovim KeyMap 合并，检测同上下文重复绑定冲突并报错或告警。
2. **统一键位引擎（`internal/ui/tui_keys.go`）**：
   - 基于 `bubbles/key` 构建单一事实源 `KeyMap`，支持多键序列（如 `gg`、`za`、`zR`、`zM`）与单键组合；
   - `?` 键位速查浮层与底栏提示均从生效 `KeyMap` 动态渲染。
3. **双栏可折叠分组树与右栏预览（`internal/ui/tui_browser.go`, `tui_preview.go`）**：
   - 分组：`待处理 (Attention)`（默认展开）、`干净 (Clean)`、`未克隆 (Missing)`、`归档与延迟 (Lazy/Deferred)`、`运行仓 (@runtime)`（默认折叠）；
   - 支持 `h/←`、`l/→`、`Enter/Space/za`、`zR/zM`、`/` 实时过滤（搜索时自动展开命中分组）、`d`（仅看脏仓）、`m`（显隐未克隆）；
   - 右栏异步防抖（~100ms）加载当前选中仓的 `git status -s` 与最近 8 条 `git log --oneline`，支持 `Tab`/`Ctrl+l` 切到右栏滚动；
   - 窄终端（`< 88` 列）优雅降级为单栏 + 底部详情卡片。
4. **快捷操作与 `lazygit` 交接**：
   - `g`：调用 `tea.ExecProcess` 启动 `tui.gitTool`（默认 `lazygit -p <dir>`；未安装时友好提示），退出后仅单仓 `InspectContext` 快速刷新；
   - `s`：对当前仓执行快速安全同步；`S`：全量 `sync --skip-blocked` 并展示结果摘要；
   - `i`：对当前选中的 `missing`/`lazy` 仓直接执行 `init` 克隆并单仓刷新；
   - `r`：重扫当前仓；`f`：刷新远端状态。

## Acceptance Criteria

- [x] `tui.keys` 与 `tui.gitTool` 配置解析、合并与冲突检测有完整单测；
- [x] 双栏分组树、`h/l` 折叠与回父组、`gg/G/zR/zM`、`/` 搜索、`?` 动态速查浮层均通过 Bubble Tea 模型测试验证；
- [x] `g` 键交接外部工具与单仓回刷路径、`i` 键按需 `init`、`s`/`S` 同步路径完整可用；
- [x] `go test -race ./...` 与 `golangci-lint run --new-from-rev=HEAD` 全部 0 issues 通过。
