# agent-repos 多仓控制面演进与受控并发

## Goal

围绕「面向人与编程 Agent 的确定性多仓 Git 工作区控制面」定位，分阶段完成默认入口收口、精确选仓与 CLI 对齐、逐仓只读预演、逐仓执行回执与防漂移，以及带分级默认安全上限的受控并发（Git 扫描/预检加速 + 轻量 `exec`）。

## Shared Constraints

- **安全默认**：无参默认入口与所有预览/计划命令严格只读，不联网、不调用外部模型、不修改引用、工作树或暂存区；绝不隐式暂存或默认归属仓库内全部脏改动。
- **架构分层**：核心控制面不依赖 LLM 和 `repos.local.yaml`；交互快捷菜单迁至显式 `agent-repos menu`（保留 `ui` / `tui` 给未来全功能 TUI）；外部 Agent CLI 命令钩子（支持 `claude`、`codex`、`pi` 等）默认不绑定 `pi`。
- **向后兼容**：现有 `status --json` / `agent-repos --json` 返回仓库数组、`plan --json` 既有字段（`source`、`recommended`、`actions`、`repositories`、`syncBlockers`、`skipped`）保持向后兼容，新增能力通过扩展字段承载。
- **先子后父**：跨仓写操作（`sync` merge、`commit`、快照更新、`push`）严格遵守嵌套父子依赖，不做跨父子关系的盲目并发。
- **分级默认安全并发上限**（允许 `--concurrency N` 显式覆盖并校验合理边界）：
  - 本地 Git 只读扫描（`discover`）：`min(NumCPU, 6)`（或 `4~6`）
  - 远端网络拉取（`fetch` / `sync` 预检）：`4`
  - 跨仓命令执行（`exec`）：`max(2, min(NumCPU/2, 4))`（保守上限，防止子进程多核叠加把机器打爆）
- **明确不做**：通用任务调度器、数据库、MCP 服务、Turborepo 式包依赖构建图与远程构建缓存、有状态的跨会话“临时工作集”、跨仓 worktree 编排。

## Child Tasks & Order

| 顺序 | 子任务 | 依赖 | 交付重点 |
| --- | --- | --- | --- |
| 01 | [01 默认只读入口、显式 menu 与可配置 Agent CLI 解耦](../12-16-默认只读入口-显式-tui-命令与内置-pi-降级/prd.md) | 无 | 无参只读概览、`menu` 子命令、默认不绑 `pi`、`plan --json` 解耦 |
| 02 | [02 多路径精确选仓、按需文件清单与 CLI 动作对齐](../12-16-scope-and-cli-parity/prd.md) | 01 | 多选择器、精确单仓（含 `.`）vs 递归目录、按需脏文件列表、`sync --behind` |
| 03 | [03 逐仓只读预演（plan --json 结构化明细）](../12-16-structured-plan-preview/prd.md) | 02 | 逐仓目标/顺序/影响/阻塞/副作用/指针差异预测与等价 CLI 映射 |
| 04 | [04 逐仓执行回执与跨调用状态防漂移](../12-16-execution-report-and-drift-guard/prd.md) | 03 | 逐仓成功/失败/未执行与新 SHA 回执、跨 `plan -> execute` 状态指纹校验 |
| 05 | [05 Git 扫描与预检的受控并发](../12-16-git-bounded-concurrency/prd.md) | 无 | `discover` 与 `sync` 预检并发池、分级安全上限、确定性输出排序 |
| 06 | [06 轻量跨仓并发命令执行（exec）](../12-16-multi-repo-exec/prd.md) | 02, 05 | `agent-repos exec` 受控并发、按仓归拢日志、超时与逐仓 JSON 退出码摘要 |

## Integration Acceptance

- [x] 6 个子任务全部独立验收完成。
- [x] 在混合多仓（含父仓本地改动、嵌套子模块落后及指针差异、独立 clone、跳过路径）端到端验证：无参只读概览 → 精确选仓与文件清单 → `plan --json` 只读预演 → 按计划执行并核对逐仓回执与防漂移保护。
- [x] 验证并发扫描、并发预检与 `exec` 在默认安全并发上限下输出顺序确定、不破坏“先子后父”写约束、不出现竞态。
- [x] `go test -race ./...`、`go vet ./...` 与跨平台编译检查通过，中英文文档与帮助信息保持同步。

## Verification

- 全部 6 个子任务已按依赖顺序逐项交付并通过独立验证与本地提交（`190e342`、`fa1e4cd`、`ea25467`、`84b7f1f`、`4b11751`、`29b46f0`）。
- 端到端集成实测（编译二进制在临时混合工作区运行）：覆盖根仓脏改动、嵌套子模块 `sub/mid` 与 `sub/mid/leaf` 落后、独立 clone `apps/svc` 落后、跳过子模块 `vendor/skip`（`update=none`），依次验证无参只读概览、`status --exact . --files --json`、`plan --json`（`behind` 可用且 `targets` 先子后父 + 预计指针差异，`sync` 受阻于 `.`）、`sync --behind --expect-state <fp> --json` 逐仓成功回执、复用旧指纹触发防漂移拦截，以及 `exec apps/svc sub/mid --json -- git rev-parse --short HEAD` 受控并发执行。
- 全量 `go test -race ./...`（37.6s）、`go vet ./...` 与 `linux/amd64`、`darwin/arm64`、`windows/amd64` 交叉编译通过。
- 规范：无需新增 — 所有对外契约、默认只读入口、受控并发默认上限与 CLI 行为均维护在 `README.md` / `README.zh-CN.md` 并由 Go 竞态集成测试约束。
