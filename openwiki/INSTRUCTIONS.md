# OpenWiki 生成说明（agent-repos）

## 读者

在 `agent-repos` 仓库中改代码的编码 Agent（Claude Code、Codex 等），其次是 Go 开发者。目标是不用遍历全部源码，就能快速定位「某类改动该动哪个文件、核心调用链和保护约束在哪里、怎么跑对应验证」。

## 语言与格式

- 正文使用中文；代码标识符、文件路径、CLI 命令与 JSON 字段名保持原样。
- 页面之间使用相对 `.md` 链接互连，便于静态导出为图谱与 Markdown 分区。
- 不写入私网地址、本机绝对路径、个人凭据或未核实的假设。

## 写什么

- 模块地图：单包 `package main` 内全部 17 个 `.go` 源文件与 11 个测试文件的职责分工。
- 核心调用链：CLI 入口与只读默认概览、双模式发现（`repos.yaml` + `.gitmodules`）与逐层受控并发、多选择器与 `--exact`/`--files`、结构化 `plan --json` 与状态指纹、先子后父 `sync`/`commit`/`push` 与逐仓回执、受控并发 `exec`、以及可选外部 Agent CLI 钩子与文本冲突安全处理。
- 配置与安全边界：`repos.yaml`（共享）与 `repos.local.yaml`（本机未跟踪）的隔离校验、Ambient `GIT_*` 环境变量清理、子模块指针保护与自更新校验。
- 测试与发布：临时真实 Git 仓库测试夹具、竞态与并发测试、跨平台发布脚本与 CI 流程。

## 不写什么

- 不复述用户向教程或完整安装说明（见仓库根 `README.md` / `README.zh-CN.md`）。
- 不记录开发任务历史或过程笔记（`.fernflow/`、`.agents/`、`.claude/` 不纳入代码知识范围）。
