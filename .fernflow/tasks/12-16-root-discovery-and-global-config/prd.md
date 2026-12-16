# 02 自动向上查找工作区根与用户级全局配置

## Goal

消除在子仓目录内操作必须每次手敲 `-C` 的摩擦，并支持用户级全局默认配置，避免在每个多仓工作区重复配置语言、主题和外部 Agent CLI 命令。

## Scope

1. **子目录自动向上查找工作区根（`workspace.go` / `main.go`）**
   - 当用户未显式传入 `-C`/`--directory` 时，从当前目录向上遍历至文件系统根，优先定位最外层含 `repos.yaml` 的 Git 工作区根；若不存在 `repos.yaml`，向上查找最外层由 `.gitmodules` 串起的顶层父仓根；若都不是嵌套子仓，则使用当前目录所在 Git 工作区根（`rev-parse --show-toplevel`）。
   - 显式传入 `-C` 时严格使用指定目录（不做隐式上跳）。
2. **用户级全局配置（`config.go` / `agent.go` / `language.go`）**
   - 路径遵循 XDG：`$XDG_CONFIG_HOME/agent-repos/config.yaml`（优先），否则 `~/.config/agent-repos/config.yaml`（通过 `os.UserConfigDir()` 或环境变量覆盖，方便测试隔离）；复用与 `repos.local.yaml` 一致的严格 YAML schema、符号链接检查和注释保留原子写入。
   - 生效优先级：`CLI 标志` > `环境变量` > `工作区 repos.local.yaml` > `历史本机 git config repos.*` > `用户级全局配置` > `repos.yaml 共享提示词` > `内置默认`。
   - `agent-repos config --global [init | set KEY VALUE | unset KEY]` 管理全局配置（允许在非 Git 目录下直接运行 `config --global`）。

## Acceptance Criteria

- [x] 在嵌套子仓目录内不传 `-C` 运行 `status`、`plan`、`run` 等命令，自动解析到顶层工作区根；显式 `-C` 严格按指定目录生效。
- [x] 全局配置文件作为 `repos.local.yaml` 的下层回退生效（覆盖 `ui.language`/`ui.style`/`ui.theme`/`sync.fetchOnStart`/`commitCommand`/`resolveCommand`/`model`/提示词），且 `config --global init|set|unset` 在工作区内外均可用。
- [x] 工作区 `repos.local.yaml` 仍高于全局配置，既有优先级与安全边界不变。

## Verification

- `go test -race ./...` 通过（39.3s），`go vet ./...` 通过。
- 新增集成测试 `TestAutoRootDiscoveryAndGlobalConfig`（`config_test.go`）：验证深层子仓目录自动寻根、显式 `-C` 不上跳、独立仓库不误跳、非 Git 目录下执行 `config --global set`、全局配置回退生效以及工作区 `repos.local.yaml` 覆盖优先级。
- 规范：无需新增 — 均由 `config_test.go` 与语言包完整性单测约束。
