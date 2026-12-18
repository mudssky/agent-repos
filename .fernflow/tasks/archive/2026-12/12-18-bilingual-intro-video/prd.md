# 基于 `apps/media-kit` 制作 `agent-repos` 中英双语产品介绍视频（PV-008）

## Goal

在 `/home/mudssky/projects/dev-workspace/apps/media-kit` 既有 Remotion + TTS + CueDock 视频管线中（当前编号排至 `PV-007`），立项 **`PV-008`**，制作面向开源用户的 **`agent-repos` 中英双语产品介绍视频**（中文版 + 英文版各 1 支，约 90–120 秒），用于 README 封面跳转、GitHub Pages 官网在线播放及社媒发布。

## Scope

1. **双语创意与分镜脚本（约 7–8 章，90–120 秒）**
   - 定位：面向「同时维护几十个 Git 仓库的开发者 & 编程 Agent」的多仓控制面 CLI/TUI；
   - 核心叙事结构：
     1. 痛点开场：多仓散落、忘记谁脏了/谁落后、切目录跑脚本/搜代码极度碎片化；
     2. 单文件清单事实源：`agent-repos.yaml` + `clone --ref/--fork` 一键纳管；
     3. 极速只读概览与默认折叠：毫秒级扫描、`missing`/`clean` 自动折叠，一眼直击待处理仓；
     4. Neovim 风格双栏控制塔 TUI：分组折叠树 + 右栏实时预览、`g` 秒进 lazygit、鼠标/键位自由切换；
     5. 跨仓生产力三件套：多选批量操作（`Space`/`V`）、全工作区脚本检索（`X`）、全工作区流式 Live Grep + `$EDITOR` 直跳（`Ctrl+f`）；
     6. 安全同步与 Agent 协作：`sync --skip-blocked` 结构化分流、`--json` 稳定契约与内置薄 Skill；
     7. 收尾 CTA：一行安装（Homebrew / Scoop / install script）+ GitHub 仓库与官网入口。
   - 分别打磨自然地道的中文稿与英文稿（非生硬机翻），同步录入 `apps/media-kit/WORKS.md`。
2. **脱敏录屏素材 & Remotion 画面合成**
   - 复用 `12-18-tui-demo-gif-and-readme-refresh` 的脱敏演示工作区，录制高帧率 CLI/TUI 终端演示片段（严格不含真实私有仓库名）；
   - 在 `apps/media-kit/apps/video/` 中新增 `PV-008` Composition（支持中文/英文双语言 Props 切换与字幕轨）。
3. **双语配音、原创配乐与响度母带（复用 PV-001 V5 成熟规范）**
   - 分别生成中文配音与英文配音（`tools/tts/build.py --per-sentence`），统一归一化至 **−16 LUFS**；
   - 生成匹配节奏的配乐与转场音效，并在 CueDock 中纳入版本化审片管理；
   - 导出成品：
     - 中文版 720p/1080p MP4 + `.srt` + `.vtt`（WebVTT）；
     - 英文版 720p/1080p MP4 + `.srt` + `.vtt`（WebVTT）；
     - 精选高清封面图（poster PNG/WebP，供 README 与官网播放器使用）。

## Acceptance Criteria

- [x] `apps/media-kit` 中建立 `PV-010` 作品目录（因 `PV-008`/`PV-009` 已被占用，按规范顺延为 `PV-010`）并在 `WORKS.md` 登记，含中英双语脚本与分镜（`apps/media-kit` 提交 `793ccc8`）。
- [x] 全片所有终端画面均来自脱敏演示工作区（`acme-workspace`），无任何真实私有仓库或敏感信息（源码/字幕敏感词扫描 `PRIVACY_CLEAN`，`betterleaks` 0 leaks）。
- [x] 中文版与英文版均完成独立配音（青简 `zh-CN-female-fern-01` 同声纹中/英逐句合成）、原创机械节拍配乐（`apps/video/music/agent-repos.mjs`）、Remotion 7 章画面合成、−16 LUFS 响度母带（中文 `-16.00 LUFS / -3.58 dBTP`，英文 `-16.02 LUFS / -2.98 dBTP`）及时间轴对齐字幕（`.srt` + `.vtt`）。
- [x] 输出可供 GitHub Pages 在线播放的 720p MP4 双语成片（中文 `6.1 MiB` / 英文 `6.3 MiB`，托管于 `v0.12.0` GitHub Release）、同源 WebVTT 字幕与 720p 封面图，经 CueDock（`PV-010` `rev 6`）审片确认并上线官网与双语 README（提交 `f1d3e40`，Pages 部署 `#50262531102` 全部返回 `200`）。

## Delivery Record

- **Work ID**: `PV-010` (`PV-010-agent-repos`, `apps/media-kit` commit `793ccc8`)
- **CueDock Review (`rev 6`)**:
  - ZH V1 (`144.10s`): `http://cuedock.internal/?view=review&work=PV-010&version=DQFZYEJVRU7ATTBXV32LBQPKYV`
  - EN V1 (`141.67s`): `http://cuedock.internal/?view=review&work=PV-010&version=T2V6ARVB7XKVU5BIMZU7B7AQ3P`
- **Public Assets & Live Website (`f1d3e40`)**:
  - EN MP4: `https://github.com/mudssky/agent-repos/releases/download/v0.12.0/agent-repos-intro-en-720p.mp4`
  - ZH MP4: `https://github.com/mudssky/agent-repos/releases/download/v0.12.0/agent-repos-intro-zh-720p.mp4`
  - Website Theater: `https://mudssky.github.io/agent-repos/#video-tour` / `https://mudssky.github.io/agent-repos/zh-cn/#video-tour`
