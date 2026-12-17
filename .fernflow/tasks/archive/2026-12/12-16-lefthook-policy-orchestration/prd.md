# 父仓 Hook 策略批量编排与 Lefthook 执行引擎集成

## 背景与目标

在多仓工作区（40~60+ 仓库）中，如果给每个子仓单独维护一份 `lefthook.yml`，一旦调整公共规则（如统一接入 `betterleaks`、调整 `golangci-lint` 或 `biome` 参数），会导致几十个子仓同时变脏并需要逐个提交。

同时，在 `agent-repos` 内部从零重造一个完整的 Git Hook 执行引擎（尤其是自动格式化后的 `stage_fixed` 部分暂存保护、`{push_files}` 计算、并行调度等）维护成本高且容易踩 Git 边界坑。

因此采用 **控制面 + 执行面解耦** 架构：
- **`agent-repos`（控制面）**：在父仓 `agent-repos.yaml` 中按 `all / tags / groups / paths` 批量声明策略，统一管理安装、巡检（`doctor`）与规则同步。
- **`lefthook`（执行面）**：复用其单二进制、原生 YAML、安全 `stage_fixed`、并行调度与多阶段文件过滤能力，通过 `LEFTHOOK_CONFIG` 环境变量加载父仓合成配置，做到**子仓工作区零污染**。

---

## 核心设计

### 1. 父仓策略声明（`agent-repos.yaml`）
支持在工作区根 `agent-repos.yaml` 定义 `hookPolicies`（按声明顺序合并）：
```yaml
hookPolicies:
  - name: base
    match:
      all: true
    lefthook: .hooks/base.lefthook.yml
  - name: go
    match:
      tags: [go]
    lefthook: .hooks/go.lefthook.yml
  - name: ts
    match:
      tags: [ts, web]
    lefthook: .hooks/ts.lefthook.yml
```
- 规则文件本身是 100% 原生 `lefthook` YAML 语法，不发明新 DSL。
- 支持 `match.all`、`match.tags`、`match.groups`、`match.paths`（glob）与 `exclude`。

### 2. 状态目录合成与 `LEFTHOOK_CONFIG` 执行
- 为每个命中的子仓在 `~/.local/state/agent-repos/hooks/<workspace-hash>/<repo-id>.lefthook.yml` 合成一份轻量配置，通过原生 `extends:` 顺序引用命中的父仓规则文件（若子仓自身存在 `lefthook.yml`，也自动叠加在最后以便子仓覆盖父仓）。
- `repos hooks install` 在子仓 `<git-common-dir>/hooks/<stage>` 写入极薄 shim（天然被所有 `git worktree` 共享、完全 untracked）：
  - shim 调用 `repos hooks run <stage> -- "$@"`（或直接设置 `LEFTHOOK_CONFIG` 调用 `lefthook run <stage> "$@"`）。
  - 保留对 `.githooks/`（零依赖简单仓）与 `.husky/` 的识别与尊重；对于纯子仓自有 `lefthook.yml`（无父仓策略命中时），支持直接委托 `lefthook install` 激活。

### 3. 开源/协作单仓导出（可选）
- 提供 `repos hooks export <repo>`：将某个仓最终生效的父仓策略渲染/物化为该子仓根目录的独立 `lefthook.yml`，方便对外开源仓在不依赖 `agent-repos` 时供外部贡献者直接使用。

### 4. 安全与降级
- 本机未安装 `lefthook` 时，`repos hooks install` / `doctor` 给出明确提示与安装指引（`brew install lefthook` 等），不静默吞错。
- 透传 Git hook 位置参数（如 `commit-msg` 的 `$1`），兼容 `LEFTHOOK=0` 紧急跳过环境变量。

---

## 验收标准
1. 父仓修改一条策略文件后，所有匹配子仓下次提交立即生效，且子仓 `git status` 无任何新增/修改文件。
2. 子仓新建 `git worktree` 后无需重新执行 install，hook 自动生效。
3. 支持 `stage_fixed: true` 自动格式化并安全回写暂存区（不把 `git add -p` 的未暂存改动误提交）。
4. `repos hooks status` 与 `repos doctor` 清晰展示每个仓的策略命中情况与激活状态。

## 补充验收（2026-12-17）

在临时父子仓中用本地构建的 `agent-repos hooks install sub` 安装策略，使用真实 Lefthook 2.3.3，配置 `no_auto_install: true`、`gofmt -w {staged_files}` 和 `stage_fixed: true`。同一个 Go 文件先暂存 `A=1`，再在另一处仅修改工作树为 `B = 2`。提交后 HEAD 为 `A = 1`、`B = 0`，工作树保留 `B = 2`，暂存区无剩余差异。该场景验证了格式化回写与部分暂存保护，不仅是模拟执行器的参数传递。
