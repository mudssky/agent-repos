# 轻量多仓 Git Hook 管理（`repos hooks`）

## 背景与痛点

在多仓 + `git worktree` + 多语言（Go / Python / Rust / TS）开发环境中，传统 `husky + lint-staged` 存在明显痛点：
1. 纯 Go / Python / Rust 仓库被迫引入 Node、`package.json` 和 `node_modules`。
2. 每次新建 `git worktree` 默认没有 `node_modules`，hook 直接失效，必须重跑 `pnpm install`。
3. 新克隆多个子仓后，容易忘记逐个启用各自仓库的 `.githooks/`。

`agent-repos`（`repos`）本身是零依赖 Go 单二进制且定位为多仓 Git 控制面，天然适合提供轻量、克制、worktree 友好的 Git Hook 管理能力。

---

## 设计范围（两层克制支持）

### 1. L1：自动激活仓内 `.githooks/`（零配置）
- `repos hooks install [selectors...]`：
  - 扫描选中仓库，若仓库根目录存在 `.githooks/` 且未配置 `core.hooksPath`，自动设置 `git config core.hooksPath .githooks`（存入共享 `.git/config`，后续新建的所有 `git worktree` 自动零安装继承）。
  - **尊重既有方案**：若仓库已存在 `.husky/`、`lefthook.yml` 或用户自定义 `core.hooksPath`，默认跳过并提示（除非显式 `--force`）。
- `repos hooks status [selectors...]`：查看各仓 hook 启用状态（`githooks` / `agent-repos` / `husky` / `lefthook` / `none`），支持 `--json`。
- `repos doctor`：当受管仓存在 `.githooks/` 或声明了 `hooks:` 但尚未激活时给出 `warn` 提示。

### 2. L2：清单声明式 `hooks:`（替代 `lint-staged` 80% 场景）
允许在 `agent-repos.yaml` 或 `.agent-repos.yaml` 中声明轻量钩子（复用 `scripts:` 的参数数组/超时风格）：

```yaml
hooks:
  pre-commit:
    - name: secrets
      cmd: ["betterleaks", "git", "--pre-commit", "--staged", "--redact", "."]
    - name: go-fmt
      glob: "*.go"
      staged: true # 自动将匹配 glob 的暂存文件路径追加为参数；无匹配文件时跳过
      cmd: ["golangci-lint", "fmt", "--diff"]
  pre-push:
    - name: go-lint
      cmd: ["golangci-lint", "run", "--new-from-merge-base=origin/main", "./..."]
```

- `repos hooks install` 在 `.git/hooks/`（或 `.githooks/`）写入极薄 shim，调用 `agent-repos hooks run <stage>`。
- `repos hooks run <stage>` 跨 Linux/macOS/Windows 统一执行声明的步骤，缺依赖直接非零退出（绝不静默跳过），支持 `--dry-run` 预演。

---

## 明确不做（防膨胀红线）
- 不内置下载/管理 linter 二进制（遵循 `project-standards` 工具缺失即失败原则）。
- 不强行接管已有 `husky` / `lefthook` 仓库。
- 不把耗时测试（`go test` / `vitest` / E2E）放进默认 `pre-commit` 模板。

---

## 验证计划
- 集成测试覆盖：`.githooks/` 自动绑 `core.hooksPath`、新建 `git worktree` 自动触发 hook、`hooks:` 声明式 `glob` 过滤暂存文件与无匹配跳过、尊重已有 `.husky` 不覆盖、`doctor` 未激活告警。
