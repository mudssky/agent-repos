# 优化 agent-repos update：包管理器感知更新与消除 GitHub API 403 限流

## Goal

让 `agent-repos update` 能识别当前安装来源（Homebrew、Scoop、独立二进制），在由包管理器安装时自动走对应包管理器更新（不破坏 Cellar/Scoop 元数据），并彻底消除 GitHub REST API 未认证 `403 Forbidden` 限流导致的更新失败与 CI 误报通知。

## Background

1. **包管理器安装与原地替换冲突**：
   - 目前 `internal/cli/update.go` 与 `internal/ops/update.go` 对所有安装方式一视同仁：直接下载 GitHub Release 裸二进制并沿软链覆盖 `os.Executable()` 真实路径。
   - 在 macOS / Linux 通过 Homebrew 安装（如 `/opt/homebrew/Cellar/agent-repos/<ver>/bin/agent-repos`）或 Windows 通过 Scoop 安装时，原地替换会导致包管理器目录版本元数据与实际二进制不一致，还会残留 `.previous` 文件在 Cellar/Scoop 目录中。
2. **GitHub API `403 Forbidden` 限流与 CI 误报**：
   - `v0.8.0` 发布流水线（run `#50078986134`）中，`secret-scan`、`lint`、`test`、GoReleaser 构建、GitHub Release（13 产物）、Homebrew Tap 与 Scoop Bucket 全部成功，唯独最后一步 `Verify self-update against the public release` 匿名请求 `api.github.com/repos/mudssky/agent-repos/releases/latest` 触发共享 runner IP 的 60 req/h 匿名限流（`GitHub release check: 403 Forbidden`），导致整个 workflow 标红并弹出失败通知。
   - `ops.LatestRelease` 目前未发送 `User-Agent`/`Accept` 请求头，也未读取 `GITHUB_TOKEN`/`GH_TOKEN`，且缺乏面向公开 Release 页面的限流降级机制。

## Proposed scope

1. **安装来源识别（Install Source Detection）**：
   - 基于 `os.Executable()` + `filepath.EvalSymlinks` 识别安装来源：`homebrew`、`scoop`、`standalone`（独立二进制）、`dev`（开发态构建）。
   - `agent-repos update --check` 与 `agent-repos update --json` 明确输出 `installSource`（以及包管理器下将执行的命令或升级指引）。
   - 交互式菜单 `UpdateNotice()` 检测到新版本时，按安装来源给出对应提示（如 Homebrew 提示 `brew upgrade mudssky/tap/agent-repos` 或统一的 `agent-repos update`）。
2. **包管理器委托更新**：
   - **Homebrew**：检测到位于 Homebrew Cellar（`/opt/homebrew/Cellar/agent-repos/`、`/usr/local/Cellar/agent-repos/`、`/.linuxbrew/Cellar/agent-repos/` 等）且 `brew` 可用时，拒绝覆盖 Cellar 文件，改为委托 Homebrew 更新（先刷新对应 tap 或执行 `brew update` + `brew upgrade mudssky/tap/agent-repos`；支持 `--dry-run` 预演，处理代理与退出码透传）。
   - **Scoop**：检测到位于 Scoop 目录（`scoop/apps/agent-repos/`）且 `scoop` 可用时，委托 `scoop update agent-repos`。
   - **独立二进制**：保持现有下载 + SHA-256 校验 + 原子替换 + 单份 `.previous` 备份逻辑不变。
3. **消除 GitHub API 403 限流与 CI 误报**：
   - `ops.LatestRelease` 请求 `api.github.com` 时设置规范的 `User-Agent`、`Accept: application/vnd.github+json`，并在存在 `GITHUB_TOKEN` 或 `GH_TOKEN` 环境变量时附带 `Authorization: Bearer <token>`（仅发送给 `api.github.com` 域名，严禁泄漏给重定向或第三方主机）。
   - 无 token 且遇到 `403`/`429` 限流时，自动降级通过 `https://github.com/mudssky/agent-repos/releases/latest` 302 重定向解析最新稳定 tag，并拉取同 tag 下的 `SHA256SUMS` 完成对应平台二进制的严格 SHA-256 校验（不降低安全校验等级）。
   - 优化 `.github/workflows/release.yml` 的 `Verify self-update against the public release` 步骤：注入 `GITHUB_TOKEN: ${{ github.token }}`，并合理处理升级自测（区分旧版未支持 token 的过渡版本与新版验证，避免正式发布产物全部成功后因匿名 API 限流误报整条 CI 失败）。

## Acceptance criteria

- [x] 单元测试覆盖 `homebrew`（Apple Silicon / Intel / Linuxbrew）、`scoop`、`standalone` 路径识别及 `--json` 字段输出；确保 Homebrew / Scoop 安装模式下绝不写入 Cellar / Scoop 目录的二进制或 `.previous`。
- [x] 可控模拟 `brew` / `scoop` 命令验证委托更新流程、非 0 退出码透传、`--check` 只读不执行升级。
- [x] 单元测试模拟 `api.github.com` 返回 `403` / `429`：验证带 token 时正确注入 Authorization（且重定向时不泄漏 token），无 token 时无缝降级至 Web 重定向 + `SHA256SUMS` 校验并完成更新。
- [x] `.github/workflows/release.yml` 更新完成并通过 `qa` 全量门禁；下一版发布流水线不再出现匿名 API 403 误报。

## Boundaries and open questions

已确认设计决策：
- **Homebrew 委托策略**：优先通过 `brew --repo mudssky/tap` 定向 `git -C <tapDir> pull --ff-only` 刷新自建 tap，再带 `HOMEBREW_NO_AUTO_UPDATE=1` 执行 `brew upgrade mudssky/tap/agent-repos`（秒级完成且避免过期 tap 假最新）；若拿不到 tap 仓库路径则回退 `brew update && brew upgrade mudssky/tap/agent-repos`。
- **`--dry-run` 预演**：为 `agent-repos update` 新增 `--dry-run`，展示安装来源和将执行的升级方式/命令，不改磁盘、不触发包管理器。
- **输出透传**：文本模式下将 `brew`/`scoop` 的 stdout/stderr 实时透传给当前终端；`--json` 模式下捕获输出保持 stdout 为合法 JSON。
- **包管理器保护红线**：若二进制位于 Homebrew Cellar 或 Scoop 目录但 PATH 找不到对应命令，直接报错并给出手动升级命令，绝不回退到原地覆盖目录文件。
