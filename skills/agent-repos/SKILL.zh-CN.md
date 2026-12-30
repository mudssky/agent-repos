---
name: agent-repos
description: 在由 agent-repos 管理的多仓 Git 工作区（包含 agent-repos.yaml、.agent-repos.yaml 或 .gitmodules 的目录）中安全高效地定位仓库、跨仓搜索代码、查询与执行脚本、查看状态计划以及维护清单。Use when 用户在多仓工作区中找仓库、跨仓搜代码（避免 .gitignore 静默跳过或 --no-ignore 扫爆）、查项目的测试/构建/发布脚本、批量执行命令、同步提交推送、归档或纳管仓库。
---

# agent-repos 多仓工作区操作指南

只要当前目录或祖先目录存在 `agent-repos.yaml`、`.agent-repos.yaml` 或 `.gitmodules`，均按本工作流操作。

## 1. 先查清单再动手（省 Token，严禁盲扫根目录）

直接读清单（零 `git status` 开销），大工作区优先采用精简或限流命令：

```bash
agent-repos list --sort recent --limit 20   # 按近期活跃度倒序看常用仓（最省 Token）
agent-repos catalog --json --compact        # 精简 JSON（仅 path、desc、tags、lazy）
agent-repos catalog @<group> --json         # 按分组或 --tag <tag> 查完整元数据
agent-repos context <repo>                  # 进子仓一步拿齐上下文：父仓注入上下文 + 主指令文档 + 项目级 Skill 索引（遵循 context 策略，--no-policy 可绕过）
agent-repos skills <repo|@group> --compact  # 跨多仓盘点项目级 Skill（L1 仅读 frontmatter；遵循 context 策略，--no-policy 可绕过）
agent-repos run -l <repo|@group>            # 查各仓可执行脚本（.agent-repos.yaml / package.json / pyproject.toml）
agent-repos status --dirty --json           # 仅查脏仓（或限定 <scope> / --sort recent --limit 20）
```

- **统一输出 Token 护栏**：在 `--json` 或非 TTY 模式下默认开启 `2000` Token 上限（`ui.maxTokens` / `AGENT_REPOS_MAX_TOKENS`）。超限时返回退出码 `0` 与 `budgetExceeded: true`、总规模分布及缩小范围 `hints`，按指引加 `--compact`、`@group`、`--limit` 或 `--max-tokens 0` 重试即可。
- **上下文边界与 Worktree 隔离**：跨仓定位/搜代码/全局协作时留在工作区根；聚焦单仓开发时直接 `cd` 进目标子仓（或领域父仓）；需要多仓并行特性分支隔离时使用 `agent-repos view create <name> <scope...>`。
- **对标 `pnpm` 的就近根解析**：在嵌套聚合父仓（如 `hubs/agent-hub`）或其子仓内运行默认停在**最近一层**工作区根（`--top` 跳至最外层，`agent-repos root` 查看当前根，`run -w` / `exec -w` 显式针对父工作区根）。跨入具体子仓或领域父仓前，先运行 `agent-repos context <repo>` 获取其规范与项目级 Skill 索引。

## 2. 多仓 CLI 避坑速查

子仓路径写在父仓 `.gitignore` 中（如 `/apps/foo/`），在根目录直接跑常规 CLI 容易踩坑：

| 场景 | 常见陷阱 | 正确做法 |
| --- | --- | --- |
| **跨多仓搜索代码** | 根目录跑 `rg <pat>` 静默跳过子仓；`rg --no-ignore` 扫爆 `node_modules/` | `agent-repos search [范围...] -- <rg参数>`（别名 `grep`；遵守各仓 `.gitignore`、嵌套去重、退出码 `1` 记 `no_match`） |
| **单仓搜索 / 找文件** | 根目录不传精确路径跑 `rg` / `fd` | 传精确路径（`rg <pat> apps/foo`、`fd <pat> apps/foo`）或进入目标子仓 |
| **禁用根目录盲扫** | `find .` / `grep -r` 扫穿 `.git` 与依赖目录 | 始终限定目标子仓，或改用 `agent-repos list` / `agent-repos search` |
| **跨仓通用命令** | `grep` / `diff` 退出码 `1` 被 `exec` 判失败 | `agent-repos exec --allow-exit 1 <范围> -- <命令>` 或 `agent-repos run -r <脚本>` |
| **单仓 Git / `gh`** | 根目录裸跑 `git` 只看父仓；`gh` 依 CWD 推 remote | 用 `git -C <仓库路径> ...`；切入目标仓执行 `gh` 或显式传 `-R owner/repo` |
| **构建 / 测试 / Lint** | 在多仓根目录直接跑 `go test` / `pnpm` / `pytest` | 在目标子仓执行，或用 `agent-repos exec` / `agent-repos run -r <脚本>` |
| **拉取聚合父仓 / 子模块** | 误以为 `clone`/`get`/`init`/`add` 默认会递归拉齐嵌套仓和子模块 | 对标 `git clone`：**默认不递归**（`clone.recursive: false`）；需递归时传 `--recursive`（`-r`），或关注输出的 `skippedNested` 提示再按需补拉 |

- **`.ignore` 约定**：大型顶层总工作区不加 `.ignore`（统一走 `agent-repos search` 或精确路径）；高内聚领域父仓（如 `hubs/agent-hub`）可在 `.ignore` 写 `!/<子仓>/` 放开检索且保留各子仓 `.gitignore`。

## 3. 默认安全同步与核心红线

```bash
agent-repos pull --json              # Agent 默认首选：安全只拉，快进干净落后仓，永不推送
agent-repos pull --dry-run --json    # 只读预演，不修改任何仓库
agent-repos plan [范围...] --json     # 写操作前先看只读计划与 stateFingerprint
```

- **核心安全红线**：
  - 遇到 `attention`（`conflicts` / `diverged` / `local_changes` / `branch_or_upstream`），直接向用户展示 CLI 给出的 `options` 与 `recommended`，**绝不擅自 `stash` / `rebase` / `merge` / `reset` / 切分支或 `init` 缺失仓**。
  - **未经用户明确授权，绝不执行 `push`、`commit --push` 或双向 `sync`**。
  - 在编程 Agent 会话内**不要调用 `agent-repos auto`**，避免套娃拉起外部 CLI。

## 4. 按需参考（仅在涉及对应任务时读取）

- **双向 `sync`、`commit`、`push`、`--expect-state`、`--strict`、`@runtime` 或 `view` 多仓 Worktree**：阅读 `references/delivery-and-sync.md`。
- **建仓/纳管/迁入（`init`/`add`/`clone`/`mv`/`relocate`/`adopt`）、`hooks`、`links`、`logs`、`stats`、`update` 或本机 `scan.*` 调优**：阅读 `references/maintenance.md`。
