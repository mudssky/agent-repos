---
type: architecture
title: 仓库发现与多选择器引擎
description: 解释 repos.yaml 与 .gitmodules 双模式发现、路径安全校验、逐层并发扫描与多路径/--exact 选择器。
tags: [architecture, workspace, manifest, git, selectors]
verified:
  - by: host-agent/openwiki-okf-0.2
    at: 2026-12-16T06:38:00.000Z
sources:
  - id: openwiki-source-workspace
    resource: repo://workspace.go
  - id: openwiki-source-manifest
    resource: repo://manifest.go
  - id: openwiki-source-git
    resource: repo://git.go
generated: { by: "host-agent", at: "2026-12-16T06:38:00.000Z" }
---

# 仓库发现与多选择器引擎

工作区拓扑完全从本地 Git 仓库、`.gitmodules` 和各层 `repos.yaml` 实时发现，不依赖数据库或共享仓库池。根仓 `.` 作为普通 Git 仓库一并参与状态扫描、筛选、同步和提交。

## 双模式子仓解析（`manifest.go` + `git.go`）

每个仓库只声明自己的直接子仓，`manifest.children(dir)` 按如下规则合并两类来源：

1. **Git 子模块（`git.go` 的 `submodules`）**：读取 `.gitmodules` 中的 `path`、`branch`、`update`，并优先读取本机 Git 配置覆盖 `submodule.<name>.update` 和 `submodule.<name>.branch`。标记 `update=none` 的条目置 `skip = true`，纳入 `workspace.skipped` 不再遍历。
2. **清单独立克隆（`manifest.go` 的 `loadManifest`）**：严格校验 `repos.yaml` 为普通文件（上限 1 MiB）、单文档、`version: 1`、`KnownFields(true)`，且 `agent` 下仅允许三个共享提示词键（`commitPrompt`、`resolvePrompt`、`syncPrompt`）。
3. **冲突与路径边界**：
   - 同一相对路径不能同时存在于 `.gitmodules` 与 `repos.yaml`。
   - `checkPath` 拒绝路径逃逸、控制字符、通配符、`.git` 段以及非目录中间节点。
   - 禁止跨层声明（父仓不可直接声明子仓内部已存在 `.git` 的后代路径）。
   - 分支名通过 `git check-ref-format --branch` 校验；`branch: "."` 仅允许用于子模块（继承父仓分支）。

## 逐层受控并发发现（`workspace.go`）

`discoverWithConcurrency(ctx, root, init, limit)` 区分两条路径：

- **初始化路径（`init == true` 或 `limit <= 1`）**：走串行 DFS `visit()`，按父先子后克隆缺失仓库、通过 `checkOrigin` 核对已有检出的 `origin`、通过 `ignoreClone` 为独立 clone 写入直接父仓 `.gitignore`（锚定规则 `/<rel>/`），并在子仓初始化后重扫父仓状态。
- **只读扫描路径（`!init && limit > 1`）**：走 `discoverConcurrent()`，按层（`frontier`）调用 `runBounded` 并发执行每层仓库的 `inspect()`、`loadManifest()`、`children()` 与 `indexPin()`，最后严格按 **DFS 前序** 扁平化拼装 `w.repos`、`w.groups` 和 `w.skipped`。
- **递归保护**：硬限制 16 层深度与 1024 个仓库；发现阶段若父仓 `ConflictFiles` 含某子模块 gitlink，跳过该冲突子仓以免误报。
- **子模块指针差异**：通过 `indexPin()` 读取父仓 index 的 `160000` gitlink SHA，与子模块当前 `HEAD` 比较得到 `PointerChanged`。

## 单仓 Git 检查与环境隔离（`git.go`）

- `gitContext` 执行系统 `git` 时固定附加 `--literal-pathspecs -c submodule.recurse=false -c fetch.recurseSubmodules=false`，并从子进程环境剥离 `GIT_DIR`、`GIT_WORK_TREE`、`GIT_INDEX_FILE`、`GIT_COMMON_DIR`、`GIT_PREFIX`、`GIT_OBJECT_DIRECTORY`，防止外层 hook 或嵌套环境把操作重定向到错误工作树。
- `repository.inspect()` 使用 `git status --branch --ahead-behind --porcelain=v2 --ignore-submodules=all -unormal -z` 一次采集分支、`HEAD`、上游、领先/落后计数以及未暂存（`unstaged`）与未跟踪（`untracked`）文件列表；再用 `git diff --cached --raw --no-abbrev -z --no-renames --ignore-submodules=none` 精确分离暂存文件（`StagedFiles`）与未合并冲突路径（`ConflictFiles`，含冲突 gitlink），同时保存原始 `index` 快照供 `recheck()` 和状态指纹使用。
- 活动 Git 操作检测检查 `MERGE_HEAD`、`CHERRY_PICK_HEAD`、`REVERT_HEAD`、`rebase-merge`、`rebase-apply`、`sequencer`（不将陈旧 `REBASE_HEAD` 误判为活动变基）。

## 多选择器、`--exact` 与 `--files`

- `selectRepos(filters, exact)` 支持传入多个路径、glob 或 `@group`（含嵌套分组 `@child/group`），按工作区发现顺序去重输出。
- 默认模式：路径 `p` 同时匹配精确路径和前缀 `p/` 下的所有子仓；空参数或 `.` 代表全工作区。
- `--exact` 模式：必须至少提供一个选择器，仅精确匹配目标路径本身（不递归子仓），支持单独选中根仓 `.` 或任意中间父仓。任一选择器无匹配立即报错，绝不静默扩大范围。
- `withFiles(repos)` 仅在指定 `--files` 时把内部采集的 `unstaged` / `untracked` 列表填充到导出字段 `UnstagedFiles` / `UntrackedFiles`，避免默认 JSON 输出膨胀。

## 相关页面

- [CLI 控制面与受控并发](cli-and-control-plane.md)
- [只读预演与状态防漂移](../concepts/planning-and-drift.md)
- [同步交付模型与执行回执](../concepts/delivery-and-sync.md)
