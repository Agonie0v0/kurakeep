# KuraKeep（蔵库）— 115 / CloudDrive2 智能云端影视洗名与刮削入库工具

**KuraKeep（蔵库，前身为 Rinse）** 是一款面向 **115 网盘 / CloudDrive2 (CD2)** 的零上传云端自动整理工具：基于 **Go + React + SQLite** 构建，配合 **MetaTube Sidecar** 实现 **国产资源智能洗名** 与 **日区番号精准刮削**，单二进制低内存运行，开箱提供现代化 Web 治理面板。

仓库地址：https://github.com/Agonie0v0/kurakeep

---

## 核心定位

- **双存储后端**：原生支持 **CloudDrive2 gRPC（推荐）** 与 **115 Cookie 直连**（基于 `elevengo`），全程仅操作网盘元数据（重命名 / 移动 / 回收站），**不下载、不上传视频文件**。
- **国产极简洗名与序号批量命名**：内置三词表清洗流水线（网址前缀、广告词、括号引流、技术参数与日期信息），支持提取文件夹关键词并批量重命名 `01/02/P3/第1集` 等纯序号子文件；可选接入 OpenAI 兼容 **AI 顾问** 辅助选片与润色。
- **国产资源自动封面**：自动复用资源包内非广告合规图片（过滤二维码/横幅），无可用图时通过内置 `ffmpeg` 对视频直链/CD2 远程多帧抽帧评分择优（仅耗数 MB 流量），输出 `2:3` `poster.jpg` 与 `16:9` `fanart.jpg`，同时支持写入本地 STRM 目录或上传回 115/CD2 网盘，并可在面板预览、指定秒数重抽或本地/URL 替换。
- **Web 面板在线更新**：直接检查 GitHub 最新版本与提交日志；挂载 `/var/run/docker.sock` 后可从面板实时查看拉取进度并通过自举临时容器平滑替换升级（失败自动回滚）。
- **日区番号解析 + MetaTube Sidecar 刮削**：内置多模式番号正则引擎与多数据源刮削（FANZA / JAVBUS / JAVDB / MGS / FC2 / HEYZO / 1Pondo / Caribbeancom 等），自动翻译标题并按模板归档。
- **轻量高性能单容器**：后端采用 Go 1.24 + 纯 Go SQLite（`modernc.org/sqlite`，`CGO_ENABLED=0`），通过 `//go:embed` 将 React 19 + Tailwind CSS v4 前端直接内嵌进单个可执行文件，Docker 镜像基于 `alpine:3.21` 并内置 `ffmpeg`。

---

## 架构与处理流程

```mermaid
flowchart LR
    Inbox["收件箱 (mixed_inbox / jav_inbox / cn_inbox)"] --> Filter["静置期检查 & 体积阈值筛选"]
    Filter --> Route{"自动分流与番号识别"}

    Route -->|"识别为日区番号 (或 jav_inbox)"| MetaTube["MetaTube Sidecar (http://metatube:8080)"]
    MetaTube -->|"刮削成功"| JavOrg["按模板重命名 & 分片/字幕配对"]
    JavOrg --> JavLib["归档至日区库 (jav_library)"]
    MetaTube -->|"低置信度 / 刮削失败"| Review["待确认工作台 (review_queue)"]

    Route -->|"识别为国产资源 (或 cn_inbox)"| Cleaner["三词表洗名 + 日期前置 (+ 可选 AI 顾问)"]
    Cleaner --> CnLib["一资源一文件夹归档至国产库 (cn_library)"]

    JavOrg --> Junk["垃圾文件移入 115 回收站 (受 Pacer 限速保护)"]
    Cleaner --> Junk

    Review -->|"人工修改番号 / 重刮 / 批准"| JavLib
    JavLib --> MediaServer["CMS / Emby (共用 MetaTube 容器)"]
    CnLib --> MediaServer
```

### 核心特性

1. **混合目录自动分流（三路由模式）**
   - 支持配置统一收件箱 `mixed_inbox`，自动识别日区番号与国产资源并分别投入 `jav_library` 与 `cn_library`。
   - **嵌套目录安全保护**：自动跳过系统设置中已配置的收件箱与媒体库保留目录，防止将 `jav_inbox` 设为 `mixed_inbox` 子目录时被误扫描并误删同级文件。
   - 同时支持独立 `jav_inbox` 与 `cn_inbox` 精准路由，满足单库或双库并行场景。
