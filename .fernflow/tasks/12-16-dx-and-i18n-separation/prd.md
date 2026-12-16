# agent-repos DX 打磨与 i18n 配置化分离

## Goal

将全部中英文界面文案抽离到 `//go:embed` 语言包并建立防漏翻单测门禁，随后完成 5 项高收益 DX 优化：子目录自动寻根、用户级全局默认配置、Shell 动态补全/短别名/`list`、写命令统一 `--dry-run`，以及只读体检命令 `doctor`。

## Shared Constraints

- 零新增第三方依赖（复用 `go.yaml.in/yaml/v3`、`cobra`、`embed`）；保持单二进制分发与既有 JSON 契约向后兼容。
- 全部文案通过 `locales/en.yaml` 与 `locales/zh-CN.yaml` 管理，并通过单测强制校验 key 对齐、占位符一致以及 Cobra 命令/标志全覆盖。
- 自动寻根仅在未显式传 `-C` 时生效；显式 `-C` 始终严格以指定目录为准。
- 全局用户配置（`$XDG_CONFIG_HOME/agent-repos/config.yaml` 或 `~/.config/agent-repos/config.yaml`）严禁被纳入工作区跟踪，优先级低于工作区 `repos.local.yaml`。
- 所有只读命令（`doctor`、`list`、`--dry-run`、动态补全）绝不修改仓库、不隐式联网。

## Child Tasks & Order

| 顺序 | 子任务 | 依赖 | 交付重点 |
| --- | --- | --- | --- |
| 01 | [01 i18n 配置化分离（embed 语言包与完整性门禁）](../12-16-i18n-embed-locales/prd.md) | 无 | `locales/en.yaml` + `locales/zh-CN.yaml`、`//go:embed`、完整性与 Cobra 覆盖门禁测试 |
| 02 | [02 自动向上查找工作区根与用户级全局配置](../12-16-root-discovery-and-global-config/prd.md) | 01 | 子目录自动寻根、`~/.config/agent-repos/config.yaml`、`config --global` |
| 03 | [03 Shell 动态补全、高频短别名与 list 路径输出](../12-16-completion-aliases-and-list/prd.md) | 02 | `completion` + 动态补全、短别名（`st`/`x`/`r`/`ci`/`p`）、`list` 一行一路径 |
| 04 | [04 统一写命令 --dry-run 预演](../12-16-unified-write-dry-run/prd.md) | 01 | `sync`/`commit`/`push` `--dry-run`（复用 `plan.go`，支持文本与 `--json`） |
| 05 | [05 工作区与环境只读体检命令（doctor）](../12-16-workspace-doctor/prd.md) | 02 | `agent-repos doctor [--json]` 一次性体检清单、`.gitignore`、origin、分支与本机配置 |

## Integration Acceptance

- [x] 5 个子任务全部独立验收并分批本地提交。
- [x] 端到端验证：在子仓目录内不传 `-C` 运行 `status`/`list`/`doctor --json`/`sync --dry-run --json`，校验全局配置回退、动态补全与中英文语言包完整覆盖。
- [x] `go test -race ./...`、`go vet ./...` 与跨平台编译通过，中英文文档同步更新。

## Verification

- 全部 5 个子任务已独立验收并分批提交（`3449b46`、`50ebb0e`、`c42aaf9`、`91fadda`、`cf7a5f3`）。
- 端到端实测（`DX_PARENT_E2E_OK`）：在非 Git 目录执行 `config --global set ui.language zh-CN`，进入受管子仓深层目录 `apps/api/pkg` 不传 `-C` 依次验证 `st`（中文输出 + 自动寻根）、`ls`、`doctor --json`、`sync --dry-run --json` 与 `__complete run ""`（补全脚本 `ping`）。
- `go test -race ./...`（39.3s，含 `TestLocaleCompletenessAndCobraCoverage` 全量语言包门禁）、`go vet ./...` 与 `linux/amd64` / `darwin/arm64` / `windows/amd64` 交叉编译通过。
- 规范：无需新增 — 语言包完整性与全部新命令/标志已由自动化测试与中英文 README 约束。
