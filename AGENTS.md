# KuraKeep 仓库开发与发布规范

本文件定义了 KuraKeep 仓库的持久化开发与发布约定，所有开发者与 AI 代理在修改代码、提交或发布版本时都必须遵守。

## 1. 提交信息与更新日志规范（强制保持简体中文）

- **提交信息（Commit Message）必须使用简体中文**：
  - 标题可沿用 Conventional Commits 前缀（如 `feat:`、`fix:`、`perf:`、`refactor:`、`docs:`、`chore:`），但描述正文**必须使用简体中文**，清楚说明本次改动的用户可见内容。
  - 涉及多项改动时，请在提交正文（body）使用中文无序列表（`- ...`）逐条列出，每条独立说明具体新增、优化或修复内容。
  - 禁止提交面向用户的纯英文 commit message（CI 自动发版会直接提取 commit 记录作为 GitHub Release 更新日志）。
- **GitHub Release 更新日志强制中文**：
  - 所有正式发布必须通过 [`scripts/generate-release-notes.ps1`](scripts/generate-release-notes.ps1) 生成简体中文更新日志，按 `✨ 新增与优化` / `🐛 问题修复` / `🔧 其他变更` 分类展示每次更新的具体内容。
  - **严禁**在 [`.github/workflows/docker.yml`](.github/workflows/docker.yml) 中改回 `gh release create --generate-notes` 或在更新日志正文追加英文 `Full Changelog` / `/compare/` 链接。
- **Web 系统更新页面约定**：
  - [`frontend/src/components/UpdateSettings.tsx`](frontend/src/components/UpdateSettings.tsx) 必须直接渲染最新版本的简体中文更新日志正文。
  - 仅展示最近一次版本的更新日志，不要默认折叠版本详情，也不要用外链替代更新日志内容。

## 2. 构建与验证约定

- **Go 后端**：提交前需确保 `go vet ./...` 与相关 `go test` 通过（Windows 环境如配置了本地 Go 工具链，可使用 `GOTOOLCHAIN=local`）。
- **前端与嵌入式静态资源**：修改 `frontend/` 后需运行 `npx tsc --noEmit` 与 `npm run build` 验证构建产物同步至 `web/dist`。
- **发布脚本回归测试**：修改发布流程或更新日志脚本后需运行 `pwsh -NoLogo -NoProfile -File ./scripts/test-generate-release-notes.ps1` 与 `./scripts/test-bump-version.ps1`。
