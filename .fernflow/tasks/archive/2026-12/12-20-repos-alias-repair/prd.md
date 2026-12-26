# 安装与自更新安全补齐 repos 短命令

ser6pro-wsl 独立二进制升级后缺 repos。仅管理标准文件名同目录的 Unix 相对链接或 Windows repos.cmd，不改 PATH、远端机器、Workstation 或包管理器文件。冲突保留并报告，不回滚成功的升级。

## 验收
- [x] 安装脚本、升级成功及已是最新版均能补缺，重复执行幂等。
- [x] 保留同名对象，check/dry-run 只读，JSON 可辨认结果。
- [x] Go 测试和安装脚本检查；记录跨平台验证边界。

## 验收记录
- TMPDIR=/private/tmp go test ./... 通过（macOS 默认临时路径有 /var 与 /private/var 差异）；补充包管理器和悬空链接场景后单独重跑更新及语言契约测试通过。
- sh 与 pwsh 安装片段临时目录验证：新建、重复、冲突均通过。Linux/Windows amd64 主程序交叉编译通过。未在 Windows 真机执行；现有 scan_perf_test.go 使用 syscall.Kill，Windows 测试包交叉编译受阻。
- 旧版本执行自更新仍运行旧逻辑，升级至含修复的版本后可再次执行 update。未发布、未修改主机。
- 规范：无需更新 — 产品行为已记录在双语 README，无通用工程规范变化。
