---
type: operation
title: 跨仓并发执行与发布更新
description: 说明 agent-repos exec 受控并发执行模型、环境隔离、输出截断，以及自更新校验与跨平台发版流程。
tags: [operations, exec, concurrency, release, update]
verified:
  - by: host-agent/openwiki-okf-0.2
    at: 2026-12-16T06:39:00.000Z
sources:
  - id: openwiki-source-exec
    resource: repo://exec.go
  - id: openwiki-source-update
    resource: repo://update.go
  - id: openwiki-source-release-sh
    resource: repo://scripts/release.sh
  - id: openwiki-source-release-yml
    resource: repo://.github/workflows/release.yml
generated: { by: "host-agent", at: "2026-12-16T06:39:00.000Z" }
---

# 跨仓并发执行与发布更新

本页覆盖跨仓受控并发命令执行（`exec.go`）、CLI 自更新机制（`update.go`）以及多平台构建与 GitHub Release 发布流水线。

## 跨仓受控并发执行（`exec.go`）

命令形态：`agent-repos exec [path|@group ...] [--exact] [-j N] [--timeout 5m] [--fail-fast] [--json] -- <command> [args...]`。

- **参数分离与无隐式 shell**：`main.go` 通过 Cobra 的 `cmd.ArgsLenAtDash()` 将 `--` 之前解析为多路径/`@group` 选择器，之后直接作为 `exec.CommandContext(repoCtx, cmd[0], cmd[1:]...)` 的参数数组执行，避免跨平台 shell 注入与转义问题（需要 shell 特性时由调用方显式传 `sh -c ...`）。
- **保守默认并发与取消**：默认使用 `defaultExecConcurrency()`（单核 `1`，多核 `max(2, min(NumCPU/2, 4))`），防止单仓测试/构建命令的多核叠加压垮宿主机。支持单仓超时 `--timeout`（默认 `5m`，`0` 关闭）与 `--fail-fast`（首个失败后 cancel 共享上下文，未开始或被中止的仓库记为 `canceled`）。
- **环境与输出保护**：
  - `cleanGitEnv()` 剥离 `GIT_DIR`、`GIT_WORK_TREE`、`GIT_INDEX_FILE`、`GIT_COMMON_DIR`、`GIT_PREFIX`、`GIT_OBJECT_DIRECTORY`，确保各仓在各自 `r.dir` 干净运行。
  - `limitedBuffer` 对每个仓库的 `stdout` 与 `stderr` 分别设 `64 KiB`（`maxExecOutputBytes`）硬上限，超限时置 `truncated: true`。
  - 缺失检出（`r.Missing`）自动跳过并记录 `status: "skipped"`。
- **结果归拢**：借助 `runBounded` 按仓库原顺序输出——文本模式按 `==> <path> (...)` 分段打印、绝不穿插乱序；`--json` 模式返回完整 `execReport`（含成功/失败/超时/取消/跳过计数、并发度、总耗时与逐仓退出码）。任一仓未成功时返回非零退出码（`--json` 走 `reportedError` 避免重复错误行）。

## 自更新机制（`update.go`）

- **版本来源**：正式发布通过 `-ldflags "-X main.version=<tag>"` 注入；`go install` 场景在 `init()` 中读取 `debug.ReadBuildInfo().Main.Version`。仅匹配 `^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$` 的稳定版参与比较。
- **后台更新检查**：仅在交互式 `menu` 刷新远端成功后触发 `updateNotice()`，结果在用户缓存目录缓存 24 小时；设置 `AGENT_REPOS_UPDATE_CHECK=0` 可关闭。无参只读概览与 `plan`/`status` 绝不联网检查更新。
- **校验与备份**：`agent-repos update` 拉取 GitHub Releases 最新稳定版与 `SHA256SUMS`，核对下载二进制的 SHA-256 摘要，安装时在原可执行文件旁保留 `.previous` 备份。

## 跨平台构建与发布链（`scripts/release.sh` + `.github/workflows/release.yml`）

- **构建矩阵**：`scripts/release.sh <vX.Y.Z>` 以 `CGO_ENABLED=0`、`-trimpath -ldflags="-s -w -X main.version=$tag"` 构建 6 个独立二进制（`linux`/`darwin`/`windows` × `amd64`/`arm64`）并生成 `dist/SHA256SUMS`。
- **CI 门禁与自动发布**：推送 `main` 或 PR 触发 `test` job（`go mod verify`、`go vet ./...`、`go test -race ./...`、`go build .`）；推送 `v*` 标签且 `test` 通过后，`release` job 自动构建、验证 `--version` 输出、创建 GitHub Release，并下载上一稳定版实测 `agent-repos update` 自更新与 `.previous` 备份回验。

## 相关页面

- [CLI 控制面与受控并发](../architecture/cli-and-control-plane.md)
- [仓库发现与多选择器引擎](../architecture/discovery-and-selection.md)
- [测试体系与双语本地化](../development/testing-and-i18n.md)
