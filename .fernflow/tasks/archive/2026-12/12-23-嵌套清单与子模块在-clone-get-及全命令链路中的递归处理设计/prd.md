# 嵌套清单与子模块在 clone/get 及全命令链路中的递归处理设计

## Goal

为 `agent-repos` 建立统一的**递归拉取策略引擎**（内置零配置默认不递归，支持全局与工作区本地按默认/平台/host/remote/路径覆写，以及 CLI 显式开关），统一覆盖 `clone`（路径与 URL 模式）、`get`、`init`、`add`、`sync --init` 等全部拉取入口，并补齐 `sync --locked` 穿过 manifest clone 父仓、嵌套清单 `scanExplicit`/`syncExplicit` 策略生效、以及父仓未检出时跨层 `@group`/深层路径按需拉取祖先父仓的 3 处关联缺口。

## Requirements

### 1. 统一递归拉取策略与配置模型

1. **内置零配置默认值（对标 Git 默认不递归 submodule 心智，全拉取入口统一）**：
   - 参照 `git clone` 默认不自动拉取 submodule（需 `--recurse-submodules` 或 `submodule.recurse=true`）的行为习惯，`clone.recursive` 内置默认值统一为 `false`。
   - 任何拉取入口（`clone <path|@group>`、`clone <url>`、`get [path|@group]`、`init [path|@group]`、`add <url|name>`、`sync --init`）在零配置且未传 `--recursive` 时，只拉取本次直接选中的目标层（如无参 `init`/`get` 拉取当前工作区第 1 层非 lazy 直接子仓/submodule；带 selector/URL 拉取选中的目标仓），**不自动钻入刚克隆或已存在的子仓内部拉取其嵌套 `agent-repos.yaml` 子仓或 `.gitmodules` 子模块**。
2. **分层配置与按来源/路径覆写**：
   - 支持在全局配置 `~/.config/agent-repos/config.yaml` 与工作区本地配置 `agent-repos.local.yaml` 中配置 `clone:` 区块：
     - `clone.recursive`: `bool`（全局/本地默认，`false` 或 `true`），支持 `agent-repos config get/set/unset/explain clone.recursive` 与环境变量 `AGENT_REPOS_CLONE_RECURSIVE`。
     - `clone.recursiveByPlatform`: `map[string]bool`（全局与本地均可用），键支持规范平台名（`github`、`gitea`、`gitlab`、`bitbucket`、`local`、`git`）、`agent-repos.yaml` 的 remote 别名、或 URL host（如 `github.com`、`git.internal`，大小写不敏感）。
     - `clone.recursiveByPath`: `map[string]bool`（**仅工作区 `agent-repos.local.yaml` 可用**，全局配置拒绝该键，与 `scan.explicit`/`sync.explicit` 保持一致），键支持工作区相对路径 glob（如 `reference/**`、`hubs/**`）。
   - **配置优先级（高 → 低）**：
     1. CLI 显式开关：`--recursive` / `-r`（强制 `true`）或 `--no-recursive`（强制 `false`）
     2. 环境变量 `AGENT_REPOS_CLONE_RECURSIVE`（覆写默认标量；仅当未命中更具体的路径/平台规则或作为默认层按约定处理，见 `design.md`）
     3. 工作区 `agent-repos.local.yaml`：`recursiveByPath`（多条命中时更具体模式优先） > `recursiveByPlatform`（host > remote 别名 > platform slug） > `clone.recursive`
     4. 全局 `~/.config/agent-repos/config.yaml`：`recursiveByPlatform`（host > remote 别名 > platform slug） > `clone.recursive`
     5. 内置默认值：`false`
   - **安全边界**：共享的 `agent-repos.yaml`（无论根仓还是嵌套子仓）不参与递归默认提权；外部被克隆仓自带的 `agent-repos.yaml` 不能绕过用户的 `false` 策略。
