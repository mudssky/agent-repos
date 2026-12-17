# 优化大仓冷启动扫描与按机器扫描调优（LPT 调度 / 本机 scan.concurrency / untrackedCache 体检）

## Goal

在不影响正常高性能机器默认体验的前提下，针对大目录树仓库及慢速外接盘宿主机进一步压缩扫描长尾耗时与冷启动开销，提供纯本机隔离的扫描并发配置、大仓优先调度及安全的 `core.untrackedCache` 体检引导。

## Background

- `v0.8.0` 将单轮 Git 调用数降低 ~54%、热启动提速 3.2×–3.35×，但在 Mac mini 外接 USB APFS SSD（`/Volumes/Data`，iPlus7100 硬盘盒写入 ~56 MB/s 且偶发 I/O 波动）冷启动执行 `repos` 时，超大目录仓 `infra/self-hosted-compose`（15,123 tracked 文件、3,000+ 子目录、`.git/index` 2.1 MB）首次仍可能超过 15s 超时，第二次命中页缓存后才变快。
- `GIT_TRACE2_PERF` 剖析证实：`infra/self-hosted-compose` 中读索引与检查全部 tracked 文件仅耗 `26 ms`，**97.2% 耗时（1,112 ms）花在 `status / untracked`（`dir / read_directory`）**。
- Mac mini 外接盘分组实测对比（`infra/self-hosted-compose`）：
  - **基线**：`read_directory` 58.0 ms（略凉时 1,112 ms），单仓 99 ms（偏凉 673 ms），`hash=bf7c6ed0501e`。
  - **仅开 `core.untrackedCache=true`**：`git update-index --test-untracked-cache` 通过，预热 125 ms；`read_directory` 降至 **11.0 ms（提速 5.3×，-81%）**，单仓降至 **50 ms（腰斩）**，`hash=bf7c6ed0501e` 一致；无常驻守护进程，缓存随 `.git/index` 持久化。
  - **`core.fsmonitor=true`（反面证据）**：在该外接 USB 盘上首次启动卡住 **116.8 s**，后续 `status` 也被阻塞，**明确不适合作为外接盘默认或推荐方案**。
- 配置现状：`scan.timeout` 已支持纯本机/全局分层（不入共享 `agent-repos.yaml`），但本地扫描并发目前写死 `min(NumCPU, 6)`，尚无按机器持久化的 `scan.concurrency` 配置项（`exec.concurrency` 仅作用于 `exec`/`run -r`）。

## Proposed scope

1. **按机器隔离的 `scan.concurrency` 配置项**：
   - 新增配置键 `scan.concurrency`（默认 `auto`，允许 `1–32` 整数）与环境变量 `AGENT_REPOS_SCAN_CONCURRENCY`，优先级：`-j/--concurrency` > `AGENT_REPOS_SCAN_CONCURRENCY` > 本机 `agent-repos.local.yaml` > 全局 `config.yaml` > `auto`（`min(NumCPU, 6)`）。
   - 严格禁止写入跨机共享 `agent-repos.yaml`（与 `scan.timeout` 同级），确保普通高性能机器维持默认并发、仅慢盘机器在本机按需调低（如 `scan.concurrency: 2`）。
2. **LPT（Longest Processing Time First）大仓优先调度**：
   - 在 Phase 2 并发 Inspect 派发队列中，按各仓 `.git/index` 文件大小降序排序入并发池（`os.Stat` 轻量探测，失败按 0 处理），**最终结果切片仍按原索引回写，输出顺序 100% 不变**，消除大仓排在队尾造成的长尾等待。
3. **`agent-repos doctor` 大仓 `untrackedCache` 健康体检（只读提示）**：
   - 识别 `.git/index` 超过阈值（如 `>= 300 KB`）且未开启 `core.untrackedCache` 的大仓，在 `doctor` 中输出 `info`/`warn` 级别建议，附带先测后开的安全可逆命令（`git -C <path> update-index --test-untracked-cache && git -C <path> config --local core.untrackedCache true && git -C <path> status`）。
   - 不自动篡改用户 Git 配置，不默认启用或推荐在外接盘开启 `core.fsmonitor`。

## Acceptance criteria

- [x] `scan.concurrency` 支持 `config get/set/unset/explain`、本机 `agent-repos.local.yaml`、全局 `config.yaml`、`AGENT_REPOS_SCAN_CONCURRENCY` 与 `-j` 覆盖，并在共享 `agent-repos.yaml` 中被显式拒绝；更新示例模板与双语文档。
- [x] Phase 2 并发扫描按 `.git/index` 大小降序调度任务，补充并发调度单测验证大仓优先入池且输出顺序严格不变。
- [x] `agent-repos doctor` 检测未开启 `core.untrackedCache` 的大仓并输出明确可逆建议；补充单测并跑通完整 `qa` 门禁。
- [x] 在 Linux 本机（默认 `auto`，验证零退化）与 Mac mini 外接盘（本机 `scan.concurrency` + Top 大仓开启 `core.untrackedCache`）对照验证冷/热扫描耗时与结果一致性。

## Verification & Benchmark Results (Step 1)

- **单测与门禁**：`internal/gitx/index_test.go`、`internal/workspace/scan_test.go`（`TestOrderInspectIndicesByIndexSize`）、`internal/cli/scan_perf_test.go`（`TestScanConcurrencyPrecedenceSharedGuardAndDoctorUntrackedCache`）全量 `-race` 通过，`golangci-lint` `0 issues`。
- **同条件对照（对比 `v0.8.1` 基线，`--plain` 输出字节级一致）**：
  - **Linux 本机**（默认 `auto`）：`v0.8.1` 5 轮 `208, 208, 211, 212, 203`（中位数 **208 ms**）→ Step 1 `185, 212, 190, 188, 184`（中位数 **188 ms**，**-9.6%**，零退化）。
  - **Mac mini 外接 APFS SSD**：`v0.8.1` 5 轮 `859, 863, 1416, 1479, 1265`（中位数 **1,265 ms**）→ Step 1 `auto`（LPT）`1310, 776, 665, 647, 880`（中位数 **776 ms**，**-38.7%**）；Step 1 `-j 2` 为 `855, 817, 798, 812, 817`（中位数 **817 ms**，抖动显著收敛）。
  - **`doctor` 大仓体检**：在 Mac mini 上精准识别出 8 个 `.git/index >= 300 KB` 且未开启 `core.untrackedCache` 的大仓（已开启的 `infra/self-hosted-compose` 自动不再告警）。

## Boundaries and open questions

已确认设计决策：
- `doctor` 保持纯只读提示，不自动篡改用户 Git 配置，输出带先测后开的可逆命令。
- 大仓阈值定为 `.git/index >= 300 KB`（`ops.DefaultLargeRepoIndexThreshold`）。
- 明确不在本任务引入 `core.fsmonitor` 自动开启或陈旧状态缓存（按需扫描与可选 TTL 缓存已拆分到 Step 2 与 Step 3）。
