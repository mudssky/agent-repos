# 多仓长任务中断续跑、智能进度展示与双层日志体系

## 背景

在跨几十个仓库执行重型任务（尤其是 `concurrency: 1` 串行跑 `repos run -r qa`、`test`、`build`）时，面临三个关键工程痛点：
1. **中断无法续跑**：单仓报错、手动 `Ctrl+C`、OOM Kill 或断电后，重新跑会把前面已经耗时几十分钟通过的仓库全量重跑一遍。
2. **等待过程黑盒**：默认缓冲输出模式下，命令耗时较长时用户看不到正在跑哪个仓库、哪条命令以及总体进度。
3. **排错日志难回溯**：当前 `MaxExecOutputBytes`（64 KiB）截断内存输出且无持久化；长任务事后排错缺少完整逐仓日志，CLI 自身排错也缺少结构化 debug 日志。

---

## 待讨论的 3 个设计模块

### 1. 中断续跑（Checkpoint / Resume）
- **状态落盘位置**：遵循 `project-standards/references/cli-runtime-directories.md` 的 XDG state 目录，存于 `~/.local/state/agent-repos/runs/<run-id>/state.json`（不污染工作区 Git 目录）。
- **抗崩溃 / 抗 OOM / 抗断电设计**：
  - 任务启动时立即原子写入初始计划（`runId`、工作区根、命令/脚本签名、目标仓列表及各仓 `beforeHead` + 脏状态指纹、初始状态 `pending`）；
  - 每开始一个仓原子写 `running`，每结束一个仓立即原子写 `succeeded` / `failed` / `timed_out`（含 `exitCode`、`durationMs`、`logFile`）；
  - 若进程被 OOM Kill（SIGKILL）或断电，上次停在 `running` 的仓库在续跑时自动视为未完成重新执行。
- **续跑策略（待拍板）**：
  - `repos run -r qa --resume [run-id|last]`：跳过上次已 `succeeded` 的仓库，继续执行 `pending` / `running` / `failed` / `canceled` 的仓库；
  - `repos run -r qa --retry-failed [run-id|last]`：仅重跑上次 `failed` / `timed_out` / `running` 的仓库；
  - **防脏跳过校验**：若某个已 `succeeded` 仓库在两次运行之间 `HEAD` 或工作树脏状态已变化（说明你改了代码），是否自动重新执行？（推荐：默认自动重跑状态已变的仓，避免“改了代码却被旧成功记录跳过”的假绿！）

### 2. 智能进度展示（当前仓库 + 延迟进度条）
- **核心原则（不破坏脚本/Agent `--json` 与管道输出）**：
  - **进度 UI 一律写 `stderr`**，绝不污染 `stdout`（`--json` 和 `--stream` 模式下默认关闭进度条）。
  - **TTY 终端**：
    - 立即显示单行状态（如 `[3/15] running apps/sitehub · pnpm run qa (12s)`），支持展示当前并发运行中的多个仓库；
    - 超过一定阈值（如 `> 1.5s` 或任务数 `>= 2`）展示紧凑进度条 + 已用时间 + 成功/失败计数，完成后自动清行打印汇总。
  - **非 TTY / CI / Agent 日志环境**：不用 ANSI 覆盖刷新，改为简洁的逐仓起止事件行（`[3/15] start apps/sitehub ...` / `ok apps/sitehub (14.2s)`），避免终端控制符乱码。
  - 提供 `--no-progress` 显式关闭。

### 3. 双层日志最佳实践（CLI 自身日志 vs 被执行命令日志）
区分两类完全不同语义的日志：

1. **被执行命令的逐仓完整日志（Job Logs）**：
   - 位置：`~/.local/state/agent-repos/runs/<run-id>/logs/<sanitized-repo-path>.log`（无 64 KiB 截断，保留完整 stdout/stderr，文件权限 `0600`）；
   - `exec` / `run` 失败汇总与 `--json` 回执中直接附带 `logFile` 路径，方便人或 Agent 直接打开排查；
   - 提供轻量回查与清理命令：`repos logs [run-id|last] [repo]`，并按保留策略自动轮转清理（例如默认保留最近 20 次运行或 14 天，防止磁盘无限增长）。
2. **CLI 自身诊断日志（CLI Debug/Trace Logs）**：
   - 使用 Go 标准库 `log/slog`（符合 `project-standards/references/logging.md`：key 用 `snake_case`，禁止混用业务输出）；
   - 默认静默（不影响正常终端输出），通过 `--debug` 或 `AGENT_REPOS_LOG=debug`（或 `--log-file <path>`）输出 Git 命令耗时、选择器命中、并发池调度、配置来源追踪等诊断事件；
   - **安全红线**：记录 URL / 环境变量 / 命令参数时做凭据脱敏（不回显带 token 的 URL 密码段或 secret）。

---

## 待拍板决策点（压缩后继续讨论）
1. `--resume` 时，已成功但工作树/HEAD 发生变动的仓库：默认自动重跑还是严格跳过？
2. 进度条默认行为：是否在 TTY 下默认开启（`stderr` 输出、`--json`/`--stream` 自动禁用），延迟阈值选 `0s`（立即显示当前仓名）还是 `1~2s`（超阈值再补进度条）？
3. 日志保留策略：默认保留最近多少次运行（如 20 次 / 14 天），以及是否需要 `repos logs` 子命令？
