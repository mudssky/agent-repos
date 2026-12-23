# Technical Design: 嵌套清单与子模块在 clone/get 及全命令链路中的递归处理设计

## Approach and Constraints

### 1. 递归策略引擎（`internal/config` + `internal/workspace`）

- **配置扩展（`internal/config/config.go`、`resolve.go`、`agent-repos.local.example.yaml`）**：
  - 在 `Keys` 与 `envKeys` 中注册标量键 `clone.recursive`（环境变量 `AGENT_REPOS_CLONE_RECURSIVE`，合法值 `""` / `"true"` / `"false"`，内置默认 `"false"`），复用现有 `ResolveContext` 与 `config get/set/unset/explain` 链路；不把 `clone` 放进 `Manifest.SharedPreferences()`，确保共享 `agent-repos.yaml` 无法提权。
  - 新增结构化策略结构体 `CloneRecursivePolicy` 与加载函数 `LoadCloneRecursivePolicyContext(ctx, root)`：
    - 从全局配置（`GlobalConfigPath`）读取 `clone.recursive` 与 `clone.recursiveByPlatform`（若全局配置出现 `clone.recursiveByPath` 则报错，与 `scan.explicit`/`sync.explicit` 规则一致）；
    - 从工作区本地配置 `agent-repos.local.yaml` 读取 `clone.recursive`、`clone.recursiveByPlatform` 与 `clone.recursiveByPath`；
    - 读取 `AGENT_REPOS_CLONE_RECURSIVE` 覆盖默认标量。
  - **规则解析方法 `Resolve(target RecursiveTarget) (enabled bool, source string)`**：
    - `RecursiveTarget` 包含 `Path`（工作区相对路径）、`Remote`（remote 别名）、`URL`（实际或清单 URL）。
    - 优先级：
      1. CLI override（`--recursive`/`-r` → `true, "flag:--recursive"`；`--no-recursive` → `false, "flag:--no-recursive"`）；
      2. Local `clone.recursiveByPath`（按工作区路径 glob 匹配，多条命中时按字面段数/长度最具体优先，打破平局按字典序稳定）；
      3. Local `clone.recursiveByPlatform`（依次查 `ExtractRemoteHost(URL)` → `strings.ToLower(Remote)` → `DetectRemotePlatform(Remote, URL)`）；
      4. `AGENT_REPOS_CLONE_RECURSIVE` 环境变量（若设置）；
      5. Local `clone.recursive`；
      6. Global `clone.recursiveByPlatform`（同上顺序：host → remote 别名 → platform）；
      7. Global `clone.recursive`；
      8. 内置默认 `false, "default"`。
    - 注意：将 `env` 放在本地特定规则（path/platform）之后还是之前？遵循 `resolve.go` 现有“env 高于文件默认、低于 flag”的直觉，更合理的实现是：若设了 `AGENT_REPOS_CLONE_RECURSIVE`，它覆盖文件里的标量默认 `clone.recursive`，但仍允许本地显式 `recursiveByPath`/`recursiveByPlatform` 细粒度豁免——或者直接让 `env` 高于文件默认且在文档中写清。为避免意外，优先采用：**flag > local byPath > local byPlatform > env > local default > global byPlatform > global default > builtin `false`**（并在单测中锁定该表）。

### 2. 工作区初始化与按需祖先拉取（`internal/workspace/workspace.go`、`internal/cli/scan.go`）

- **重构 `InitOptions`**：
  - 将原先只能做静态精确集合匹配的 `Targets map[string]bool` 演进为结构化的目标判定与递归评估：
    - `ExplicitTargets map[string]bool`：用户本次直接请求拉取的目标路径（不要求预先把未检出后代列进去）。
    - `ExcludeSelectors []string`：保留 `!exclude` 排除选择器，确保递归新发现的后代同样受 `!exclude` 过滤。
    - `Exact bool`：仅拉取目标本身，不展开后代。
    - `RecursivePolicy func(r Repository) (bool, string)`：对即将展开后代的已检出仓库 `r`（深度 `depth >= 1`）判定是否递归初始化其内部非 lazy 子仓与 `.gitmodules`。
    - `OnSkippedNested func(SkippedNestedInfo)` 或在 `Workspace` 上收集 `SkippedNested []SkippedNestedInfo`（记录 `ParentPath`, `NestedRepos`, `Submodules`, `Reason`）。
