# 搭建 `agent-repos` 中英双语 GitHub Pages 官网与在线演示页

## Goal

为 `github.com/mudssky/agent-repos` 建设一套现代、高质感、可自动部署的 **GitHub Pages 官网与文档站**（`https://mudssky.github.io/agent-repos/`），采用 **Astro + Starlight + Tailwind CSS v4** 架构，融合「多仓控制塔（Control Tower / Mission Telemetry）」深色终端视觉美学，提供中英双语无缝切换、沉浸式 TUI 交互演示、一键安装复制栏、结构化文档与 Pagefind 全文搜索，以及双语宣传片在线播放槽位。

## Architecture & Visual Direction

- **技术栈**：独立 `website/` 目录内的 Astro 7 + `@astrojs/starlight` + Tailwind CSS v4（`@astrojs/starlight-tailwind`）+ 本地打包的 `@fontsource-variable/space-grotesk` 与 `@fontsource-variable/jetbrains-mono`（零外链字体请求，纯静态构建）。
- **视觉语言**：以东京夜深色终端控制塔（TokyoNight / Control Tower Telemetry）为基底，搭配战术坐标网格、微弱祖母绿/天青遥测光晕、1px 精细高光边框、键盘键帽徽标与双栏终端实景舞台；保留 Starlight 深/浅色模式切换能力（首次访问默认暗色）。
- **单源素材复用**：通过 `website/scripts/sync-assets.mjs` 在 `predev`/`prebuild` 阶段同步 `docs/assets/` 下的脱敏 GIF/PNG（以及后续 `PV-008` 的 MP4/VTT）到 `website/public/media/`（已 `.gitignore`），避免 Git 仓库内二进制资产重复存储。
- **双语路由**：Starlight 原生 `locales`（英文根路径 `/` + 简体中文 `/zh-cn/`），顶栏语言切换 + 首次访问首页自动识别中文浏览器语言（尊重用户手动切换偏好）。

## Scope

1. **炫酷 Splash 官网首页（EN `/` & ZH `/zh-cn/`）**
   - **Hero 首屏**：遥测状态栏（`v0.12.0 · CONTROL TOWER ONLINE`）、渐变主标语、核心标签、一键复制多平台安装条（Homebrew / Shell / PowerShell / Scoop，附短命令 `repos` 说明）、交互式终端控制塔演示舞台（支持在「实时 TUI 动图」「Live Grep 模态框」「双栏概览」三视图间切换 + 快捷键 HUD 提示条）。
   - **工作区拓扑蓝图**：可视化展示 `agent-repos.yaml` + `agent-repos.local.yaml` 如何同时编排活跃仓库、延迟参考仓（`reference/*`）、非 Git 本地运行目录（`kind: dir`）与多仓 Worktree 视图（`view`）。
   - **Bento 核心能力矩阵**：6 卡片非对称网格，涵盖双栏控制塔 TUI、先预演后执行与 `sync --skip-blocked`、编程 Agent `--json` 协议与内置 Skill、Runtime Links（`kind: repo/dir`）、Worktree 多仓视图、多平台快捷克隆与 70+ 仓性能分层。
   - **Human vs Agent 双模式切换演示**：交互对比人类键盘控制塔与 Agent 确定性 JSON 工作流。
   - **双语宣传片在线播放舞台**：原生支持 EN / 中文视频流切换与 WebVTT（`.vtt`）字幕挂载（通过 `src/data/media.ts` 配置）；在 `PV-008` 视频成片接入前以互动 TUI 演练剧场优雅兜底，不出现残缺占位。
2. **结构化中英双语文档（Starlight Sidebar + Pagefind 搜索）**
   - 快速开始（安装、`init`/`adopt`/`clone`）
   - 控制塔 TUI 指南（键位速查、鼠标交互、流式 Live Grep、脚本检索、自定义配置）
   - 清单与运行链接（`agent-repos.yaml`、`agent-repos.local.yaml`、分组筛选、`kind: repo` / `kind: dir`）
   - 安全同步与多仓视图（`plan`、`sync --skip-blocked`、`relocate`、`mv`、`view`）
   - 编程 Agent 集成（`--json` 契约、安全边界、内置 Skill）
   - CLI 命令与短别名速查表
3. **自动化部署与 README 联动**
   - 新增 `.github/workflows/pages.yml`（仅监听 `website/**`、`docs/assets/**`、`.github/workflows/pages.yml` 与手动 `workflow_dispatch`，不干扰 Go CLI `release.yml`）；
   - 在 `README.md` 与 `README.zh-CN.md` 顶部补充官网与在线文档链接。

## Acceptance Criteria

- [x] `website/` 静态构建通过（`pnpm build`），桌面端与移动端无横向溢出，EN `/` 与 ZH `/zh-cn/` 页面结构对称无漏翻。
- [x] 一键复制安装栏、Hero 三视图终端舞台、Human/Agent 切换演示与双语视频播放器组件均可正常交互（经无头浏览器实拍视觉检查）。
- [x] `.github/workflows/pages.yml` 配置正确，支持 `actions/deploy-pages` 自动部署 `https://mudssky.github.io/agent-repos/`。
- [x] 不影响既有 Go 测试、lint、betterleaks 与 GoReleaser 发布流程。
