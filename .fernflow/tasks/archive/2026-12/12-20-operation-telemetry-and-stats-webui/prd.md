# 全量操作遥测统计、Agent/模型归因与可视化看板

> 状态：`planning`（讨论稿，待架构方案与开关策略确认后进入实现）

## Goal

为面向 Coding Agent 的 CLI 建立**低开销、纯本地、隐私安全**的全量操作遥测与可视化分析能力：
1. **数据驱动 CLI 调优**：记录每次 CLI/TUI 调用的命令、参数形态、耗时、退出码、错误分类以及 **stdout 字节数 / 估算 Token / 预算护栏触发情况**，让后续优化 Skill、默认参数与输出压缩有据可依。
2. **Agent 宿主（Harness）与模型归因**：识别或显式标记调用来源（如 `claude`、`codex`、`omp`、`cursor`、`opencode`、`tui`、`cli`）及模型标识，支持对比不同模型与 harness 在命令偏好、参数使用、踩坑报错与上下文消耗上的差异。
3. **可视化统计看板与跨 CLI 复用**：提供直观的 CLI 报表与本地统计 WebUI，并在架构上按“核心通用事件模型 + CLI 专属插件扩展”设计，为后续抽成通用 Go + Cobra 遥测包（含统一 WebUI）并沉淀到工程规范铺路。

---

## 背景与核心研究问题

传统面向人类的 CLI，开发者靠体感就能知道常用命令；但面向 Agent 的 CLI 面临持续调优难题——同一套工具在不同模型、不同 harness 下的调用模式差异极大。引入本地操作遥测后，主要回答以下问题：

- **命令与参数分布**：哪些子命令与 flag 高频出现？哪些 Skill 里的推荐命令根本没被用过，或者总是被拼错？
- **上下文体量监控（通用指标）**：哪些命令经常吐出几千上万 Token？`--max-tokens` 护栏被触发后，Agent 是否按 `hints` 成功缩小范围并完成下一步，还是直接传 `--max-tokens 0`？
- **摩擦与报错热点**：不同模型/harness 最常触发哪类错误（参数错误、脏工作树受阻、`--expect-state` 漂移、超时）？
- **性能画像**：各命令 P50/P95 耗时、缓存命中率、大工作区扫描瓶颈在哪里？

---

## 架构设计

### 1. 存储选型：为什么 CLI 写入层**不引入 SQLite**，改用按月 Append-Only JSONL

| 维度 | 按月 Append-Only JSONL（推荐） | 直接在 CLI 内引入 SQLite |
| --- | --- | --- |
| 单次写入延迟 | **< 0.5 ms**（单次 `O_APPEND` 追加一行，无连接初始化） | 每次短生命周期进程需打开 DB / WAL / 锁协商（数 ms 起） |
| 并发 subagent 竞争 | POSIX `O_APPEND` 小行原子追加，无写锁冲突 | 多子 Agent 并发调用易触发 `SQLITE_BUSY` 锁竞争 |
| 二进制体积与构建 | **0 新增依赖**，继续保持单一轻量静态 Go 二进制（`CGO_ENABLED=0`） | `modernc.org/sqlite` 增加 ~8–10 MB 体积；cgo 版破坏跨平台静态发布 |
| 留存清理与排障 | 按月文件 `events-YYYY-MM.jsonl`，超期整文件删除，可用 `jq`/`rg` 直接查 | 需额外迁移、VACUUM、锁文件清理 |
| 与多工具生态兼容 | 与现有 XDG `state` 日志语义一致，任意外部聚合端（如带 SQLite 的工作台）可直接增量读取 | 外部工具需耦合内部表结构 |

**结论**：
- **写入侧（CLI 进程内）**：坚持零 SQLite，落盘到 XDG state 目录（延续 `internal/runstate` 约定）：
  `~/.local/state/agent-repos/telemetry/events-YYYY-MM.jsonl`（权限 `0600`，按留存策略如 `telemetry.maxAge` 自动清理过期月份文件）。