- **逐层初始化语义（`visit` / `visitChild`）**：
  - **深度 0（当前工作区根 `.`）**：
    - 无 selector（整仓 `init`/`get`/`sync --init`）：根 `.` 的直接子仓按 `!c.Lazy || opts.IncludeLazy` 初始化；
    - 有 selector：匹配的直接子仓初始化。
  - **深度 >= 1（进入刚克隆或已存在的子仓 `r`）**：
    - 当 `r` 属于本次拉取作用域（无 selector 时全树可达；有 selector 时 `r` 本身被命中或其祖先被命中且允许递归），且 `!opts.Exact`：
      - 调用 `enabled, reason := opts.evalRecursive(r)`：
        - 若 `enabled == true`：继续初始化 `r` 内部符合 `!c.Lazy || opts.IncludeLazy` 且未被 `!exclude` 排除的直接子仓与 submodule（且递归传播到更深层，逐层再调 `evalRecursive`）。
        - 若 `enabled == false`：不初始化 `r` 内部任何缺失子仓/submodule；统计 `r` 内缺失的嵌套子仓数与未初始化 submodule 数，若 `> 0`，记录一条 `SkippedNestedInfo` 供 CLI 渲染提示与 JSON 输出。
  - **已存在父仓幂等补齐**：由于 `visitChild` 在父仓已存在时仍会进入 `w.visit(ctx, sub, ...)`，只要父仓在本次选中集合内且 `evalRecursive(sub) == true`，内部缺失的子仓与 submodule 就会自动补齐。
- **跨层 `@group` 与深层路径按需拉取祖先父仓（`discoverForInit`）**：
  - 现状问题：在 `discoverForInit` 中，`pre.SelectReposWithExcludes(req.selectors, false)` 遇到未检出父仓下的路径（如 `@vaults` 展开为 `hubs/eternity-kingdom/career` 等，或直接传 `hubs/eternity-kingdom/career`）时，因为 `pre.Repos` 里还没有这些节点，会报错 `no repositories match`。
  - 方案：在 `discoverForInit` 增加一个有界迭代预解析环（最多 16 轮，防死循环）：
    1. 展开当前已知的 `@group`（来自已检出层级的 `pre.Groups`），拿到原始目标路径/模式集合 `wantedPatterns`；
    2. 对每个目前在 `pre.Repos` 中未命中的 positive pattern（排除 `!`），检查其父前缀是否匹配 `pre.Repos` 中某个 `Missing: true` 的祖先仓库 `anc`（例如 `hubs/eternity-kingdom/career` 的前缀 `hubs/eternity-kingdom` 存在且 `Missing`）；
    3. 若找到缺失祖先，仅克隆这些必需的祖先仓库本身（`Exact: true`、不拉兄弟仓），然后刷新 `pre` 拓扑并进入下一轮，直到所有可解析祖先都已检出或不再有新祖先可拉；
    4. 最后在完整展开的 `pre` 上执行 `SelectReposWithExcludes`，把最终命中的目标仓集合交给正式 `DiscoverWithConfig(Init: true)`（此时祖先父仓已存在但不在 `ExplicitTargets` 中，因此不会顺带拉取未选中的兄弟仓；而命中的目标子仓会被拉取，且其更深层是否递归仍走 `evalRecursive`）。

### 3. `clone <url>` 与 `add <url|name>` 接入统一策略（`internal/ops/clone.go`、`internal/ops/adopt.go`）

