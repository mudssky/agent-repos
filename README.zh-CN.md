# agent-repos 中文指南

[English](README.md)

在一个工作区管理多个独立 Git 仓库及子模块。根仓仍然可以单独开发和提交。只使用子模块的项目可直接运行，无需新增仓库清单。

## 快速开始

从 [GitHub Releases](https://github.com/mudssky/agent-repos/releases/latest) 下载对应系统和架构的文件并核对 `SHA256SUMS`。重命名为 `agent-repos`（Windows 下为 `agent-repos.exe`），放到 PATH。Linux 和 macOS 需要执行权限。也可以在源码目录运行 `go build .`。

```sh
agent-repos --lang zh-CN --help
agent-repos config set ui.language zh-CN
agent-repos -C /path/to/workspace status
agent-repos tree -v
agent-repos sync --help
```

`--lang` 优先于环境变量 `AGENT_REPOS_LANG`，其次是工作区设置 `ui.language`。可选 `zh-CN`、`en` 和 `auto`。自动模式依次检查 LC_ALL、LC_MESSAGES、LANG，中文区域使用中文，其他区域使用英文。底层 Git 报错保留原文，便于排错。切换界面语言不会重写已有提示词或提交规范。

## 检查与同步

菜单默认展示本地跟踪记录。↑ 表示领先，↓ 表示落后。方向键移动，回车确认。选择刷新后重新计算推荐。可用 `agent-repos config set sync.fetchOnStart true` 开启启动刷新，`--no-fetch` 单次跳过。

| 操作 | 命令 |
| --- | --- |
| 仅查看本地状态 | `agent-repos status` |
| 刷新远端跟踪引用，不移动工作区 | `agent-repos status --fetch` |
| 初始化受信任的工作区 | `agent-repos init` |
| 快进干净的同名跟踪分支 | `agent-repos sync` |
| 先初始化，再同步 | `agent-repos sync --init` |
| 按父仓索引恢复子模块 | `agent-repos sync --locked` |
| 导出 VS Code 多根工作区 | `agent-repos workspace > product.code-workspace` |

子模块未配置分支时默认固定版本，`update=none` 会跳过。“快照差异”表示子模块当前提交与父仓索引中的指针不同，日常开发可以保留这种差异。

## 仓库清单

每个仓库只声明自己的直接子仓。示例 `repos.yaml` 如下。

```yaml
version: 1
defaults: {remote: team, branch: main}
remotes: {team: https://github.com/example}
repos:
  apps/api: {repo: backend}
  apps/web: {}
groups:
  product: ["apps/*"]
```

键是相对检出路径，也可通过 `url` 指定完整地址。已由 `.gitmodules` 管理的路径无需重复声明。初始化会核对已有 clone 的 origin，并为独立子仓写入直接父仓的忽略规则。按目录或分组选取仓库，例如 `agent-repos status apps`、`agent-repos status @product`。

## 提交与 Agent

```sh
agent-repos config init
agent-repos config set model local/glm-5.3-flash
agent-repos config set commitPrompt "标题保留包名"
agent-repos config
agent-repos prompt
agent-repos auto apps/api
agent-repos commit -m "fix: 修复输入校验"
agent-repos commit --agent --sync-first --push
agent-repos push
```

`config init` 仅在第一次需要生成模板时使用。个人模型、命令与补充要求放在根目录 [repos.local.yaml](repos.local.example.yaml)，不要提交此文件。项目共享提示词写在 [repos.yaml](repos.yaml) 的 `agent` 下。可按需设置 `commitCommand` 和 `resolveCommand` 为 `pi`、`manual` 或命令参数数组。自定义程序必须可信。

`prompt` 只输出交接说明。`auto` 优先处理普通文本冲突，只暂存解决后的文件，留给人复核。没有冲突时，Agent 根据暂存差异生成提交说明。差异和冲突块会发送给所配置的模型服务，请先检查内容。它不会自动推送。

提交只包含暂存内容。仅在明确选择 `--snapshot` 时额外记录变化的子仓指针。`--push` 会推送所选仓库中已有和新增的领先提交，先子后父。跨仓操作无法保证原子性，失败后先用 `status -v` 复查。

## 更新

`agent-repos --version` 显示版本，`agent-repos update --check` 只检查更新。`agent-repos update` 下载并校验 GitHub 稳定版，在原命令旁保留 `.previous` 备份。使用包管理器安装时，通过原包管理器升级。