3. **逐层判定语义**：
   - 策略评估对象是**当前正准备展开其后代的仓库 R**（依据 R 的工作区路径、remote 别名、URL host 与检测平台）：
     - 若评估为 `true`，则递归初始化 R 内部的非 lazy 嵌套 `agent-repos.yaml` 子仓（遵循 `--include-lazy` 与 `!exclude` 排除选择器）以及 R 的 `.gitmodules` 子模块；并对每个新检出/已检出的直接子仓继续逐层应用同一策略（受 16 层 / 1024 仓上限保护）。
     - 例如：`clone.recursive: true` 且 `clone.recursiveByPlatform.github: false` 时，拉取 `gitea` 父仓 A 会拉取 A 的直接子仓/submodule（即使其中某个直接 submodule B 指向 GitHub），但进入 B 时因 B 命中 `github: false`，不会继续递归进 B 内部拉取 B 的后代。
   - **幂等补齐**：当目标父仓已存在于本地、但内部存在未克隆的嵌套子仓或未初始化的 submodule 时，再次执行 `clone <hub>` / `get <hub>` / `init <hub>`（在策略解析为 `true` 或传 `--recursive` 时），须继续进入父仓并补齐缺失后代。
4. **跳过提示（不静默吞掉）**：
   - 当任何已检出目标仓库因递归策略为 `false` 而跳过其内部未初始化的嵌套子仓或 `.gitmodules` 子模块时，须：
     - 在可读输出中打印清晰提示（指出仓路径、未初始化的嵌套子仓/子模块数量、命中的策略原因及一键补拉命令如 `agent-repos get --recursive <path>`）；
     - 在结构化 JSON 报告中提供可机读的跳过明细字段（兼容既有消费者）。

### 2. CLI 开关与命令覆盖

- 拉取类命令统一新增互斥开关（不再引入 `--exact`，保持 `--exact` 仅用于 `status`/`sync`/`list` 等过滤型命令）：
  - `--recursive` / `-r`：本次强制递归拉取嵌套清单子仓与 submodule；
  - `--no-recursive`：本次强制不递归（覆盖全局/本地配置中的 `true`）。
  - 覆盖命令：`clone`（路径模式与 URL 模式均支持）、`get`、`init`、`add`、`sync`（与 `--init` 配合使用）。
- 放行 `clone <path|@group>` 携带 `--recursive` / `-r` / `--no-recursive` / `--include-lazy`（`validateManifestCloneFlags` 仅拦截 URL 专用参数 `--ref`/`--fork`/`--path`/`--branch`/`--upstream`/`--register`/`--desc`/`--tag`）。

### 3. 全命令链路关联缺口修复

1. **`sync --locked`（`RestorePins`）穿过 manifest clone 父仓**：
   - `workspace.RestorePins` 不再只用空 `manifest.Manifest{}` 沿 `.gitmodules` 遍历，而是同时加载当前目录的 `agent-repos.yaml`（若有），对已检出的 manifest clone 子仓继续递归调用 `RestorePins`，从而恢复嵌套在 manifest clone 子仓内部的 `.gitmodules` submodule pin；未检出或 `Skip` 的子仓按安全规则跳过，继续保留 16 层递归上限与脏工作区/悬空 detached HEAD 保护。
2. **嵌套 `agent-repos.yaml` 的 `scanExplicit` / `syncExplicit` 生效**：
   - 嵌套父仓（如 `hubs/eternity-kingdom/agent-repos.yaml`）自身声明的 `scanExplicit` / `syncExplicit` 路径模式，须按该父仓的工作区相对路径前缀归一化后仅作用于该父仓子树内的后代（不越权影响根仓、祖先或兄弟仓）；
   - 保持既有的单仓显式覆写（`scan: default` / `sync: default`）和本地 `agent-repos.local.yaml` 强制覆写优先级。
3. **父仓未检出时，跨层 `@group` 与深层路径按需拉取祖先父仓**：
   - 当根仓 `agent-repos.yaml` 定义了跨层 group（如 `@vaults` 指向 `hubs/eternity-kingdom/career` 等）或用户显式传入深层路径（如 `clone hubs/eternity-kingdom/career`、`get @vaults`），而祖先父仓 `hubs/eternity-kingdom` 尚未检出时：
     - 识别目标路径的未检出祖先父仓（存在于已知清单中），先按需仅拉取该祖先父仓本身（**不顺带拉取该父仓下未选中的兄弟仓**）；
     - 祖先检出后重新解析其嵌套清单与 `.gitmodules`，再定位并拉取用户显式请求的目标子仓；
     - 目标子仓自身是否继续向下递归，照常由统一递归策略引擎决定。
   - 若多级祖先均未检出，允许按路径前缀逐层向下按需拉取祖先（受 16 层深度保护），直至命中目标或确认目标不存在并给出明确错误。

### 4. Skill 与文档同步（防止 Agent 误判默认递归）

