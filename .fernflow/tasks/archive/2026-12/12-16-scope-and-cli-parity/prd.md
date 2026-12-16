# 02 多路径精确选仓、按需文件清单与 CLI 动作对齐

## Goal

突破单选择器与强制递归的限制，让调用方可以每次显式传入精确的任务仓库范围、按需查看未暂存/未跟踪文件，并补齐 `menu` 交互动作与 CLI 命令之间的缺口。

## Scope

1. **多路径与精确/递归选择器**
   - `status`、`plan`、`tree`、`sync`、`commit`、`push`、`prompt`、`auto`、`workspace` 等支持传入多个选择器（不再限于 `cobra.MaximumNArgs(1)`），去重并保留工作区发现顺序。
   - 区分“精确选中单个仓库（含单独选中根仓 `.` 或某个中间父仓）”与“递归选中目录下全部仓库”（具体语法在实施前确认，例如默认精确或显式通配/标志如 `--exact` / `...`，并评估对既有 `agent-repos status apps` 用法的兼容策略）。
   - 继续支持 `@group` 与路径混用；无效或无匹配的选择器明确报错，不静默扩大范围。
2. **按需输出未暂存与未跟踪文件清单**
   - 在 `git.go` / `workspace.go` 按需收集并输出每个仓库的未暂存（unstaged）和未跟踪（untracked）文件路径（默认保持现有精简输出不膨胀大工作区 JSON，例如通过 `--files` 或等价开关启用）。
   - 坚持“不自动暂存、不自动把仓内全部脏改动归属当前 Agent”。
3. **补齐菜单动作与 CLI 的关键缺口**
   - 为 `sync` 补齐仅快进落后干净仓库的能力（如 `sync --behind`，复用 `syncBehind`），避免父仓有本地改动时阻断落后子仓快进。
   - 审视并补齐 `push --sync-first`（或明确对齐 `menu` 中所有可组合写动作与 CLI 参数的一一映射）。

## Exclusions

- 不引入有状态的“临时工作集”或隐式上下文切换。
- 不在本任务重构 `plan --json` 结构化动作明细（留给子任务 03）。
- 不新增自动 `git add` 能力。

## Acceptance Criteria

- [x] 可一次传入多个路径与 `@group` 组合，结果去重且顺序稳定。
- [x] 能单独选中根仓 `.` 或中间父仓执行 `status` / `plan` / `commit` / `push` / `sync`，不再被迫连带其全部子仓；同时保留递归选中子目录仓库的方式。
- [x] 按需参数开启后，可看到各仓的已暂存、未暂存与未跟踪文件路径；默认输出保持向后兼容不膨胀。
- [x] 在父仓有本地改动、嵌套子仓落后且干净的工作区中，可通过 CLI 仅快进落后仓库而不被父仓阻塞。

## Verification

- `go test -race ./...` 通过（26.7s），`go vet ./...` 通过。
- 新增集成测试：`TestMultiSelectorsExactAndFiles`（多路径与 `@group` 组合去重、精确选根仓 `.` 与中间父仓、精确提交不波及子仓、`--files` 按需输出未暂存/未跟踪文件与默认省略）和 `TestSyncBehindAndPushSyncFirst`（脏父仓不阻塞 `sync --behind` 快进干净落后子仓、`push --sync-first` 先同步再推送）。
- 规范：无需新增 — 多选择器、`--exact`、`--files` 与 `sync --behind` / `push --sync-first` 行为已记录在 `README.md` / `README.zh-CN.md` 并由 Go 集成测试覆盖。