- **读取与看板侧**：
  - 本地单机几万到十几万条 JSONL 事件，Go 内存流式扫描聚合仅需 **20–80 ms**，完全不需要为了 WebUI 硬塞 SQLite；
  - 若未来需要跨主机、跨仓库、超百万条长期研究聚合，则由独立聚合工作台（服务端本来就有 SQLite）作为消费方读取同一份 JSONL 契约，而不是把数据库塞进短生命周期 CLI。

### 2. Go + Cobra 统一埋点最佳实践（通用中间件模式）

在 Cobra 技术栈里，常见误区是只把埋点写在 `PersistentPostRun`——**当 `RunE` 返回错误、或参数校验失败、或命中未知子命令时，Cobra 不会执行 `PersistentPostRun`**，恰恰漏掉了最关键的报错与误用数据。

**推荐挂钩模式（外层包裹 `ExecuteContext` + 轻量 `CountingWriter`）**：
1. **外层总入口包裹**（位于 `internal/cli/cli.go` 的 `Execute` 处）：
   - 在 `cli.ExecuteContext(ctx)` 前记录 `start := time.Now()`，并用一个极轻量的 `countingWriter` 包装 stdout（仅在写入时累加字节数与 UTF-8 非 ASCII 计数，**不缓冲内容、不改变流式输出、不影响 TTY 检测**，仅增加纳秒级原子计数开销）；
   - 在 `PersistentPreRunE` 里记录实际命中的 `executedCmd`（用于获取标准化的 `cmd.CommandPath()` 与被显式修改过的 flag 名单）；
   - 在 `ExecuteContext(ctx)` 返回后（无论成功还是失败，含退出码、错误类别），组装单条 `Event` 并以 best-effort 方式追加一行 JSONL——**任何遥测写盘错误永远静默吞掉，绝不阻塞或破坏正常 CLI 退出码**。
2. **CLI 专属插件指标通道（Context Collector）**：
   - 通过 `context.Context` 注入一个轻量 `Recorder`（`telemetry.RecordExtra(ctx, key, val)`），让具体业务命令按需上报通用层拿不到的领域字段（例如 `repo_count`、`budget_exceeded`、`budget_limit`、`cache_hit`、`workspace_kind`）；
   - 普通命令一行埋点代码都不用写，天然获得命令名、flag 列表、耗时、退出码、输出字节数与估算 Token。
3. **自排除规则**：
   - `stats` / `completion` / `__complete` 等辅助查询命令默认不写入遥测，避免统计自身污染数据。

### 3. 事件 Schema v1（通用内核 + `extra` 扩展槽）

每条记录是一行紧凑 JSON（约 250–450 字节）：

```json
{
  "schema": 1,
  "ts": "2026-12-20T11:30:00Z",
  "app": "agent-repos",
  "app_version": "v0.16.0",
  "cmd": "catalog",
  "flags": ["json", "compact", "limit"],
  "exit_code": 0,
  "error_kind": "",
  "duration_ms": 42,
  "stdout_bytes": 6120,
  "estimated_tokens": 1680,
  "is_tty": false,
  "caller": {
    "harness": "claude",
    "model": "claude-opus-4-7",
    "session_hash": "a1b2c3d4e5f6",
    "source": "env+auto"
  },
  "workspace_hash": "9f8e7d6c5b4a",
  "extra": {
    "repo_count": 82,
    "shown_count": 20,
    "budget_exceeded": false,
    "sort": "recent"
  }
}
```

**隐私与脱敏红线（开源工具必须遵守）**：
- **纯本地存储，零网络上报**（never phone home）；
- 不记录任何自由文本参数值（绝不记录 `commit -m` 提交信息、`search` 搜索词、`exec` 原始命令、URL、凭据或环境变量真实值）；
- 仅记录被设置的 flag 名称与白名单枚举值（如 `sort`、`format`）；
- 工作区路径与会话 ID 统一做单向截断哈希（`sha256` 前 12 位，加本机随机盐），仅用于同会话串联分析，不暴露本机目录名。

