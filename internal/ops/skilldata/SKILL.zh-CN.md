---
name: agent-repos
description: 在由 agent-repos 管理的多仓 Git 工作区（包含 agent-repos.yaml、.agent-repos.yaml 或 .gitmodules 的目录）中安全高效地定位仓库、跨仓搜索代码、查询与执行脚本、查看状态计划以及维护清单。Use when 用户在多仓工作区中找仓库、跨仓搜代码（避免 .gitignore 静默跳过或 --no-ignore 扫爆）、查项目的测试/构建/发布脚本、批量执行命令、同步提交推送、归档或纳管仓库。
---

# agent-repos 多仓工作区操作指南

只要当前目录或祖先目录存在 `agent-repos.yaml`、`.agent-repos.yaml` 或 `.gitmodules`，均按本工作流操作。

## 1. 先查清单再动手（严禁在根目录盲扫）

**不要**通过全盘遍历目录来猜测有哪些仓库，也**不要**先翻 CI workflow 猜测试/构建/发布命令——直接查清单与可执行脚本（纯清单读取，不触发 `git status`）：

```bash
agent-repos list                    # 轻量仓库路径列表（大工作区最省上下文的首选总览）
agent-repos catalog [范围] --json    # 查仓库路径、说明(desc)、标签(tags)、远端与分支（大工作区建议带 @分组/--tag）
agent-repos run -l <repo|@group>    # 查各仓可执行脚本（自动兼容 .agent-repos.yaml、package.json、pyproject.toml）
agent-repos list --tag <tag>        # 按标签筛选仓库（支持通配符）
agent-repos list @<group>           # 按分组筛选仓库
agent-repos status <scope> --json   # 延迟检查（仅对命中仓库执行 git status）
```

- **查仓库**：大工作区优先用 `agent-repos list` 或带范围的 `agent-repos catalog <范围> --json`（除非确实需要全量元数据，避免无筛选直接输出全仓 `catalog --json` / `status --json`）。
- **查测试/构建/安装/发布入口**：先跑 `agent-repos run`（当前仓）或 `agent-repos run -l <路径|@分组|--tag> --json`。
- **上下文边界与 Worktree 隔离**：跨仓定位/搜代码/全局协作时留在工作区根；聚焦单仓开发时直接 `cd` 进目标子仓（或领域父仓）收窄上下文；需要多仓并行特性分支隔离且不打扰现有检出时，使用 `agent-repos view create <name> <scope...>` 创建隔离 Worktree 视图。
- **对标 `pnpm` 的就近工作区解析**：
  - 在嵌套聚合父仓（如 `hubs/agent-hub`）或其子仓内运行 `agent-repos`，默认停在**最近一层**工作区根，不越界到最外层总仓。
  - 在子仓内运行 `agent-repos run [脚本]` 优先执行当前仓自身脚本（无则回退父仓）；`agent-repos run -w [脚本]` 显式针对父工作区根；`agent-repos exec -w -- <命令>` 在父工作区根执行临时命令；加全局 `--top` 跳至最外层总工作区；`agent-repos root` 输出当前解析到的根路径。
- 进入具体子仓或 `hubs/*` 领域父仓后，遵循该仓库自身的 `AGENTS.md` / `CLAUDE.md` / 领域规范。

## 2. 多仓 CLI 避坑规则

独立子仓路径都写在父仓 `.gitignore` 中（如 `/apps/foo/`），在根目录直接跑常规 CLI 会出现隐蔽陷阱：

