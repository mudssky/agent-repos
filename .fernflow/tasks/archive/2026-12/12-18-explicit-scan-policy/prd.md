# 支持参考/Fork 大仓按需扫描（scan: explicit 与轻量变动自唤醒）

## Goal

允许将平时很少改动的参考/Fork 大仓（例如 `infra/self-hosted-compose/reference/{bifrost,nocodb,localai}`）标记为按需扫描策略，使无参 `repos`/`status` 默认跳过对它们的全盘 `git status` 开销，仅在显式指定或检测到真实变动时再自动扫描，从而显著降低冷盘启动耗时。

## Background

- `dev-workspace` 中的参考 fork 子模块合计包含 12,400+ 个 tracked 文件，在慢速 USB 外接盘冷启动时占据大量目录遍历开销，但日常 99% 的时间不会修改它们的代码。
- Git 原生 `submodule.<name>.update = none` 会把子模块完全踢出工作区与同步链，粒度过重；需要更温和的“在册可见、默认延迟扫描、改动即唤醒”策略。
- 本任务作为冷启动性能优化的 **Step 2**，独立于 Step 1（`12-18-cold-scan-and-machine-tuning`）单独测量并验证收益。

## Proposed scope

1. **按需扫描策略声明与本机覆盖**：
   - 支持在清单（如仓库声明或通配规则）及本机 `agent-repos.local.yaml` 中将特定路径/模式设为 `scan: explicit`（名称待规划确认）。
   - 无参 `repos` / `repos status` 默认跳过对这些仓的 `git status`，在概览底部以类似 `Lazy (N)` 的方式安静折叠展示 `Deferred (N)` 提示。
2. **显式触发与 1 ms 轻量自唤醒**：
   - 显式传入路径/分组、`--all`、或位于目标子仓内执行命令时，始终执行完整实时扫描。
   - **自动唤醒**：
     - 对 submodule：若父仓 gitlink 指针与子模块当前 `HEAD` 不一致，自动唤醒本轮扫描；
     - 对所有 `scan: explicit` 仓：轻量 `os.Stat` 比对 `.git/HEAD` 与 `.git/index` 的 `(mtime, size)` 快照（存储在 `<stateDir>`），只要发生过 `git add`/`commit`/`checkout`/`pull` 即自动唤醒本轮扫描。
3. **写操作安全边界**：
   - 写/规划/交付命令（`sync`/`commit`/`push`/`auto`/`plan`）若命中了被延迟的仓库，按 `policy` 决定默认排除（需显式点名）或在命中前强制执行实时扫描，绝不把未扫描仓库当成 clean。

## Acceptance criteria

- [x] 无参概览默认跳过 `scan: explicit` 仓（零 `git status` 调用），底部清晰折叠提示；`list`/`catalog` 仍完整可见。
- [x] 显式指定路径、`--all`、submodule 指针变更或 `.git/HEAD`/`.git/index` 变动时自动触发真实扫描。
- [x] 在 Mac mini 外接盘上基于 Step 1 基线单独对比引入 Step 2 前后的 Git 调用数、冷/热耗时与结果一致性。
- [x] 补充单元测试与集成测试，通过完整 `qa` 门禁。

## Verification & Benchmark Results (Step 2)

- **自动化回归**：`internal/cli/scan_policy_test.go`（`TestExplicitScanPolicyDeferAutoWakeAndSubmodulePinWake`、`TestLocalScanExplicitConfigOverrideAndGlobalRejection`）覆盖共享 `scanExplicit`、单仓 `scan: explicit`、本机 `agent-repos.local.yaml#scan.explicit`、无参折叠、`--clean` 排除、`list` 保留、显式路径/`--all`/`cwd` 自动唤醒、`.git/index` 变动唤醒与脏态保持唤醒、submodule `HEAD != pin` 指针变化自动唤醒及无范围 `plan` 安全排除，全量 `-race` 通过，`golangci-lint` `0 issues`。
- **Mac mini 外接盘实测对照（基于 Step 1 基线）**：
  - Step 1（无 `scan.explicit`）：`155 calls`，5 轮 `732, 721, 708, 744, 617`（中位数 **721 ms**）。
  - Step 2（本机配置 `scan.explicit: ["infra/self-hosted-compose/reference/*"]`）：`reference/nocodb`（无变动）被精准跳过显示 `Deferred (1)`，`reference/bifrost`（存在真实 `pointerChanged=true`）被 1 ms 轻量 `HEAD != pin` 自动唤醒零漏报；`152 calls`，5 轮 `473, 527, 501, 543, 474`（中位数 **501 ms**，较 Step 1 再降 **-30.5%**）。

## Boundaries and open questions

已确认设计决策：
- 共享清单支持顶层 `scanExplicit: [...]`（通配列表，支持前缀递归覆盖子模块）及单仓 `repos.<path>.scan: explicit|default`；本机未跟踪 `agent-repos.local.yaml` 支持 `scan.explicit: [...]` 覆盖。
- 轻量 `.git` 变动检测仅通过 `os.Stat`/`os.OpenRoot` 读取 `HEAD`/ref/`packed-refs`/`index`（零 `git` 子进程）；仅编辑未 `git add` 的工作树文件需通过显式路径或 `--all` 触发扫描。
