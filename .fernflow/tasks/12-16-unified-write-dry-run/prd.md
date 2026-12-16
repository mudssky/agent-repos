# 04 统一写命令 --dry-run 预演

## Goal

让 `sync`、`commit`、`push` 与 `run` 拥有一致的 `--dry-run` 预演体验：在不换敲 `plan` 子命令的情况下，直接预演当前参数组合对应的目标仓库、执行顺序、受阻原因、副作用与指针差异预测。

## Scope

1. 为 `sync`、`commit`、`push` 注册 `--dry-run` 标志（与 `sync --init` / `sync --locked` 按需清晰说明或支持）。
2. 底层直接复用 `plan.go` 的 `buildActionPlan`（根据命令与参数精确映射到 `sync`、`behind`、`commit`、`commit-push`、`sync-commit`、`sync-commit-push`、`push`、`sync-push`、`snapshot`），同步带出 `stateFingerprint` / `repoFingerprints`、目标顺序、阻塞、跳过与指针差异预测。
3. 严格只读不变量：`--dry-run` 绝不发起 `git fetch`、不调用外部命令、不修改工作树/暂存区/引用；支持文本与 `--json` 输出。

## Acceptance Criteria

- [ ] `sync --dry-run`、`sync --behind --dry-run`、`commit --dry-run`（含 `--push`/`--snapshot`/`--sync-first`）、`push --dry-run`（含 `--sync-first`）均可输出对应动作的精确预演（文本与 `--json`）。
- [ ] `--dry-run` 全程严格只读，不改变 `HEAD`、暂存区或远端跟踪引用。
- [ ] 即使动作因本地改动/未暂存等受阻，`--dry-run --json` 仍返回结构化预演并清晰标出 `available: false` 与阻塞原因。

## Verification

- `go test -race ./...`、`go vet ./...`。
- 集成测试覆盖各类写命令 `--dry-run` 文本/JSON 预演准确性与只读不变性。
