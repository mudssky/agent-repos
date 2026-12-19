---
title: 安全同步与多仓视图
description: 先只读预演再安全落盘、用 sync --skip-blocked 批量快进健康仓库、无损迁入旧克隆，以及跨仓联动 Worktree 视图。
---

`agent-repos` 严格区分**只读观察 / 预演**与**显式写入**，确保大工作区同步绝不覆盖未提交改动或触发意外变基。

## 先预演，再安全同步

```sh
# 1. 只读分析工作区并生成确定性执行计划
agent-repos plan

# 2. 预演快进同步：自动跳过脏仓、分叉仓与未克隆仓
agent-repos sync --skip-blocked --dry-run

# 3. 核对预演结果无误后正式执行
agent-repos sync --skip-blocked
```

开启 `--skip-blocked` 后：
- 所有干净且追踪上游的仓库会按“先子仓、后父仓”顺序安全快进；
- 脏工作区、分叉、冲突或未克隆仓库**绝不强行覆盖**，而是归类进结构化 `attention` 列表并给出推荐操作；
- `lazy`、`scanExplicit` 与 `kind: dir` 条目默认保持不动。

## 灵活范围选择器

`status`、`plan`、`sync`、`exec` 与 `search` 共享同一套范围筛选语法：

```sh
# 按分组或标签选中
agent-repos status @apps
agent-repos sync --dry-run @libs

# 动态时间窗口 + 排除分组 + 只看脏仓
agent-repos status --since 30d '!@archive' --dirty

# 精确命中指定路径（包括根仓 .）
agent-repos status --exact . apps/beacon-api
```

## 无损迁入旧克隆与归档移动

```sh
# 按 Git origin 匹配外部目录中的已有克隆（默认只读预演）
agent-repos relocate --from ../legacy-repos --json
agent-repos relocate --from ../legacy-repos --apply

# 迁移含相对路径子模块与仓内/仓外关联 worktree 的仓库，并在原路径保留兼容软链
agent-repos relocate --from ../legacy-repos --with-worktrees --leave-symlink --json
agent-repos relocate --from ../legacy-repos --with-worktrees --leave-symlink --apply

# 移动或归档受管仓库，同步更新 agent-repos.yaml 与 .gitignore
agent-repos mv apps/old-service archive/apps/old-service
```

- `--with-worktrees`：允许迁移含相对路径子模块与关联 worktree 的仓库；搬迁后自动执行 `git worktree repair`（仓内 worktree 随仓同搬并同步双向指针，仓外 worktree 原地不动仅修指针，缺失项告警跳过，失败自动回滚）。
- `--leave-symlink`：搬迁与 worktree 修复成功后在原源路径保留指向新目录的兼容软链，平滑过渡容器挂载或旧路径脚本引用。

## 多仓联动 Worktree 视图

开发跨仓库特性时，无需在主工作区里反复 `git stash`：

```sh
# 一键跨 3 个仓库创建联动 Worktree 视图
agent-repos view create feat-oauth apps/beacon-api apps/prism-web libs/flux-sdk

# 查看当前活跃视图
agent-repos view list

# 特性合并后一键清理视图
agent-repos view remove feat-oauth
```
