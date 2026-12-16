# Agent 无关的隔离视图工作区（`agent-repos view`）

## 背景与目标

在包含几十个仓库的父工作区（如 `dev-workspace`）中工作时，直接从父仓根目录启动编程 Agent 会带来两个问题：
1. **上下文噪音与误操作风险**：Agent 一次能看到全部 30+ 仓库，搜索范围过大，且可能误改无关仓库；
2. **敏感仓库暴露**：工作区中若存在隐私或密钥类仓库，普通编码会话不应看见或访问它们；同时 `agent-repos` 当前的 `resolveWorkspaceRoot` 逻辑在子仓内运行时会自动向上爬到最外层父仓，暴露全部兄弟仓库。

本任务目标是在**文件系统 / OS 层**提供 **100% Agent 无关**的隔离视图能力（无需针对 Claude Code、Codex、OpenCode、Zed 等不同 CLI 分别适配），按需从父仓挑出 2–N 个目标仓库组成干净的临时工作区。

---

## 核心能力设计

### 1. 隔离视图生命周期管理（`agent-repos view`）

支持复用现有路径、分组与筛选器语法创建/管理轻量视图工作区：

```sh
# 按选择器创建隔离视图（默认放父仓外部的独立目录，如 ~/.local/share/agent-repos/views/<name>）
agent-repos view create <name> apps/sitehub libs/ui-kit [--mode worktree|symlink] [--branch <branch>]

# 列出与查看视图
agent-repos view list [--json]
agent-repos view path <name>

# 在视图内启动任意命令或 Agent CLI（Agent 无关；Linux 下可选叠加 bwrap 硬隔离）
agent-repos view run <name> [--sandbox none|bwrap] -- <cmd> [args...]

# 清理视图（安全检查无未提交/未推送改动后移除 worktree 或软链，不删原仓）
agent-repos view rm <name> [--force]
```

### 2. 三种底层投影/隔离模式取舍

| 模式 | 机制 | 定位 |
| --- | --- | --- |
| **`worktree`（默认推荐）** | 对选中仓库执行 `git worktree add` 投影到独立视图目录，并在视图根目录生成仅含所选子仓的精简 `repos.yaml` | 全是真实目录，100% 兼容 `rg`/`fd` 与所有 Agent CLI，跨 Linux/macOS/Windows，天然支持多 Agent 并发隔离开发 |
| **`symlink`（可选轻量模式）** | 在视图目录创建指向原仓的符号链接 | 零拷贝、共享工作树与依赖，但需提示用户 `rg`/`fd` 默认跳过目录软链以及 `realpath` 会暴露父路径 |
| **`--sandbox bwrap`（Linux 可选硬隔离外壳）** | 执行 `view run` 时通过 `bubblewrap` 将选中仓直接 `--bind` 到虚拟 `/workspace/<repo>`，不挂载父仓其余目录 | **内核级硬隔离** + 零拷贝 + 真实目录语义，即使 Agent 通过 `Bash` 执行命令也物理上看不到父仓其他仓库；100% Agent 无关 |

### 3. 控制面防向上穿透边界（`resolveWorkspaceRoot`）

- 现状问题：在父仓内的子仓或嵌套目录中执行 `agent-repos` 时，`resolveWorkspaceRoot` 会自动向上查找到最外层拥有该路径的父仓。
- 改造方案：
  1. 支持环境变量 `AGENT_REPOS_NO_UPWARD=1` 与 CLI 标志 `--no-parent`：锁死当前 Git 仓或视图目录为工作区根，不再向上穿透；
  2. 视图目录生成的清单或边界标记文件自动阻止 `agent-repos` 向上逃逸，确保视图内运行 `agent-repos status` / `plan` / `commit` 时**只看得见视图内的子集仓库**；
  3. `view run` 启动子进程时默认注入 `AGENT_REPOS_NO_UPWARD=1`。

---

## 待讨论设计细节

1. **视图目录默认存放位置**：放 `~/.local/share/agent-repos/views/<workspace-hash>/<name>`（跨父仓全局统一，彻底脱离父仓目录树），还是支持用户通过 `config` 自定义目录？
2. **视图内 `repos.yaml` 与相对路径保持**：在视图里保留原层级（如 `apps/sitehub`、`libs/ui-kit`）还是平铺为顶层（`sitehub`、`ui-kit`）？（保留原层级能最大程度保持脚本/文档里的相对路径一致。）
3. **`bwrap` 挂载策略**：在 `view run --sandbox bwrap` 中，如何安全最小化挂载宿主工具链、Git 凭据（SSH agent / `gh` config）与 Agent 自身配置（如 `~/.claude`、`~/.codex`），同时屏蔽父工作区其余路径？
4. **与 `lazy` / `profiles` 的配合**：是否支持在 `repos.yaml` 预定义命名 `views` / `profiles`（如 `views: { sitehub-ui: [apps/sitehub, libs/ui-kit] }`），直接 `agent-repos view create sitehub-ui` 复用？

## 验收标准

- 支持通过 `agent-repos view create/list/path/rm` 在父仓外部生成并清理多仓子集隔离视图（至少落地 `worktree` 与 `symlink` 模式）；
- 视图目录内运行 `agent-repos` 与任意外部 CLI（无需特定 Agent 适配）仅能发现视图内选中的仓库；
- 支持 `AGENT_REPOS_NO_UPWARD=1` / `--no-parent` 阻止向上穿透父仓；
- Linux 环境下（检测到 `bwrap` 时）支持 `view run --sandbox bwrap -- <cmd>` 进行内核级只见所选仓的硬隔离运行，并具备完整单测与安全校验。
