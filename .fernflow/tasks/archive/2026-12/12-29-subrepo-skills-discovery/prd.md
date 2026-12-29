# 子仓项目级 Skill 渐进式发现命令（`agent-repos skills`）

## Goal

在 `agent-repos` 多仓工作区中，跨仓进入子仓工作时，Agent harness 通常仅在启动目录加载 Skill，无法自动感知子仓内的 `.agents/skills/` 或 `.claude/skills/`。本任务新增纯只读命令 `agent-repos skills [path|@group ...]`，按**渐进式加载 L1 原则**只解析各子仓 `SKILL.md` 的 YAML frontmatter，输出极简的 `name`、`description` 与相对路径，并全面接入仓库筛选器、软链去重和 `--max-tokens` 预算保护。

## Requirements

1. **命令接口**：
   - `agent-repos skills [path|@group ...]`（纯只读命令，支持全部通用仓库筛选参数：`--tag`、`--dirty`、`--clean`、`--exact`、`--kind`、`--remote`、`--since`、`--all` 等，以及 `--json`、`--compact`、`--limit`、`--max-tokens`）。
   - 默认在无选择器且工作区含多个仓库时遍历选中仓库（遵循 `scan: explicit` 显式分组规则，不扫描 `@reference` / `@archive` / `@runtime`，显式指定路径或 `--all` 时放开）。
2. **发现与去重规则**：
   - 扫描每个已检出仓库根下的 `.agents/skills/*/SKILL.md` 与 `.claude/skills/*/SKILL.md`（按 `.agents/skills` 优先于 `.claude/skills` 的顺序；同时识别单级嵌套符号链接指向的真实目录）。
   - 通过 `filepath.EvalSymlinks` 解析真实文件路径，对同一物理 `SKILL.md` 自动去重（例如 `.claude/skills/foo -> ../../.agents/skills/foo` 只输出一次，优先保留 `.agents/skills/` 规范路径）。
   - 仅读取每个 `SKILL.md` 头部 frontmatter（上限 16 KiB，遇到第二个 `---` 即停止读取），解析 `name` 与 `description`；缺少 `name` 时回退目录名，解析失败不中断其余 Skill。
   - 不做重型 Git 状态扫描（当未指定 Git 状态过滤条件时走快速清单路径，毫秒级完成）。
3. **输出与预算保护**：
   - 文本输出按仓库分组展示 `name`、`description`（超长适当裁剪或完整单行展示）与 `SKILL.md` 相对路径，提示按需 `Read` 命中的 `SKILL.md`（L2）。
   - `--json` 输出结构化文档；`--json --compact` 输出极省 Token 的扁平数组（`repo` / `name` / `description` / `path`）。
   - 接入 `isBudgetGuarded` 与 `budgetHintsForCommand`，遵循全局 `--max-tokens`（非 TTY / `--json` 默认 2000）防扫爆上下文。
4. **文档、双语 Locale 与内建 Skill 同步**：
   - 补齐 `internal/i18n/locales/{en,zh-CN}.yaml`、`README.md`、`README.zh-CN.md`、`website/src/content/docs/{,zh-cn/}reference/commands.md` 与内建 `skilldata`（确保 `TestCLIDocsAndLocalesParity` 与 `TestSkillSync` 通过）。
   - 更新本机 `agent-repos` 二进制并在 `dev-workspace` 实测 `agent-repos skills infra/self-hosted-compose --compact`。

## Checklist

- [x] 实现核心扫描与 frontmatter 解析逻辑 `internal/ops/repo_skills.go` + 单元测试
- [x] 注册 CLI 命令 `agent-repos skills`（`commands.go`、`cli.go`、`budget.go`、`scan.go`）+ 集成测试
- [x] 更新中英文 Locale、README、Website 命令参考与内建 Skill 文档
- [x] 运行 `go test -race ./...` 与 `golangci-lint` 全绿
- [x] 构建并安装本机 `agent-repos`，在 `dev-workspace` 实测并更新 `dev-workspace/AGENTS.md`