| 场景 | 常见陷阱 | 正确做法 |
| --- | --- | --- |
| **跨多仓搜索代码** | 在根目录直接跑 `rg <pat>` 或 `rg <pat> apps/` 会被 `.gitignore` 静默跳过返回空；加 `rg --no-ignore` 会连带 `node_modules/` 与全部仓库扫爆 | 使用 `agent-repos search [范围...] -- <rg参数>`（别名 `grep`；遵守各子仓 `.gitignore`、嵌套父仓自动去重、退出码 `1` 记为 `no_match` 不报错） |
| **单仓搜索 / 找文件** | 在根目录不传精确子仓路径跑 `rg` / `fd` | 传精确仓库路径（如 `rg <pat> apps/foo`、`fd <pat> apps/foo`）或进入目标子仓目录 |
| **禁用根目录盲扫命令** | 在根目录执行 `find .` / `grep -r` 会扫穿所有仓、`.git` 与依赖目录 | 始终限定到目标子仓，或改用 `agent-repos list` / `agent-repos search` |
| **跨仓通用命令** | `grep` / `diff` / `git diff --quiet` 返回退出码 `1` 会被 `exec` 判成失败 | `agent-repos exec --allow-exit 1 <范围> -- <命令>` 或 `agent-repos run -r <脚本>` |
| **单仓 Git 操作** | 在根目录直接跑 `git status`/`diff`/`add` 只作用于父仓 | 使用 `git -C <仓库路径> ...` 或切入目标子仓 |
| **GitHub CLI (`gh`)** | `gh` 依据当前目录 remote 推断仓库，在 Gitea 父仓下会报错 | 切入对应 GitHub 子仓，或显式传 `-R owner/repo` |
| **构建 / 测试 / Lint** | 在多仓根目录直接跑 `go test`、`pnpm`、`pytest`、`biome` | 在目标子仓执行，或用 `agent-repos exec` / `agent-repos run -r` |

### `.ignore` 配置约定
- **大型顶层总工作区**（几十个无关项目）：默认不加 `.ignore`，防止误扫无关仓；搜索统一走 `agent-repos search` 或精确路径。
- **高内聚领域父仓**（如 `hubs/agent-hub`、`hubs/eternity-kingdom`）：可在父仓 `.ignore` 写入 `!/<子仓>/` 放开检索，同时子仓自己的 `.gitignore`（如 `node_modules/`）依然生效。

## 3. 安全同步与确定性交付流程

### 日常同步仓库（只拉 `pull` 与双向 `sync`）
- **安全只拉（Agent 默认首选）**：`agent-repos pull` 只拉取快进干净的落后仓、**绝不推送**，自动跳过未检出 `missing` 仓与受阻仓并输出结构化 `attention` 与 `nextSteps`：
  ```bash
  agent-repos pull --json          # 安全只拉：快进干净落后仓，跳过受阻与未检出仓，永不推送
  agent-repos pull --dry-run --json # 仅预演（不修改任何仓库）
  ```
- **双向同步（拉取 + 推送，仅经用户明确要求双向同步或授权推送时执行）**：`agent-repos sync` 先子后父快进落后仓，再推送可安全推送的领先提交（允许工作树有未提交改动，前提是无冲突/无进行中操作且经 fetch 校验未分叉）。可用 `--no-push` 或配置 `sync.push=false` 关闭推送。
  ```bash
  agent-repos sync --json          # 双向同步：快进落后仓并推送领先提交
  agent-repos sync --dry-run --json # 预演待拉取与待推送仓库（不修改任何仓库）
  ```
- **严格同步模式**：需要全仓强一致（如父子联调/CI）或单仓精确同步时，对 `pull` / `sync` 传 `--strict`（也可通过 `sync.mode=strict` / `sync.missing=fail` 持久化配置）；`--skip-blocked` 保留为显式覆盖开关。
- **遵循 CLI 提示向用户确认**：对 `attention` 中的 `conflicts` / `diverged` / `local_changes` / `branch_or_upstream`，直接向用户展示 CLI 给出的 `options` 与 `recommended`，**绝不擅自 `stash`/`rebase`/`merge`/`reset`/切分支或 `init` 缺失仓**。
- **`@runtime` 运行配置仓**：`nextSteps` 提醒存在未纳入的运行仓时，仅按需提示或经用户确认后执行 `agent-repos status @runtime --json`；**绝不读取凭据内容**，先区分运行态噪声（建议补 `.gitignore`）与真实配置改动再决定处理。

### 提交与推送交付
写操作始终遵循 **只读检查 → 计划 → 防漂移显式写入**：

1. **先看计划**：
   ```bash
   agent-repos plan [范围...] --json
   ```
   读取 `recommended`、`stateFingerprint`、`repoFingerprints` 与 `plans`（含目标顺序、受阻原因与副作用）。
2. **防止状态漂移**：
   将 `plan --json` 返回的指纹传给 `--expect-state <stateFingerprint>`（或 `<path>=<repoFingerprint>`）再执行 `sync`、`commit` 或 `push`。
3. **复杂写操作先预演**：
   `sync`、`commit`、`push`、`mv`、`add`、`adopt`、`run` 均支持 `--dry-run [--json]`。
