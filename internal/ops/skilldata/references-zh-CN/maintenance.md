# 工作区维护、运维命令与本机调优

仅在执行建仓、纳管、迁移归档、Hook、运行仓链接、日志、遥测统计、CLI 升级或本机扫描调优时阅读本参考。

## 1. 维护命令速查

```bash
agent-repos init --template workspace --git-init          # 用模板初始化新工作区
agent-repos get [path|@group ...] [-r|--no-recursive]     # 按清单拉取缺失仓库（对标 git clone 默认不递归；支持 --include-lazy）
agent-repos add <url|repo> <path> [-r|--no-recursive]     # 登记并克隆单个仓库（--desc "..."、--tag a,b、--lazy）
agent-repos clone <url|path|@group> [-r|--no-recursive]   # 克隆远程 URL（--ref/--fork）或清单路径/@分组（跨层分组/深层路径自动按需仅拉必需祖先）
agent-repos mv <src> archive/<name> --drop                # 移动/归档并安全清理干净检出
agent-repos relocate --from ../forgejo --json             # 默认预演迁入；含子模块/worktree 加 --with-worktrees，需兼容旧路径加 --leave-symlink，确认后加 --apply
agent-repos adopt --dry-run                               # 扫描并纳管未登记的本地仓库
agent-repos catalog --write README.md                     # 原地刷新 README.md 仓库目录区块（自动豁免 --limit 与 --max-tokens）
agent-repos doctor --json                                 # 只读体检工作区、清单、大仓 untrackedCache 与配置
agent-repos status --fresh / --all                        # 绕过只读 scan.cacheTTL 缓存强刷 / 强制检查 scan: explicit 仓
agent-repos hooks status / install / export <repo>        # 管理 worktree 友好的 Git Hook（.githooks、hookPolicies 零污染 LEFTHOOK_CONFIG，或导出独立 lefthook.yml）
agent-repos links list --all / scan / apply --dry-run     # 按需探测并预演跨平台运行仓 linkTemplates 与本机 linkOverrides
agent-repos links apply / doctor / rm <key>               # 显式激活目录映射（写 .git/info/exclude）、体检漂移或安全解绑（不动目标仓文件）
agent-repos run -r qa --resume                            # 从上次中断/失败的批处理任务断点续跑（改过代码的仓自动重跑）
agent-repos logs last --failed                            # 回查上次失败仓库的完整不截断日志（也支持 logs last <repo> / prune）
agent-repos stats [--days 30] [--web] [--all-apps]        # 查看本机 CLI 操作遥测、Token 体积，或启动本地统计 WebUI 看板
agent-repos update --dry-run / update                     # 自动识别 Homebrew / Scoop / 独立二进制升级，并联动刷新本机全局 Skill（--no-sync-skill 可跳过）
agent-repos skill install --global --lang zh-CN           # 安装或更新本 Skill（支持 zh-CN / en）
```

## 2. 叶子仓元数据与脚本声明

叶子仓可在以下文件声明自身的 `desc`、`tags` 与 `scripts`：
- `.agent-repos.yaml`
- `package.json`（`"agentRepos"` 与原生 `"scripts"`）
- `pyproject.toml`（`[tool.agent-repos]`、`[project].description`、`[tool.poe.tasks]`）

子仓 `desc` 覆盖父仓，`tags` 父子合并去重。

## 3. 本机扫描、输出预算与遥测调优

均写在未跟踪的 `agent-repos.local.yaml` 或 `~/.config/agent-repos/config.yaml`（绝不提交）：

- **拉取递归策略（对标 `git clone` 默认不自动拉取 submodule）**：
  - `clone`、`get`、`init`、`add`、`sync --init` 内置默认**不递归**（`clone.recursive: false`），仅拉取本次直接选中的目标层；需按次覆写时传 `--recursive`（`-r`）或 `--no-recursive`（也支持环境变量 `AGENT_REPOS_CLONE_RECURSIVE`）。
  - 当前根工作区的 `agent-repos.yaml`（以及 `init --template workspace / monorepo-hub / hybrid-submodules` 默认模板）支持共享声明 `clone:`（如 `recursive: true`、`recursiveByPlatform: { github: false }`、`recursiveByPath: { "reference/**": false }`），本机 `agent-repos.local.yaml` 与全局 `~/.config/agent-repos/config.yaml` 仍可按分层覆写；**仅当前根工作区清单生效，被克隆的子仓或外部仓自带的 `agent-repos.yaml` 绝不参与，无法反向提权**。
  - 策略按每一层仓库独立判定（例如 `gitea` 父仓可拉取直接挂接的 `github` 子模块，但不会继续钻进该 `github` 子模块内部）。因策略跳过的嵌套子仓/子模块不会静默吞掉，CLI 文本与 JSON `skippedNested` 均会给出数量、策略来源与补拉命令（如 `agent-repos get --recursive <path>`，对已检出父仓可幂等补齐）。
  - 父仓尚未检出时，直接执行跨层 `@分组` 或深层路径（如 `agent-repos clone @vaults`、`clone hubs/ek/career`）会自动按需仅拉取必需的祖先父仓，不会顺带拉取未选中的兄弟仓。
- **扫描调优**：
  - `scan.timeout`（默认 `15s`，`--scan-timeout` 覆盖）
  - `scan.concurrency`（`auto` 或 `1–32`）
  - `scan.cacheTTL`（默认 `0` 关闭；开启后只读视图标注 `cached`，`--fresh` 强刷，写/规划命令永不信缓存）
  - `scan.explicit` / 共享 `scanExplicit`（支持嵌套清单声明并自动限定在其自身子树内；参考大仓无参折叠跳过，显式指定、`--all` 或 `.git`/子模块指针变动时自动唤醒）
  - `sync.explicit` / 共享 `syncExplicit`（支持嵌套清单声明并自动限定在其自身子树内，或单仓 `sync: explicit` / `sync: default`：无范围 `sync`/`pull`/`status --fetch` 始终跳过网络同步，即使存在本地改动也不连网 fetch，显式指定路径/分组或 `--all` 才同步）
- **输出预算护栏**：`ui.maxTokens` / `AGENT_REPOS_MAX_TOKENS` / `--max-tokens`（`--json` 与非 TTY 默认 `2000`，`0` 表示关闭）。
- **本机遥测**：`telemetry.enabled`（或 `DO_NOT_TRACK=1` / `AGENT_REPOS_TELEMETRY=off` / `--no-telemetry`），`telemetry.dir`（`AGENT_REPOS_TELEMETRY_DIR`，自定义目录会自动登记给 `cli-telemetry serve`）。

## 4. 运行态 `linkTemplates` 与 `linkOverrides`

- 共享运行项候选声明在 `agent-repos.yaml` 的 `linkTemplates`（默认 `policy: explicit`；支持 Git 运行仓及 `kind: dir` 非 Git 目录如 `~/.agents`，支持 `search` 跨仓检索且 Git 操作自动跳过）。
- 本机路径覆盖/禁用与旧版 `links` 写在未跟踪的 `agent-repos.local.yaml`（`linkOverrides` / `links`）。
- `explicit` 运行项在 `list`/`status` 可见，但 `sync`/`commit`/`push`/`exec`/`run`/`search`/`hooks`/`plan` 须通过 `@runtime`、`live/...` 或 `--kind linked` 显式选中；目录链接不控制编辑器索引或沙箱权限。
