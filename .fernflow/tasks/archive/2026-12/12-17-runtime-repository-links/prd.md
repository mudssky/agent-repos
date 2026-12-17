# 为运行仓提供跨平台目录映射与显式批量操作

## Goal

增强 agent-repos 的 links，支持跨平台路径与本机覆盖、按需发现和缓存、安全映射、显式选择运行仓并批量操作。

## 范围与交接

从 dev-workspace 的 [12-17-agent-config-live-workspace](../../../../../../../.fernflow/tasks/12-17-agent-config-live-workspace/prd.md) 拆出。本仓独立交付通用 CLI、测试、使用文档和仓内 Skill；消费方另行负责共享清单和本机接入。跨仓引用仅用于定位，不创建 FernFlow 跨项目依赖。

已选原生增强 links，不另建独立工作区。共享平台默认值加本机覆盖，不引入机器 Profile。以下方案已完成实现并在 Linux 真机验证。

## 已确认方案（优化定稿）

- **稳定键与目录映射**：以 `live/example` 等工作区相对路径为稳定键。CLI 复用 `kind: linked`，目录链接、仓库发现、状态和批量命令使用同一已确认目标。Linux/macOS 使用目录软链接，Windows 本地目录使用 NTFS Junction（拒绝 UNC 网络路径；移除前严格校验 reparse point 与目标一致，且仅用非递归 `os.Remove`）。
- **零污染本机忽略**：`links apply` 将受管目录链接路径写入本机未跟踪的 `.git/info/exclude` 托管块（`links remove` 同步清理条目及空父目录），绝不改写受跟踪的 `.gitignore`，确保各机器独立激活/移除不弄脏总仓 `git status`。
- **共享模板与本机覆盖**：
  - 共享 `agent-repos.yaml` 新增 `linkTemplates`，支持 `path` 简写字符串或 `{default, linux, darwin, windows}` 分平台声明、`branch`/`remote`/`desc`/`tags`、`mount`（默认 `true`，可选 `false` 为纯 CLI 虚拟挂载）及 `policy`（默认 `explicit`，可选 `default`）。CLI 不内置个人配置清单或宿主规则。
  - 未跟踪的 `agent-repos.local.yaml` 新增 `linkOverrides`（支持简写路径字符串或映射：`enabled`、`path`、`mount`、`policy`、`branch`、`remote`、`desc`、`tags`），按本机工作区隔离，不依赖 hostname。保留原有仅本机 `links` 的行为；同键与 `linkTemplates`/`linkOverrides` 冲突时明确报错，不静默接管。
- **路径优先级与安全变量展开**：
  - 优先级：本机禁用（`enabled: false`）→ 本机 `linkOverrides.path` → 当前平台（`linux`/`darwin`/`windows`，WSL 的 Linux CLI 按 `linux`）→ `default`。
  - 仅对最终选中的原始路径展开 `~` 与白名单 `${VAR}`（`HOME`、`XDG_CONFIG_HOME` 默认 `~/.config`、`XDG_DATA_HOME` 默认 `~/.local/share`、`XDG_STATE_HOME` 默认 `~/.local/state`、`APPDATA`、`LOCALAPPDATA`、`USERPROFILE`），不执行 shell，拒绝未授权变量与相对路径逃逸。
  - 显式覆盖失效、变量缺失、目标非精确 Git 根（校验 `git rev-parse --show-toplevel` 与规范化路径一致，拒绝子目录、bare 仓、自引用或与工作区已有仓真实路径重复）时明确报告原因，不回退到另一份仓库，不创建或克隆目标。按真实路径去重，不按 origin 合并不同 worktree。
- **显式授权、孤儿链接恢复与寻根边界**：
  - 共享声明不自动授予外部目录访问权。`links apply --dry-run` 无需预先 `scan` 即可在内存中直接完成解析与预演（不落盘），展示逻辑键、命中层、解析目标、动作和冲突；显式 `links apply` 后才激活绑定与目录链接。
  - 若 `StateDir` 缓存被清空或工作区搬迁，磁盘已有指向同一预期真实 Git 根的软链/Junction 会在 `apply --dry-run` 中标为 `rebind`，确认 `apply` 后幂等恢复绑定；同名真实目录、普通文件或指向他处的链接严格阻断。
  - 进入运行仓目录链接后，寻根停留在当前运行仓边界，不向上冒泡到总工作区；跨仓批量操作统一在总仓显式发起。
- **`explicit` 策略的全命令边界**：
  - 只读清点命令（`list`、`status`、`tree`、`overview`）默认可见已激活运行仓。
  - 操作/写/执行/规划类命令（`sync`、`commit`、`push`、`auto`、`exec`、`run`、`search`、`plan`、`menu`、`hooks`、`catalog`、`workspace`、`view`）默认排除 `explicit` 运行仓，必须通过显式正向选择器（路径、前缀、glob、`@group`，不含全仓 `.`）或 `--kind linked` 才会纳入；纯 `!排除` 与纯动态标志（如 `--dirty`/`--behind`）以及 `hookPolicies` 的 `match: { all: true }` 均不触发 `explicit` 运行仓。
  - `search` 根仓扫描自动排除已挂载的 `linked` 目录，防止穿透进入运行仓；显式选中后默认遵守 Git 忽略规则。`adopt` / `discover` 自动跳过受管链接与符号链接，不误报为未纳管仓库。
  - 已激活运行仓若发生漂移或目标丢失，只读命令（`status`/`list`/`overview`/`doctor`）单行标注异常而不中断整仓展示；命中该漂移仓的写/执行命令立即阻断并提示修复。