- 同步更新 `internal/ops/skilldata/` 与 `skills/agent-repos/` 下的中英 `SKILL.md`、`SKILL.zh-CN.md` 及 `references/maintenance.md`、`references-zh-CN/maintenance.md`（通过 `skill_sync_test.go` 一致性校验）：
  - 明确说明 `clone` / `get` / `init` / `add` / `sync --init` 对标 `git clone`，**默认不自动递归拉取**嵌套 `agent-repos.yaml` 子仓与 `.gitmodules` 子模块；
  - 说明何时传 `--recursive` / `-r` 或 `--no-recursive`，以及 `clone.recursive`、`clone.recursiveByPlatform`、`clone.recursiveByPath` 配置方式；
  - 提醒 Agent 关注跳过提示/报告字段，避免在仅拉取父仓后误以为嵌套子仓或子模块已经检出；
  - 同步补充跨层 `@group` / 深层路径（如 `clone @vaults`）按需拉取祖先父仓的用法。
- 同步更新 `agent-repos.local.example.yaml`（通过 `example_sync_test.go`）与中英 `README.md` / `README.zh-CN.md`（通过 `docs_parity_test.go`）。

### 5. 排除项（Non-Goals）

- 不改变 `adopt` / `mv` 的单根边界（不跨子仓修改嵌套 `agent-repos.yaml`，`mv` 继续拒绝移动 submodule）。
- 不引入自动从共享 `agent-repos.yaml` 启用默认递归（遵循已确认的 D1-A）。
- 本期仅支持布尔递归开关（`true`/`false`），不拆分 `manifests`/`submodules` 细粒度枚举值（数据结构预留扩展余地即可）。

## Verification Strategy

遵循项目 Go 工程规范，使用 `go test ./...`、`golangci-lint run` 及 CLI 文档契约测试（`docs_parity_test.go`）作为核心验证手段：
1. **配置与策略引擎单测**（`internal/config`、`internal/workspace`）：覆盖全局/本地/env/flag 解析、合法性校验、拒绝全局 `clone.recursiveByPath`、优先级（CLI > local path > local platform/host/remote > local default > global platform/host/remote > global default > builtin `false`）及 `config list/get/set/unset/explain`。
2. **拉取入口集成测试**（`internal/cli`、`internal/ops`）：
   - 零配置下 `init`、`get`、`clone <hub>`、`clone <url>`、`add <url>` 均默认不递归后代，且输出跳过提示与结构化字段；
   - 全局配置 `clone.recursive: true` + `clone.recursiveByPlatform.github: false` 下的跨平台混合拓扑（gitea 父仓 + github submodule + 嵌套 `agent-repos.yaml`）逐层递归行为；
   - 已存在父仓再次执行 `clone <hub>` / `get <hub>` 的幂等补齐；
   - `--recursive` / `-r`、`--no-recursive`、`--include-lazy`、`!exclude` 组合行为与互斥报错；
   - `sync --init` 与 `--recursive`/`--no-recursive` 配合。
3. **关联缺口集成测试**：
   - `sync --locked` 穿过已检出 manifest clone 父仓恢复其内部 submodule pin（含多层嵌套与脏保护）；
   - 嵌套 `agent-repos.yaml` 声明 `scanExplicit`/`syncExplicit` 仅对子树生效、不越权且可被子仓 `default` 覆盖；
   - 父仓未检出时执行 `clone @vaults` 与 `clone hubs/eternity-kingdom/career` 按需仅拉祖先父仓与选中子仓（不拉无关兄弟仓）。
4. **文档与既有测试回归**：
   - 更新受零配置默认 `false` 影响的既有嵌套初始化测试（如 `internal/cli/workspace_test.go`）；
   - 同步更新 `agent-repos.local.example.yaml`、README（中英）及内置 Skill 文档，通过 `example_sync_test.go` 与 `docs_parity_test.go`。

## Acceptance Criteria

