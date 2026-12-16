---
type: architecture
title: 仓库发现与多选择器引擎
description: 解释自动向上寻根、repos.yaml 与 .gitmodules 双模式发现、路径安全校验、逐层并发扫描以及排除与动态 Git 筛选引擎。
tags: [architecture, workspace, manifest, git, filters]
verified:
  - by: host-agent/openwiki-okf-0.2
    at: 2026-12-16T08:03:00.000Z
sources:
  - id: openwiki-source-workspace
    resource: repo://workspace.go
  - id: openwiki-source-filter
    resource: repo://filter.go
  - id: openwiki-source-manifest
    resource: repo://manifest.go
  - id: openwiki-source-git
    resource: repo://git.go
generated: { by: "host-agent", at: "2026-12-16T08:03:00.000Z" }
---

# 仓库发现与多选择器引擎

工作区拓扑完全从本地 Git 仓库、`.gitmodules` 和各层 `repos.yaml` 实时发现，不依赖数据库或共享仓库池。

## 子目录自动寻根（`workspace.go`）

`resolveWorkspaceRoot(dir, explicit)` 在未显式传入 `-C`/`--directory` 时从当前目录向上遍历祖先 Git 根，优先选取**最外层且其 `repos.yaml` 或 `.gitmodules` 实际管辖当前路径前缀**的工作区根（避免误跳到无关祖先目录），否则退回最近的 Git 工作树根；显式传 `-C` 时严格使用指定目录不上跳。

## 双模式子仓解析（`manifest.go` + `git.go`）

每个仓库只声明直接子仓，`manifest.children(dir)` 合并两类来源：

1. **Git 子模块（`git.go` 的 `submodules`）**：读取 `.gitmodules` 的 `path`/`branch`/`update` 并尊重本机 Git 配置覆盖；`update=none` 纳入 `workspace.skipped`。
2. **清单独立克隆（`manifest.go` 的 `loadManifest`）**：严格校验 `repos.yaml` 为普通文件（<= 1 MiB）、单文档、`version: 1`、`KnownFields(true)`；`agent` 下仅允许三个共享提示词键；`scripts` 支持字符串、参数数组与对象（`desc`/`cmd`/`scope`/`timeout`/`failFast`）三种严格校验形态，且仅由显式 `agent-repos run` 读取执行。
3. **路径与来源边界**：同一路径不能同时属于 `.gitmodules` 与 `repos.yaml`；`checkPath` 拒绝逃逸与非法字符；禁止跨层声明。

## 逐层受控并发发现与单仓 Git 检查

- `discoverWithConcurrency` 在 `init == false && limit > 1` 时走 `discoverConcurrent` 按层并发执行 `inspect()`/`loadManifest()`/`children()`/`indexPin()`，最后严格按 **DFS 前序** 扁平化拼装，硬限制 16 层深度与 1024 个仓库；初始化路径继续走串行 `visit()`。
- `gitContext` 剥离 Ambient `GIT_*` 环境变量；`inspect()` 使用 `git status --porcelain=v2 -z` 与 `git diff --cached --raw -z` 精确分离暂存文件、冲突路径（含冲突 gitlink）、未暂存与未跟踪文件列表。

## 统一筛选引擎：排除与动态条件（`filter.go`）

`selectAndFilter(ctx, selectors, rf, localLimit)` 为全部多仓命令提供统一筛选：

- **静态正选与 `!` 排除**：位置参数支持多路径、glob、`@group` 与 `!` 排除前缀（`!apps/legacy`、`!@docs`、`!.`）；全排除时自动以全工作区为基集；`!.` 仅精确排除根仓 `.`。引用不存在的 `@group` 立即报错。
- **动态具名过滤（取交集 `AND`）**：
  - 零额外 Git 调用：`--dirty`、`--clean`（与 `--dirty` 互斥）、`--staged`、`--behind`（非 `sync` 命令）、`--ahead`、`--branch <pattern>`、`--kind <root|clone|submodule>`。
  - 按活跃时间：`--since <30d|2w|24h|YYYY-MM-DD|RFC3339>`，仅在显式传入时通过 `runBounded` 并发执行 `git log -1 --format=%ct` 过滤最新提交时间。
- **0 命中行为**：静态范围合法但动态筛选命中 0 仓时，查询命令、`list` 与 `exec`/`run -r` 返回退出码 `0` 与清晰空结果（JSON 为 `[]`）。

## 相关页面

- [CLI 控制面与受控并发](cli-and-control-plane.md)
- [只读预演与状态防漂移](../concepts/planning-and-drift.md)
- [跨仓并发执行与发布更新](../operations/exec-and-release.md)
