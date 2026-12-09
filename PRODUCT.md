# PRODUCT.md

- **register**: product
- **platform**: web（SPA，Go 单二进制内嵌 `web/dist`）

## 定位

KuraKeep 是**个人影音库云盘自动整理指挥台**：接管 CloudDrive2 / 115 云盘中的收件箱，自动识别、刮削（MetaTube）、重命名、归档到日区 / 国产目标库，并清理垃圾文件。用户是单人自托管（NAS / Docker），目标是"设好规则后放手，出问题时能一眼看懂并介入"。

## 七大板块契约

| 板块 | 职责 | 主要 API |
| --- | --- | --- |
| 概览 | 运行状态、累计入库、14 日趋势、最近记录、连通性 | `/api/dashboard` `/api/status` `/api/run` |
| 待整理 | 收件箱条目、人工确认队列（review） | `/api/inbox*` `/api/review*` |
| 影视媒体库 | 已入库记录的筛选（演员 / 数据源 / 字幕标记）、封面、导出 | `/api/history*` `/api/library/summary` `/api/cover/*` |
| 云盘浏览器 | 浏览 / 新建 / 重命名 / 删除云盘文件，标记垃圾 | `/api/explorer/*` |
| 刮削实验室 | 沙盒文件名测试、MetaTube 手动搜索与命名预览 | `/api/sandbox/test` `/api/metatube/*` |
| 日志与体检 | 运行日志、一键体检（存储 / MetaTube / FFmpeg / AI / 调度） | `/api/logs` `/api/runs` `/api/diagnostics/check` |
| 设置 | 云盘、路径、MetaTube、命名模板、引擎、词库、AI、封面、更新 | `/api/config` `/api/words` `/api/test/*` `/api/dirs` `/api/system/*` |

## 原则

- 所有现有 API 100% 向下兼容，新能力只增不改。
- 危险操作（删除 / 重命名）必须有明确确认与审计日志；根目录与已配置的收件箱 / 目标库受保护。
- 未配置时给出友好中文提示，不抛技术性错误。
