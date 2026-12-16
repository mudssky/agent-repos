# 01 i18n 配置化分离（embed 语言包与完整性门禁）

## Goal

将散落在全部 `.go` 文件中的 `l.text(en, zh)` 内联文案与 `language.go` 中的手写映射表（`zhCommands`、`zhFlags`、`reason`、`diagnostic`）抽离至独立 YAML 语言文件并通过 `//go:embed` 嵌入二进制，彻底实现文案配置与业务逻辑分离，并加自动化单测防止漏翻或占位符错位。

## Scope

1. 新建 `locales/en.yaml` 与 `locales/zh-CN.yaml`，结构化组织 `commands`、`flags`、`reasons`、`diagnostics` 与 `messages` 键空间。
2. 在 `language.go` 使用 `//go:embed locales/*.yaml` 加载并缓存语言包，提供 `l.t(key)` / `l.tf(key, args...)` 查表与回退（缺失时回退英文），同步重构全部 9 个业务文件中的 `l.text(...)` 调用与中英文帮助渲染。
3. 在 `language_test.go` 新增自动化门禁测试：
   - 断言 `en.yaml` 与 `zh-CN.yaml` 的全部 key 集合完全一致且无空值；
   - 断言成对翻译中的 `fmt` 格式化动词序列完全匹配；
   - 反射遍历 `command()` 注册的全部 Cobra 子命令及本地/持久 flags，断言每个命令与 flag 在两个语言包中均有对应翻译，杜绝以后新增命令漏翻译。

## Acceptance Criteria

- [x] 业务源码中不再存在硬编码双语 `l.text(en, zh)`，全部文案收敛到 `locales/en.yaml` 和 `locales/zh-CN.yaml`。
- [x] 保持单二进制零外部文件依赖、零新增第三方包，中英文界面/帮助/诊断输出与既有测试行为兼容。
- [x] 完整性门禁测试覆盖 key 对齐、占位符匹配及全部 Cobra 命令/标志。

## Verification

- `go test -race ./...` 通过（40.8s），`go vet ./...` 通过。
- 新增门禁测试 `TestLocaleCompletenessAndCobraCoverage`（`language_test.go`）：校验 `locales/en.yaml` 与 `locales/zh-CN.yaml` 的 `commands`/`flags`/`reasons`/`messages` key 对齐与 `fmt` 占位符匹配、覆盖全部 Cobra 可见子命令与 flag，并静态扫描非测试 `.go` 文件断言零 `.text(` 残留且全部 `l.t`/`l.tf` key 存在。
- 规范：无需新增 — 语言包目录与门禁测试本身即强制约束后续改动。
