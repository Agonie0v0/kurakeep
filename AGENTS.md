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

## 3. 前端间距系统与移动端原生适配规范

- **4px 基准与语义间距档位（由外向内逐级减小）**：
  - 所有页面区块、卡片、表单与组件间距必须以 `4px` 为基准（`4 / 8 / 12 / 16 / 20 / 24 / 32px`），优先使用 [`frontend/src/styles/tokens.css`](frontend/src/styles/tokens.css) 中的语义令牌：`--space-page-gap`（`20px`，移动/紧凑 `16px`）≥ `--space-card-pad`（`20px`/`16px`）≥ `--space-grid-gap` / `--space-group-gap` / `--space-subcard-pad`（`16px`/`12px`）> `--space-item-gap`（`8px`）> `--space-inline-gap`（`4px`）。
  - 同级同类卡片保持统一内边距，严禁外层页面间距小于内部卡片内边距的“外紧内松”。
- **亲密性原则与可见边缘留白核算**：
  - 先按内容关联分组，再分配间距（组内 `4~8px`，组间 `16~20px`），拉开视觉归属层次而非堆砌冗余边框。
  - 始终按**可见边缘**核对各方向总留白：嵌套容器（如 `.panel` / `.kk-section-body` 内嵌子卡或表单栅格）禁止叠加双重 padding；所有底部浮动栏（`.kk-dirty-bar`、`.selection-bar`、桌面 Toast）统一锚定 `--dock-clearance`，确保与底部 Dock 之间保有 `16px` 呼吸间隙。
- **移动端原生体验约束**：
  - **禁止裸写 `:hover`**：全部悬停态（缩放、阴影、背景变化）必须包裹在 `@media (hover: hover) and (pointer: fine)` 中，并配套轻快 `:active` 按压反馈，杜绝触屏粘滞悬停。
  - **视口与安全区**：禁止使用旧 `vh`（统一 `dvh` / `svh`），禁止 `user-scalable=no` / `maximum-scale=1`；触控输入控件在 `@media (pointer: coarse)` 下保持 `>=16px` 防 iOS 缩放；固定顶栏、底部 Dock、抽屉与弹窗必须适配 `env(safe-area-inset-*)`。
  - **滚动与防误触**：根节点保持 `overscroll-behavior: none`，所有内滚面板/抽屉/弹窗/滚表必须设 `overscroll-behavior: contain`；交互控件统一 `touch-action: manipulation`、`user-select: none` 与 `-webkit-touch-callout: none`（正文与可复制路径/番号保持可选）。
  - **状态栏配色**：`<meta name="theme-color">` 必须同步当前主题顶部页面背景色（而非强调色），随明暗/预设切换实时更新。
