# agent-repos GitHub CI（test 82s）剖析与压进 60s 内

## Baseline（2027-01-01）

### GitHub Actions 基线（`CI and release`）

- 汇总：中位 **94s**（峰值 **232s**，含发版 tag 的 GoReleaser），常规 `main` push 耗时由 `test`（82–90s）主导，超过 L1 60s 红线。
- 近期运行步骤级实测（`gh run view` 只读采样）：
  - Run `53028650039`（`main` push，冷缓存）：`test` **82s**（`go test -race ./...`: **59s**，其中 `internal/cli` 32.61s + `-race` 编译 ~26s；`go build .`: **13s**）、`lint` **48s**（`golangci-lint run ./...`: **38s**）、`secret-scan` **5s**。
  - Run `52661056421`（`main` push，所谓“缓存命中”）：`test` **83s**（`go test -race ./...`: **60s**，其中 `internal/cli` 33.91s + `-race` 编译 ~26s；`go build .`: **13s**）、`lint` **28s**（`golangci-lint`: **16s**）、`secret-scan` **5s**。
  - Run `52661056709`（`v0.22.0` tag）：`test` **90s**（`go test -race ./...`: **68s**；`go build .`: **12s**）、`lint` **25s**（`golangci-lint`: **13s**）、`secret-scan` **7s**、`release` **135s**。
- **关键 CI 根因发现**：`test` 与 `lint` 均使用 `actions/setup-go` 默认 `cache: true`（同一主缓存键）。`lint` 总是先完成并占键保存仅含非 `-race` 对象的缓存；`test` 结束时触发 `Unable to reserve cache` / `Cache hit ... not saving cache`，导致 `test` 每次运行都冷编译 `-race` 标准库与依赖（~26s）以及非 `-race` `go build .`（~13s），且 `lint` 未缓存 `~/.cache/golangci-lint`。

### 本地 Go 测试基线（同机 16 核 Linux，Go 1.26.12，Git 2.53.0）

| 套件 | 总墙钟 | `internal/cli` | 其余 13 包合计 | 顶层用例数 / 累计耗时 |
|---|---:|---:|---:|---|
| `go test -count=1 ./...` | **67.18s** | **66.22s**（98.6%） | < 1.0s | 201 个 / 67.50s（1.0x 串行） |
| `go test -race -count=1 ./...` | **128.10s** | **115.45s**（90.1%） | ≤ 2.45s | 201 个 / 117.67s（1.0x 串行） |

- **本地基线 Top 10 慢用例**：
  - 普通测试：`TestViewLifecycle`（3.77s）、`TestCLISlowRepoOutputsExitCodesIsolationAndGuards`（2.74s）、`TestNestedCloneURLAddAndConfigPolicies`（1.84s）、`TestPullOnlyAndBidirectionalSyncWithDirtyAheadPush`（1.73s）、`TestPureSubmodulesAndNestedManifest`（1.59s）、`TestSyncSkipBlockedFastForwardsCleanReposAndReportsOptions`（1.58s）、`TestSyncDefaultBestEffortConfigAndStrictPriorityOrdering`（1.57s）、`TestSyncExplicitPolicySkipsNetworkSyncEvenWhenAwakeOrDirty`（1.42s）、`TestUnifiedMissingFoldingAcrossPlanRunHooksAndDoctor`（1.35s）、`TestExplicitScanPolicyDeferAutoWakeAndSubmodulePinWake`（1.34s）。
  - `-race` 测试：`TestRejectConflict`（**4.69s**）、`TestPullOnlyAndBidirectionalSyncWithDirtyAheadPush`（3.74s）、`TestNestedCloneURLAddAndConfigPolicies`（3.71s）、`TestConcurrentDiscoveryAndSyncMatchesSerial`（3.57s）、`TestRejectAgentCommit`（**3.48s**）、`TestPushPreflightSkipBlockedDirtyAndSyncFirst`（2.99s）、`TestCLISlowRepoOutputsExitCodesIsolationAndGuards`（2.98s）、`TestViewLifecycle`（2.41s）、`TestSyncDirtyWorktreeNonOverlappingFastForwardsAndOverlappingBlocks`（2.19s）、`TestRootManifestSharedClonePolicyTemplatesAndNoChildEscalation`（2.17s）。
- **测试根因**：
  1. 全仓 201 个顶层测试 **零 `t.Parallel()`**，`internal/cli/testutil_test.go` 的 `setup(t)` 在每条用例中重复调用 12 次 `t.Setenv`，直接阻塞并行。
  2. `seed()` 在 `internal/cli` 中被调用 **288 次**，每次拉起 4 个 `git` 子进程（`init`、`add`、`commit`、`rev-parse`），累计 **1,152 次**冗余子进程；`advance()`（81 次）额外每次拉起 `git rev-parse HEAD`。
  3. `fakeAgent()` 通过 `os.Executable() -test.run=^TestFakeAgent$` 自启完整测试二进制；在 `-race` 下每次拉起 30MB+ TSan 二进制，导致 `TestRejectConflict` / `TestRejectAgentCommit` 跃升至 Top 5。