2. **多 CD 分片与外挂字幕保护**
   - 自动提取 `CD1/CD2`、`Part1/Part2`、`Disc1/Disc2` 与 `-A/-B/-C` 分片标记；通过目录多文件上下文消歧，避免将单独的 `-C`（中文字幕标记）误判为分片 3。
   - 保护 `.srt` / `.ass` / `.ssa` / `.vtt` / `.sub` / `.idx` 外挂字幕，按主视频与语言后缀（`.zh` / `.chs` / `.cht` 等）配对重命名。
3. **预演与待确认工作台（Review Workbench）**
   - 支持扫描预览并将低置信度或刮削失败条目送入待确认队列。
   - 支持在网页端直接修改番号、切换日区/国产分类、触发重新刮削、下拉切换不同 Provider 候选结果，以及单条/批量批准入库。
4. **风控优先的限速机制（Pacer）**
   - 默认开启 `dry_run`（干跑预览模式），确认无误后再切换正式运行。
   - 仅扫描配置指定的收件箱目录；遵守下载静置期（默认 `10` 分钟内有修改跳过）；每次写操作随机停顿 `3~8` 秒；单轮严格限制 `max_ops_per_run=60` 与 `max_items_per_run=20`；接口异常立即触发急停（`StopRunError`）；所有删除均进入 115 回收站。
5. **全功能 Web 控制台**
   - 独立登录页、总览仪表盘（14 天入库统计柱图）、待确认工作台、SSE 实时任务与日志终端、规则与刮削沙盒、入库历史审计（支持 CSV/JSON 导出）、模板与三词表编辑器、系统设置与远程目录可视化选择器。

---

## Docker Compose 一键部署

### 1. 拉取仓库并准备配置

```bash
git clone https://github.com/Agonie0v0/kurakeep.git
cd kurakeep
```

查看根目录 [docker-compose.yml](docker-compose.yml)，**强烈建议先修改 `KURAKEEP_PASSWORD`**（默认密码为 `kurakeep`）：

```yaml
services:
  kurakeep:
    image: ghcr.io/agonie0v0/kurakeep:latest
    # 本地从源码构建可改为：build: .
    container_name: kurakeep
    restart: unless-stopped
    depends_on:
      - metatube
    environment:
      - KURAKEEP_DATA_DIR=/data
      # 桥接模式下保持容器内默认 8080，只需修改下方 ports 左侧宿主机端口；仅 host 网络模式才需设置此项
      # - KURAKEEP_PORT=8080
      - KURAKEEP_PASSWORD=请改成你的强密码
      - TZ=Asia/Shanghai
    ports:
      - "18218:8080"
    volumes:
      - ./data:/data
      # 可选：挂载 docker.sock 以启用 Web 面板一键拉取镜像更新
      # - /var/run/docker.sock:/var/run/docker.sock
      # 可选：挂载本地国产 STRM 目录以零网盘写操作输出 poster.jpg / fanart.jpg
      # - ./strm_cn:/strm_cn

  metatube:
    image: ghcr.io/metatube-community/metatube-server:latest
    container_name: metatube
    restart: unless-stopped
    command:
      - "-dsn"
      - "/config/metatube.db"
    environment:
      - GIN_MODE=release
      - TZ=Asia/Shanghai
      - REQUEST_TIMEOUT=15s
      # - HTTP_PROXY=http://192.168.1.10:7890
      # - HTTPS_PROXY=http://192.168.1.10:7890
      # - NO_PROXY=localhost,127.0.0.1,kurakeep,metatube
    volumes:
      - ./metatube:/config
    ports:
      - "18219:8080"
```

### 2. 启动容器

默认直接拉取 GitHub Actions 自动构建的 GHCR 多架构镜像（支持 `linux/amd64` 与 `linux/arm64`）：

```bash
docker compose pull
docker compose up -d
```

> 若你在本地修改了源码并希望基于本地代码构建，可将 [docker-compose.yml](docker-compose.yml) 中的 `image:` 替换为 `build: .` 后执行 `docker compose up -d --build`。

启动后在浏览器访问 `http://<NAS_IP>:18218`，输入你设置的密码登录控制台：

1. 进入 **「系统设置」**，选择存储后端（推荐 **CloudDrive2**，填写 `IP:19798` 与具备文件操作权限的 API 令牌；或选择 **115 直连** 填写 Cookie），点击测试连接。
2. 通过目录「浏览」弹窗选定 `mixed_inbox`（或 `jav_inbox` / `cn_inbox`）与 `jav_library` / `cn_library`。
3. 确认 MetaTube 服务地址为默认的 `http://metatube:8080` 并测试探测。
4. 建议保持 **干跑模式（Dry Run）** 先运行一轮或使用 **待确认工作台** 扫描预览，确认规则与刮削效果后再开启正式运行与定时调度。

### 3. Emby / Jellyfin 共用 `metatube-server` 容器

