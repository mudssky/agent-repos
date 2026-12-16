# 归档默认不拉取（lazy）、仓库移动归档（mv）与 CLI/TUI 可定制列（含平台图标）

## 背景与目标

在个人多仓总工作区（如 `dev-workspace`，包含 30+ 跨 Gitea/Forgejo 与 GitHub 的活跃及归档仓库，且顶层按业务职责 `apps/`、`tools/`、`libs/`、`infra/`、`labs/`、`archive/` 混排）落地过程中，暴露出三项核心痛点：

1. **归档/低频仓库不想默认全量拉取**：希望把不常用或已归档仓库保留在 `repos.yaml` 中作为完整索引，但默认 `init` / `sync` 不拉取它们，且 `status` / `menu` 不把未检出的归档仓报为 `missing` 告警；
2. **调整仓库分类或移入归档目录操作繁琐易漏**：手动移动目录后还要同步改 `repos.yaml` 键名、`groups` 显式引用与父仓 `.gitignore` 锚定规则；
3. **跨平台混排时缺乏直观且省空间的远端辨识**：不按平台拆顶层目录后，希望在 `status` / `menu` TUI 中能通过极省空间的平台图标辨识 GitHub / Gitea 等来源，同时允许用户按需定制展示列（可随时隐藏不需要的列）。

本任务作为 `dev-workspace` 路线 B 的前置工具能力。

---

## 需求一：归档目录与“默认不拉取（lazy / optional）”机制

### 配置设计（支持单仓与目录/规则双层声明）
- **单仓声明**：在 `repos.<path>` 中支持布尔字段（候选名：`lazy: true` 或 `autoInit: false`，推荐 `lazy: true` 语义简洁直观）。
- **目录 / 模式规则（强烈需要）**：支持在 `repos.yaml` 中声明按路径模式生效的默认不拉取规则（例如 `defaults` / `rules` 或专门字段如 `lazyPaths: ["archive/*"]`、`archive: ["archive/*"]`），使得把任意仓库放进 `archive/` 目录下时**无需在每个仓库条目重复写 `lazy: true`**，配合 `mv` 移动到 `archive/` 即可自动生效。

### 行为契约
- **`init` / `sync --init`**：
  - 未传路径选择器时，默认跳过所有 `lazy` 且本地未检出的仓库；
  - 显式传入目标路径/分组（如 `agent-repos init archive/old-proj` 或 `agent-repos init @archive`）或传入全局开关（如 `--include-lazy` / `--all`）时，正常执行克隆；
  - **一旦某个 `lazy` 仓库已在本地检出**，则正常参与 `status` / `sync` / `commit` / `push` 等后续操作（除非被 `!@archive` 等选择器显式排除）。
- **`status` / `menu` / `plan` / `doctor`**：
  - 未检出的 `lazy` 仓库不应标记为异常 `missing` 阻塞推荐操作（可标记为独立状态如 `lazy` / `uncloned`，并在普通概览中折叠或仅在 `--all` / `-v` 时展示）。
  - JSON 输出（`status --json` / `plan --json`）保留确定性字段（如 `lazy: true`），不破坏既有非 lazy 仓契约。

---

## 需求二：`agent-repos mv <src> <dst>` 仓库移动与归档命令

### 核心流程
执行 `agent-repos mv <src> <dst>` 时，原子化完成以下操作：
1. **校验**：确认 `<src>` 是当前直接清单 `repos.yaml` 中已声明的 `clone` 仓库（暂不直接改写 submodule，或明确给出提示）、`<dst>` 合法且未冲突、满足路径安全校验（不逃逸父仓根目录）。
2. **移动本地目录**：若 `<src>` 在本地已检出，创建目标父目录并移动整个目录到 `<dst>`；若本地未检出（例如未拉取的 `lazy` 仓），则仅更新配置。
3. **更新 `repos.yaml`**：
   - 将 `repos` 下的键从 `<src>` 重命名为 `<dst>`（注意：若原条目未显式指定 `repo:` 且新路径 basename 改变，需自动保留原 `repo:` 名称以免远端仓库名解析漂移）；
   - 更新 `groups` 中对 `<src>` 的精确路径引用（通配符如 `apps/*` / `archive/*` 无需修改，自动按新路径匹配）。
