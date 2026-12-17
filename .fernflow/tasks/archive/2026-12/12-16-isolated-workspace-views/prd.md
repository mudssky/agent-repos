# 多仓 Worktree 隔离视图与可配置父目录

## 背景与目标

在大型工作区中只选择本次要改的仓，例如 `apps/sitehub` 与 `libs/ui-kit`。在父仓外创建一个可直接用编辑器或任意 Agent 打开的目录，保留原相对路径，每个子仓都是独立 Git worktree。前置任务：[P1 统一分层配置](../12-17-unified-config/prd.md)。

**边界**：隔离工作树、暂存区和 `agent-repos` 的发现范围，不承诺限制进程访问宿主文件。Git 对象库、引用、配置和公共钩子仍可能共享。取消软链接投影，暂缓 bwrap 等系统沙箱，不提供自动合并、推送或删除分支。

## 现状与兼容性（v0.4.1）

- [ResolveRootWithOptions](../../../../../internal/workspace/workspace.go) 默认选择最近的管理工作区，`--top` 才向外找最外层，显式 `-C` 直接指定目录。现有根发现依赖 `.git`；普通目录里只有 `agent-repos.yaml` 不够。
- 现有发现会递归读取子清单、子模块和本机外挂仓。不能仅精简顶层清单或先完整扫描再过滤。沿用 [CheckPath](../../../../../internal/manifest/manifest.go) 的安全限制。
- [命令入口](../../../../../internal/cli/cli.go)、[补全](../../../../../internal/cli/completion.go)、hooks 和 logs 都要使用同一边界。普通工作区未启用新选项时行为不变。

## 建议的使用流程

以下命令在实现后的二进制上使用：

```sh
repos view create site-ui apps/sitehub libs/ui-kit --exact --dry-run --json
repos view create site-ui apps/sitehub libs/ui-kit --exact
repos view list --json
repos view path site-ui
repos view run site-ui -- repos status --json
repos view rm site-ui --dry-run
repos view rm site-ui
```

### 配置与父目录

复用 P1 的逐键优先级，各项可分别在全局、项目共享、项目本地声明。环境变量和参数只覆盖本次创建。以下名称与默认值为提案：

| 配置键 | 环境变量 / 参数 | 默认行为 |
| --- | --- | --- |
| `view.baseDir` | `AGENT_REPOS_VIEW_BASE_DIR` / `--base-dir` | 系统用户数据目录下的 `agent-repos/views`，Linux 默认在 `~/.local/share` 下 |
| `view.parentMode` | `AGENT_REPOS_VIEW_PARENT_MODE` / `--parent-mode` | `directory`，也可选择 `worktree` |
| `view.branchTemplate` | `AGENT_REPOS_VIEW_BRANCH_TEMPLATE` / `--branch` | 默认 `view/{name}`；显式分支名跳过模板展开 |

- **directory**：生成精简清单与边界标记，不执行 `git init`，视图根不是可提交的仓。
- **worktree**：根目录也是源父仓的 worktree，继承已跟踪的 AGENTS.md、Skills 等项目文件。不篡改已跟踪的完整清单；通过独立视图记录限制发现范围。完整清单仍可被外部程序读取。建议父仓仅在显式选择 `--exact .` 时作为写入目标，默认不连带提交父仓或更新子模块指针。
- 目标为 `<baseDir>/<父仓规范路径摘要>/<视图名>`。在独立于 baseDir 的用户状态目录登记实际绝对路径、父仓身份、模式、成员、起始 HEAD、分支及进度。改配置后仍能定位和移除已有视图，不按新默认值重算旧路径。不同父仓允许同名。

### 创建与启动

1. 复用路径、分组、筛选器、排除和 `--exact`；展开去重后固定成员，不随分组变化而扩大。允许单独选择已检出的嵌套叶子仓并保留层级。空选择、未检出仓、外部链接、重复映射或路径冲突在写入前报错；不自动 clone、初始化子模块或复制未提交改动。
2. `--dry-run --json` 展示实际目录、父模式、成员、起点、分支及阻塞原因，无文件或 Git 写入。校验名称、分支占用、路径穿越、大小写冲突、软链替换和父仓跟踪内容冲突；禁止覆盖已有目录或写回源工作区。按父仓和视图名加锁，执行前复核。
3. 从各仓本地 HEAD 创建新分支和 worktree，不重置已有分支。默认不安装依赖，也不复制凭据、本机覆盖或依赖目录。创建中断仅回收本次创建且确认未修改的资源，保留其余登记和恢复提示。
4. `list` 限当前父仓，`path` 只输出已就绪视图的绝对路径。`run` 在视图根以原始参数数组启动命令，传递退出码和中断信号，注入视图身份和 `AGENT_REPOS_NO_UPWARD=1`。直接打开视图也应识别边界，不依赖特定 Agent。

