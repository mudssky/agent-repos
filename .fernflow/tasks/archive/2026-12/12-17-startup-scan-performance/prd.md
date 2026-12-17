# 优化 repos 启动扫描性能与慢仓库反馈

## Goal

让多仓工作区扫描进度可见、慢仓可定位、等待可取消，减少重复 Git 调用，并在 Mac mini 外接盘上对照验证。

## Background

- Mac mini 在 USB 外接 APFS SSD 的 dev-workspace 执行无参 `repos` 时长时间没有输出。Ctrl+C 时提示 `apps/lifeops: git status: signal: interrupt`，仅证明当时该命令被中断，未复现长时间阻塞，不能认定是 LifeOps 或磁盘故障。
- v0.6.0 只读抽测（GIT_OPTIONAL_LOCKS=0）：清单 64 项，完整扫描实际执行 34 次 status、共 266 次 Git 调用。LifeOps 独立 status 24–56 ms；默认 Git 与直接调用同版本 Command Line Tools Git 各 3 次，无参命令均值约 1.76 s / 1.02 s，输出相同。调整 -j 未见稳定收益。该样本不是冷启动基准。
- internal/cli/cli.go 在输出概览或进入菜单前等待全量发现；internal/workspace/workspace.go 的 Repository.Inspect 多次调用 gitx.Git，未将扫描上下文传递至子进程。

## Proposed scope

1. 无参命令仍是只读概览，显式 menu 才进入交互界面。终端启动后尽早展示扫描反馈，异步更新已完成数量、慢仓相对路径、当前步骤和耗时；保留最终排序与退出行为。
2. 让取消信号传到正在执行的 Git 命令，限制单仓等待。慢仓超时应可辨识，其余仓继续检查；未完成状态不能当作 clean，不能让依赖完整结果的操作继续执行。
3. 用 --debug 对照各类 Git 调用次数和耗时，优先合并单轮内重复查询，保留工作树身份、origin、冲突、未跟踪文件及子模块指针校验。保持并发有界，不硬编码 macOS Git 路径。

## Acceptance criteria

- [x] 用可控的慢 Git 进程模拟单仓阻塞：在它结束前看到首条反馈、正常仓进度及慢仓信息；验证超时提示、非成功退出、Ctrl+C 及时中止和子进程回收。
- [x] 无参概览不自动 fetch、不等待输入；--plain、--json、管道和非交互输出不混入进度或控制字符。定向 status 仍只检查命中范围，完整扫描结果与现有语义一致。
- [x] 对比同工作区、同 Git 路径、同并发下的新旧版本，记录首条反馈、总耗时、Git 调用数、最慢仓与结果一致性；至少 5 轮热启动比较中位数，首次运行单列。展示调用数下降及实际耗时变化，不把更换 Git 的收益算入代码优化。
- [x] 补充扫描、取消、异常与输出兼容回归测试，运行仓库 qa；在 Mac mini 外接盘复测，未能复现的冷启动场景单独注明。

## Verification & Benchmark Results

### 1. 自动化测试与 QA 门禁
- 回归测试：`internal/workspace/scan_test.go`（gitlink / 未跟踪文件 / 按需 `diff --cached` 语义）、`internal/cli/scan_perf_test.go`（可控慢 Git 包装脚本、进度反馈、单仓超时 + 其余仓继续完成、孙进程组回收、Ctrl+C 取消、`--plain`/`--json`/管道零控制符、定向 `status` 跳过慢仓、`scan.timeout` 优先级与共享清单拦截、写/计划命令阻断、`menu` 异步扫描页与部分结果写锁定）。
- 完整 `qa` 门禁：`golangci-lint fmt --diff`、`golangci-lint run --new-from-rev=af8f9b5...`（`0 issues`）、`go mod tidy -diff`、`betterleaks`（`no leaks found`）、`go mod verify`、`go test -race -count=1 ./...` 全部通过；`GOOS=windows/amd64` 与 `GOOS=darwin/arm64` 交叉编译通过。