4. **更新父仓 `.gitignore`**：将直接父仓 `.gitignore` 中的 `/<src>/` 锚定规则替换为 `/<dst>/`。
5. **预演与安全**：支持 `--dry-run [--json]` 预览所有文件与配置变更；移动进 `archive/<name>` 时自动命中上述 `lazy` 路径规则。

### 可选归档清理参数（`--drop`）
- 支持 `agent-repos mv apps/foo archive/foo --drop`（或独立子命令/标志）：移动配置到归档路径后，**先校验本地仓库完全干净（无未提交、无未跟踪关键变更、无未推送领先提交）**，校验通过后安全删除本地工作树释放磁盘空间，仅保留 `repos.yaml` 中的归档索引。

---

## 需求三：CLI / TUI 可定制展示列与 Nerd Font / Unicode 平台图标

### Remote 平台识别与图标渲染
- 根据仓库的 `remote` 别名与解析后的远端 URL（host）识别平台，并映射紧凑图标：
  - **Nerd Font 模式（默认优先，极省空间）**：如 GitHub (`` / ``)、Gitea/Forgejo (`` / 对应 NF 图标)、GitLab (``)、Bitbucket (``)、通用 Git (``)；
  - **Unicode 降级模式**：无 Nerd Font 终端时使用通用 Unicode 符号或紧凑标签（如 `GH` / `GT` / `GL` / `git`，或可配置别名缩写）；
  - **ASCII / 纯文本降级**：当 `NO_COLOR`、`--plain` 或显式配置 `ui.icons: ascii` 时输出纯文本别名（如 `github` / `gitea`），保证管道与 Agent 友好。
- 图标模式支持配置项（如 `ui.icons: auto | nerdfont | unicode | ascii`），可在 `repos.local.yaml` 与 `~/.config/agent-repos/config.yaml` 中设置。

### 可定制展示列（CLI `status` 与 TUI `menu`）
- 允许用户自由配置表格要显示的列及顺序（如 `ui.columns` 配置项，覆盖 `path`、`remote`、`source`/`kind`、`branch`、`status` 等列），例如：
  - 希望精简时可移除 `remote` 或 `source` 列；
  - 在 `menu` TUI 的设置页（`s`）中也可交互开关常用列与图标模式并持久化到 `repos.local.yaml`。
- 同步补充 `--remote <alias>` 筛选标志（可与 `!` 排除组合，如 `--remote github`、`--remote gitea`），与现有筛选器体系保持一致。

---

## 待讨论 / 设计确认点

1. **`lazy` 规则的 YAML 语法**：倾向于在 `repos.yaml` 顶层加 `lazy: ["archive/*"]`（类似 `groups` 模式），还是扩展 `rules` / `defaults` 块？
2. **Nerd Font 自动探测策略**：`ui.icons: auto` 是否默认使用 `nerdfont` 还是 `unicode`（因为终端是否装了 Nerd Font 很难 100% 静态探测，可能需结合配置或 `NERD_FONT` 环境变量）？
3. **`mv` 范围边界**：第一版仅支持同一 `repos.yaml` 父仓内的 `clone` 仓移动，是否足够覆盖 `dev-workspace` 日常调整与归档？

## 验收标准

- `archive/` 下声明的未检出仓默认不被 `init` / `sync` 拉取，也不在 `status` / `menu` 中触发 `missing` 告警；显式指定路径可按需拉取；
- `agent-repos mv apps/foo archive/foo` 正确同步目录、`repos.yaml` 与 `.gitignore`，支持 `--dry-run` 与 `--drop` 安全校验；
- `status` 与 `menu` 支持 `remote` 平台图标列（Nerd Font + Unicode/ASCII 降级）、可定制列显隐配置，以及 `--remote` 筛选；
- 全量单元测试覆盖上述配置解析、边界校验与降级渲染，不破坏 `--json` 向后兼容契约。
