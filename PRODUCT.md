# PRODUCT.md

- **register**: product
- **platform**: web（SPA，Go 单二进制通过 `//go:embed` 内嵌 `web/dist`）
- **version**: v1.1.0

## 定位

KuraKeep（蔵库）是**个人影音库云盘自动整理与资产治理指挥台**：接管 CloudDrive2 / 115 云盘收件箱，零上传完成日区番号刮削（MetaTube）与国产资源洗名（纯 Go 繁转简 + 三词表 + 别名 + 可选 AI），输出封面与极简 `movie.nfo`，并提供重复查重、存量回洗、死链巡检、Emby 验收、有限回滚、TG 交互审批及 SQLite 一致性备份迁移。目标用户为单人自托管（NAS / Docker），原则是「默认保守护航，设好规则后放手，异常时能一眼看懂并介入」。

## 导航契约（5 大一级分组 · 14 个板块）

桌面侧栏分为概览、资源整理、媒体管理、工具与规则、系统管理。移动端底栏提供概览、自动整理、手动整理、媒体库和更多入口。桌面「工作台」与移动「概览」共用 `#/overview`。

| 一级板块 | Hash 路由 | 二级页签（`?tab=`） | 核心职责与主要 API |
| --- | --- | --- | --- |
| 工作台 | `#/overview` | — | 查看引擎状态、入库量、媒体容量、待确认和离线任务。支持近 7 天或 14 天趋势、最近入库预览与 6 个可编辑快捷操作 (`/api/panel` `/api/panel/connections` `/api/run` `/api/offline/tasks`) |
| 自动整理 | `#/auto-organize` | `run` 执行与监控（默认）<br>`routes` 路由与分类<br>`schedule` 调度与风控<br>`runs` 批次与回滚 | 全自动流水线执行与进度监控、媒体分类与路由规则编排、定时调度与退避风控策略、运行批次审计与有限回滚 (`/api/run*` `/api/config` `/api/runs*`) |
| 手动整理 | `#/inbox` | `browse` 收件箱整理（默认）<br>`manual` 指定目录整理 | 收件箱选片浏览与按需「在线刮削」开关控制；**指定目录整理**支持任意云盘目录浏览、强制分类覆写（`force_route`）、预览与正式入库 (`/api/inbox*` `/api/explorer/*`) |
| 待确认 | `#/review` | — | 待确认队列核验、`manual_title`/番号改名重跑、批准入库、忽略与来源拉黑 (`/api/review*`) |
| 离线任务 | `#/offline` | — | **本地优先低风控策略**：打开页面默认仅读本地持久化缓存与本地提交任务列表（0 远程 RPC），移除后台 30s 自动轮询；仅点击「同步云端」时按云账号去重单页拉取最新云端任务 (`/api/offline/tasks*`) |
| 媒体库 | `#/library` | — | 按分类、演员、数据源、后缀、画质(`4K`/`1080p`/`720p`/`SD`)、死链/Emby/可疑状态筛选、封面与 `quality_json` 详情、CSV/JSON 导出 (`/api/history*` `/api/library/summary` `/api/cover/*`) |
| 库治理 | `#/governance` | `duplicates` 重复检测（默认）<br>`rewash` 批量重命名<br>`deadlinks` 死链巡检<br>`emby` Emby 入库验收 | 指纹查重(`keep_selected`/`keep_all`)、存量回洗预览/执行与本地 STRM 目录同步重命名、游标式死链扫描与清理、Emby 定点刷新与验收 (`/api/duplicates*` `/api/library/rewash/*` `/api/deadlinks*` `/api/emby/*`) |
| 云盘浏览 | `#/explorer` | — | 浏览、新建、重命名、删除云盘目录与文件，标记垃圾文件，发送至待确认 (`/api/explorer/*` `/api/inbox/prepare`) |
| 测试沙盒 | `#/sandbox` | `sandbox` 文件名沙盒（默认）<br>`search` MetaTube 直搜<br>`replay` 规则回放 | 多行文件名分流洗名沙盒、MetaTube 番号/关键词直搜与详情预览、100/500 条历史草稿回放 diff (`/api/sandbox/*` `/api/metatube/*`) |
| 命名规则 | `#/naming` | `words` 模板与词表（默认）<br>`blacklist` 来源黑名单 | 命名模板与三词表编辑（含繁转简开关）、广告词/发布组来源黑名单维护 (`/api/words*` `/api/config`) |
| 学习与别名 | `#/learning` | `learn` 学习建议（默认）<br>`aliases` 别名映射 | 人工改名学习候选采纳/拒绝、标题别名正则映射维护 (`/api/learn/*` `/api/aliases*`) |
| 运行日志 | `#/logs` | `logs` 实时日志（默认）<br>`runs` 运行记录与回滚 | SSE 实时日志、批次审计与 `run_actions` 有限回滚（不恢复回收站） (`/api/logs` `/api/runs*`) |
| 体检与备份 | `#/health` | `health` 全链路体检（默认）<br>`backup` 备份与配置迁移 | 全链路体检（存储/刮削/FFmpeg/通知/Emby）、SQLite `VACUUM INTO` 快照备份恢复、JSON 配置导出/导入 (`/api/diagnostics/check` `/api/system/backups*` `/api/config/export` `/api/config/import`) |
| 系统设置 | `#/settings` | `storage` 存储与刮削（默认）<br>`appearance` 外观与主题<br>`engine` 风控与调度<br>`media` 封面与 NFO<br>`notify` 推送与 TG<br>`emby` Emby 联动<br>`system` 安全与更新 | CD2/115 凭据与目录路由、外观主题、限流/风控、封面/NFO/防假片/AI、TG(含长轮询)/Bark/Webhook、Emby 映射与延迟、账号改密/Docker 自更新 (`/api/config` `/api/test/*` `/api/dirs` `/api/system/*`) |