本编排自带的 `metatube` 容器不仅服务于 KuraKeep，还可直接被 Emby / Jellyfin 的 **MetaTube 插件** 复用，共享同一份 `/config/metatube.db` 元数据缓存：

- **场景 A：Emby 在宿主机或另一台设备 / 独立 Docker 网络中**
  - 在 Emby 的 MetaTube 插件设置中，将 **MetaTube Server** 地址填为：`http://<NAS_IP>:18219`
- **场景 B：Emby 与 KuraKeep 部署在同一 Docker Compose 网络中**
  - 在 Emby 的 MetaTube 插件设置中，直接填写同网段内网地址：`http://metatube:8080`（此时可把 `docker-compose.yml` 中 `metatube` 的 `ports: ["18219:8080"]` 注释掉，避免额外暴露端口）。
- **可选 Token 安全加固**：如果在 `metatube` 的 `command` 中启用了 `-token`，请在 KuraKeep「系统设置」的 MetaTube Token 以及 Emby MetaTube 插件中填入相同密钥。
- **MetaTube 刮削超时 / 代理配置排查**：
  - 若工作台出现 `context deadline exceeded` 超时报错，通常是因为容器直连海外数据源受阻或单个站点挂死。建议在 `docker-compose.yml` 的 `metatube.environment` 中配置 `HTTP_PROXY` / `HTTPS_PROXY` 指向局域网代理，并设置 `REQUEST_TIMEOUT=15s`。
  - 修改后重启容器，在「系统设置」点击「探测 MetaTube」即可实测并发刮削样例番号 `SSIS-001` 的真实连通性与延迟。

### 4. 自动构建与多架构镜像

仓库内置 [.github/workflows/docker.yml](.github/workflows/docker.yml) 工作流：每次推送到 `main` 分支或创建 `v*` 标签时，会自动运行 Go / TypeScript 检查与全量单测，并构建发布 `linux/amd64` 与 `linux/arm64` 双架构镜像至：

```text
ghcr.io/agonie0v0/kurakeep:latest
```

> **提示**：首次通过 Actions 推送 GHCR 镜像包后，请在 GitHub 仓库右侧 **Packages -> kurakeep -> Package settings** 确认包可见性为 **Public**，这样任意 NAS 即可免登录直接 `docker pull`。

本地手动多架构构建（可选）：

```bash
docker buildx build --platform linux/amd64,linux/arm64 -t kurakeep:latest .
```

6. **Web 面板检查更新与平滑自更新**
   - 侧边栏左下角及 **「系统设置 -> 系统版本与在线更新」** 会自动检查 GitHub 仓库最新提交，展示近期更新摘要。
   - 若在 `docker-compose.yml` 中挂载了 `/var/run/docker.sock:/var/run/docker.sock`，点击 **「一键拉取更新」** 后系统会实时推送镜像下载进度，拉取完成后通过新版镜像自举一次性临时容器完成无缝切换；若新容器启动异常还会自动回滚恢复旧容器，零额外常驻守护容器。
7. **国产资源自动封面（Emby 海报墙补全）**
   - 国产入库时优先提取并校验包内自带合规图片（自动排除 `<20KB` 小图、二维码、发布页横幅和纯色废图）；若无合适图片，则对已归档视频通过 `ffmpeg` 进行 HTTP Range 远程多帧定位抽帧（按配置的百分比分段抓单帧，自动剔除黑屏并择优）并智能裁剪为 `2:3` `poster.jpg` 与 `16:9` `fanart.jpg`。
   - **保存位置可在设置页灵活三选一**：仅写入本地挂载的 CMS/STRM 目录（`local_strm`，零 115 上传零风控）、直接上传回 115/CD2 同目录（`cloud`）、或两处双写（`both`）。
   - **面板交互管理**：总览与历史页可直接预览国产封面；点击进入详情抽屉后支持「输入秒数重新抽帧」「本地上传图片」或「输入图片 URL 替换」。

---

## 本地开发与测试（Windows PowerShell 7）

### 环境要求

- **Go**: `1.24.5+`（若未加入全局 `PATH`，`dev.ps1` 会自动检测并临时注入 `C:\Go\bin` 且设置 `GOTOOLCHAIN=local`）
- **Node.js**: `22+` / `npm 10+`
- **PowerShell**: `PowerShell 7 (pwsh)`

### 一键热重载启动

在仓库根目录直接执行 [dev.ps1](dev.ps1)：

```powershell
./dev.ps1
```

