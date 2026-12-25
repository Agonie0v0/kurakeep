# Claude / AI Agent 指引

请始终遵守仓库根目录 [`AGENTS.md`](AGENTS.md) 中的全部开发与发布约定，特别是：

1. 所有面向用户的 Git 提交信息（标题与 `- ` 列表正文）必须使用**简体中文**，准确描述每次更新内容。
2. GitHub Release 必须始终使用 `scripts/generate-release-notes.ps1` 生成简体中文更新日志，禁止改为 `--generate-notes` 或附加英文对比链接。
3. Web 更新页（`frontend/src/components/UpdateSettings.tsx`）仅直接展示最新版更新日志，不折叠详情。