4. **提交与推送红线**：
   - 按仓库显式暂存（`git -C <repo> add ...`），再用 `agent-repos commit <scope> -m "..."` 提交。
   - **未经用户明确授权，绝不执行 `push`（或 `commit --push`）**。
   - 在编程 Agent 会话内**不要调用 `agent-repos auto`**，避免套娃拉起外部 CLI。

## 4. 工作区维护常用命令

```bash
agent-repos init --template workspace --git-init          # 用模板初始化新工作区
agent-repos add <url|repo> <path> --desc "..." --tag a,b  # 登记并克隆单个仓库
agent-repos clone <url> [--ref | --fork]                  # 克隆只读第三方参考仓（reference/...，默认 --ref）或个人 Fork（forks/...）
agent-repos view create <name> <scope...> --dry-run       # 预演多仓隔离 Worktree 视图（配套 view list / rm <name>）
agent-repos mv <src> archive/<name> --drop                # 移动/归档并安全清理干净检出
agent-repos relocate --from ../forgejo --json             # 默认预演迁入；含子模块/worktree 加 --with-worktrees，需兼容旧路径加 --leave-symlink，确认后加 --apply
agent-repos adopt --dry-run                               # 扫描并纳管未登记的本地仓库
agent-repos catalog --write README.md                     # 自动刷新 README.md 仓库目录区块
agent-repos doctor --json                                 # 只读体检工作区、清单、大仓 untrackedCache 与配置
agent-repos status --fresh / --all                        # 绕过只读 scan.cacheTTL 缓存强刷 / 强制检查 scan: explicit 仓
agent-repos hooks status / install / export <repo>        # 管理 worktree 友好的 Git Hook（.githooks、父仓 hookPolicies 零污染 LEFTHOOK_CONFIG 编排，或导出独立 lefthook.yml）
agent-repos links list --all / scan / apply --dry-run     # 按需探测并预演跨平台运行仓 linkTemplates 与本机 linkOverrides
agent-repos links apply / doctor / rm <key>               # 显式激活目录映射（写 .git/info/exclude）、体检漂移或安全解绑（不动目标仓文件）
agent-repos run -r qa --resume                            # 从上次中断/失败的批处理任务断点续跑（改过代码的仓自动重跑）
agent-repos logs last --failed                            # 回查上次失败仓库的完整不截断日志（也支持 logs last <repo> / prune）
agent-repos update --dry-run / update                     # 自动识别 Homebrew / Scoop / 独立二进制并委托升级，升级后联动刷新本机全局 Skill（--no-sync-skill 可跳过）
agent-repos skill install --global --lang zh-CN           # 安装或更新本 Skill（支持 zh-CN / en）
```

- 叶子仓可通过 `.agent-repos.yaml`、`package.json`（`"agentRepos"` 与原生 `"scripts"`）或 `pyproject.toml`（`[tool.agent-repos]`、`[project].description`、`[tool.poe.tasks]`）声明自身的 `desc`、`tags` 与 `scripts`（子仓 `desc` 覆盖父仓，`tags` 父子合并去重）。
- 扫描调优（纯本机 `agent-repos.local.yaml`，不进共享清单）：支持 `scan.timeout`（默认 `15s`，`--scan-timeout` 覆盖）、`scan.concurrency`（`auto` 或 `1–32`）、`scan.cacheTTL`（默认 `0` 关闭，开启后只读视图标注 `cached`，`--fresh` 强刷，写/规划命令永不信缓存）与 `scan.explicit` / 共享 `scanExplicit`（参考大仓无参折叠跳过，显式指定、`--all` 或 `.git`/子模块指针变动时自动唤醒）。
- 共享运行项候选声明写在 `agent-repos.yaml` 的 `linkTemplates`（默认 `policy: explicit`；除 Git 运行仓外也支持 `kind: dir` 非 Git 目录如 `~/.agents`，支持 `search` 跨仓检索且 Git 操作自动跳过），本机路径覆盖/禁用与旧版 `links` 写在未跟踪的 `agent-repos.local.yaml`（`linkOverrides` / `links`）。`explicit` 运行项在 `list`/`status` 可见，但 `sync`/`commit`/`push`/`exec`/`run`/`search`/`hooks`/`plan` 须通过 `@runtime`、`live/...` 或 `--kind linked` 显式选中；目录链接不控制编辑器索引或沙箱权限。
