---
type: operation
title: 跨仓并发执行与发布更新
description: 说明 agent-repos exec、repos.yaml 命名脚本 run（根仓与 -r 多态并发）、--stream 流式输出，以及自更新与跨平台发版流程。
tags: [operations, exec, run, stream, release, update]
verified:
  - by: host-agent/openwiki-okf-0.2
    at: 2026-12-16T08:03:00.000Z
sources:
  - id: openwiki-source-exec
    resource: repo://exec.go
  - id: openwiki-source-run
    resource: repo://run.go
  - id: openwiki-source-update
    resource: repo://update.go
  - id: openwiki-source-release-sh
    resource: repo://scripts/release.sh
  - id: openwiki-source-release-yml
    resource: repo://.github/workflows/release.yml
generated: { by: "host-agent", at: "2026-12-16T08:03:00.000Z" }
---

# 跨仓并发执行与发布更新

本页覆盖跨仓受控并发命令执行（`exec.go`）、工作区命名脚本（`run.go`）、自更新机制（`update.go`）以及多平台发版流水线。

## 跨仓并发执行与流式输出（`exec.go`）

`runExecInRepos` 与 `runExecTasks` 为 `exec` 和 `run` 提供统一底座：

- **保守默认并发与环境隔离**：默认采用 `defaultExecConcurrency()`（单核 `1`，多核 `max(2, min(NumCPU/2, 4))`），支持 `-j`/`--concurrency`、`--timeout`（默认 `5m`）与 `--fail-fast`；`cleanGitEnv()` 剥离 `GIT_*` 环境变量；`limitedBuffer` 对单仓 stdout/stderr 各设 `64 KiB` 上限保护。
- **两种输出模式**：
  - 默认与 `--json`：按仓库顺序归拢日志，输出含逐仓退出码、耗时与截断摘要的 `execReport`（任一仓失败退出非零）。
  - `--stream`（与 `--json` 互斥）：通过带共享互斥锁的 `prefixLineWriter` 按 `[<repo-path>] ` 前缀实时逐行输出，整行不撕裂，末尾附统一汇总。

## 工作区命名脚本 `agent-repos run`（`run.go`）

平移 `npm run` 与 `pnpm -r run` 心智，解决根仓无 `package.json` 且跨语言子仓混排的痛点：

- `agent-repos run`（无脚本名）：只读列出根仓（或 `-r` 跨仓）在 `repos.yaml` 中声明的脚本（支持 `--json`）。
- `agent-repos run <name> [-- extra-args]`：默认仅在根仓执行；支持 shell 字符串（Unix 上安全经 `sh -c "<cmd> \"$@\"" -- <extra>` 透传参数）与参数数组两种形态，绝不隐式触发。
- `agent-repos run -r <name> [selectors/filters...]`（或根仓脚本声明了 `scope`）：复用统一筛选器（含 `!` 排除与 `--since`/`--dirty` 等），优先运行各子仓自己 `repos.yaml` 的同名脚本（分仓多态），无覆盖时若根仓声明了 `scope` 则使用集中脚本，均未定义则标记 `skipped`（若全部选中仓均未定义则报错防拼写错误）。
- `--dry-run [--json]`：只读预演命中的仓库、每仓命令、并发上限与超时，不启动任何子进程。

## 自更新与跨平台发布链（`update.go` + `scripts/release.sh` + `.github/workflows/release.yml`）

- `update.go` 仅接受稳定语义版本标签，在交互式 `menu` 刷新后最多每 24 小时检查一次（`AGENT_REPOS_UPDATE_CHECK=0` 关闭），安装前校验 `SHA256SUMS` 并保留 `.previous` 备份。
- `scripts/release.sh <vX.Y.Z>` 以 `CGO_ENABLED=0` 构建 `linux`/`darwin`/`windows` × `amd64`/`arm64` 6 个独立二进制与 `SHA256SUMS`；`.github/workflows/release.yml` 在推送 `v*` 标签后跑全量门禁、构建发布并实测上一稳定版 `update` 自更新。

## 相关页面

- [CLI 控制面与受控并发](../architecture/cli-and-control-plane.md)
- [仓库发现与多选择器引擎](../architecture/discovery-and-selection.md)
- [测试体系与双语本地化](../development/testing-and-i18n.md)