### 4. Agent 宿主（Harness）与模型归因策略

子进程 CLI 能自动看到的信息有限：**宿主（Harness）通常可通过环境变量名可靠识别，但精确的 LLM 模型名往往不会自动透传给子进程**。因此采用分层归因：

| 层级 | 来源 | 可识别内容 | 说明 |
| --- | --- | --- | --- |
| L1 显式声明（最高优先） | `AGENT_REPOS_CALLER` / `AGENT_REPOS_MODEL` / `AGENT_REPOS_SESSION`（或通用 `AGENT_CLI_HARNESS` / `AGENT_CLI_MODEL`） | 精确 `harness` + 精确 `model` + 会话关联 | 可在各 harness 的 Hook / Profile / Wrapper 中注入一次，全局生效 |
| L2 环境变量自动探测 | 仅检查环境变量名是否存在（不读值）：`CLAUDECODE`/`CLAUDE_CODE_ENTRYPOINT` → `claude`、`CODEX_*` → `codex`、`OMP_SESSION`/`OH_MY_PI` → `omp`、`CURSOR_*` → `cursor`、`OPENCODE` → `opencode` | `harness`（及部分已知会话变量哈希，如 `CLAUDE_SESSION_ID`、`CODEX_THREAD_ID`） | 零配置开箱可用 |
| L3 模型名安全兜底 | 仅当白名单模型环境变量存在且符合 `[a-zA-Z0-9._:/-]+` 安全 token 格式时读取（如 `CLAUDE_MODEL`、`ANTHROPIC_MODEL`、`OPENAI_MODEL`） | 尽力而为的 `model` | 绝不触碰任何含 `KEY`/`TOKEN`/`SECRET` 的变量 |
| L4 人类终端兜底 | 检测 `isatty` + 是否进入 `tui`/`menu` | `tui` 或 `cli` | 区分人类操作与 Agent 操作 |

### 5. 性能影响与默认开关策略

- **性能实测预期**：
  - 正常开启时仅做：1 次时间戳 + 1 个轻量计数 writer + 1 次 `O_APPEND` 写入 ~350 B（< 0.5 ms），对绝大多数 Git 扫描/命令（20 ms–2 s）几乎零感知。
  - 关闭时在入口直接短路为 `noop`，零文件 I/O。
- **开关控制层级**（优先级从高到低）：
  1. 单次覆盖：`--no-telemetry`；
  2. 环境变量：`AGENT_REPOS_TELEMETRY=0|1`（同时尊重行业惯例 `DO_NOT_TRACK=1`）；
  3. 配置文件：`telemetry.enabled`（支持全局配置与项目 `agent-repos.local.yaml`）与 `telemetry.retentionDays`（如默认 90 天）。
- **默认开启策略（待确认）**：
  - 既然是**纯本地**（不联网、不上传）、开销亚毫秒级且支持一键关闭，前期迭代阶段倾向**本地默认开启 + 文档明示 + 一行关闭**（`agent-repos config set telemetry.enabled false` 或 `DO_NOT_TRACK=1`），并在 `agent-repos stats` 中直接展示数据存放路径与清空命令（`stats clear`）。

### 6. 统计报表与 WebUI 方案（支持插件扩展与跨 CLI 复用）

- **CLI 原生子命令 `agent-repos stats`**：
  - `agent-repos stats [--days 30] [--harness claude] [--model ...] [--json]`：终端直接输出总调用量、Top 命令、报错热点、Token 体量分布（P50/P95/Max）、护栏触发率与各 harness/model 对比表；
  - `agent-repos stats clear [--before 30d]`：本地数据清理。
