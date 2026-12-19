# CLI 文档契约测试与 update 自动联动同步 Skill

## Goal

1. 新增自动化 CLI ↔ 文档 / i18n 契约测试（`internal/cli/docs_parity_test.go`），确保以后新增公开子命令或 flag 时，若漏配双语 `README`、官网中英 `commands.md` 或 `internal/i18n/locales/*.yaml`，`go test` 直接红灯拦截；
2. 增强 `agent-repos update`：当本机二进制升级成功后，默认自动调用升级后的**新版二进制**检测并刷新已安装的本机全局 Skill（`~/.agents/skills/agent-repos/SKILL.md`，未安装或为软链指向源码仓时安全跳过），提供 `--no-sync-skill` 显式关闭，同步输出结构化 JSON 字段 `skillSync` 与双语提示。

## Scope & Design

### 1. CLI ↔ 文档 / i18n 一致性契约测试
- 遍历根命令树下全部非隐藏一级公开子命令（排除 Cobra 内建 `help` 与 `completion`）：
  - 断言每个一级子命令名均出现在 `README.md`、`README.zh-CN.md`、`website/src/content/docs/reference/commands.md`、`website/src/content/docs/zh-cn/reference/commands.md` 中；
  - 断言每个公开子命令及其子命令（递归）的所有非隐藏 flag（排除 Cobra 内建 `help`）均在 `internal/i18n/locales/en.yaml` 与 `zh-CN.yaml` 的 `flags:` 映射中登记。
- 若现有某命令（如 `pull`）尚未写入官网 `commands.md` 或某 flag 漏配 locale，一并顺手补齐，确保契约基线 100% 干净。

### 2. `update` 联动刷新已安装的本机全局 Skill
- 新增 `ops.SkillSyncSummary` 与 `ops.SyncInstalledGlobalSkill(ctx, binaryPath, lang)`：
  - 先用只读探测检查 `~/.agents/skills/agent-repos`：
    - 若不存在 → 返回 `status: "skipped_not_installed"`（不替用户强行首次安装）；
    - 若为软链 → 返回 `status: "skipped_symlink"`（保护源码仓开发态软链）；
    - 若已安装为常规目录副本 → 优先通过升级后的新二进制执行 `<binary> skill install --global --lang <lang> --json`（绝不用旧进程内存中的旧版内嵌 Skill），解析 `SkillInstallReport` 并同步检查 `~/.claude/skills/agent-repos`（若为独立复制副本非软链则一并刷新），返回 `updated` 或 `unchanged`。
- `update` 命令新增 `--no-sync-skill` 标志（默认 `false`），同时注册到中英 locale `flags.no-sync-skill`。
- `update --dry-run` 时仅只读探测本机是否已安装全局 Skill，若已安装则在 JSON `skillSync.status = "planned"` 与文本中预告将联动刷新。
- 升级后若 Skill 同步失败，不回滚已成功的二进制升级，而是在 `skillSync.status = "failed"` / `skillSync.error` 及文本输出中清晰告警并给出手动恢复命令。

## Verification

- `go test -race -count=1 ./...` 全包通过（含新增 `docs_parity_test.go` 与 `update_test.go` 联动单测）。
- `golangci-lint fmt --diff` 与增量 `golangci-lint run` 0 issues。
- 若更新官网 `commands.md`，执行 `pnpm -C website build` 验证 0 错误。
