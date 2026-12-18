# PRODUCT.md

- **register**: product
- **platform**: web（SPA，Go 单二进制通过 `//go:embed` 内嵌 `web/dist`）
- **version**: 见 `VERSION`

## 定位

KuraKeep（蔵库）用于整理和管理自托管影音库，支持 CloudDrive2、115 网盘和本地存储。用户可预览文件去向，配置分类、刮削和命名规则，在「待确认」中处理匹配冲突。

## 导航契约

桌面侧栏按工作台、刮削与整理、媒体管理、规则与系统分组。移动端底栏提供概览、整理、媒体库、刮削和更多入口。可用 `?tab=` 指定页签，例如 `#/organize?tab=article`。

| 一级板块 | Hash 路由 | 二级页签（`?tab=`） | 核心职责与主要 API |
| --- | --- | --- | --- |
| 概览 | `#/overview` | — | 查看整理状态、入库趋势、待确认项和离线任务，预览或启动整理 (`/api/panel` `/api/run` `/api/offline/tasks`) |
| 刮削中心 | `#/scraper` | `sources` 数据源与优先级（默认）<br>`search` 番号直搜<br>`translate` 翻译与映射<br>`media` 输出与水印<br>`openapi` 对外 API | 测试数据源、查找影片、配置翻译、媒体文件输出、原生 STRM 与 302 播放、管理 API 密钥与 STRM Webhook (`/api/scraper/*` `/api/translator/test` `/api/strm/preview` `/api/strm/test-play` `/api/strm/rotate-secret` `/api/open-api/keys` `/api/integrations/strm/webhook`) |
| 整理中心 | `#/organize` | `run` 自动执行（默认）<br>`inbox` 手动整理<br>`routes` 分类路由<br>`schedule` 定时计划<br>`article` Article 联动<br>`runs` 运行记录 | 设置收件箱和存放目录，配置 Article 映射和定时任务，预览整理、入库及撤销批次 (`/api/run*` `/api/inbox*` `/api/config` `/api/runs*`) |
| 待确认 | `#/review` | — | 待确认队列核验、`manual_title`/番号改名重跑、批准入库、忽略与来源拉黑 (`/api/review*`) |
| 离线下载 | `#/offline` | — | 提交下载任务、查看本地记录和同步云端状态 (`/api/offline/tasks*`) |
| 媒体库 | `#/library` | `posters` 海报墙（默认）<br>`roots` 索引目录<br>`emby` Emby 媒体库<br>`history` 入库记录 | 扫描目录、筛选影片、编辑资料和字幕、查看入库记录 (`/api/media/roots*` `/api/media/items*` `/api/history*`) |
| 演员管理 | `#/actors` | — | 编辑演员资料、管理别名、合并重复档案、同步 Emby (`/api/actors*`) |
| 补齐与洗版 | `#/maintenance` | `backfill` 缺失补齐（默认）<br>`replacement` 智能洗版<br>`cleanup` 重复与死链<br>`rewash` 二次洗版<br>`strm` STRM 同步<br>`emby` Emby 同步 | 补齐缺失资源、替换影片版本、查重、巡检死链、批量重命名、原生 STRM 增量同步与 Emby 验收 (`/api/media/backfill/*` `/api/replacement/*` `/api/duplicates*` `/api/deadlinks*` `/api/library/rewash/*` `/api/strm/*` `/api/emby/*`) |
| 云盘浏览 | `#/explorer` | — | 浏览、新建、重命名、删除云盘目录与文件，标记垃圾文件，发送至待确认 (`/api/explorer/*` `/api/inbox/prepare`) |
| 规则与测试 | `#/rules` | `sandbox` 编号测试（默认）<br>`words` 识别词与命名<br>`learning` 别名学习<br>`blacklist` 黑名单<br>`replay` 队列回放 | 测试文件名解析、编辑模板和词表、处理学习建议、维护别名和来源黑名单、回放历史结果 (`/api/sandbox/*` `/api/words*` `/api/learn/*` `/api/aliases*`) |
| 运维与日志 | `#/ops` | `logs` 实时日志（默认）<br>`runs` 运行记录<br>`health` 系统体检<br>`backup` 备份与恢复 | 查看日志、撤销批次、检查服务连接、管理数据库备份和配置导入导出 (`/api/logs` `/api/runs*` `/api/diagnostics/check` `/api/system/backups*` `/api/config/export` `/api/config/import`) |
| 系统设置 | `#/settings` | `storage` 云盘与分类（默认）<br>`notify` 通知与 Emby<br>`appearance` 主题与外观<br>`system` 账号与版本 | 配置存储、115 多端扫码登录、通知和 Emby，调整主题、修改密码和更新应用 (`/api/config` `/api/storage/115/qr/*` `/api/test/*` `/api/dirs` `/api/system/*`) |

## 概览数据加载

`GET /api/panel` 从同一份 SQLite 快照读取统计、配置和最近 10 条正式入库记录。离线任务单独读取本地缓存。服务连接状态来自 `/api/diagnostics`，点击「检查连接」会请求 `/api/diagnostics/check`。

## 安全与风控默认策略（v1.1.0）

- **默认配置**：除 `words.normalize_simplified`（纯 Go 繁转简）默认为 `true`、`engine.dry_run` 默认为 `true`、`engine.blocked_source_policy` 默认为 `"review"` 外，其余所有高风险写能力与外部联动（`duplicate_intercept`、`cross_run_backoff`、`cover.generate_nfo`、`cover.anti_fake_enabled`、`strm.enabled`、`backup.enabled`、`notify.enabled`、`notify.telegram_polling_enabled`、`emby.enabled`、`deadlink.enabled`、`ai.enabled`、`engine.scheduler_enabled`）在默认配置中均保持 **关闭 (`false`)**，需用户按需显式开启。
- **离线任务本地优先低风控**：`GET /api/offline/tasks` 默认仅读取本地 SQLite 缓存快照与本系统提交记录（0 云盘 RPC），`POST / DELETE / Retry` 成功后立即同步更新本地缓存；页面无后台定时轮询，仅用户主动点击「同步云端」时通过 `?sync=1&force=1` 按云账号去重拉取第 1 页最新任务。
- **并发与数据一致**：数据库恢复、全量配置导入与任务执行受 `WithMaintenanceLock` 互斥保护；恢复与全量导入前强制自动留存 `pre-restore` / `pre-import` 保底备份，恢复后热重载会话密钥（`AuthManager.ReloadSecret`）与引擎配置。
- **有限回滚边界**：运行回滚（`POST /api/runs/{id}/rollback`）需显式传入 `confirm: true`，仅逆序还原 `run_actions` 中保留并移动的文件与目录，**绝不**尝试从云盘回收站恢复已删除的冗余文件。

## 原则

- 旧版 Hash 路由应解析到对应页面与页签。例如，`#/article` 打开 `#/organize?tab=article` 对应的联动设置。
- 危险操作（删除、查重删冗、存量回洗、运行回滚、数据库恢复、含凭据导出、全量配置导入）必须有明确二次确认、边界校验与审计记录；根目录与已配置收件箱/目标库受嵌套保护。
- 面向用户的提示与错误信息使用友好简体中文，并严禁在日志、API 脱敏视图或错误文本中泄漏任何凭据密钥。
