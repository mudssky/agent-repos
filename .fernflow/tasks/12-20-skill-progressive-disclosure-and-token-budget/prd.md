# Skill 渐进披露拆分与大工作区列表省 Token 排序限流策略

> 状态：`planning`（讨论稿，待方案拍板后再进入实现）

## Goal

1. **Skill 渐进披露拆分**：让 `SKILL.md` 保持精简、只常驻高频且安全的日常工作流；把高危/低频的同步推送细节与工作区管理命令下沉到 `references/*.md` 按需加载，并同步升级 CLI 内嵌与 `agent-repos skill install` 的多文件分发能力。
2. **大工作区列表/目录/状态省 Token 策略**：降低 Agent 在几十到上百个仓库的顶层工作区中无筛选调用输出带来的上下文浪费，通过更合理的推荐命令、排序策略（如最近改动/提交优先）与条数限制/精简输出，让高频定位既准又省。

---

## 现状审计与实测数据

在一个约 82 个纳管仓库的真实大型多仓工作区中实测各只读命令输出规模：

| 命令 | 行数 | 字节数 | 估算 Token | 观察结论 |
| --- | ---: | ---: | ---: | --- |
| `agent-repos list` | 82 | 2,221 B | ~600 | 非常轻，全量列出几十个仓库完全可接受 |
| `agent-repos list --json` | 84 | 2,634 B | ~700 | 与纯文本接近，轻量 |
| `agent-repos status` | 57 | 8,281 B | ~2.2k | 中等，默认已按 `priority`（冲突/脏/领先）排序 |
| `agent-repos catalog --json` | 1,098 | 31,850 B | ~8k–10k | **主要 Token 消耗大户**，此前被排在 `SKILL.md` 第 1 条推荐命令 |
| `agent-repos status --json` | 1,547 | 33,813 B | ~9k–10k | 全量展开所有仓库状态字段，无筛选调用开销大 |

**关键发现**：
- 真正容易浪费上下文的不是 `list`（80+ 仓仅 2.2 KB），而是无筛选的 `catalog --json`（31.8 KB）与 `status --json`（33.8 KB）。
- `SKILL.md` 目前约 105 行 / 10.7 KB，虽然总行数不长，但信息密度偏高：日常安全操作与低频/高危运维命令（如 `init`、`add`、`mv --drop`、`relocate --apply`、`adopt`、`hooks`、`links`、双向 `sync`/`commit`/`push`、本机 `scan.*` 调优参数等）全部平铺在首屏上下文里，每次命中 Skill 都会全量注入。
- 现有过滤器已支持 `--since <dur|date>`、`--dirty`、`--clean`、`--missing`、`--staged`、`--ahead`、`--behind`、`--branch`、`--kind`、`--remote`、`--tag`、`--exact`、`@group`、`!exclude`；`status` 已有 `--sort priority|path`。但 `list` / `catalog` / `status` 尚不支持：
  - 按近期活跃度排序（`--sort recent`，按最近提交/工作区修改时间倒序）；
  - 展示条数上限（`--limit <N>`）及截断元数据（`total` / `shown` / `truncated` / `hint`）；
  - `catalog --json` / `status --json` 的紧凑输出模式（如 `--compact` 或 `--fields`）；
  - 可配置的默认排序/限流策略。

---

## Workstream 1：Skill 渐进披露拆分（`SKILL.md` + `references/`）

### 目标分层

- **`SKILL.md`（目标 ~55–65 行，高频安全核心）**：
  1. **Orient First（省 Token 定位）**：首选 `agent-repos list` / 带范围 `catalog @group|--tag --json` / `run -l <scope>`；说明上下文边界（跨仓留根、单仓 `cd` 进子仓、多仓并行隔离用 `view create`）与 `pnpm` 式就近根解析。
  2. **多仓 CLI 避坑表**（保留高价值速查表 + `.ignore` 规则）。
  3. **默认安全同步与只读检查**：只拉 `agent-repos pull --json`、只读预演 `agent-repos plan [scope] --json`、以及最核心红线（绝不私自 `stash/rebase/reset/push`、绝不调用 `agent-repos auto`）。
  4. **按需参考索引（3–4 行）**：明确触发条件，引导 Agent 仅在需要时读取 `references/`：
     - `references/delivery-and-sync.md`：双向 `sync`、`commit`、`push`、`--expect-state` 防漂移、`--strict`、`attention` 处理、`view` 多仓 Worktree 生命周期。
     - `references/maintenance.md`：低频/高危运维命令（`init`、`add`、`clone`、`mv --drop`、`relocate --with-worktrees/--leave-symlink/--apply`、`adopt`、`hooks`、`links` / `linkTemplates`、`update`、`scan.*` 调优）。

### 代码配套改造（`internal/ops/skill.go`）

当前 `internal/ops/skill.go` 仅通过 `//go:embed skilldata/*` 嵌入并安装**单个 `SKILL.md` 文件**，拆分 `references/` 需要同步扩展：
1. **目录与内嵌结构**：支持按语言组织并内嵌 `SKILL.md` + `references/*.md`（需明确英文与中文两套 `references/` 如何存放与按 `--lang` 安装，避免把另一种语言的多余文件装进目标目录）。
2. **安装与升级清理**：扩展 `RunSkillInstall` / `RunSkillStatus` / `update` 自动同步逻辑，安装整个目录树，并在升级或切换语言时清理旧版遗留文件；同时兼容 Windows 无法建软链时的目录拷贝回退（含 Claude Code 链接/同步）。
3. **契约测试**：扩展 `internal/ops/skill_sync_test.go`，确保 `skills/agent-repos/`（含 `references/`）与 `internal/ops/skilldata/` 严格逐文件一致，且 `skill install` / `skill status` / `update` 均覆盖多文件场景。

