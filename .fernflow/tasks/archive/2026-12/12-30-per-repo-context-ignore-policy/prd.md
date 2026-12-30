# per-repo-context-ignore-policy

## Goal

在 `agent-repos` 中统一收口于 `context:` 配置区块，支持工作区按仓库或路径模式精细控制子仓上下文装配：
1. **屏蔽控制**：单独关闭指定仓库的指令文档（`AGENTS.md` / `CLAUDE.md`）、关闭该仓全部项目级 Skill，或按名称/glob 屏蔽单个或多个指定 Skill（支持全局与单仓层级合并及 `!pattern` 放行）；
2. **父仓上下文注入**：由父工作区通过内联文本（`inject`）或父仓文件（`injectFiles`）向指定子仓或路径分组注入额外上下文（不修改子仓自身的 `AGENTS.md`），在 `agent-repos context <repo>` 中作为独立区块展示。

## Requirements

### 1. 统一配置入口（仅收口于 `context:` 区块）

在活跃工作区根的 `agent-repos.yaml`（共享）与 `agent-repos.local.yaml`（本机覆写）中扩展 `context:` 配置；全局 `~/.config/agent-repos/config.yaml` 支持顶层 `context.excludeSkills`（但不支持工作区路径相关的 `byPath`）。

```yaml
context:
  maxInstructionChars: 6000
  maxSkills: 20
  maxSkillDescChars: 160
  excludeSkills:
    - "fern-flow"
  byPath:
    "reference/**":
      instructions: false
      skills: false
    "infra/self-hosted-compose":
      excludeSkills:
        - "antd"
        - "ui-ux-*"
        - "!ui-ux-local"
    "apps/askify":
      inject: |
        桌面端私有发布流程见父仓 scripts/publish-askify-desktop.sh，勿直接修改子仓 release 脚本。
      injectFiles:
        - ".agent-repos/context/askify.md"
```

- 保持与现有 `context.maxInstructionChars`、`context.maxSkills`、`context.maxSkillDescChars`（含 `agent-repos config get/set/explain`）完全兼容。
- 不在 `repos.<path>` 下新增重复字段，保持单一配置源。

### 2. 匹配优先级与叠加规则

- **布尔开关（`instructions`、`skills`）**：
  - 按路径最具体优先：`local.byPath`（最具体） > `shared.byPath`（最具体） > 默认 `true`；
  - 记录命中的策略来源（如 `project.path:reference/**`、`local.path:apps/legacy`）。
- **单个 Skill 屏蔽（`excludeSkills`）**：
  - 匹配 Skill 的规范 `name`（frontmatter `name`，缺省为目录名），支持精确名与 `path.Match` glob（如 `ui-ux-*`），支持前缀 `!` 反向放行；
  - 按由宽到窄顺序求值（后命中覆盖前命中）：`global.excludeSkills` → `shared.excludeSkills` → 命中的 `shared.byPath`（按泛到精） → `local.excludeSkills` → 命中的 `local.byPath`（按泛到精）。
- **父仓上下文注入（`inject`、`injectFiles`）**：
  - 命中多条 `byPath` 规则时（例如同时命中 `"apps/*"` 与 `"apps/askify"`），按泛到精顺序叠加：`shared.byPath`（泛 → 精） → `local.byPath`（泛 → 精）；
  - 重复的 `injectFiles` 路径按首次出现去重；不存在的 `injectFiles` 不阻断命令，输出明确警告/缺失标记。

### 3. 命令联动、输出可见性与临时绕过

- **跨命令一致**：
  - `skills: false` 与 `excludeSkills` 同时对 `agent-repos context` 和 `agent-repos skills` 生效；
  - `instructions`、`inject`、`injectFiles` 仅作用于 `agent-repos context`。
- **输出位置与显式跳过提示**：
  - 在 `agent-repos context` 中，父仓注入内容排在子仓 `## Instructions (<repo>/AGENTS.md)` **之前**，以 `## Workspace Context`（文件注入标明相对路径）独立呈现，确保父仓约束与私有入口优先可见；
  - 注入文件与内联文本同样受 `maxInstructionChars`（及 512 KiB 读取上限）保护，被裁剪时写入 `truncatedFiles` 清单（带文件路径与展示字符/行数）；
  - 当指令文档或 Skill 被策略跳过时，文本与 JSON 输出均明确标注原因与命中规则来源（如 `Instructions: skipped (disabled by config: project.path:reference/**)`、被屏蔽的 Skill 数量/名称），防止 Agent 误判为“文件不存在”而自行补读。
- **临时绕过**：
  - `agent-repos context` 与 `agent-repos skills` 均支持 `--no-policy` 标志，临时忽略全部 `context` 屏蔽与注入策略，直接查看子仓原始上下文/Skill。

### 4. 安全与嵌套边界（与 `clone.recursiveByPath` 对齐）

- 仅当前活跃工作区根的 `agent-repos.yaml`、`agent-repos.local.yaml`（及全局 `config.yaml` 中的 `excludeSkills`）生效；
- 嵌套子仓或外部仓自带的 `agent-repos.yaml` 中的 `context` 策略绝不反向覆盖或提权；
- `injectFiles` 必须为相对路径且解析后（含软链 `EvalSymlinks`）严格位于活跃工作区根内，拒绝绝对路径、`..` 越界、控制字符及软链逃逸。

### 5. 排除项（本次不做）