- [x] 零配置下执行 `agent-repos clone <hub>`、`get <hub>`、`init`、`get`、`clone <url>`、`add <url>` 均只拉取直接目标层而不自动递归后代；当目标仓内存在未初始化的嵌套子仓或 submodule 时，终端与 JSON 输出均明确提示跳过数量、策略原因及补拉命令。
- [x] 在全局配置设置 `clone.recursive: true` 且 `clone.recursiveByPlatform.github: false` 后：`clone hubs/eternity-kingdom`（gitea）自动递归拉取其全部非 lazy 嵌套子仓；`clone https://github.com/...` 不自动递归并输出提示；若 gitea 父仓包含指向 GitHub 的直接 submodule，该 submodule 会被拉取但不再递归进其内部。
- [x] 已检出父仓但缺失嵌套子仓/submodule 时，在递归生效条件下再次执行 `clone <hub>` / `get <hub>` 幂等补齐缺失后代；传 `--no-recursive` 时跳过后代；传 `--recursive` / `-r` 时覆盖 `false` 策略。
- [x] `agent-repos config get/set/unset/explain clone.recursive` 与环境变量 `AGENT_REPOS_CLONE_RECURSIVE` 正常工作；全局配置写入 `clone.recursiveByPath` 时被明确拒绝，工作区 `agent-repos.local.yaml` 生效且按路径 glob > 平台/host/remote > 默认优先级解析。
- [x] `agent-repos sync --locked` 能穿过已检出的 manifest clone 父仓恢复其内部 submodule pin，且未破坏既有脏检查与 detached HEAD 保护。
- [x] 嵌套 `agent-repos.yaml` 中声明的 `scanExplicit` / `syncExplicit` 自动按父仓前缀归一化并仅作用于该子树，不越权影响父仓或兄弟仓。
- [x] 父仓 `hubs/eternity-kingdom` 尚未检出时，执行 `agent-repos clone @vaults` 或 `agent-repos clone hubs/eternity-kingdom/career` 能自动先拉取 `hubs/eternity-kingdom` 本身，再仅拉取目标子仓（不顺带拉取未选中的兄弟仓）。
- [x] `go test ./...`（含 `skill_sync_test.go`、`example_sync_test.go`、`docs_parity_test.go`）与 `golangci-lint run` 全部通过；`internal/ops/skilldata/` 与 `skills/agent-repos/`（中英 `SKILL` 及 `maintenance.md`）、`agent-repos.local.example.yaml` 及中英 README 均已明确写出“对标 Git 默认不递归、`--recursive`/`-r`/`--no-recursive` 与 `clone.recursive*` 策略配置”指引。

## Delivery Summary & Verification Evidence

- **核心交付**：
  - `internal/config/clone_policy.go`、`config.go`、`resolve.go`、`manifest/preferences.go`：新增 `clone.recursive`、`clone.recursiveByPlatform`、`clone.recursiveByPath` 策略引擎与 `AGENT_REPOS_CLONE_RECURSIVE` 支持。
  - `internal/workspace/init_recursive.go`、`workspace.go`、`report.go`、`scan.go`、`scan_policy.go`、`sync.go`：实现逐层递归判定、`SkippedNestedInfo` 结构化回报、嵌套 `scanExplicit`/`syncExplicit` 子树作用域归一化，以及 `RestorePins` 穿过已检出 manifest clone 父仓。
  - `internal/ops/clone.go`、`adopt.go`、`internal/i18n/locales/*.yaml`：`clone <url>` 与 `add` 接入统一策略与 `--no-recurse-submodules` 编排，并输出跳过提示与 JSON `skippedNested`。
  - `internal/cli/init_plan.go`、`clone.go`、`commands.go`、`cli.go`、`dispatch.go`、`scan.go`：全拉取入口绑定 `--recursive`/`-r` 与 `--no-recursive`，支持跨层 `@group` 与深层路径按需仅拉取必需祖先父仓。
  - `internal/ops/skilldata/`、`skills/agent-repos/`、`agent-repos.local.example.yaml`、`README.md`、`README.zh-CN.md`、`website/src/content/docs/**/reference/commands.md`：同步更新中英 Skill、配置模板与文档。
- **验证证据**：
  - `golangci-lint run` → `0 issues.`
  - `go test -count=1 ./...` → 全部 10 个测试包（含 `internal/config/clone_policy_test.go`、`internal/cli/nested_recursive_clone_test.go`、`docs_parity_test.go`、`example_sync_test.go`、`skill_sync_test.go`、`language_test.go`）全部通过。
- **规范**：无需更新 — 本次策略优先级、默认不递归语义、文档及 Skill 同步约束已由单测、契约测试、lint 与内置 Skill 完整兜底，且 `.fernflow/spec` 无相关旧规范冲突。
- **后续提醒**：本机安装新版二进制后可执行 `agent-repos skill install --global --lang zh-CN` 刷新全局 Skill 副本，并按需配置 `agent-repos config --global set clone.recursive true` 及 `clone.recursiveByPlatform.github: false`。
