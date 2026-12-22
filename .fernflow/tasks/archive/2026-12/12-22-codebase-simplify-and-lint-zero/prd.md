# agent-repos 开源仓库 Simplify 代码治理与全仓 golangci-lint 清零

## 1. 背景与目标

`agent-repos` 已公开发布至 GitHub（含 GoReleaser、Homebrew、Scoop 与文档官网）。实测 `-trimpath -ldflags="-s -w"` 静态二进制仅 13 MB（gzip 分发包 4.98 MB），无大体积静态资源嵌入，**无需做二进制体积压缩**。

但当前仓库通过 `.github/workflows/release.yml` 中的历史基线 `GOLANGCI_LINT_BASELINE` 屏蔽了 **164 条存量 `golangci-lint` 告警**，且存在 6 个 1000～1600 行单文件（首当其冲是 1613 行的 `internal/cli/cli.go`）。本轮 Simplify 治理目标如下：

1. **正确性与安全缺陷清零**：修掉 `gosec`、`nilerr`、`makezero`、`ineffassign`、`errchkjson`、`recvcheck`、`contextcheck`、`forbidigo`、`unused`、`unparam`、`usetesting`；
2. **代码可读性与复杂度收敛**：拆平 `funlen`（2）、`gocognit`（30）、`nestif`（23），按职责清晰拆解 `internal/cli/cli.go`，清理 `gocritic`（54）与 `goconst`（34）；
3. **CI 门禁升级**：全仓 `golangci-lint run ./...` 归零后，移除 `.github/workflows/release.yml` 中的历史豁免基线 `GOLANGCI_LINT_BASELINE`，永久守住全仓零告警质量门；
4. **行为零回归**：严格保留 CLI 输出格式、TUI 交互、Skill 渐进披露与 Token 预算护栏等全部既有契约，全量 `go test -race ./...` 与官网构建检查通过。

## 2. 分批执行计划

- **Batch 1（安全/正确性/context/测试缺陷）**：集中修复 `gosec`、`nilerr`、`makezero`、`ineffassign`、`errchkjson`、`recvcheck`、`contextcheck`、`forbidigo`、`unused`、`unparam`、`usetesting`。
- **Batch 2（`gocritic` 与 `goconst` 风格一致性治理）**：按包清理字符串重复常量、切片/分支惯用法与测试辅助噪音。
- **Batch 3（复杂度收敛与 `internal/cli/cli.go` 分域拆分）**：拆平 `funlen` / `gocognit` / `nestif`，并将 1613 行 `internal/cli/cli.go` 拆分为清晰的命令域文件。
- **Batch 4（CI 门禁升级与全量验证）**：去掉 `release.yml` 历史基线，跑通 `golangci-lint fmt --diff`、`golangci-lint run ./...`、`go test -race ./...`、`betterleaks` 及 `website` check。

## 3. 验收标准

- [x] `golangci-lint run ./...` 报告 `0 issues.`（不带 `--new-from-rev` 豁免）
- [x] `golangci-lint fmt --diff` 零差异
- [x] `go test -race ./...` 全包通过
- [x] `internal/cli/cli.go` 按子命令域合理拆分，核心文件结构清晰易读
- [x] `.github/workflows/release.yml` 升级为全仓 `golangci-lint run ./...`
- [x] `betterleaks dir` 零泄漏，`website` `pnpm check` 通过