- 不在 `repos.<path>` 下加内联上下文配置字段；
- 不支持按仓覆写 `maxInstructionChars` / `maxSkills` / `maxSkillDescChars`（后续按需扩展）；
- 不支持替换或自定义子仓指令探测文件名列表（仍保持 `AGENTS.md` 优先、回退 `CLAUDE.md`）；
- 不允许 `injectFiles` 读取工作区根之外的宿主机路径。

## Verification Strategy

- `internal/manifest` 与 `internal/config` 单元测试：
  - `ContextPolicy` YAML 解析与旧标量键兼容（`config get/set/explain`）；
  - 路径特异性排序、`local` > `shared` 覆盖、`excludeSkills` 顺序求值与 `!pattern` 放行；
  - `injectFiles` 路径越界、绝对路径、空模式、未知字段与全局 `byPath` 拒绝校验。
- `internal/ops` 单元测试：
  - `CollectRepoContext`：禁用 `instructions` / `skills`、单 Skill 屏蔽、多规则叠加 `inject` / `injectFiles`、注入前置展示、注入文件裁剪写入 `truncatedFiles`、缺失注入文件降级提示、双语文本与 JSON 序列化；
  - `DiscoverRepoSkills`：策略屏蔽整仓与单 Skill 过滤、跳过计数提示。
- `internal/cli` 端到端与一致性测试：
  - `context` 与 `skills` 的 `--no-policy` 绕过、嵌套子仓清单不反向生效；
  - `TestCLIDocsAndLocalesParity`、`TestRootExampleConfigMatchesEmbeddedTemplate`、`TestRepoSkillsMatchEmbeddedSkillData`；
  - 全量 `golangci-lint run ./...` 与 `go test -race -count=1 ./...`。

## Acceptance Criteria

- [x] 在 `agent-repos.yaml` 或 `agent-repos.local.yaml` 的 `context.byPath` 中配置 `"reference/**": { instructions: false, skills: false }` 后，执行 `agent-repos context reference/...` 不读取上游 `AGENTS.md`/`CLAUDE.md` 与 Skill，并明确提示因配置策略跳过（含命中规则来源）；执行 `agent-repos skills reference/...` 同样跳过该仓 Skill。
- [x] 配置工作区顶层 `context.excludeSkills` 与单仓 `byPath.<repo>.excludeSkills`（含 glob 与 `!name` 放行）后，`agent-repos context` 与 `agent-repos skills` 均按由宽到窄顺序准确过滤对应 Skill，保留同仓其他有效 Skill，并提示已跳过数量。
- [x] 在 `context.byPath` 中配置 `inject` 与 `injectFiles`（含泛路径 `"apps/*"` 与精确路径 `"apps/askify"` 同时命中）时，`agent-repos context apps/askify` 在子仓 `## Instructions` 之前按泛到精顺序输出 `## Workspace Context`，超长注入文件按 `maxInstructionChars` 裁剪并列入 `truncatedFiles` 清单。
- [x] 执行 `agent-repos context <repo> --no-policy` 或 `agent-repos skills <repo> --no-policy` 时，临时忽略所有屏蔽与注入策略，输出子仓原始上下文/Skill。
- [x] 越界 `injectFiles`（`..`、绝对路径或软链指向工作区外）与全局 `config.yaml` 中的 `context.byPath` 均在加载校验时被明确拒绝；嵌套子仓 `agent-repos.yaml` 中的 `context` 策略不会影响父工作区解析结果。
- [x] 现有标量配置（`context.maxInstructionChars` / `maxSkills` / `maxSkillDescChars`）及 `agent-repos config get/set/explain` 保持完全兼容；中英文文档、`agent-repos.local.example.yaml`、i18n locale、内置 `SKILL*.md` 与全部测试、`golangci-lint` 通过。

## Delivery & Verification

- **实际交付**：
  - 清单与配置层：`internal/manifest/context_policy.go`、`internal/manifest/manifest.go`、`internal/manifest/preferences.go`、`internal/config/context_policy.go`、`internal/config/config.go`、`internal/config/context_policy_test.go`、`agent-repos.local.example.yaml`（同步至 `internal/config/agent-repos.local.example.yaml`）。
  - 装配与命令层：`internal/ops/context.go`、`internal/ops/repo_skills.go`、`internal/ops/context_test.go`、`internal/cli/cli.go`、`internal/cli/commands.go`、`internal/cli/budget.go`、`internal/cli/context_test.go`、`internal/i18n/locales/{en,zh-CN}.yaml`。
  - 文档与内置 Skill：`README.md`、`README.zh-CN.md`、`website/src/content/docs/{,zh-cn/}reference/commands.md`、`skills/agent-repos/SKILL*.md`（同步至 `internal/ops/skilldata/`）。
- **验证证据**：
  - `golangci-lint fmt --diff && golangci-lint run ./...`：0 issues；
  - `go mod tidy -diff && go mod verify`：all modules verified；
  - `go test -race -count=1 ./...`：全部包（含 `internal/config`、`internal/ops`、`internal/cli` 全部单测与一致性测试）通过。
- **方案差异**：无；严格按 `design.md` 落地，`internal/ops` 本身已单向依赖 `internal/config`，因此直接复用 `config.ContextPolicy` 避免无谓抽象。
- **遗留事项**：无。
- **规范**：无需更新 — 本仓未初始化 `.fernflow/spec/`，且路径安全校验、分层配置解析、文档/示例/Skill 一致性均已有自动化单测与 `golangci-lint` 兜底。