- **`ops.RunClone`（`internal/ops/clone.go`）**：
  - `CloneOptions` 新增 `Recursive *bool`（来自 CLI `--recursive`/`--no-recursive`）或直接接收解析好的 `RecursivePolicy`。
  - 顶层仍执行 `git clone --no-recurse-submodules ...`（统一由 `agent-repos` 编排，避免 Git 原生递归失控且便于逐层应用平台策略与安全协议检查）。
  - 克隆完成后（非 `DryRun`）：
    - 构造该新仓的 `RecursiveTarget{Path: rep.Path, URL: rep.URL}`，向策略引擎查询 `enabled, reason`；
    - 若 `enabled == true`：调用复用的 `workspace.InitializeSubtree(ctx, destAbs, rep.Path, initOpts)`，按逐层策略初始化该仓内的 `.gitmodules` 与嵌套 `agent-repos.yaml`（并受协议白名单和 16 层/1024 仓上限保护）；
    - 若 `enabled == false`：只读扫描 `destAbs` 的直接 `.gitmodules` 与嵌套 manifest，若有未初始化后代，写入 `CloneReport.SkippedNested` 并在 `RenderCloneReport` 输出清晰提示与补拉命令（如 `agent-repos get --recursive <path>`）。
- **`ops.RunAddRepo`（`internal/ops/adopt.go`）**：
  - 同样在 `applyAddRepoDiskChanges` 完成顶层 `workspace.Initialize` 后，通过同一套 `evalRecursive` 判定：命中 `true` 则调用 `workspace.InitializeSubtree`，命中 `false` 则检测并填充 `AddRepoReport.SkippedNested` 与提示。

### 4. `sync --locked`（`RestorePins`）修复（`internal/workspace/sync.go`）

- `RestorePins(dir string, depth int)` 改动：
  - 将 `(manifest.Manifest{}).Children(dir)` 改为先 `m, err := manifest.Load(dir)` 再 `children, err := m.Children(dir)`（注意：需过滤掉 `c.Discovered` 还是保留？仅对声明的 `Module != ""` 执行 `restoreSubmodulePin`，对声明的普通 clone 子仓 `c.Module == "" && !c.Discovered` 且本地 `.git` 已存在时，递归调用 `RestorePins(childDir, depth+1)`；未检出的 clone 子仓不在此处自动克隆，保持 `--locked` 只恢复 submodule pin 的纯粹语义）。
  - 保持对 submodule 的原有全部保护：index pin 校验、脏工作区拒绝、无 ref 指向的 detached HEAD 拒绝、16 层深度上限。

### 5. 嵌套清单 `scanExplicit` / `syncExplicit` 生效（`internal/workspace/scan.go`、`workspace.go`、`scan_policy.go`）

- 现状：`discoverTopology` 与 `visit` 已经逐节点调用 `manifest.Load(dir)`，但只收集了 `m.Groups` 而忽略了非根节点的 `m.ScanExplicit` 与 `m.SyncExplicit`。
- 方案：
  - 新增辅助函数 `prefixPolicyPatterns(parentPath string, patterns []string) []string`（类似 `collectNodeGroups` 的路径归一化方式），把嵌套父仓 `hubs/eternity-kingdom` 中声明的 `reference/**` 转为 `hubs/eternity-kingdom/reference/**`，并限定匹配范围只能命中以 `parentPath + "/"` 为前缀的后代（拒绝 `..` 等越权模式，已有 `ValidateLazyPattern` 兜底）。
  - 在 `scanNode`（两阶段扫描）与 `visit`（初始化扫描）中收集嵌套节点的归一化 `scanExplicit` / `syncExplicit` 列表，并在 `applyExplicitScanPolicies` / `applyExplicitSyncPolicies` 中将其与根仓共享模式合并应用（仍然遵守单仓 `scan: default` / `sync: default` 豁免，以及 `agent-repos.local.yaml` 最高优先级）。

### 6. CLI 开关与输出兼容（`internal/cli/commands.go`、`clone.go`、`dispatch.go`、`cli.go`）