## 分步优化与实测对比

| 阶段 | Commit | 核心改动 | `go test -count=1 ./...` | `go test -race -shuffle=on -count=1 ./...` | `internal/cli` (`-race`) | 备注 |
|---|---|---|---:|---:|---:|---|
| Baseline | `bd1c730` | 优化前基线 | 67.18s | 128.10s（无 shuffle） | 115.45s | 100% 串行 |
| Step 1 | `ebf6197` | `seed()` 改为 `sync.Once` 内存快照模板仓复制（`--template=`）；`advance()` 优先 `gitx.ReadGitStateStamp` 读 `HEAD` OID；Unix `fakeAgent()` 改用轻量 `/bin/sh` 替身（Windows 保留 `TestFakeAgent` 回退） | —（同机高负载波动） | 61.54s（`go test -race -count=1`: 64.49s） | 58.43s（60.39s） | `-race` 降幅 **-50% ~ -52%**；`TestRejectConflict` / `TestRejectAgentCommit` 掉出 Top 15 |
| Step 2 | `84ae719` | `TestMain` 统一初始化 10 个常量环境变量与默认只读配置/状态目录；写全局配置/状态目录的 16 处测试与辅助函数切至 `setupIsolated(t)` 保持串行；清理 `nested_recursive_clone_test.go` 5 处冗余 `t.Setenv`；为 100 个完全隔离用例开启 `t.Parallel()` | **21.06s**（高负载 22.04s / 31.10s） | **25.22s**（连跑多轮 23.99s–26.88s；`GOMAXPROCS=4` 模拟 4 核 runner 35.94s–38.27s） | **24.37s**（普通 **20.40s**） | 较基线：普通 **-68.7%**，`-race` **-80.3%**；100 个并行测试合计仅约 6.5s |
| Step 3 | `b133d10` | `.github/workflows/release.yml` 关闭 `setup-go` 默认缓存，按 lane 拆键：共享 `~/go/pkg/mod`（`gomod`）、`test` 独占 `~/.cache/go-build`（`gobuild-test`）、`lint` 独占 `~/.cache/go-build` + `~/.cache/golangci-lint`（`lint`），均固定 `actions/cache@55cc8345863c7cc4c66a329aec7e433d2d1c52a9`（v6.1.0） | 21.06s | 25.22s | 24.37s | 消除 `lint`/`test` 缓存抢占；线上热缓存收益待推送后配对验收 |

> 注：本地实测期间同机存在并发任务（`load average` 9–31），上述最终数据在 `load average` ~9.35 下测得；空闲机器与 4 核 GitHub runner 上预期更稳定。

## 本地全量门禁验证

- `go vet ./...`：通过
- `golangci-lint fmt --diff`：通过
- `golangci-lint run ./...`：通过（0 issues）
- `go mod verify` & `go mod tidy -diff`：通过
- `betterleaks git --redact --no-banner --no-color -c .betterleaks.toml .`：通过（no leaks found）
- `go test -race -shuffle=on -count=1 ./...`：连续多轮随机顺序全绿，零竞态、零 flaky
- `go build -o /dev/null .`：通过（热缓存 0.55s）
- `.github/workflows/release.yml`：`go.yaml.in/yaml/v3` 解析合法（4 jobs），未削弱任何安全扫描、`-race` 或发版验证

## 剩余建议（非阻塞）

1. **推送后核对 GitHub CI 热缓存实测**：首次推送到 `main` 后将写入新的 `gomod` / `gobuild-test` / `lint` 缓存，第二次同 `go.sum` 运行即可确认 `test` job 落入 ≤ 40s、`lint` job 落入 ≤ 15s。
2. **串行尾部（可选）**：当前剩余 49 个串行用例（合计 ~22.4s，主要由 `view_test.go` 8.4s 与 `scan_perf_test.go` 3.3s 构成）因涉及 `AGENT_REPOS_VIEW_BASE_DIR` / `PATH` / `t.Chdir` / `--global` 保持串行隔离；当前整套单测已稳进 ≤ 30s 健康区，按 `test-layering.md` 不建议以牺牲隔离性换取少量收益。

## Acceptance Criteria

- [x] 完整记录本地与 GitHub CI 基线。
- [x] 日常 Go 测试压至 ≤ 60s（普通 21.06s、`-race -shuffle=on` 25.22s），lint/测试/betterleaks 全绿。
