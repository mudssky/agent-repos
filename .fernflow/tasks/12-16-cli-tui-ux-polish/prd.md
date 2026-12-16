# CLI 默认展示与 TUI 交互体验优化

## 背景与痛点

在管理 40+ 仓库的工作区时，默认 `repos` 概览、`repos status` 表格和 `repos menu` TUI 存在以下明显体验短板：
1. **缺少表头与宽字符错位**：裸跑 `repos`（`OverviewWithOptions`）和 `repos menu` 主视图均无表头；`OverviewWithOptions` 仍使用按字节算宽的 `tabwriter`，在中文与 NerdFont 图标下容易错位且不截断超长行。
2. **缺少重要度置顶**：默认严格按路径顺序展示，冲突、脏改动和领先提交常埋在几十个干净仓中间。
3. **缺少语义配色与状态引导**：纯黑白输出扫读效率低；全干净时输出干瘪；`status` 几十行干净仓容易把有改动的仓顶出屏；底部缺少常用入口提示。
4. **TUI 交互效率偏低**：主菜单仅靠 `j/k` 逐项移动；仓库浏览器（`Tab`/`b`）缺少表头、缺少「只看有改动仓」快捷键，也无法查看选中仓的实时文件与脚本。

---

## 核心改进方案

### 1. 统一宽字符表格渲染与表头
- `OverviewWithOptions` 弃用 `tabwriter`，改用 `lipgloss.Width` + `ansi.Truncate` 计算列宽并输出带表头、分隔线的对齐表格，按终端宽度优雅截断超长状态/文件列表。
- `repos menu` 主视图与仓库浏览器均补齐表头行。

### 2. 稳定重要度置顶排序（`--sort priority|path`）
- 定义 5 档重要度权重（同档位内按原始路径顺序稳定排序）：
  - **P0 阻断/危险**：冲突、`Operation != ""`（merge/rebase 等）、分支分叉（`Ahead > 0 && Behind > 0`）
  - **P1 本地待交付**：已暂存、未提交改动
  - **P2 同步待办**：领先未推、落后待拉、子模块快照变化
  - **P3 缺失与分支/配置异常**：未拉取检出（`missing`）、偏离目标分支、无 upstream、分离头
  - **P4 干净仓**
- 默认 `repos` 概览与 `repos status` 使用 `priority` 排序；`repos tree` 维持目录层级结构不变；提供 `--sort priority|path`（以及 TUI 内一致的排序）随时切换。

### 3. TTY 自适应语义配色、全干净确认与分区提示
- 仅在 TTY 且非 `--plain` / 非 `NO_COLOR` / 非 `ui.theme=mono` 时启用语义着色（红=冲突/缺失、黄=脏改/分叉/告警、青=暂存、蓝/紫=↑/↓、暗灰=干净/表头/分隔线）；非 TTY 或 `--plain` 保持零 ANSI 纯文本。
- 全干净态时在概览中展示清晰确认提示；底部附 1 行轻量命令引导（`repos menu` · `repos status` · `repos plan`）。
- `repos status` 在同时存在关注仓与干净仓且按 `priority` 排序时，插入轻量分区分隔提示（如 `── 以下 N 个仓库干净 ──`）。

### 4. TUI（`repos menu`）交互增强
- 主菜单支持数字键 `1-9` 直接选择并触发对应操作（带编号前缀）。
- 主视图与仓库浏览器支持语义配色与表头。
- 仓库浏览器新增 **`d` 键一键切换「仅看有改动/需关注仓」**，以及 **`Enter` 展开选中仓详情**（展示实时暂存/未暂存/未跟踪文件与可执行 `scripts` 列表）。

---

## 验收标准
1. 裸跑 `repos`、`repos status` 与 `repos menu` 均有清晰表头、宽字符对齐无错位，冲突/改动/领先仓默认排在顶部。
2. 非 TTY / `--plain` / `--json` 保持零 ANSI 污染，现有全部测试与新增测试全绿。
3. 顺带修复 `.github/workflows/release.yml` 中 `previous/` 导致 GoReleaser dirty worktree 报错的问题，并成功完成 `v0.4.1` 三渠道发版。
