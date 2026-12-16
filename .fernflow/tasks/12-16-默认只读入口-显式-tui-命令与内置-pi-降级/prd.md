# 默认只读入口、显式 menu 命令与可配置 Agent CLI 解耦

## Goal

将无参数 `agent-repos` 改为安全、非侵入的只读工作区概览（不抢屏、不联网、不触发写操作），把交互式快捷操作菜单移到显式子命令 `agent-repos menu`（把 `ui` / `tui` 留给未来可能的全功能 TUI），并将可配置的外部 Agent CLI 命令钩子（支持 `claude`、`codex`、`pi` 等）默认改为不绑定 `pi`、与面向外部编程 Agent 的 `plan --json` 主路径解耦。

## Scope

1. **无参默认入口改为只读概览**
   - 运行 `agent-repos`（无子命令）直接向 stdout 输出当前工作区的只读状态概览并退出，不进入 AltScreen、不启动后台远端刷新或更新检查、不等待键盘输入。
   - TTY、PTY、管道和 Agent 调用下的默认行为保持一致；保留 `agent-repos --json` 返回仓库数组的既有兼容性。
2. **显式快捷菜单子命令 `agent-repos menu`**
   - 原无参启动的交互快捷操作菜单（含异步刷新、推荐操作、一键同步/提交/推送/冲突辅助、设置页和更新检查）迁至显式子命令 `agent-repos menu`。
   - 交互菜单专属参数（`--style`、`--theme`、`--no-fetch`）迁至 `menu` 子命令下，保持根命令参数干净；在非交互环境或指定 `--plain` / `--style plain` 运行 `menu` 时，回退为只读预览，不阻塞等待输入。
3. **可配置 Agent CLI 命令钩子去 `pi` 强绑定，并与 Agent 主路径解耦**
   - **默认不绑 `pi`**：`commitCommand` / `resolveCommand` 未配置时默认视为未启用（等同 `manual`），不再隐式尝试调用 `pi --model local/glm-5.3-flash`。
   - **保留通用配置能力与 `pi` 预设**：用户可显式配置任意可信外部 Agent CLI 命令数组（如 `["claude", ...]`、`["codex", ...]`）或显式设置 `pi` 预设；`commit --agent`、`auto` 和 `menu` 中的自动提交标题/文本冲突辅助在已配置对应命令时照常工作，未配置时给出清晰提示（引导使用 `-m` 或在 `repos.local.yaml` 配置命令）。
   - **主路径解耦**：`plan --json` 面向外部编程 Agent，走纯确定性控制面，不再把依赖外部命令钩子的 `resolve` 写入推荐动作（冲突场景只输出冲突文件与只读检查/交接信息，避免在 Claude Code / Codex 会话里套娃调用另一个 CLI）；人工在 `agent-repos menu` 中且已配置 `resolveCommand` 时，继续保留冲突处理菜单项。
   - **零依赖底线**：核心只读与确定性写命令（无参概览、`status`、`plan`、`sync`、`commit -m`、`push`）零依赖外部模型 CLI 和 `repos.local.yaml`。
4. **文档、模板与测试同步更新**
   - 更新 `repos.local.example.yaml`、`README.md`、`README.zh-CN.md` 与中英文 `--help`：统一新的一句话定位；写明无参只读概览与显式 `menu` 子命令；用通用「可配置外部 Agent CLI 命令」表述替换 `pi` 强绑定，补充 `claude` / `codex` / `pi` 示例。
   - 同步更新 `main.go`、`menu.go`、`dashboard.go`、`agent.go`、`config.go`、`language.go` 及全部受影响测试（`agent_test.go`、`config_test.go`、`conflicts_test.go`、`menu_test.go`、`dashboard_test.go`、`language_test.go` 等）。

## Exclusions

- 不删除 `agent.go` / `conflicts.go` 的通用命令钩子能力，也不移除 `pi` 可选预设。
- 不实现未来的全功能多仓 TUI（`ui` / `tui` 留待后续）。
- 不在本任务中实施「逐仓只读预演增强（`plan --json` 动作明细与 CLI 映射）」「多路径与精确选择器（单选根仓 `.`）」「逐仓执行回执」或「多仓并发扫描/并发 `exec`」。
- 不改动底层 `syncRepos`、`delivery.execute`、子模块指针保护与快照更新规则。

## Key Trade-offs

- **为什么用 `menu` 而非 `ui`**：当前交互看板是“选一个推荐动作执行并退出”的快捷操作菜单，不是常驻全功能工作区界面；用 `menu` 语义准确，且把 `ui` / `tui` 留给未来。
- **为什么默认不绑 `pi`**：未安装 `pi` 或使用 `claude` / `codex` 的用户在默认状态下不会看到误导性的 `Pi · local/glm-5.3-flash` 选项或点进去才报错；现有本地已显式配置 `pi` 或自定义命令的用户不受影响（未显式配置而依赖旧隐式 `pi` 默认值的本地工作区，只需执行一次 `agent-repos config set commitCommand pi` / `resolveCommand pi` 即可恢复）。
- **`config` 展示**：未配置命令时显示 `manual`（或未配置），`model` 仅在显式配置或使用 `pi` 预设时生效。

## Acceptance Criteria

- [x] 无参数运行 `agent-repos` 在 TTY 和非 TTY 下均直接输出只读概览并退出，不进入 AltScreen、不发起 `git fetch` 或更新检查、不修改仓库。
- [x] `agent-repos --json` 仍返回仓库数组，保持向后兼容。
- [x] 运行 `agent-repos menu` 在交互终端进入原快捷操作菜单（支持 `--style`、`--theme`、`--no-fetch`、异步刷新、同步/提交/推送/冲突处理、设置与帮助）；在非交互环境或 `--plain` 下输出只读预览不阻塞。
- [x] `commitCommand` / `resolveCommand` 未配置时默认不绑定 `pi`（视为 `manual`）；显式配置为 `pi` 或 JSON 命令参数数组（如 `claude`、`codex`）时，在 `menu`、`commit --agent`、`auto` 中正常生效；未配置时执行 `commit --agent` / `auto` 返回清晰引导错误。
- [x] `agent-repos plan --json` 即使配置了 `resolveCommand`，在存在文本冲突时也不再推荐 `resolve` 动作，只输出确定性的只读状态与建议；人类在 `agent-repos menu` 且已配置 `resolveCommand` 时仍可看到并执行冲突辅助。
- [x] `repos.local.example.yaml`、`README.md`、`README.zh-CN.md` 与中英文 `--help` 准确反映新定位、无参只读概览、显式 `menu` 命令以及通用可配置 Agent CLI 命令钩子（含 `claude` / `codex` / `pi` 示例）。

## Verification

- `go test -race ./...` 通过（24.5s），`go vet ./...` 通过。
- Linux 真实 PTY 实测无参 `agent-repos --lang zh-CN`：退出码 0、输出 `工作区 · 1 个仓库 · 本地记录`、未进入 AltScreen（无 `\x1b[?1049h`）。
- 新增与更新测试：`TestMenuPreview`、`TestLocalFirst`、`TestAgentPlan`、`TestPlanDecoupledFromResolveCommand`、`TestAutoCommit`、`TestAgentSettingsAndHandoff`、`TestDashboardCommit`、`TestLanguageSelection`。
- 规范：无需新增 — 入口边界、显式 `menu` 与可配置 Agent CLI 命令钩子行为已维护在 `README.md` / `README.zh-CN.md` 并由 Go 集成测试约束。

