# 双向同步、确定性交付与多仓 Worktree 视图

仅在需要执行双向 `sync`、`commit`、`push`、防漂移写操作、`@runtime` 排查或 `view` 多仓 Worktree 隔离时阅读本参考。

## 1. 双向同步与只拉区分

- **安全只拉（Agent 默认首选）**：`agent-repos pull --json` 仅拉取快进干净的落后仓，跳过未检出 `missing` 与受阻仓，**绝不推送**。
- **双向同步（仅经用户明确要求双向同步或授权推送时执行）**：
  ```bash
  agent-repos sync --dry-run --json  # 预演待拉取与先子后父待推送仓库
  agent-repos sync --json            # 快进落后仓并推送可安全推送的领先提交
  agent-repos sync --no-push --json  # 仅拉不推（或配置 sync.push=false）
  ```
  - 仓库工作树存在未提交改动时，只要其已提交历史严格领先 `origin/<branch>` 且无冲突、无进行中操作、经 fetch 校验未分叉，`sync` 仍可安全推送已提交内容。
- **严格模式**：需要全仓强一致（如父子联调/CI）或单仓精确同步时，对 `pull` / `sync` 传 `--strict`（或配置 `sync.mode=strict` / `sync.missing=fail`）；`--skip-blocked` 可单次覆盖严格模式。
- **`attention` 处置**：遇到 `conflicts` / `diverged` / `local_changes` / `branch_or_upstream`，直接向用户展示 CLI 的 `options` 与 `recommended` 并等待确认；绝不擅自 `stash` / `rebase` / `merge` / `reset` / 切分支或 `init` 缺失仓。
- **`@runtime` 运行配置仓**：`nextSteps` 提醒存在排除的运行仓时，仅按需提示或经用户确认后执行 `agent-repos status @runtime --json`；绝不读取凭据内容，先区分运行态噪声（建议补 `.gitignore`）与真实配置改动。

## 2. 确定性提交与推送交付

写操作始终遵循 **只读检查 → 计划 → 防漂移显式写入**：

1. **先看计划与指纹**：
   ```bash
   agent-repos plan [范围...] --json
   ```
   读取 `recommended`、`stateFingerprint`、`repoFingerprints` 与 `plans`（含目标顺序、受阻原因与副作用）。
2. **防止状态漂移**：
   将 `plan --json` 返回的指纹传给 `--expect-state <stateFingerprint>`（或 `<path>=<repoFingerprint>`）再执行 `sync`、`commit` 或 `push`。
3. **复杂写操作先预演**：
   `sync`、`commit`、`push`、`mv`、`add`、`adopt`、`run` 均支持 `--dry-run [--json]`。
4. **显式暂存与授权红线**：
   - 按仓库显式暂存（`git -C <repo> add ...`），再用 `agent-repos commit <scope> -m "..."` 提交。
   - 未经用户明确授权，绝不执行 `push`（或 `commit --push`）。
   - 在编程 Agent 会话内不要调用 `agent-repos auto`。

## 3. 多仓隔离 Worktree 视图（`view`）

需要跨多个仓库并行开发特性分支且不打扰现有检出时使用 `view`：

```bash
agent-repos view create <name> <scope...> --dry-run   # 预演隔离多仓 Worktree 视图
agent-repos view create <name> <scope...> --branch feat/<name>
agent-repos view list                                 # 查看现有视图
agent-repos view rm <name>                            # 合并后清理视图
```