### 发现边界

- 普通目录中，`--no-parent` 或 `AGENT_REPOS_NO_UPWARD=1` 停在最近 Git 根，与 `--top` 冲突时报错。视图内以已核验的视图根为发现上限，从成员子目录启动也能定位同一视图。
- 在递归读取前校验登记及成员身份。子清单、`.gitmodules`、`discover`、本机 links、父仓分组和脚本均不能扩大选仓范围。越界 `-C`、`--top`、未知版本或登记不一致时拒绝，不回退到完整工作区。不能验证作用范围的操作明确报不支持。

### 清理与数据保护

- `rm --dry-run` 逐仓列出路径与阻塞原因。实际删除前复核全部成员和父目录的身份、占用和状态；任一阻塞则不开始删除。发现暂存、未暂存、未跟踪、可能丢失的忽略文件、进行中的 Git 操作或未推送提交时停止。登记过的子 worktree 与工具生成物须和用户文件区分。
- 新分支无上游但仍在创建起点可清理；已移动又无法证明安全则保留。先子后父使用 Git 移除 worktree，保留分支，不递归删除未知目录。路径被替换时拒绝；中断记录完成项与剩余项，允许安全重试。首版建议不开放通用 `--force`。

## 验收标准

- [x] 临时父仓含两个选中仓和一个未选中仓。两种父模式均跑通预演、创建、列出、定位、执行和移除；原工作树与暂存区不变，父仓完整清单无改写。
- [x] 覆盖配置跨层继承、临时覆盖、跨父仓同名和修改 baseDir 后管理旧视图；父模式和分支以创建时记录为准。
- [x] 从视图根、嵌套成员与 `view run` 核对补全、catalog、status、plan 和提交预演；无未选中仓或意外父仓写入。不递归加载额外仓；普通工作区最近根、`--top`、`-C` 与新开关分别回归。
- [x] 验证并发同名、分支占用、路径碰撞、创建失败、清理中断、脏文件、无上游新提交及路径替换均不会造成数据丢失。默认不安装依赖或启动外部初始化命令。

## 实施前待确认

- 首版是否支持同时选择嵌套父子仓及 Git submodule（含父仓 worktree 已跟踪的 gitlink）？建议先支持独立嵌套叶子仓；无法证明路径、指针和清理安全的组合在预演中拒绝。
- 是否需要显式依赖初始化入口？建议首版用 `view run` 手动执行，避免创建视图即运行仓内脚本。

## 交付与验证

- 依赖 P1 已交付。采用版本化目录 `arv1-<父仓摘要>` 配合用户私有登记作为边界。父目录默认 directory，可配 worktree；保留父清单，仅显式 `--exact .` 包含父仓。子仓只接受已检出的独立叶子仓（支持嵌套路径），拒绝子模块、管理型父仓和重叠投影；依赖安装交给用户显式执行。未实现软链或操作系统沙箱。
- TestViewLifecycle / TestViewBoundaryAndCleanupGuards / TestViewNestedLeafAndNoParent：两种父模式、同名不同源、旧目录寻址、嵌套发现、补全、命令范围与源工作树隔离。TestViewValidationAndLocks / TestViewParentCollisionAndOverrides：配置与参数覆盖、分支冲突、锁、父仓跟踪路径碰撞和路径替换。
- TestCreationRollback / TestRemovalRecovery / TestReservedBoundaryAndUnknownContent：第二仓建分支失败回收、清理断点恢复、未知文件与登记缺失保护。Linux 临时仓使用编译后的 CLI 实测子进程返回码 27、越界 -C 拒绝、视图内真实提交不移动原分支、无上游新提交阻止清理。真实总仓选 tools/agent-repos 和 tools/fern-flow 仅做创建预演。
- 格式与增量 lint、依赖校验、Betterleaks、go test -race -count=1 ./... 通过。Linux 本机构建及 darwin/amd64、windows/amd64 交叉编译通过，未在后两者上运行。
- 规范：无需新增 — 视图边界与清理契约已写入双语 README、配置样例和失败场景测试，无独立规范目录。
