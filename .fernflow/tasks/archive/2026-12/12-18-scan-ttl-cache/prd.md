# 可选只读扫描 TTL 缓存（默认关闭，按机器/大仓显式配置）

## Goal

在 Step 1（基础无损提速）与 Step 2（参考大仓按需扫描）完成并量化后，如慢盘宿主机仍需要高频连续只读命令的极速响应，提供默认关闭、纯本机可配置的只读扫描 TTL 缓存（带 `.git` 轻量失效与显式陈旧标注），并严格保证写操作永不信任缓存。

## Background

- 高性能本地 SSD 上真实全盘扫描已压至 ~220 ms，默认开启 TTL 缓存会引入“工作树刚编辑未暂存却看到 cached clean”的心智负担；因此默认策略必须为 **关闭（`0`）**。
- 在慢速 USB 外接盘等特殊宿主机上，若用户显式配置短期 TTL（推荐开启值 `2m`–`5m`），可显著加速几分钟内连续多次只读检查。
- 本任务作为冷启动与扫描优化的 **Step 3（备选）**，在 Step 1 与 Step 2 独立验证后再按实际收益决定是否推进。

## Proposed scope

1. **纯本机配置入口（默认 `0` 关闭）**：
   - 新增 `scan.cacheTTL`（默认 `0`，支持如 `2m`、`5m`；环境变量 `AGENT_REPOS_SCAN_CACHE_TTL`；禁止写入跨机共享 `agent-repos.yaml`），并可选支持仅针对大仓或本机指定路径启用。
   - 新增 `--fresh` / `--no-cache` 持久 flag，随时一键绕过缓存强刷。
2. **缓存持久化与 1 ms 轻量自动失效**：
   - 按工作区隔离存储在 `<stateDir>/scan-cache/<digest>.json`（绝不写入仓库目录）。
   - 即使在 TTL 内，命中前先用 `os.Stat` 核对 `.git/HEAD`、`refs/heads/<branch>`、`.git/index` 的 `(mtime, size)`：只要发生过 `git add`/`commit`/`checkout`/`pull`，立即自动失效并重扫。
3. **显式标注与写操作铁律**：
   - 命中缓存的仓库在只读输出中明确标出 `cached <age> ago`（`--json` 输出 `cached: true` 与 `cachedAt`），绝不伪装为实时检查结果。
   - 所有写/规划/交付命令（`sync`/`commit`/`push`/`auto`/`plan`/`--dry-run`）永远忽略缓存，强制实时执行 `git status`。

## Acceptance criteria

- [x] 默认 `scan.cacheTTL=0` 时行为与无缓存完全一致，零额外磁盘读写。
- [x] 显式开启后：TTL 内重复只读命令命中缓存并明确标注 `cached`；`--fresh` 强制重扫；执行 `git add`/`commit`/`checkout` 后即使在 TTL 内也自动失效重扫。
- [x] 所有写/规划/交付命令无视缓存强制实扫；共享 `agent-repos.yaml` 拒绝 `scan.cacheTTL`。
- [x] 基于 Step 1 + Step 2 基线独立对比 Step 3 的实测收益并通过完整 `qa` 门禁。

## Verification & Benchmark Results (Step 3)

- **自动化回归**：`internal/cli/scan_cache_test.go`（`TestScanTTLCacheDisabledByDefaultHitFreshInvalidationAndWriteBypass`）验证默认 `0` 不写缓存目录、显式开启后命中缓存并标注 `Cached (N)` / `cached ... ago`、`--fresh` 绕过缓存、`git add` 改变 `.git/index` 立即单仓失效重扫（其余仓继续命中）、`plan`/`commit --dry-run` 永远绕过缓存、以及共享 `agent-repos.yaml` 拒绝 `scan.cacheTTL`；全仓 `qa` 门禁（`golangci-lint` `0 issues`、`betterleaks`、`-race` 全量测试、Windows/macOS 交叉编译）全部通过。
- **独立实测对照（`AGENT_REPOS_SCAN_CACHE_TTL=2m`，零 `git status` 调用）**：
  - **Linux 本机**：Step 1 中位数 `188 ms`（165 calls）→ Step 3 缓存命中 5 轮 `69, 69, 68, 68, 68`（中位数 **68 ms**，**-63.8%**，Git 调用降至 **25 calls**，显示 `Cached (49)   up to <1s ago (pass --fresh to rescan)`）。
  - **Mac mini 外接 APFS SSD**：缓存填充 `1,685 ms` → Step 3 缓存命中 5 轮 `177, 218, 220, 189, 172`（中位数 **189 ms**，**-75.6%**，Git 调用降至 **33 calls**，显示 `Cached (44)   up to 1s ago (pass --fresh to rescan)`）；`--fresh` 一键强刷 `516 ms`。

## Boundaries and open questions

已确认设计决策：
- 默认值固定为 `0`（关闭），不写入跨机共享 `agent-repos.yaml`，仅按机器显式启用（推荐开启值 `2m`–`5m`）。
- 仅在纯只读展示命令（无参概览、`status`、`tree`，且未传 `--fetch`）启用；`menu` 及全部写/规划/同步/执行/钩子命令始终执行实时检查，且 `CheckOperationalScanHealth` 兜底拒绝任何带 `ScanCached=true` 的仓库。
- 缓存存储于 `<stateDir>/scan-cache/<digest>.json`（原子写 `0o600`，纯 JSON 零数据库依赖）。
