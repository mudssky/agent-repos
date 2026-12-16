# 05 工作区与环境只读体检命令（doctor）

## Goal

提供一次性只读体检命令 `agent-repos doctor [--json]`，一次性汇总工作区、清单、子模块、Git 环境与本机/全局配置中的全部健康问题，不再在第一个错误处中断。

## Scope

1. 新建 `doctor.go`，实现非短路只读体检，涵盖以下检查项（每项返回 `ok` / `warn` / `error` 状态、检查类别、仓库路径、摘要与修复建议）：
   - **环境**：`git` 可执行文件与版本；
   - **工作区根与发现**：解析到的工作区根路径、各层 `repos.yaml` 与 `.gitmodules` 语法及冲突检查；
   - **独立 clone 边界**：`.gitignore` 是否已包含锚定规则 `/<rel>/`，已有 clone 的 `remote.origin.url` 是否与清单一致；
   - **仓库状态健康度**：缺失检出、未解冲突、进行中 Git 操作、游离 HEAD、缺失 `origin/<branch>` 同名上游、分支偏离配置目标、历史分叉；
   - **配置与外部 CLI**：`repos.local.yaml`（未跟踪/非符号链接/语法）与用户级全局配置状态，以及已配置的 `commitCommand` / `resolveCommand` 可执行文件是否存在于 `PATH` 中。
2. 输出格式：
   - 文本模式按 `✓` / `!` / `✗` 分类展示全部发现项及修复提示，末尾输出汇总计数；
   - `--json` 模式输出结构化 `doctorReport`（含 `root`、`ok`、`errors`、`warnings`、`checks`）。
3. 退出码约定：存在 `error` 级问题时返回非零退出码（`--json` 走 `reportedError` 避免 stderr 重复错误 JSON）；仅有 `ok` / `warn` 时返回 `0`。

## Acceptance Criteria

- [x] `agent-repos doctor` 严格只读，不修改任何文件、不联网、不调用模型。
- [x] 在存在多个问题的工作区（如缺 `.gitignore` 规则、缺上游、游离 HEAD、无效外部 CLI 命令）中一次性列出全部问题并给出修复建议，不因首个问题短路。
- [x] `--json` 输出完整结构化 `doctorReport`，存在 `error` 时退出码非零，健康或仅告警时退出码为 `0`。

## Verification

- `go test -race ./...` 通过（39.3s），`go vet ./...` 通过，Linux/macOS/Windows 交叉编译通过。
- 新增集成测试 `doctor_test.go`：`TestDoctorHealthyAndMultiIssueWorkspace`（验证健康工作区零错误通过、多问题混合工作区一次性全量检出缺失 `.gitignore` 锚定规则 / 游离 HEAD / 无效 `commitCommand` 可执行文件、`--json` 完整回执与非零退出码、中文文本输出及只读不变性）。
- 规范：无需新增 — 所有新命令/标志已由 `TestLocaleCompletenessAndCobraCoverage` 和中英文 README 覆盖。