## 工作台数据加载

`GET /api/panel` 从同一份 SQLite 快照读取统计、配置和最近 10 条正式入库记录。离线任务单独读取本地缓存。已配置存储或启用 MetaTube 时，工作台在显示统计后再请求 `/api/panel/connections`。有待确认项时只取最新 3 条预览，打开媒体容量明细时再请求 `/api/library/summary`。原有 `/api/dashboard` 和 `/api/status` 仍可使用。

## 安全与风控默认策略（v1.1.0）

- **默认保守护航**：除 `words.normalize_simplified`（纯 Go 繁转简）默认为 `true`、`engine.dry_run` 默认为 `true`、`engine.blocked_source_policy` 默认为 `"review"` 外，其余所有高风险写能力与外部联动（`duplicate_intercept`、`cross_run_backoff`、`cover.generate_nfo`、`cover.anti_fake_enabled`、`backup.enabled`、`notify.enabled`、`notify.telegram_polling_enabled`、`emby.enabled`、`deadlink.enabled`、`ai.enabled`、`engine.scheduler_enabled`）在默认配置中均保持 **关闭 (`false`)**，需用户按需显式开启。
- **离线任务本地优先低风控**：`GET /api/offline/tasks` 默认仅读取本地 SQLite 缓存快照与本系统提交记录（0 云盘 RPC），`POST / DELETE / Retry` 成功后立即同步更新本地缓存；页面无后台定时轮询，仅用户主动点击「同步云端」时通过 `?sync=1&force=1` 按云账号去重拉取第 1 页最新任务。
- **并发与数据一致**：数据库恢复、全量配置导入与任务执行受 `WithMaintenanceLock` 互斥保护；恢复与全量导入前强制自动留存 `pre-restore` / `pre-import` 保底备份，恢复后热重载会话密钥（`AuthManager.ReloadSecret`）与引擎配置。
- **有限回滚边界**：运行回滚（`POST /api/runs/{id}/rollback`）需显式传入 `confirm: true`，仅逆序还原 `run_actions` 中保留并移动的文件与目录，**绝不**尝试从云盘回收站恢复已删除的冗余文件。

## 原则

- 所有现有 API 与旧版 Hash 路由（如 `#/auto`、`#/manual`、`#/manual-organize`、`#/history`、`#/sandbox`、`#/rules`、`#/logs`、`#/workbench`、`#/inbox-queue`、`#/gov-duplicates`、`#/rules-learn`、`#/ops-runs`、`#/set-storage` 等）保持 100% 向下兼容并自动重定向至对应板块与 `?tab=` 页签，新能力只增不改。
- 危险操作（删除、查重删冗、存量回洗、运行回滚、数据库恢复、含凭据导出、全量配置导入）必须有明确二次确认、边界校验与审计记录；根目录与已配置收件箱/目标库受嵌套保护。
- 面向用户的提示与错误信息使用友好简体中文，并严禁在日志、API 脱敏视图或错误文本中泄漏任何凭据密钥。
