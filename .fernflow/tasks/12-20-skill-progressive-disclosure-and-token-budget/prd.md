# Skill 渐进披露拆分与大工作区列表省 Token 排序限流策略

> 状态：`planning`（方案已初步确认，待排期进入实现）

## Goal

1. **Skill 渐进披露拆分**：让 `SKILL.md` 保持精简、只常驻高频且安全的日常工作流；把高危/低频的同步推送细节与工作区管理命令下沉到 `references/*.md` 按需加载，并同步升级 CLI 内嵌与 `agent-repos skill install` 的多文件分发能力。
2. **大工作区列表/目录/状态省 Token 策略**：降低 Agent 在几十到上百个仓库的顶层工作区中无筛选调用输出带来的上下文浪费，通过更合理的推荐命令、排序策略（最近改动/提交优先）、条数限制与紧凑输出，让高频定位既准又省。
3. **统一输出 Token 预算护栏（Output Token Budget Guardrail）**：在 CLI 输出层提供统一的 Token 上限保护（默认 `2000`），当单次返回体量超过预算时不再倾倒大块内容或截断出残缺 JSON，而是明确告知总规模与缩小范围的操作指引，由 Agent 自主选择精简/筛选参数重试。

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

## Workstream 3：统一输出 Token 预算护栏（`--max-tokens`）

### 核心设计

1. **统一配置与覆盖链**：
   - 全局持久参数：`--max-tokens <N>`（`0` 表示本次放行不限制）；
   - 配置文件项：`ui.maxTokens`（支持 `agent-repos.local.yaml` 与全局配置，延续现有 `config set` 体系）；
   - 环境变量：`AGENT_REPOS_MAX_TOKENS`。
   - 优先级：`--max-tokens` > `AGENT_REPOS_MAX_TOKENS` > `ui.maxTokens` > 内置默认值。
2. **默认生效范围（区分人机场景）**：
   - **默认 `2000` tokens**：在 `--json` 模式或非 TTY 输出（管道 / Coding Agent 调用）下自动启用；
   - **交互式 TTY 人工终端**：默认不限制（除非显式传 `--max-tokens` 或在配置中显式设定 `ui.maxTokens`），不影响人类在终端直接查看完整表格。
3. **Token 估算口径（零外部依赖、确定性）**：
   - 使用轻量的确定性估算函数（区分 ASCII 与多字节字符，如 `ceil(asciiBytes/4 + nonAsciiRunes*1.5)`，无需引入重型 tokenizer 依赖），同时报告精确的 `actualBytes` 与 `estimatedTokens`。
4. **超限行为：纯护栏 + 退出码 `0` + 精准操作指引**：
   - **绝不硬截断输出**（避免截出语法损坏的 JSON）；
   - 当 `estimatedTokens > maxTokens` 时，返回**退出码 `0`** 的结构化超限回执（避免 Agent 误判为命令报错而陷入无意义重试）：
     - `--json` 模式输出统一结构：
       ```json
       {
         "budgetExceeded": true,
         "command": "catalog",
         "maxTokens": 2000,
         "estimatedTokens": 8420,
         "actualBytes": 31850,
         "totalItems": 82,
         "breakdown": { "apps": 18, "agents": 6, "libs": 4, "tools": 12 },
         "hints": [
           "agent-repos catalog --json --compact",
           "agent-repos catalog @apps --json",
           "agent-repos list --sort recent --limit 20",
           "agent-repos catalog --json --max-tokens 0"
         ]
       }
       ```
     - 文本非 TTY 模式输出等价的紧凑提示（说明当前估算 token、字节数、总条目数、按顶层目录/分组的分布摘要，以及针对当前子命令的缩小范围示例和 `--max-tokens 0` 逃生口）。
   - **按子命令定制 `hints`**：
     - `catalog` → 推荐 `--compact`、`@group`、`--tag`、`--limit`、`list`；
     - `status` / `plan` → 推荐 `--dirty`、`--ahead`、`--behind`、`--since 7d`、`--limit`、限定 scope；
     - `search` → 推荐 `-l`（仅文件路径）、限定 `@group` / 单仓路径、收窄正则；
     - `list` → 推荐 `--sort recent --limit 20`、`@group`、`--tag`；
     - `logs` → 推荐 `--failed`、`--limit 10`；
     - 统一附带 `--max-tokens 0` 显式放行参数。
5. **豁免列表（永远不触发护栏）**：
   - 交互式与控制类：`tui`、`menu`、`workspace`、`root`、`prompt`、`completion`、`skill print`；
   - 文件落盘/流式输出：`catalog --write <path>`、`--stream`（流式输出无法先全量缓冲再裁决）。

---

## 已确认决策（Decisions Confirmed）

1. **`--limit` 默认行为**：默认 `0`（不限条数），仅在显式传 `--limit N` 或配置时生效；`catalog --write` 永远豁免，不破坏现有脚本与文档生成。
2. **`--sort recent` 信号源**：采用零子进程的 `os.Stat` 读取每个已检出仓库的 `.git/logs/HEAD` 与 `.git/index` 取 `max(mtime)`（需正确解析 worktree / submodule 的 `.git` 指针文件），保持毫秒级耗时；需要精确提交历史筛选时配合已有 `--since`。
3. **JSON 向后兼容**：`list --json` 保持默认顶层字符串数组兼容；新增 `catalog --json --compact` 输出精简字段（`path`、`desc`、`tags`）及截断/分页元数据；触发 `--max-tokens` 护栏时返回带 `budgetExceeded: true` 的结构化摘要对象。
4. **`references/` 双语目录布局**：源码仓采用 `skills/agent-repos/references/*.md`（英文）+ `skills/agent-repos/references-zh-CN/*.md`（中文），安装时按 `--lang` 统一映射写入目标目录的 `SKILL.md` + `references/*.md`，并在升级或切换语言时清理旧版遗留文件。
5. **统一 Token 护栏**：新增 `--max-tokens` / `ui.maxTokens` / `AGENT_REPOS_MAX_TOKENS`，对 `--json` 与非 TTY 默认限 `2000` tokens，超限时返回退出码 `0` 与结构化摘要 + 按命令定制的缩小范围指引，后续结合遥测数据微调阈值。

---

## 预期验收标准

- [ ] `SKILL.md` 与 `SKILL.zh-CN.md` 精简为高频安全核心，低频/高危命令迁入 `references/` 且双语对等。
- [ ] `agent-repos skill install` / `skill status` / `update` 完整支持 `SKILL.md` + `references/*.md` 多文件安装、更新与旧文件清理（含 Windows 拷贝回退与契约测试）。
- [ ] `list` / `catalog` / `status` 落地 `--sort recent`（`os.Stat` 解析 `.git`）、`--limit <N>` 与 `catalog --json --compact`，且不破坏现有默认脚本与 `catalog --write`。
- [ ] 全局输出层落地 `--max-tokens` / `ui.maxTokens` / `AGENT_REPOS_MAX_TOKENS` 统一预算护栏（`--json`/非 TTY 默认 `2000`，豁免清单生效，退出码 `0` + 精准 `hints` + `--max-tokens 0` 放行）。
- [ ] 补齐单元测试、CLI 文档契约测试（`TestCLIDocsAndLocalesParity`）与中英文 README / 官网文档说明。
