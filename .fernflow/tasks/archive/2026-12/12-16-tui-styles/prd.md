# 03 可切换工作区界面

## Goal

使用 Bubble Tea、Bubbles 与 Lip Gloss 构建 dashboard、compact、plain，分区汇总，适配窄屏、无色终端和管道。

为 Agent 增加 --plain 和非交互 plan --json，复用菜单的安全判断和推荐排序。

## 验证
Go 测试和 vet 通过。伪终端下检查了 18 个仓库的分区与紧凑界面、只读纯文本和 JSON。单测覆盖窄屏、确认与取消、手动提交标题、Agent 提示词入口、配置了启动刷新时预览不移动跟踪引用，以及 plan 的跨语言和范围约束。

规范：无需新增。两份 README 已说明 Agent 预览、显式动作、样式和主题。
