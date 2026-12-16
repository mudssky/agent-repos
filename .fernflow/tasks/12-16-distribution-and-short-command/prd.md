# 多渠道发布（GoReleaser / Homebrew / Scoop）、`repos` 短命令与 Windows 兼容收口

## 背景

`agent-repos` 已具备 GitHub Releases（6 平台二进制 + `SHA256SUMS`）与 `go install` 发布能力，但仍存在以下体验与分发缺口：

1. **命令较长**：`agent-repos`（11 字符带横杠）作为项目名和配置文件名（`agent-repos.yaml`）清晰不冲突，但日常终端高频输入偏长。用户已确定短命令名为 **`repos`**。
2. **包管理器分发缺失**：macOS/Linux 用户希望通过 Homebrew（`brew install`）安装，Windows 用户希望通过 Scoop / 安装脚本安装，无需依赖本地 Go 工具链。
3. **Windows 兼容小缺口**：`internal/ops/skill.go` 在给 `~/.claude/skills/agent-repos` 建软链时直接调用 `os.Symlink`，未开开发者模式的 Windows 可能因权限失败。

---

## 目标与设计要点

### 1. 短命令 `repos`（零膨胀、跨平台无权限痛点）
- **保留规范名**：仓库名、Go module、配置名（`agent-repos.yaml` / `.agent-repos.yaml` / `agent-repos.local.yaml`）与主二进制名保持 `agent-repos`。
- **提供 `repos` 短入口**：
  - **Linux / macOS（本机安装、Homebrew、`install.sh`）**：通过软链 `repos -> agent-repos` 提供（Homebrew Formula 使用 `bin.install_symlink "agent-repos" => "repos"`）。
  - **Windows（Scoop / `install.ps1`）**：Scoop 原生生成 `repos.exe` shim（`"bin": ["agent-repos.exe", ["agent-repos.exe", "repos"]]`），无需管理员或开发者模式软链权限。
  - **CLI 行为一致**：`completion` 与 `update` 兼容以 `repos` 或 `agent-repos` 任意入口调用；本地 `.agent-repos.yaml` 的 `install` 脚本同步维护 `~/.local/bin/repos -> agent-repos`。

### 2. GoReleaser 自动化多渠道发布
- 新增 `.goreleaser.yaml`，每次推送 `vMAJOR.MINOR.PATCH` 标签时由 GitHub Actions 自动执行：
  1. 构建 6 平台（`linux`/`darwin`/`windows` × `amd64`/`arm64`）压缩包与独立裸二进制（兼容旧版 `agent-repos update` 自升级下载格式）+ `SHA256SUMS`。
  2. 发布 GitHub Release（保留自升级验证）。
  3. 自动推送 Formula 更新至 `mudssky/homebrew-tap`（含 `repos` 软链与 shell 补全安装）。
  4. 自动推送 Manifest 更新至 `mudssky/scoop-bucket`（含 `repos` shim）。
- 可选提供仓库内轻量脚本 `scripts/install.sh` / `scripts/install.ps1`（拉取 GitHub Releases 并校验 `SHA256SUMS`，同步建 `repos` 入口）。
- 后续可选扩展：Winget（`microsoft/winget-pkgs`）。

### 3. Windows 兼容收口与小修复
- `internal/ops/skill.go`：`--global` 维护 `~/.claude/skills/agent-repos` 时，若 `os.Symlink` 失败（典型为 Windows 非开发者模式），自动降级为复制 `SKILL.md` 到 `~/.claude/skills/agent-repos/SKILL.md` 并在报告中如实标注。
- 修正 `internal/i18n/locales/zh-CN.yaml` 中 `skill.install_done` 占位符语序（`Skill (%s) %s：%s` 与参数顺序对齐）。
- 确认 `agent-repos update` 通过 `repos` 软链调用时能解析真实二进制路径（`filepath.EvalSymlinks`）并正确原地更新。

---

## 待确认项

1. 是否新建 `github.com/mudssky/homebrew-tap` 与 `github.com/mudssky/scoop-bucket` 两个公开仓库，并在 `mudssky/agent-repos` 配置推送用的 Fine-grained PAT（如 `HOMEBREW_TAP_GITHUB_TOKEN`）？
2. 是否同步提供 `scripts/install.sh` 和 `scripts/install.ps1`？
3. `SKILL.md` / `SKILL.zh-CN.md` 中主示例命令继续写 `agent-repos`（顶部注明可用短名 `repos`）还是改为 `repos`？
