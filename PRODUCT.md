# PRODUCT.md

- **register**: product
- **platform**: web（SPA，Go 单二进制通过 `//go:embed` 内嵌 `web/dist`）
- **version**: v1.0.0

## 定位

KuraKeep（蔵库）是**个人影音库云盘自动整理与资产治理指挥台**：接管 CloudDrive2 / 115 云盘收件箱，零上传完成日区番号刮削（MetaTube）与国产资源洗名（纯 Go 繁转简 + 三词表 + 别名 + 可选 AI），输出封面与极简 `movie.nfo`，并提供重复查重、存量回洗、死链巡检、Emby 验收、有限回滚、TG 交互审批及 SQLite 一致性备份迁移。目标用户为单人自托管（NAS / Docker），原则是「默认保守护航，设好规则后放手，异常时能一眼看懂并介入」。

## v1.0.0 导航契约（4 组 · 9 模块 · 23 子项）

| 分组 | 一级模块 | 二级子项 / 路由 | 核心职责与主要 API |
| --- | --- | --- | --- |
| 日常入库 | 概览总台 | `overview` | 运行状态、治理/学习快捷 KPI、14 日趋势、最近记录、全链路入口 (`/api/dashboard` `/api/status` `/api/run`) |
| 日常入库 | 入库工作台 | `inbox-browse` 收件箱浏览<br>`inbox-queue` 待确认队列<br>`inbox-blacklist` 来源黑名单 | 浏览收件箱、待确认列表、国产 `manual_title` 改名重跑、忽略并拉黑来源、黑名单管理 (`/api/inbox*` `/api/review*`) |
| 日常入库 | 影视媒体库 | `library` | 按日区/国产、演员、数据源、后缀、画质(`4K`/`1080p`/`720p`/`SD`)、死链/Emby/可疑状态筛选、封面与 `quality_json` 详情、CSV/JSON 导出 (`/api/history*` `/api/library/summary` `/api/cover/*`) |
| 资产治理 | 媒体库治理 | `gov-duplicates` 重复检测<br>`gov-rewash` 存量库回洗<br>`gov-deadlinks` 死链巡检<br>`gov-emby` Emby 入库验收 | 指纹查重(`keep_selected`/`keep_all`)、国产存量回洗预览/执行与本地 STRM 目录同步重命名、游标式死链扫描与清理、Emby 定点刷新与验收 (`/api/duplicates*` `/api/library/rewash/*` `/api/deadlinks*` `/api/emby/*`) |
| 资产治理 | 云盘浏览器 | `explorer` | 浏览、新建、重命名、删除云盘目录与文件，标记垃圾文件 (`/api/explorer/*`) |
| 智能与规则 | 清洗与学习 | `rules-words` 模板与三词表<br>`rules-replay` 规则回放验证<br>`rules-learn` 修正学习建议<br>`rules-aliases` 别名映射库 | 命名模板与词表编辑（含繁转简开关）、100/500 条历史草稿回放 diff、人工改名学习候选采纳/拒绝、标题别名维护 (`/api/words*` `/api/sandbox/replay` `/api/learn/*` `/api/aliases*`) |
| 智能与规则 | 刮削实验室 | `lab-search` MetaTube 搜索<br>`lab-sandbox` 文件名沙盒 | MetaTube 番号/关键词直搜与详情预览、多行文件名分流洗名沙盒 (`/api/metatube/*` `/api/sandbox/test`) |
| 运维与系统 | 运行与运维 | `ops-runs` 运行记录与回滚<br>`ops-logs` 实时日志流<br>`ops-health` 系统体检<br>`ops-backup` 备份与配置迁移 | 批次审计与 `run_actions` 有限回滚（不恢复回收站）、SSE 实时日志、全链路体检（含通知/Emby）、SQLite `VACUUM INTO` 快照备份恢复、JSON 配置导出/导入 (`/api/runs*` `/api/logs` `/api/diagnostics/check` `/api/system/backups*` `/api/config/export` `/api/config/import`) |
| 运维与系统 | 系统设置 | `set-storage` 存储与刮削源<br>`set-engine` 风控与退避<br>`set-media` 封面 · NFO · 防假片<br>`set-notify` 推送与 TG 交互<br>`set-emby` Emby 联动<br>`set-system` 安全 · 外观 · 更新 | CD2/115 凭据与目录路由、限流/黑名单策略/查重拦截/跨轮次退避/定时死链、封面/NFO/3 帧防假片/AI、TG(含长轮询)/Bark/Webhook、Emby 映射与延迟、改密/主题/Docker 自更新 (`/api/config` `/api/test/*` `/api/dirs` `/api/system/*`) |

## 安全与风控默认策略（v1.0.0）

- **默认保守护航**：除 `words.normalize_simplified`（纯 Go 繁转简）默认为 `true`、`engine.dry_run` 默认为 `true`、`engine.blocked_source_policy` 默认为 `"review"` 外，其余所有高风险写能力与外部联动（`duplicate_intercept`、`cross_run_backoff`、`cover.generate_nfo`、`cover.anti_fake_enabled`、`backup.enabled`、`notify.enabled`、`notify.telegram_polling_enabled`、`emby.enabled`、`deadlink.enabled`、`ai.enabled`、`engine.scheduler_enabled`）在默认配置中均保持 **关闭 (`false`)**，需用户按需显式开启。
- **并发与数据一致**：数据库恢复、全量配置导入与任务执行受 `WithMaintenanceLock` 互斥保护；恢复与全量导入前强制自动留存 `pre-restore` / `pre-import` 保底备份，恢复后热重载会话密钥（`AuthManager.ReloadSecret`）与引擎配置。
- **有限回滚边界**：运行回滚（`POST /api/runs/{id}/rollback`）需显式传入 `confirm: true`，仅逆序还原 `run_actions` 中保留并移动的文件与目录，**绝不**尝试从云盘回收站恢复已删除的冗余文件。

## 原则

- 所有现有 API 与旧版 Hash 路由（如 `#/history`、`#/sandbox`、`#/rules`、`#/logs`、`#/workbench`）保持 100% 向下兼容，新能力只增不改。
- 危险操作（删除、查重删冗、存量回洗、运行回滚、数据库恢复、含凭据导出、全量配置导入）必须有明确二次确认、边界校验与审计记录；根目录与已配置收件箱/目标库受嵌套保护。
- 面向用户的提示与错误信息使用友好简体中文，并严禁在日志、API 脱敏视图或错误文本中泄漏任何凭据密钥。