---

## Workstream 2：大工作区列表/目录/状态的省 Token 排序与限流策略

### 候选能力

1. **排序策略（`--sort` 统一扩展）**：
   - `list` / `catalog` / `status` 统一支持 `--sort`:
     - `path`：按路径字典序（稳定可预期，适合脚本与 `catalog --write README.md`）；
     - `priority`：按异常/活跃优先级（冲突/脏/领先/落后优先，适合 `status`）；
     - `recent`：按**最近活跃度倒序**（优先看最近提交时间或工作树变更时间，把正在开发的常用仓排到最前面）。
   - 性能注意：`list` / `catalog` 默认是零 Git 调用的纯清单操作；若启用 `--sort recent`，需评估最小开销的活跃度信号源（如轻量读取 `.git/logs/HEAD` / `HEAD` ref mtime、或可选走 `scan.cacheTTL` / 最近提交时间，避免把毫秒级 `list` 拖慢到秒级）。
2. **展示条数限制（`--limit <N>`）与截断提示**：
   - 支持 `--limit <N>`（`0` 表示不限制），同时支持配置项（如 `agent-repos.local.yaml` 或 `agent-repos.yaml` 中的默认策略，见下方待讨论问题）。
   - 发生截断时，文本模式尾部提示 `... showing 20 of 82 repos (use --limit 0, @group, or --tag to see more)`；JSON 模式保持明确元数据（如 `total`、`shown`、`truncated`、`hint`），避免 Agent 误以为工作区只有前 N 个仓库。
3. **紧凑输出（面向 Agent 的 `catalog --json` / `status --json`）**：
   - 为 `catalog --json` 提供精简视图（如 `--compact` 或 `--fields path,desc,tags`，去掉冗余 `remote`/空字段/默认分支），预计可将 82 仓 `catalog --json` 从 ~32 KB 压到 ~6–8 KB。
   - `status --json` 鼓励配合 `--dirty` / `--ahead` / `--behind` / `--since 7d` / `--limit` 使用，避免全量输出所有干净仓的完整结构。

---

## 待讨论与拍板问题（Open Questions）

1. **`--limit` 的默认行为与脚本兼容性**：
   - 若给 `list` / `catalog` / `status` 配置默认条数上限，是否应**默认不限（`0`）**，仅在用户显式传 `--limit N` 或在配置（如 `ui.limit` / `output.limit`）里主动开启时生效？这样不会静默破坏依赖全量输出的脚本或 `catalog --write README.md`。
   - 或者，是否仅在配置了 `defaults.listLimit` / 环境变量 / `--limit` 时截断，并在 `SKILL.md` 里引导 Agent 优先用 `list --sort recent --limit 20` / `status --dirty`？
2. **`--sort recent` 的活跃度信号怎么定义最划算**：
   - **选项 A（极快、零子进程）**：读取每个已检出仓库的 `.git/index` 或 `.git/logs/HEAD` 文件 mtime（纯 `os.Stat`，80 仓只需几毫秒，天然覆盖“最近改动/暂存/提交/切分支”）。
   - **选项 B（精准 Git 提交时间）**：并发执行轻量 `git log -1 --format=%ct`（精确但比 `os.Stat` 慢，约百毫秒级）。
   - **选项 C（混合）**：默认用 `.git/logs/HEAD` + `.git/index` 的 `max(mtime)`（毫秒级），需要精确提交历史时配合已有 `--since 14d`。
3. **JSON 结构向后兼容**：
   - 当前 `agent-repos list --json` 输出是顶层字符串数组 `["apps/a", ...]`；若加上 `truncated`/`total`，是保持无 `--limit` 时原数组格式、还是新增 envelope / `--compact`？需要确认现有测试与外部调用约定。
4. **`references/` 的双语目录布局**：
   - 在源码仓采用 `skills/agent-repos/references/*.md`（英文）+ `skills/agent-repos/references-zh-CN/*.md`（中文），安装到目标目录 `~/.agents/skills/agent-repos/` 时统一映射为 `SKILL.md` + `references/*.md`（按 `--lang` 只写入所选语言），这样 Agent 看到的相对链接始终统一是 `references/maintenance.md`，且不会在已安装目录混入双语重复文件。是否认可这种映射方式？

---

## 预期验收标准（待方案确认后细化）

- [ ] `SKILL.md` 与 `SKILL.zh-CN.md` 精简为高频安全核心，低频/高危命令迁入 `references/` 且双语对等。
- [ ] `agent-repos skill install` / `skill status` / `update` 完整支持 `SKILL.md` + `references/*.md` 多文件安装、更新与旧文件清理（含 Windows 拷贝回退与契约测试）。
- [ ] `list` / `catalog` / `status` 按确认方案落地排序（`recent`）、限流（`--limit` + 配置项）及精简 JSON 输出，且不破坏现有默认脚本与 `catalog --write`。
- [ ] 补齐单元测试、CLI 文档契约测试（`TestCLIDocsAndLocalesParity`）与中英文 README / 官网文档说明。