### 2. 同条件 A/B 基准对照（默认并发，无参概览 `--plain` 与 `status --json` 输出字节级一致）

| 环境 / Git 路径 | 版本 | 首次耗时 | 5 轮热启动（ms） | 热启动中位数 | Git 调用数 | 最慢仓 | 结果一致性 |
| --- | --- | ---: | --- | ---: | ---: | --- | --- |
| **Linux 本机** `dev-workspace`（`/home/mudssky/.local/bin/git` 2.53.0） | `v0.7.0` | 721 ms | 748, 837, 804, 626, 629 | **748 ms** | **361** | `.`（56 calls, 154 ms） | 基准 |
| **Linux 本机** `dev-workspace`（同 Git） | 新版 | **224 ms** (-68.9%) | 215, 254, 228, 223, 208 | **223 ms** (**-70.2%**, 3.35×) | **165** (**-54.3%**) | `infra/self-hosted-compose`（6 calls, 96 ms） | `--plain` / `--json` 字节一致 |
| **Mac mini 外接 APFS SSD** `/Volumes/Data/projects/dev-workspace`（`/usr/bin/git` Apple Git-157） | `v0.7.0` | 2625 ms | 1723, 1625, 1608, 1652, 1822 | **1652 ms** | **338** | `.`（61 calls, 482 ms） | 基准 |
| **Mac mini 外接 APFS SSD**（同 Git） | 新版 | **737 ms** (-71.9%) | 499, 496, 602, 516, 516 | **516 ms** (**-68.8%**, 3.20×) | **154** (**-54.4%**) | `infra/self-hosted-compose`（6 calls, 179 ms） | `--plain` / `--json` 字节一致 |

- **首条 TTY 反馈实测**（本机 PTY）：`first_byte_ms = 164 ms` 即输出 `Scanning [...]` 进度行，总耗时 `269 ms`；慢仓阻塞回归测试中在慢仓超时前即可稳定观测到首条反馈、正常仓进度及慢仓路径/步骤/耗时。
- **冷启动说明**：本轮 Mac mini 复测未强制卸载磁盘或重启宿主机，因此外接盘首次完全冷盘（page cache 清空 + APFS 元数据冷读）的极端阻塞场景未在实机复现，已通过可控慢 Git 包装进程回归测试覆盖该类阻塞时的反馈、单仓超时隔离、Ctrl+C 取消与子进程组回收。

## Boundaries and open questions

已确认设计决策：
- **单仓扫描超时与配置入口**：默认单仓超时 `15s`（`0` 禁用超时）；优先级为 CLI 持久 flag `--scan-timeout` > 环境变量 `AGENT_REPOS_SCAN_TIMEOUT` > 配置项 `scan.timeout`（支持全局 `config.yaml` 与本机 `agent-repos.local.yaml`，不写入跨机共享 `agent-repos.yaml`）。
- **`menu` 扫描与部分结果呈现**：交互式 `menu` 秒开进入扫描进度页（展示已完成数、慢仓相对路径、当前步骤与耗时，支持 `q`/`Esc`/`Ctrl+C` 取消）；若扫描出现单仓超时/失败，允许进入 TUI 查看已完成仓状态与醒目警告横幅，但阻断/禁用依赖全量状态的写/同步/交付操作，仅开放只读浏览、详情、刷新重试、设置与退出；非交互/`--plain` 回退只读预览并在存在未完成仓时返回非 0 退出码。
- **只读 Git 锁隔离**：仅对 `agent-repos` 自身拉起的只读 Git 查询子进程注入 `GIT_OPTIONAL_LOCKS=0`，不修改用户全局 Git 配置、PATH 或磁盘布局，写操作保持原样。

边界保持不变：跨启动状态缓存、FSMonitor 和 untracked cache 先作为备选，不默认启用；不以忽略未跟踪文件换取速度；提交、同步和推送仍须重新检查真实状态。