脚本会自动完成以下工作：
1. 自动补齐前端依赖（若缺少 `frontend/node_modules` 则自动运行 `npm install`）。
2. 启动 Vite 开发服务器（监听 `:5173`，将 `/api` 请求自动代理至后端 `:8080`）。
3. 编译并启动临时二进制 `bin/kurakeep-dev.exe`（监听 `:8080`，数据目录 `./data`，默认密码 `kurakeep` 或读取当前 `$env:KURAKEEP_PASSWORD`）。
4. 轮询监听 `cmd/` 与 `internal/` 下所有 `.go` 文件（500ms 防抖），保存代码后自动重新编译并热重启后端。
5. 按 `Ctrl+C` 自动清理并退出前后端全部进程。

开发调试请在浏览器打开：`http://127.0.0.1:5173`。

### 常用校验与测试命令

```powershell
# 如 Go 不在默认 PATH，先执行：
$env:PATH = "C:\Go\bin;$env:PATH"; $env:GOTOOLCHAIN = "local"

# 运行全部 Go 后端单元测试
go test -v -count=1 ./...

# 前端 TypeScript 类型检查与生产构建（输出到 web/dist/）
Set-Location frontend
npx tsc --noEmit
npm run build
```

---

## 环境变量说明

| 变量名 | 默认值 | 说明 |
| --- | --- | --- |
| `KURAKEEP_DATA_DIR` | Docker: `/data`<br>本地开发: `./data` | SQLite 数据库（`kurakeep.db`）存储目录，包含系统配置、词表、运行批次、入库历史、待确认队列、日志与会话密钥（向后兼容 `RINSE_DATA_DIR`）。 |
| `KURAKEEP_PORT` | `8080` | Web 服务与 API 监听端口（向后兼容 `RINSE_PORT`）。 |
| `KURAKEEP_PASSWORD` | `kurakeep` | 初始管理员登录密码（首次启动数据库尚无密码记录时生效；部署务必修改；向后兼容 `RINSE_PASSWORD` / `WEB_PASSWORD`）。 |
| `KURAKEEP_DOCKER_SOCK` | `/var/run/docker.sock` | Docker Engine Socket 路径覆盖，用于非标准 Docker Socket 宿主机开启 Web 在线更新。 |
| `KURAKEEP_UPDATE_IMAGE` | 自动读取当前容器镜像 | 显式覆盖面板一键更新时拉取的目标镜像名与标签。 |
| `TZ` | `Asia/Shanghai` | 容器与日志/统计按天聚合所使用的时区。 |

> **安全提示**：登录后可在 Web 控制台 **「系统设置」** 中在线修改管理员密码，修改后的密码哈希持久化在 `kurakeep.db` 中；后端接口返回的敏感凭据（CD2 Token、115 Cookie、MetaTube Token、AI API Key）均经过脱敏掩码处理，且更新配置时留空密钥字段不会覆盖原有凭据。

---

## 从旧版 Rinse (v1 Python) 升级说明

KuraKeep 使用 Go + React 全面重构了存储引擎、前端交互与日区处理能力，相比 v1 Python 版本有以下重要变化：

1. **持久化卷路径与格式变更**
   - **v1**：挂载 `./config:/config`（环境变量 `RINSE_CONFIG_DIR=/config`），使用 `config.json`、`history.jsonl`、`cleaner.log`。
   - **KuraKeep**：改用挂载 `./data:/data`（环境变量 `KURAKEEP_DATA_DIR=/data`），全部状态统一存入单文件 SQLite（`/data/kurakeep.db`，启用 WAL 模式）。
   - **升级建议**：新建 `./data` 与 `./metatube` 目录启动 KuraKeep，保留原 `./config/config.json` 作为参考，登录后在 Web 控制台重新填写凭据与目录路由，并先用默认 **干跑模式** 验证一轮。
2. **密码与鉴权方式升级**
   - 环境变量由 `WEB_PASSWORD` / `RINSE_PASSWORD` 升级为 `KURAKEEP_PASSWORD`（**代码仍自动向后兼容旧变量**）。
   - 登录方式从 v1 的浏览器原生 HTTP Basic 弹窗升级为独立登录页 + 会话 Cookie，并支持在网页端直接修改密码。
3. **新增 MetaTube Sidecar 容器**
   - 默认通过 `docker-compose.yml` 同编排启动 `metatube-server` 供日区番号刮削；若只整理国产资源，可在「系统设置」关闭 MetaTube 或仅配置 `cn_inbox` -> `cn_library`。
4. **目录路由映射调整**
   - v1 的单组 `inbox` -> `library` 扩展为 `mixed_inbox` / `jav_inbox` / `cn_inbox` -> `jav_library` / `cn_library`；仅需国产洗名时，配置 `cn_inbox` + `cn_library`（或 `mixed_inbox` + `cn_library`）即可获得一致行为。