- 在 `clone`、`get`、`init`、`add`、`sync` 绑定 `--recursive` / `-r` 与 `--no-recursive`（互斥）；不向 `clone`/`get`/`init`/`add` 引入 `--exact`，避免与过滤型命令的 `--exact` 语义混淆。
- `validateManifestCloneFlags` 拆分为：仅检查 URL 专用标志（`--ref`, `--fork`, `--path`, `--branch`, `--upstream`, `--register`, `--desc`, `--tag`），允许 `clone <path|@group>` 使用 `--recursive`、`-r`、`--no-recursive`、`--include-lazy`。
- 报告提示：
  - `clone <url>` / `add`：文本输出追加 `hint:` 行，JSON 报告增加 `skippedNested`（`omitempty`）。
  - `clone <path>` / `get` / `init` / `sync --init`：文本输出在表格/结果后输出跳过汇总提示（stderr 或 stdout 遵循现有 `verbose`/hint 惯例，确保 `--json` 下 stdout 保持纯合法 JSON，不混入文本 hint；可在非 JSON 模式下打印提示，JSON 模式下保留结构化信息或通过现有 stderr 规则处理——实施时核对 `TestGetAndManifestCloneCommands` 等 `--json` 契约，保证不破坏 `[]Repository` JSON 解析）。

## Key Decisions

1. **为什么全入口内置默认统一为 `false`（D1-A）而非保留无参 `init`/`get` 为 `true`？**
   - 对标 Git 原生心智：`git clone` 默认不自动拉取 submodule（需 `--recurse-submodules` 或配 `submodule.recurse=true`）。`agent-repos` 将嵌套 `agent-repos.yaml` 与 `.gitmodules` 统一归口为同一套“默认不递归 + 策略可配”模型，既贴合开发者和 Agent 的直觉，也避免零配置下误拉不可信/超大嵌套仓或 submodule。
   - **迁移风险与保护**：
     - 既有依赖“零配置无参 `init` 拉取第 2 层嵌套仓”的测试（如 `internal/cli/workspace_test.go:97`）需同步调整（显式加 `--recursive` 或设置配置，并新增零配置默认跳过+hint 测试）；
     - 同步更新 `internal/ops/skilldata/` 与 `skills/agent-repos/` 中英 Skill，避免 Agent 误以为默认会递归拉取；落地后提醒执行 `agent-repos skill install` 刷新本机已安装 Skill 副本；
     - 对真实用户：跳过时强制输出清晰提示与一键补拉命令（及配置指引），降低升级困惑；回退成本极低，只需一行 `agent-repos config --global set clone.recursive true`。
2. **为什么顶层 `clone <url>` 也统一加 `--no-recurse-submodules` 再由 `agent-repos` 接管递归？**
   - 如果直接透传 `git clone --recurse-submodules`，Git 会绕过 `agent-repos` 的逐层平台策略（例如 `gitea` 父仓内挂 `github` submodule 再挂孙子 submodule 的截断控制）、深度/数量上限保护与嵌套 `agent-repos.yaml` 处理。统一由 `workspace.InitializeSubtree` 编排可以保证所有保护和提示逻辑只有一份实现。
3. **为什么不让 `clone.recursiveByPath` 出现在全局配置？**
   - 与现有 `scan.explicit`、`sync.explicit` 保持一致：工作区相对路径是强绑定单个工作区布局的，放在全局配置容易在不同工作区间误匹配；平台/host/remote 维度的 `clone.recursiveByPlatform` 才是跨工作区通用的。
4. **为什么父仓未检出时 `clone @vaults` 采用“只拉必需祖先 + 再选目标”而不是直接整棵递归拉？**
   - 如果用户只想要 `hubs/eternity-kingdom/career` 一个子仓，直接递归拉 `hubs/eternity-kingdom` 会把其他 5 个未选中的兄弟仓也全拉下来。按需仅拉祖先父仓（`Exact: true`）再精确拉目标子仓，既满足跨层快捷分组与深层路径直达，又不污染工作区。
