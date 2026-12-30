# Technical Design: per-repo-context-ignore-policy

## Approach and Constraints

沿用现有 `ClonePolicy`（`internal/manifest/manifest.go:388` 与 `internal/config/clone_policy.go`）的分层策略模式，将 `Manifest.Context` 从 `map[string]string` 升级为结构化类型，同时保持既有标量偏好键（`context.maxInstructionChars`、`context.maxSkills`、`context.maxSkillDescChars`）与 `config.Resolve` / `config get|set|explain` 的完全向后兼容：

1. **Manifest 层（`internal/manifest/manifest.go`、`internal/manifest/preferences.go`）**：
   - 将 `Manifest.Context` 改为 `ContextPolicy` 结构体：
     - 标量指针字段：`MaxInstructionChars *int`、`MaxSkills *int`、`MaxSkillDescChars *int`
     - 策略字段：`ExcludeSkills []string`、`ByPath map[string]ContextPathRule`
     - `ContextPathRule` 包含 `Instructions *bool`、`Skills *bool`、`ExcludeSkills []string`、`Inject string`、`InjectFiles []string`。
   - `Manifest.SharedPreferences()` 将三个非 nil 标量指针转为字符串键注入，使 `config.Resolve` 与既有偏好验证流程零破坏。
   - 新增 `validateManifestContextPolicy(file string, pol *ContextPolicy)`：校验非负整数、`excludeSkills` 非空且合法 glob、`byPath` 路径模式合法性及 `injectFiles` 相对路径无 `..`/绝对路径/控制字符。

2. **Config 分层策略层（`internal/config/config.go`、`internal/config/context_policy.go`）**：
   - 在 `parseConfigSection` 中对 `key == "context"` 放行结构化子键 `excludeSkills`（global 与 local 均允许）与 `byPath`（仅 workspace `agent-repos.local.yaml` 允许，global 明确报错，与 `clone.recursiveByPath` 一致）。
   - 新增 `internal/config/context_policy.go`，定义 `ContextPolicy` 与 `LoadContextPolicyContext(ctx, root)`：
     - 仅加载全局 `config.yaml`（`excludeSkills`）、活跃根 `agent-repos.yaml`（`excludeSkills` + `byPath`）、活跃根 `agent-repos.local.yaml`（`excludeSkills` + `byPath`），天然隔离嵌套子仓清单。
     - 复用 `clone_policy.go` 的路径匹配与特异性打分规则（拆出公共辅助或复用 `matchPathGlob` / `pathPatternSpecificity`）：
       - 布尔开关（`instructions`、`skills`）：取单层内最具体命中，`local` 优先于 `shared`；
       - 叠加型字段（`excludeSkills`、`inject`、`injectFiles`）：先按特异性升序（泛 → 精，同分按字典序稳定排序）收集 `shared.byPath` 命中项，再叠加 `local` 命中项。
     - 对外暴露 `ResolveRepo(repoPath string) ResolvedRepoContextPolicy`，提供 `InstructionsEnabled`、`InstructionsSource`、`SkillsEnabled`、`SkillsSource`、`ShouldExcludeSkill(name string) (bool, string)` 及去重后的有序 `Injections` 列表。

3. **Ops 装配层（`internal/ops/context.go`、`internal/ops/repo_skills.go`）**：
   - `ContextOptions` 新增 `Policy *config.ContextPolicy`（或通过不引入循环依赖的 `ops` 值类型接口/适配器传入，保持 `internal/ops` 依赖方向干净）与 `NoPolicy bool`。
   - `DiscoverRepoSkillsWithOptions`（保持现有 `DiscoverRepoSkills` 签名兼容）接受按仓策略回调，在 `skills` 命令与 `context` 命令间共享同一套 `skills: false` / `excludeSkills` 过滤与跳过计数逻辑。
   - `loadInjectedContext` 在打开 `injectFiles` 前校验 `filepath.EvalSymlinks` 仍在 `workspaceRoot` 之内，复用 `loadInstructionFile` 的 512 KiB 读上限、换行归一化与按行边界字符裁剪，被裁剪文件以 `Kind: "injected"` 写入 `doc.TruncatedFiles`。
   - 文本渲染顺序：`# Context: <repo>` → 元信息 → `## Workspace Context`（如有）→ `## Instructions`（或跳过提示）→ `## Skills`（或跳过提示，含被 `excludeSkills` 过滤的条数提示）→ `## 已裁剪文件`。

4. **CLI 与文档同步（`internal/cli/`、`internal/i18n/locales/`、`README*.md`、`website/`、`skills/`）**：
   - `context` 与 `skills` 子命令绑定 `--no-policy` 标志并补齐中英文 locale 描述；
   - 更新 `agent-repos.local.example.yaml` 与 `internal/config/agent-repos.local.example.yaml` 保持字节一致；
   - 更新双语 `SKILL*.md` 与 `internal/ops/skilldata/` 保持一致。

## Key Decisions

1. **统一收口到 `context:` 区块，不在 `repos.<path>` 下双写**：
   - 备选方案是在 `repos.<path>` 下增加内联 `context:` 字段。
   - 不采用原因：`discover:` 发现的 `reference/*/*/*`、`forks/*` 与嵌套子仓并不出现在根 `repos:` 表中，且 `agent-repos.local.yaml` 本身没有 `repos:` 表；统一收口到 `context.byPath` 能用同一套语法覆盖单仓、glob 分组、发现仓和本机覆写，减少心智负担。
2. **布尔开关取最具体覆盖，排除列表与注入内容按泛到精叠加**：
   - `instructions: false` 与 `skills: false` 是互斥布尔态，最具体路径胜出（与 `clone.recursiveByPath` 一致，符合直觉）；
   - `excludeSkills` 支持 `!pattern` 反向放行，按全局 → 共享泛/精 → 本机泛/精顺序求值，既满足“全局去重 + 单仓追加屏蔽”，又能处理“单仓重新放开某个被全局屏蔽的 Skill”；
   - `inject` / `injectFiles` 按泛到精叠加，可自然组合“组级约定（`apps/*`）+ 单仓私货（`apps/askify`）”。
3. **父仓注入展示在子仓 `AGENTS.md` 之前，且严格限制工作区根内路径**：
   - 放在前面让工作区私有脚本/约束先入为主，避免被冗长的子仓规范淹没；
   - `injectFiles` 强制工作区根内相对路径并检查软链逃逸，防止恶意或误配的清单读取宿主机敏感文件。
4. **保持 `internal/ops` 对 `internal/config` 的依赖边界整洁**：
   - 需核实当前 `internal/ops` 是否已引入 `internal/config`；若未引入或存在反向风险，在 `internal/ops` 定义轻量 `RepoContextRule` / `ContextPolicyResolver` 接口，由 `internal/cli` 胶水层注入 `config.ContextPolicy`。
