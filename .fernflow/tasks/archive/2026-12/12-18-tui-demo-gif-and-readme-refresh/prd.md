# 脱敏演示工作区、TUI 交互 GIF 录屏与中英双语 README 全面更新

## Goal

为 `agent-repos` 准备一套可直接嵌入双语 README、宣传视频与 GitHub Pages 官网的**脱敏演示资产**（完全虚构仓库名与内容，参考 `dev-workspace` 的多分组布局但不暴露任何真实私有仓），并全面刷新 `README.md` 与 `README.zh-CN.md` 至 `v0.12.0` 最新能力。

## Scope

1. **可复现脱敏演示工作区生成脚本（`scripts/demo-workspace.sh` 或临时生成脚本）**
   - 在 `/tmp` 下自动初始化一套完全虚构、结构逼真的多仓工作区（带本地 bare origin 远端）：
     - 参照 `apps/*`、`libs/*`、`infra/*`、`reference/*`、`forks/*`、`archive/*`、`@runtime` 等多分组分层结构；
     - 模拟真实状态分布：待处理仓（含未提交变更、`↑2` 领先提交、`↓1` 落后提交、子模块快照差异）、干净仓、未克隆/lazy 仓、延迟归档仓与 `@runtime` 运行仓；
     - 预置可执行的演示脚本（`package.json` / `.agent-repos.yaml`）和可检索的示例源代码（用于演示 `Ctrl+f` 跨仓 Live Grep 与 `x`/`X` 脚本检索）；
     - 严格禁止出现任何真实个人仓库名、内网域名、Token 或真实路径。
2. **TUI 交互 GIF 与高清截图录制**
   - 优先使用 Charmbracelet `vhs`（`.tape` 脚本可重复录制，结合已安装的 `ffmpeg` 优化体积与帧率）录制 **英文主版 + 中文版**（或至少一套清晰可读的 TUI GIF + 关键帧 PNG 截图）：
     - 场景串联：启动 `agent-repos tui` 双栏控制塔 → `j/k` 浏览分组与右侧实时预览 → `/` 仓名过滤 → `Space` 多选 & `a` 批量动作弹窗 → `X` 全工作区脚本检索大弹窗 → `Ctrl+f` + `Tab` 跨仓流式 Live Grep 代码预览 → `?` 快捷键速查弹窗；
   - 输出存放在 `docs/assets/`（控制单张 GIF 体积适合 GitHub 渲染，避免仓库膨胀）。
3. **双语 README 全面更新（`README.md` & `README.zh-CN.md`）**
   - 顶部保留中英双语互链，并嵌入高清 TUI 演示 GIF；
   - 补齐 `v0.9.0`–`v0.11.0` 新增核心能力文档：
     - `agent-repos tui` 独立控制塔（Neovim 风格键位、`tui.keys`、`tui.gitTool`、`tui.mouse`、批量操作、脚本检索、后台流式 fetch、跨仓 Live Grep + `$EDITOR` 跳转）；
     - `agent-repos clone --ref/--fork` 多平台快捷克隆；
     - 默认折叠 `missing`/`clean`（`ui.showMissing`/`ui.showClean`、`--all`/`--missing`）；
     - `sync --skip-blocked` 安全分流同步与启动扫描加速（`scan.concurrency`/`scan.explicit`/`scan.cacheTTL`）；
     - 显式说明中英语言切换方式（默认 `auto` 自动检测、`--lang zh-CN|en`、`AGENT_REPOS_LANG`、`config --global set ui.language`）。

## Acceptance Criteria

- [x] 脱敏演示工作区脚本可在任意干净环境一键生成并销毁，不包含任何真实个人仓库或敏感信息（通过 `betterleaks` 检查）。
- [x] 生成清晰的 TUI 交互 GIF 与核心界面 PNG 截图，放入 `docs/assets/` 且视觉无截断、无乱码。
- [x] `README.md` 与 `README.zh-CN.md` 同步更新并保持结构对等与顶部互链，覆盖 `v0.12.0` 全部特性与手动语言切换命令。
- [x] 跑通 `qa` 质量门禁（含 `betterleaks`、`go test -race ./...`）。
