# 02 工作区脚本（run）与并行流式输出（--stream）

## Goal

在无 `package.json` 的根仓和多语言子仓中，通过 `repos.yaml` 提供类似 `npm run` / `pnpm -r run` 的命名脚本能力（默认根仓执行、`run -r` 跨仓多态受控并发、`--dry-run` 预演），并为 `exec` 与 `run` 补齐可选的 `--stream` 实时前缀流式输出。

## Scope

1. **`repos.yaml` 的 `scripts` 声明（`manifest.go`）**
   - 在 `repos.yaml` 顶层新增可选 `scripts` 映射（继续保持 `KnownFields(true)` 严格校验）。
   - 每条脚本支持三种紧凑形态：
     - Shell 字符串：`check: "go test -race ./... && go vet ./..."`（执行时交由平台默认 shell：`sh -c` / Windows `cmd /c`）；
     - 参数数组：`lint: ["golangci-lint", "run"]`（直接 `exec`，无 shell 拼接）；
     - 对象形态：`{ desc, cmd (字符串或数组), scope (可选默认选择器列表), timeout (可选), failFast (可选) }`。
   - 保持 `agent` 字段安全边界不变，仅显式调用 `agent-repos run` 才会读取并执行 `scripts`。
2. **`agent-repos run` 子命令**
   - `agent-repos run`（无脚本名）：只读列出根仓（加 `-r` 时汇总各选中仓）已声明的脚本名、说明与默认范围（支持 `--json`）。
   - `agent-repos run <name> [-- <extra-args...>]`（默认模式）：在**根仓 `.`** 执行根仓 `repos.yaml` 声明的 `<name>` 脚本（解决根仓无 `package.json` 的痛点）。若脚本对象显式定义了 `scope` 或命令行传了 `-r` / 选择器 / 动态过滤标志，则进入跨仓受控并发模式。
   - `agent-repos run -r <name> [selectors/filters...] [-- <extra-args...>]`（跨仓多态并行模式，对标 `pnpm -r --if-present run`）：
     - 对选中仓库依次检查各自 `repos.yaml` 是否定义了 `<name>`：
       - 子仓有定义 → 执行该子仓自己的脚本（支持 Go / Node / Python 混排多态）；
       - 子仓无定义但根仓脚本对象声明了 `scope`（集中式跨仓脚本）→ 对命中仓执行集中定义的命令；
       - 均无定义 → 跳过该仓并标记 `skipped`（`reason: "script not defined"`），若所有选中仓均未定义且非 `--if-present` 可按默认清晰报错或提示（默认类似 `pnpm -r --if-present`，无任何仓定义时报错防拼写错误）。
     - 复用子任务 01 的全部排除与动态筛选标志（如 `agent-repos run -r test --since 30d !@docs`）和 `exec.go` 的受控并发池、`cleanGitEnv()`、超时、`--fail-fast` 与 `--json` 结构化回执。
   - `--dry-run`（含 `--json`）：严格只读预演，输出将命中的仓库列表、每仓待执行的精确命令、执行方式（shell/argv）、并发度与超时，绝不启动子进程。
3. **`--stream` 实时前缀流式输出（`exec` 与 `run` 共用）**
   - 默认模式与 `--json` 继续保持按仓缓冲归拢输出（确定性顺序、适合编程 Agent）。
   - 新增 `--stream`（与 `--json` 互斥）：并发执行时实时逐行流式输出到终端，每行带 `[<repo-path>] ` 前缀（带互斥锁保证整行不撕裂），最后仍输出统一的成功/失败/跳过汇总行。

## Exclusions

- 不自动扫描并解析子仓的 `package.json` / `Makefile`（只认 `repos.yaml` 中的 `scripts`，保持契约单一可预测）。
- 不做 Turborepo 式包依赖图（`^build`）与构建结果缓存。

## Acceptance Criteria

- [x] `repos.yaml` 支持字符串、参数数组和对象三种 `scripts` 声明；非法字段或空命令明确报错。
- [x] `agent-repos run` 无参列出可用脚本；`agent-repos run <name>` 默认在根仓执行一次；`agent-repos run <name> --dry-run [--json]` 只读预览目标仓库与命令不执行。
- [x] `agent-repos run -r <name> [selectors/filters...]` 支持子仓多态同名脚本与集中 `scope` 脚本，复用到 `--since`、`--dirty`、`!` 排除与保守默认安全并发上限，未声明脚本的仓库跳过并标注。
- [x] `agent-repos exec` 与 `agent-repos run` 支持 `--stream` 实时带 `[repo]` 前缀输出且整行不撕裂，同时保持默认归拢模式与 `--json` 回执不变。
- [x] 只读命令（无参概览、`status`、`plan`、`init`）绝不触发任何 `scripts` 执行。

## Verification

- `go test -race ./...` 通过（38.9s），`go vet ./...` 通过，Linux/macOS/Windows 交叉编译通过。
- 新增集成测试 `run_test.go`：`TestRunRootAndPolymorphicScriptsWithFilters`（无参列脚本、根仓字符串/数组脚本与 `-- extra-args` 透传、集中 `scope` 脚本、`-r` 跨仓多态脚本与未定义仓跳过、`--since 30d !@docs --dry-run --json` 只读预演、未知脚本报错）和 `TestStreamOutputAndInvalidScriptSchema`（`run --stream` 与 `exec --stream` 并发 `[repo]` 前缀整行流式输出、`--stream --json` 互斥校验，以及 5 类非法 `scripts` 声明拒绝）。
- 规范：无需新增 — `repos.yaml` 的 `scripts` 声明、`run` 显式执行信任边界与 `--stream` 行为已记录在 `README.md` / `README.zh-CN.md` 并由 `run_test.go` 回归约束。
