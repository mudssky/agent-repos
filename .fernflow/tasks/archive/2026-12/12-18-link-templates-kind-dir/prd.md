# `linkTemplates` 支持非 Git 目录映射（`kind: dir`）与 TUI 目录态预览/检索

## Goal

允许在 `agent-repos.yaml` 的 `linkTemplates` 中显式声明非 Git 目录映射（`kind: dir`，默认 `kind: repo`），用于把 `~/.agents`（`live/dot_agents`）等跨 Agent 共享运行态目录安全挂载进工作区，同时保持与 Git 运行配置仓（`kind: repo`）清晰隔离、零静默漂移。

## Scope

1. **Manifest Schema（`internal/manifest/link_templates.go`）**
   - `LinkTemplate` 新增 `Kind string`（`yaml:"kind,omitempty"`），合法值：`""`/`repo`（默认）、`dir`。
   - `kind: dir` 禁止声明 `branch` 或 `remote`，校验失败给出明确错误。
   - 默认 `mount: true`、`policy: explicit` 保持与 `repo` 一致。

2. **Links 探测与挂载引擎（`internal/links/`）**
   - `ResolvedRule`、`Entry`、`EntryState`、`ActiveBinding` 透传 `Kind`（旧缓存缺省空值归一化为 `repo`），并将 `kind` 纳入 `RuleFingerprint` 计算。
   - `probeTargetContext` / `verifyActiveBindingContext`：
     - `kind: repo` 维持严格 `.git` 根目录校验（不静默降级）。
     - `kind: dir` 校验目标存在、是目录、不指向工作区自身、不与已有受管仓库冲突，无需 `.git`。
   - `links list` / `links scan` / `links apply` / `links doctor` / `links remove`（含 `--json`）完整展示并支持 `kind: dir`，复用 `.git/info/exclude` 托管块与跨平台软链/Junction 清理。

3. **Workspace 发现、扫描与 Git 命令隔离（`internal/workspace/`, `internal/ops/`）**
   - `Repository` 新增 `LinkKind string`（`json:"linkKind,omitempty"`）与 `IsDirLink() bool`。
   - Phase 1 发现：`kind: dir` 只要目录存在即非 `Missing`，跳过 Git 身份与 status 检查，不启动任何 Git 子进程。
   - 展示与排序：`RepoPriority` 将健康的 `dir` 链接归为 `priorityClean`（绝不因 `noUpstream` 进入 `Attention`）；`formatRepoStatusText` / `repoBriefState` 显示 `dir`（或中文 `目录`）。
   - Git 读写命令隔离：`sync`、`sync --skip-blocked`、`commit`、`push`、`plan`、`hooks`、`auto` 遇到 `IsDirLink()` 时安全跳过（不报 `not a git repository` 或阻塞队列）。
   - 搜索支持：`ops.RunSearchInRepos` 与根仓 `directChildExcludes` 支持已挂载 `dir` 链接（`rg` 不依赖 `.git`，显式选中或 `@runtime` 可搜，根仓默认排除避免重复命中）。

4. **控制塔 TUI 目录态体验（`internal/ui/`）**
   - 保持在 `@runtime` 分组下展示，状态列显示 `dir`；
   - 右栏预览展示源路径、描述、标签及一级子目录/文件概览（如 `skills/ (31)`、`.skill-lock.json`）；
   - 上下文底栏与动作菜单对 `dir` 链接隐藏 `lazygit`/`sync`/`fetch`/`push`/`init`，仅保留「Live Grep 搜此目录」「子 Shell 打开目录」「重扫」等有效操作；
   - 在 `live/dot_agents` 上按 `Ctrl+f` 可直接 Live Grep 搜索其中全部文件。

## Acceptance Criteria

- [x] `linkTemplates` 的 `kind: dir` schema 校验（合法值、`branch`/`remote` 互斥、向后兼容默认 `repo`）具备单测；
- [x] `links scan/apply/list/doctor/remove`（含 `--json`）完整支持非 Git 目录，且 `kind: repo` 缺 `.git` 仍严格报 `invalid`；
- [x] `status`/`overview`/`sync --skip-blocked`/`search` 对 `kind: dir` 行为正确：不进 Attention、不触发 Git 报错、显式搜索可命中；
- [x] TUI 预览、上下文底栏、动作菜单与 Live Grep 对 `kind: dir` 通过 Bubble Tea 模型测试；
- [x] 完整 CI 门禁（`golangci-lint` 基线、`betterleaks`、`go test -race ./...`）全部 0 issues 通过。
