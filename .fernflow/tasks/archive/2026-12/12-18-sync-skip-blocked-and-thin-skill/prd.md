# 厚 CLI 安全分流同步（sync --skip-blocked）与薄 Skill 升级

## Goal

让 `agent-repos sync` 支持安全尽力同步模式（`--skip-blocked`）：自动把所有可安全 `fast-forward` 的已检出干净仓按先子后父全部拉齐，对受阻/异常仓库不中断其余仓，而是在结构化回执与文本报告中按原因分类输出**具体选项与推荐方案**，从而让内置双语 Skill 保持“薄封装”即可稳定支撑「一句话让 Agent 同步仓库」。

## Background

- 现有 `agent-repos sync` 与 `agent-repos sync --behind`（`internal/workspace/sync.go`）采用严格全检（all-or-nothing preflight）：只要选中范围内有任意一个仓存在 `missing`、`local changes`、`diverged`、`detached HEAD` 或分支不匹配，就会在预检阶段整批中止，所有其他干净可快进的仓全部 `not_run`。
- 在像 Mac mini `dev-workspace`（74 仓，含 30+ 刻意未检出的 `missing` 仓、若干脏仓/分叉仓、定制分支外挂仓与 10 个 `@runtime` 运行仓）这样的真实日常工作区里，用户和 Agent 需要一种“能安全快进的先全部处理完，不能处理的给出明确选项和推荐方案询问用户”的工作流。
- 遵循 **「厚 CLI、薄 Skill」** 原则：把确定性分流、安全快进和结构化下一步选项沉淀在 CLI 输出中，Skill 只保留简洁入口规则，避免长篇硬编码剧本随版本老化。

## Proposed scope

1. **新增 `agent-repos sync --skip-blocked` 模式（支持 `--dry-run` 与 `--json`）**：
   - **能快进的全部安全处理**：自动过滤受阻仓，对所有已检出、干净、跟踪同源分支且远端可 `fast-forward` 的仓库并发 `fetch` 预检并按先子后父执行 `merge --ff-only`。
   - **受阻仓按原因归类并输出「选项 + 推荐方案」**：在 `ExecutionReport` 向后兼容扩展 `attention` 与 `nextSteps` 字段（全部 `omitempty`）：
     - 每条 `AttentionItem` 包含：`path`、`category`（`conflicts` / `diverged` / `local_changes` / `branch_or_upstream` / `missing` / `fetch_failed` / `ff_failed`）、`reason`、`ahead`、`behind`、`changes`、`action`（`ask_user` / `ignore_unless_requested` / `retry_or_report`）、`options`（可选处理方案列表）与 `recommended`（推荐方案）。
     - 文本渲染按类别分组输出，大量 `missing` 仓库折叠汇总为一行不刷屏，并清晰展示可选项与推荐方案。
   - **运行仓与延迟仓提示**：当工作区存在未纳入本次同步的 `@runtime`（`explicit` 链接仓）或未唤醒 `scan: explicit` 仓时，在 `nextSteps` 中附带轻量提示（如 `agent-repos status @runtime --json`，强调不读凭据、先区分运行态噪声与真实配置再决策）。
   - **退出码语义**：所有可快进仓顺利完成、仅存在按策略跳过的受阻仓写入 `attention` 时返回 **exit 0**（`success: true`）；仅当发生真实执行错误（如 `fetch` 网络失败或 `merge --ff-only` 失败）时返回 **exit 1**。
2. **薄 Skill 与内置 `skilldata` 同步更新**：
   - 更新 `skills/agent-repos/SKILL.{md,zh-CN.md}` 与 `internal/ops/skilldata/SKILL.{md,zh-CN.md}`：
     - 新增精简同步入口规则：用户要求同步仓库时运行 `agent-repos sync --skip-blocked --json`，直接依据 `attention`（含 `options` / `recommended`）与 `nextSteps` 向用户汇报并给出选项与推荐方案确认；
     - 顺手补齐 `v0.9.0` 能力说明（`--fresh`、`--all`、`--scan-timeout`、`scan: explicit`、`scan.cacheTTL` 与包管理器感知的 `agent-repos update`）。
   - 更新双语 README 与 i18n 词条。

## Acceptance criteria

- [x] `agent-repos sync --skip-blocked` 在混合工作区（含干净落后仓、`missing`、本地改动、分叉、冲突、非跟踪分支）中：干净落后仓按先子后父成功快进，其余仓不被修改并归类写入 `attention`（含 `options` 和 `recommended`），无执行错误时退出码为 0。
- [x] `agent-repos sync --skip-blocked --dry-run [--json]` 准确预演哪些仓将快进、哪些仓将跳过并给出 `attention` / `nextSteps`，零磁盘与 ref 改动。
- [x] 当某个本应快进的仓发生真实 `fetch` 或 `merge --ff-only` 失败时，其余结果准确记录且命令返回非 0 退出码。
- [x] 默认 `agent-repos sync`（或最终确认的默认模式）行为与单测完全一致；双语 Skill 与 `internal/ops/skilldata/` 通过 `TestEmbeddedSkillMatchesSource` 一致性校验，仓库完整 `qa` 门禁全绿。

## Boundaries and open questions

已确认设计决策：
- **默认模式保持严格 `block`**，`agent-repos sync --skip-blocked` 开启安全尽力同步（快进全部干净仓，跳过受阻仓并输出 `attention` 的 `options` + `recommended` 及 `nextSteps`）。
- `--skip-blocked` 与 `--init`、`--locked` 互斥，可与 `--behind`、`--dry-run`、`--json`、`--expect-state` 组合。
- 仅存在按策略跳过的受阻仓且无真实 `fetch`/快进错误时返回 exit 0；真实执行错误返回 exit 1。
- 同步模式绝不自动修改或提交 `@runtime` 运行仓，也绝不自动执行 `stash`、`rebase`、`merge`、`reset` 或 `init`。
