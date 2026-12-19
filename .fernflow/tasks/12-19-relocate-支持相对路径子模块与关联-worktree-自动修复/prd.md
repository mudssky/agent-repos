# relocate 支持相对路径子模块与关联 worktree 自动修复

## Goal

增强 `agent-repos relocate`，在保持默认保守行为不变的前提下，通过显式参数 `--with-worktrees` 安全迁移包含相对路径 Git 子模块和仓内/仓外关联 worktree 的仓库；搬迁后自动执行双向指针修复与完整性校验，确保搬仓库不影响任何现有 worktree 的正常使用。

## Scope & Design

### 1. 默认安全边界保持兼容
- 未传 `--with-worktrees` 时，`relocate` 保持既有保守行为：遇到 `.git/worktrees`、`.git/modules`、`.gitmodules` 或嵌套 `.git` 仍报 `conflict`，并在提示中指引可改用 `--with-worktrees` 预演核对。
- 仍严格拒绝：跨卷移动、目标已占用、路径逃逸/符号链接、存在 `index.lock`、`objects/info/alternates`、`commondir`、`core.worktree`（主仓）、绝对路径子模块、指向源仓库外部主仓的 linked worktree、以及存在活跃冲突的不安全嵌套仓库。

### 2. `--with-worktrees` 支持范围与校验
启用 `--with-worktrees` 时，对每个候选源仓 `src` 在预演与执行前都执行完整图谱校验：
- **相对路径子模块**：允许 `.gitmodules` 与 `.git/modules/**`，要求每个已初始化子模块的 `<subDir>/.git` gitfile 为相对路径指向 `src/.git/modules/...`，且其模块 `config` 中 `core.worktree` 为相对路径指回 `<subDir>`；未初始化子模块（目录为空或无 `.git`）直接允许；绝对路径子模块明确报 `conflict`。
- **仓内与仓外 linked worktree**（覆盖主仓与每个已初始化相对路径子模块）：
  - 解析 `<gitDir>/worktrees/<id>/gitdir`，区分：
    - `inside`（位于 `src/` 内，随 `renameExclusive(src, dst)` 一起迁移至 `dst/<rel>`）
    - `outside`（位于 `src/` 外，如 `~/.worktrees/...`，物理目录原地不动，仅修复双向指针）
    - `missing`（目标目录已不存在 / prunable，记录 warning 并在 `repair` 时安全跳过，不中断其余合法 worktree 修复）
  - 校验每个存在的 worktree 无 `index.lock`、其 `.git` 为普通文件（非符号链接逃逸）且确实回指当前 `<gitDir>/worktrees/<id>`。
- **仓内非子模块、非本仓 worktree 的嵌套 `.git`**：
  - 若为指向 `src` 外部的 gitfile（外部仓库的 worktree/submodule），严格拒绝报 `conflict`；
  - 若为完全自包含的独立嵌套 `.git` 目录（常见于测试/验证产物缓存目录），校验其不含 `worktrees`、`alternates`、`commondir`、`index.lock`、`core.worktree` 后允许随父仓整目录迁入，并记入 warning 提醒。

### 3. 移动、修复与失败回滚
1. 搬前采集完整的 `relocationPlan`（主仓 + 相对路径子模块 + 每个 worktree 的 `id` / `oldPath` / `newPath` / `kind`）。
2. 同卷原子移动 `renameExclusive(src, dst)`。
3. 修复顺序（覆盖主仓与每个含 worktree 的子模块）：
   - 对 `inside` worktree：先原子更新 `<newGitDir>/worktrees/<id>/gitdir` 为 `<newPath>/.git`，解决“主仓与仓内 worktree 双端同时移动”导致原生 `git worktree repair` 无法自动配对的问题；
   - 对所有存在的 `inside` + `outside` worktree 路径，执行 `git -C <dstRepo> worktree repair <paths...>`，同步修复 worktree 侧 `.git` 文件与 gitdir 侧双向指针。
4. 搬后校验：对每个存在的 worktree 运行 `git -C <wtPath> rev-parse --git-common-dir`，确认解析路径严格等于 `<newGitDir>`。
5. 失败回滚：若修复或校验失败，自动尝试逆向 `renameExclusive(dst, src)`、恢复 `inside` worktree 的原 `gitdir` 并重新执行 `git -C <srcRepo> worktree repair`，保证失败不留半残态。

### 4. 输出与文档同步
- `Relocation` JSON 增加可选字段（`omitempty`）：`submodules`、`insideWorktrees`、`outsideWorktrees`、`repaired`、`warnings`。
- 文本输出在预演和结果行展示子模块/worktree 数量及 warning 摘要。
- 同步更新中英 i18n 文案、README 与内嵌/仓内 `SKILL.md`。

## Verification Plan

- Go 单元测试与 CLI 集成测试（`go test -race -count=1 ./...`）：
  1. 默认模式（无 `--with-worktrees`）仍拒绝 worktree/submodule/nested，既有测试全通过；
  2. `--with-worktrees` 迁移含仓外 worktree + 仓内 worktree 的主仓（保留脏文件与未跟踪文件），搬后两边 `git status` / `rev-parse --git-common-dir` 全正常；
  3. `--with-worktrees` 迁移含相对路径子模块 + 子模块仓外 worktree + 子模块仓内 worktree + 缺失/prunable worktree 的复合父仓（精确模拟 `sprite-trellis` / `xhgj-ai-harness` 场景）；
  4. 拒绝不安全场景：指向外部主仓的仓内 linked worktree、绝对路径子模块、`worktrees/<id>/index.lock`；
  5. i18n 占位符测试、skill 同步测试、`golangci-lint` 与 `betterleaks` 全绿。
- 真机验收：发布新版本安装到 `aiadmin`，用 `agent-repos relocate --with-worktrees` 预演并迁移公司 `xh-workspace` 第二批仓库。