- **可视化 WebUI 路线对比**：
  - **方案 A：内置零依赖单页本地看板（`agent-repos stats --web` / `stats serve`）**
    - 仅监听 `127.0.0.1`（随机或指定端口），通过 `//go:embed` 内嵌单文件轻量 HTML/JS（零 Node 构建链依赖、零 SQLite），启动时内存聚合 JSONL 提供 `/api/summary`、`/api/events`、`/api/compare` 接口；
    - 优点：开源用户零配置开箱即用，单二进制自包含。
  - **方案 B：接入统一多工具观测工作台（复用已有 SQLite + React WebUI）**
    - `agent-repos` 只输出标准 `events-YYYY-MM.jsonl`，由统一的中心工作台负责多主机、多 CLI 汇总与高级图表分析；
    - 优点：可把 `agent-repos`、`fern-flow` 等多工具数据放同一看板横向研究。
  - **方案 C（推荐分阶段演进）：通用包 + 插件化 WebUI**
    - **Phase 1**：先在 `agent-repos` 的 `internal/telemetry` 按“无业务耦合”边界实现 JSONL 写入、`stats` CLI 报表与内置轻量 `--web` 看板（含通用视图：命令频次、耗时、错误率、Token 分布、Harness/Model 对比 + 插件卡片区：如 `budget_exceeded` 与 `repo_count` 分布）；
    - **Phase 2**：在第二个 Go + Cobra CLI 实际接入并验证契约稳定后（遵循工程规范的“两仓同构再抽取”原则），抽成独立的 Go 共享包（含 Cobra 中间件、JSONL 存储、插件接口 `Plugin{Extract, Cards}` 与通用内嵌 WebUI，且支持扫描多个 `~/.local/state/*/telemetry/` 目录同屏对比所有 CLI）；
    - 同步把“面向 Agent 的 Go/Cobra CLI 本地遥测与上下文监控规范”补充进 `project-standards`。

---

## 待讨论与拍板问题（Open Questions）

1. **默认开关策略**：确认前期是否采用「纯本地默认开启 + 尊重 `DO_NOT_TRACK=1` + `telemetry.enabled: false` 一键关闭 + `stats clear` 随时清空」？还是默认关闭、用户自己配置开启？
2. **WebUI 形态选择**：优先做 **方案 A/C 的 Phase 1（`agent-repos stats --web` 轻量内置单页看板，零 SQLite）**，还是直接走 **方案 B（仅产出 JSONL + CLI `stats`，WebUI 统一交给外部工作台）**？
3. **跨 CLI 通用环境变量命名**：如果未来多个自研 CLI 都要统一接入，显式归因环境变量是否直接定为通用名（如 `AGENT_CLI_HARNESS`、`AGENT_CLI_MODEL`、`AGENT_CLI_SESSION`），同时兼容各工具专属前缀（`AGENT_REPOS_*`）？
4. **沉淀到 `project-standards` 的时机**：是否先在 `project-standards` 新增一份轻量的规范草稿（定义 Cobra 埋点位置、JSONL schema v1、通用上下文字段、脱敏红线与默认开关约定），再按规范先在 `agent-repos` 落地首个参考实现？

---

## 预期验收标准（已完成）

- [x] 新增独立解耦的 `github.com/mudssky/cli-telemetry`（`v0.2.0`，Go/Python/TS 跨语言 SDK + Cobra 适配层），覆盖所有命令的成功/失败/耗时/输出字节数/估算 Token 记录。
- [x] 支持按月 Append-Only JSONL 落盘（XDG `state` 目录 + 5 层可配置目录 + `registry.json` 自动登记、`0600` 权限、留存清理），单次额外开销 `< 1ms`，写盘失败永不中断主流程。
- [x] 支持分层 Harness / Model 归因与严格隐私脱敏，并提供 `telemetry.enabled` / `telemetry.dir` / `DO_NOT_TRACK` / `--no-telemetry` 全链路开关。
- [x] 落地 `agent-repos stats`（文本/JSON 报表、按 harness/model 过滤、清理子命令）及内嵌 WebUI v0.2（含暗/亮主题、Sources 抽屉与 L1/L2 `dashboard.json` 声明式插件）。
- [x] 补齐单元测试（含并发追加、脱敏校验、错误退出码捕获、开关短路、自定义目录自动登记）与双语文档。
