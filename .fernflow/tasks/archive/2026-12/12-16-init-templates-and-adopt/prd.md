# init 脚手架模板、多远端纳管与复杂嵌套多仓接入讨论

## Goal

围绕「把几十个异构仓库（Gitea + GitHub 多远端、monorepo、monorepo + submodule、以及像 `agent-hub` 这样的多层嵌套仓）统一装进一个个人父仓」的真实场景，讨论：
1. `agent-repos init` 提供多套开箱即用的工作区模板供选择（含交互选择与 `--template <name>` 非交互参数）；
2. 扫描并纳管已有本地仓库（`adopt` / `init --scan`），自动识别多远端前缀、区分已有 `.gitmodules` 与独立 clone、按直接父仓分层归属（不破坏嵌套子仓自己的 `.gitmodules`/`repos.yaml`）；
3. 增量加仓命令（`add`）与脚手架创建（支持在空目录一步 `git init`）。

本任务仅讨论收敛方案，暂不实施代码。

## 真实复杂场景核实（来自 `agent-hub` 与个人多仓形态）

- **多远端混排**：个人仓库同时分布在自建 Gitea/Forgejo 与 GitHub（SSH / HTTPS 混用）；公司 GitLab 项目应单独隔离，不混入个人父仓。
- **异构仓库并存**：
  - 单体工具仓（如 `agent-repos`）；
  - 普通 monorepo（单 Git 仓内含多包）；
  - monorepo + submodule 混合仓（如 `media-kit` 内挂 `cuedock`）；
  - 多层嵌套父仓（如 `agent-hub` 自身带 `.gitmodules`，下辖 `agent-config/*`、`knowledge/*`、`media-kit`、`workflows/trellis` 等，且子仓还有自己的 `.gitmodules`）。
- **与现有架构的天然契合点**：`agent-repos` 本身遵循「每个仓库只声明自己的直接子仓」（`manifest.go`）且递归兼容 `.gitmodules` + `repos.yaml` 混用。因此总父仓只需在 `repos.yaml` 声明 `agent-hub` 这一层，不需要把 `agent-hub` 内部的十几层子仓平铺搬到总父仓，避免跨层声明冲突，同时 `agent-repos` 仍能一键递归发现、筛选和同步整个树。

## 议题一：`init` 模板化脚手架

| 模板名（草案） | 适用场景 | 预置目录 / `repos.yaml` 内容 |
| --- | --- | --- |
| `minimal` | 最小起步（当前默认行为） | 精简 `version: 1` + `repos: {}` |
| `polyrepo`（或 `workspace`） | 个人/团队几十个仓库总父仓（Gitea + GitHub 多远端） | 预置 `remotes`（如 `gitea`/`github` 占位）、`defaults`、按领域分层 `groups`（`apps`/`tools`/`libs`/`infra`/`docs`/`archive`）与常用 `scripts`（如 `sync-active`） |
| `hybrid-submodules` | 已有 `.gitmodules` 的项目渐进迁移到清单 | 保留已有子模块、生成最小 `repos.yaml` 示范如何逐个追加独立 clone 与分组 |
| `monorepo-hub` | 含多个 monorepo 与子服务仓的研发中心 | 预置 `scripts`（跨仓 `test`/`lint`/`check`）与按活跃时间筛选脚本示例 |

- 交互终端运行 `agent-repos init`（在空目录或未初始化目录）可按模板选择；非交互/Agent 通过 `agent-repos init --template <name>` 确定性创建；可选 `--git-init` 在非 Git 目录直接初始化父仓。

## 议题二：扫描纳管已有本地仓库（`adopt` / `init --scan`）

- 面向“本机已有几十个仓库、不想手工抄 URL”的痛点：
  1. 扫描工作区下直接未纳管的本地 `.git` 仓库（遇到已是 `.gitmodules` 的路径自动跳过，遇到子仓 `.git` 后**停止向下渗透**以尊重直接父仓归属原则）；
  2. 自动读取各仓 `remote.origin.url` 与当前分支，聚类高频远端前缀为 `remotes` 别名（如 `gitea`、`github`），按顶层目录自动建议 `groups`；
  3. 默认支持 `--dry-run [--json]` 预览将写入的 `repos.yaml` 与 `.gitignore` diff，确认后再原子写入；
  4. **与 `doctor` 联动**：`agent-repos doctor` 增加只读检查项，发现工作区下存在未在 `repos.yaml` / `.gitmodules` 中登记的本地 `.git` 目录时给出提示（引导执行 `adopt` 纳管或清理临时目录）。

## 议题三：增量加仓（`agent-repos add`）

- `agent-repos add <url> [path] [--branch B] [--remote alias]`：一步完成克隆、写入 `repos.yaml` 和写入直接父仓 `.gitignore` 锚定规则，替代手改 YAML + `init`。

## 议题四：跨父目录外挂仓库（仅限 `repos.local.yaml`）与非 Git 目录边界

- **跨父目录外挂仓库（已达成方向共识）**：
  - 共享 `repos.yaml` 严禁引用父目录外路径（保持可移植性与 `checkPath` 路径防逃逸边界）。
  - 在未跟踪、本机受信任的 `repos.local.yaml` 中支持外挂跨目录本地仓库（如 `links` / `externalRepos`，可指向单个外部仓库或临时目录），标记为独立来源类型（如 `kind: "linked"`），参与 `status` / `plan` / `sync` / `commit` / `push` / `exec` / `run` / `workspace`，但**不参与父仓 `init` 克隆或 `.gitignore` 写入**。
- **非 Git 目录边界（已达成方向共识）**：
  - 分组中间容器目录（如 `apps/`、`tools/`，本身无 `.git` 但下辖 Git 子仓）已原生支持。
  - 纯非 Git 叶子普通目录不作为 `repository` 纳管（避免污染 Git 状态契约与 `--json`）；父仓内的普通脚本/文档目录天然归根仓 `.` 的 Git 管理。

## 待讨论问题

1. **模板清单**：上述 3～4 个模板（`minimal`、`workspace`/`polyrepo`、`hybrid-submodules`、`monorepo-hub`）是否贴合需求？是否需要交互式向导问答（如询问主远端前缀）还是静态模板即可？
2. **纳管命令形态**：扫描纳管已有仓库更倾向做成 `agent-repos init --scan`（归入初始化心智），还是独立子命令 `agent-repos adopt` / `import`？
3. **多层嵌套父仓（如 `agent-hub`）**：总父仓纳管 `agent-hub` 后，内部已有 `.gitmodules` 保持原样还是后续逐步转为 `agent-hub/repos.yaml`？（目前 `agent-repos` 原生支持“外层清单 + 内层子模块”混用，可零改造成本直接接入。）
