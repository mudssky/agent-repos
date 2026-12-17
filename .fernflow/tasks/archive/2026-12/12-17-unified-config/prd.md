# 统一分层配置、运行时覆盖与来源诊断

## Goal

按键解析全局、项目共享与项目本地偏好，支持环境变量和显式 CLI 覆盖，保留旧配置兼容与信任边界，提供类型校验及 config 来源诊断，为 Worktree 视图提供配置基础。

## Current Behavior

[现有配置模块](../../../../../internal/config/config.go) 已有全局和本地 YAML、部分项目共享字段、类型校验及编辑能力。当前 `Settings` 对 UI、并发和日志等偏好按本地文件是否存在决定是否读取全局值；例如本地仅设置主题，也可能丢失全局并发偏好。Agent 字段另有旧 Git 配置回退。目标是统一解析规则，不另起一套配置文件。

## Requirements

- 普通偏好按**单个键**由低到高解析：内置默认 → 用户全局 → 项目共享 → 项目本地 → 环境变量 → 显式 CLI 参数。后两者仅在运行时生效。保留 `AGENT_REPOS_CONFIG`、XDG 路径及既有语言、图标环境变量。省略参数不覆盖已有值；明确区分缺省、显式 false、无效值和 unset。
- 沿用全局 `config.yaml`、项目 `agent-repos.yaml` 和未跟踪的 `agent-repos.local.yaml`。项目范围沿用最近工作区、`--top` 与显式 `-C`，不逐级合并所有祖先清单。以键白名单定义类型、默认值、合法来源和校验；业务层使用强类型结果。
- 区分偏好与仓库声明：不从全局或环境变量注入 repos、remotes、groups、hookPolicies 或本机 links。共享清单不能新增外部 Agent 命令执行权限。保留 `repos.*` 旧 Git 配置和 Agent 提示词的既有回退顺序并在诊断中标明例外，避免静默改变已配置的命令。
- 保留 `config init/get/set/unset` 和 `--global` 的现有调用；未指定写入层时仍写项目本地。明确区分单层查询和最终值，补齐 `config list`、`config explain <key>` 及只读 JSON 输出，列明各层来源、被覆盖值与胜出原因。敏感信息和可能含凭据的命令参数不得原样输出。诊断不联网、不执行命令、不落盘。
- 优先评估 Koanf 与现有 Cobra/pflag + yaml.v3 方案，按逐键来源、严格解析、兼容性、依赖成本作选择并记录理由；未预先决定引入库。即使引入加载库，也不得用合并结果覆盖原文件或破坏无关字段、注释。
- 为[视图任务](../12-16-isolated-workspace-views/prd.md)定义可扩展的配置入口，支持目录、枚举和分支模板。P1 可用现有偏好独立验收；视图字段接入和命令由 P2 实现，不在本任务创建 worktree。

## Acceptance Criteria

- [x] 全局设置并发、本地只改主题时两个值同时生效；同一键跨层冲突、显式 false、unset 回退、环境变量与显式 flag 均有测试，诊断与实际执行一致。
- [x] 无配置、已有配置、旧 Git 配置、嵌套工作区和仓外全局操作均有兼容验证；明确记录按键继承带来的行为变化，更新中英文说明和样例。
- [x] 非法类型、未知/重复键、越权来源、受跟踪的本机配置和软链写入被拒绝，失败不破坏原文件；覆盖[现有配置边界测试](../../../../../internal/cli/config_test.go)。
- [x] 文本与 JSON 均可定位最终来源，不暴露敏感值；在临时目录验证读操作无写入、编辑只影响指定层。

## Verification

- 复用 Cobra/pflag 与 yaml.v3。Koanf 可组合数据源，但仍需保留原有 YAML 节点编辑、严格校验、Agent 特例和逐层脱敏追踪；仅按键合并无需引入第二套解析依赖。共享层仅开放安全偏好，不开放执行命令、自动拉取或修改日志保留策略。
- 新增 TestPerKeyPreferences、TestPreferenceDiagnosticsBoundaries，结合已有配置边界、仓外全局操作、旧 Git 提示词、语言选择和菜单测试验证。配置演示与读写规则已更新至双语 README 和同步样例。
- 格式检查、增量 lint、go mod tidy -diff、Betterleaks 目录扫描、go mod verify、go test -race -count=1 ./... 通过。
- 规范：无需新增 — 用户契约由双语 README 与配置边界测试维护，未另建规范目录。