## 本机发现与缺失处理（已确认按需扫描与本机缓存）

- Git 只保存候选清单。人工覆盖与探测结果分开：后者复用 CLI 的 `runstate.StateDir()`（`<stateDir>/links/<workspaceDigest>.json`），按工作区隔离，保存上次检查时间、规则指纹、状态、命中层、解析结果和已激活绑定，不提交 Git，不把缺失写成永久禁用。
- 仅在显式 `links scan`、`links apply` 或 `links doctor` 时探测声明路径，不遍历磁盘、不执行宿主程序。`links scan` 只刷新本机发现记录，不自动激活；`--dry-run` 不落盘。以可用精确 Git 根为准，不用 PATH 判断工具安装情况。目录不存在标 `missing` 并跳过，不阻塞其余可用项；非仓、权限异常、显式路径配置错误或真实路径冲突单列诊断。
- 日常 `list`/`status`/批量选择只纳入已激活且指纹匹配的项；已知缺失项不再探测，`links list --all` 直接读缓存展示上次结果。没有可选仓（如空 `@runtime` 分组）时返回未匹配错误，绝不退回全工作区。
- 安装新工具后可定向 `links scan <key>` / `links apply <key>` 刷新并激活。规则、本机覆盖或解析路径变化仅使受影响项进入 `stale`（待刷新），旧绑定绝不授权新路径。

## 命令与交付边界

- 提供全量或按键的 `links list [--all]`、`links scan`、`links apply [--dry-run]`、`links doctor`、`links remove|rm [--dry-run] [--all]`，全子命令支持 `--json` 结构化输出，统一状态枚举：`active`、`available`、`missing`、`disabled`、`stale`、`drifted`、`invalid`、`legacy`。
- `links apply` 仅激活目录、`.git/info/exclude` 与 CLI 绑定，不运行安装器、配置生成或提取脚本，不改目标仓内容。不通过全局分发、发版或真实目录写入完成本任务验收。
- 文档与仓内 Skill（同步 `skills/agent-repos/` 与 `internal/ops/skilldata/`）说明配置、旧版兼容、安装后刷新、批量选择边界和安全移除；说明外部编辑器索引及沙箱权限不受链接控制。向消费方提供可验证的 CLI 版本或构建标识、配置样例及平台验证结果。

## 既有证据

拆分前在 Linux 用 v0.6.0 和两个临时 Git 仓验证了手工软链接和本机 links 能共同使用，按目录或标签批量 exec 命中真实仓。该实验依赖独立工作区，不证明新功能已实现。

## 验收结果

- [x] 在临时 Git 仓验证：通过入口编辑样例文件、运行相对路径脚本、查看 Git 状态，结果与直接进入目标一致；submodule 不变（`TestRuntimeLinksLifecycleIsolationAndSafeRemoval`、`TestRuntimeLinksRejectNonGitRootDuplicateRealPathAndKeepSubmodulesIntact`）。
- [x] 选中运行仓时每个真实仓只执行一次，按分组或目录批量检查能识别单仓改动；顶层无范围写操作、纯排除、纯动态筛选、`hookPolicies(all: true)` 和普通仓组不选中运行仓（`TestRuntimeLinksLifecycleIsolationAndSafeRemoval`、`TestRuntimeLinksHookPolicyAndVirtualMount`）。
- [x] 同一声明下通过 `RuntimeEnv` 模拟验证 Linux、macOS、Windows 路径解析与优先级，以及自定义路径覆盖、本机禁用、失效覆盖不回退、目标漂移阻断、缓存丢失 `rebind`、旧 `links` 兼容与共享声明未激活隔离（`TestResolveRuleCrossPlatformAndPriority`、`TestExpandLinkPathSecurityAndErrors`、`TestRuntimeLinksOverridesConflictsDriftRebindAndLegacyCompat`）。
- [x] 混合可用与缺失、空 `@runtime` 分组报错不退回全工作区、日常 `links list --all` 复用缓存不重扫缺失项、后装后定向 `links scan`/`apply` 刷新激活，且扫描与激活不产生总仓 Git 改动（写入 `.git/info/exclude` 托管块）。
- [x] 验证路径覆盖、缺失目标、同名真实目录、非精确 Git 根、重复真实路径与重复执行；`links remove/rm` 安全校验归属和目标一致后移除入口，不影响目标仓及未提交改动。
- [x] 覆盖 `links list/scan/apply/doctor/remove` 命令级验证与无范围/显式 `search` 行为边界；全量 `go test -race ./...`、`golangci-lint`（基线 `0 issues`）、`betterleaks` 和 Linux/macOS/Windows 三端交叉编译通过。
- **交付构建标识**：实现提交 `6697fb6`（本地验收构建 `agent-repos version dev-6697fb6`）。
- **平台实测说明**：Linux（x86_64）已在真实临时 Git 仓完成端到端运行测试；macOS 与 Windows 已完成交叉编译及 `RuntimeEnv` 路径解析/变量展开/UNC 拒绝单元测试，**macOS 真机软链与 Windows 真机 NTFS Junction 实机运行待在对应宿主机复核**。
