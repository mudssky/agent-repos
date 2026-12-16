# 03 Shell 动态补全、高频短别名与 list 路径输出

## Goal

打磨人类终端高频交互与管道脚本体验：启用 Cobra Shell 动态补全（补全仓库路径、`@group` 与 `repos.yaml` 脚本名）、增加高频短别名，并提供轻量一行一路径的 `list` 命令。

## Scope

1. **Shell 动态补全**
   - 启用 Cobra `completion` 子命令（`bash`/`zsh`/`fish`/`powershell`），移除 `DisableDefaultCmd = true` 并在语言包中补齐中英文描述。
   - 为接受仓库选择器的命令添加 `ValidArgsFunction`：只读扫描当前工作区，补全仓库路径、`@group`（以及 `!` 排除前缀）。
   - 为 `run` 命令的第一个参数补全 `repos.yaml` 中的脚本名（含 `-r` 时跨仓脚本名），后续参数补全仓库选择器。
2. **高频短别名**
   - `status` (`st`)、`plan` (`p`)、`exec` (`x`)、`run` (`r`)、`commit` (`ci`)、`list` (`ls`)。
3. **轻量路径列表命令 `agent-repos list [selectors/filters...]`**
   - 复用统一筛选器（多路径、`!` 排除、`--exact`、`--since`、`--dirty`/`--clean`/`--staged`/`--behind`/`--ahead`/`--branch`/`--kind`）。
   - 文本模式每行输出一个命中仓库的相对路径（无表头装饰，便于管道 `xargs` 与快速确认筛选命中）；支持 `--abs` 输出绝对路径与 `--json` 输出路径数组（`[]string`）。

## Acceptance Criteria

- [x] `agent-repos completion bash|zsh|fish` 可正常生成补全脚本，且 `__complete` 对 `status` 补全路径/`@group`、对 `run` 补全脚本名。
- [x] 短别名 `st`/`p`/`x`/`r`/`ci`/`ls` 正常工作且不破坏原命令。
- [x] `agent-repos list` 支持全套筛选条件，一行一路径输出，`--abs` 输出绝对路径，`--json` 输出字符串数组。

## Verification

- `go test -race ./...` 通过（38.4s），`go vet ./...` 通过。
- 新增测试 `completion_test.go`：`TestCompletionAliasesAndList`（覆盖 `completion bash`、`__complete status` 补全 `@group`/仓库路径与 `!` 排除项、`__complete run` 补全脚本名与说明、短别名 `st`/`ls`/`r`/`x`、`list` 一行一路径 / `--abs` / `--json`）。
- 规范：无需新增 — 语言包覆盖门禁测试已自动校验新增的 `list`/`completion` 命令与标志。
