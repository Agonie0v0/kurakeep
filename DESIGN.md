# DESIGN.md

register=product · platform=web · version=v1.1.0

## 基础字阶

根字号固定 **16px**。界面使用 DM Sans Variable 和系统中文字体，路径与日志使用 `--mono`。工作台问候语和关键数字使用 `clamp()` 随视口调整。

| 级别 | 令牌 | 用途 | 尺寸 |
| --- | --- | --- | --- |
| 页面标题 | `--fs-page` | 每个板块顶部唯一标题 | `1.5rem` (24px) |
| 区块标题 | `--fs-section` | 面板 / 分组标题 | `0.9375rem` (15px) |
| 条目 | `--fs-item` | 列表行、表单标签、按钮 | `0.875rem` (14px) |
| 元信息 | `--fs-meta` | 时间、路径、徽标、辅助说明 | `0.78125rem` (12.5px) |

## 布局

- **桌面侧栏** 按 5 组列出 14 个板块。`--rail-w` 默认 `14rem`，视口宽度为 901–1170px 时缩至 `12.5rem`，收起后为 `4.65rem`。内容区的 `--container-max` 为 `102rem`。
- **黏性顶栏** 显示「分组 / 板块」，首页显示「工作台」。顶栏提供深浅色切换、封面隐私模式和账号菜单。`Ctrl+K`（macOS `⌘K`）打开命令面板，可跳转板块与子页签、切换主题或执行常用操作。
- **移动端（`<= 900px`）** 使用五项底栏「概览 / 自动整理 / 手动整理 / 媒体库 / 更多」。点开「更多」可从完整目录进入全部板块。
- **间距刻度**：统一使用 `--sp-1` ~ `--sp-8`（4 / 8 / 12 / 16 / 20 / 24 / 32px）。

## 主题与材质（5 套）

| 主题 ID | 名称 | 说明 |
| --- | --- | --- |
| `liquid-glass` | 湖畔青瓷（默认，浅色） | 青绿强调色 `#087d72`、白色面板、灰绿底色。登录页与工作台共用湖景图 |
| `liquid-aurora` | 极光薄荷（浅色） | 浅色实底内容卡片 + 极光青绿光斑 + 顶栏/登录框/浮层半透明玻璃 |
| `liquid-dusk` | 暮光蜜桃（浅色） | 浅色实底内容卡片 + 暖粉橙调光斑 + 顶栏/登录框/浮层半透明玻璃 |
| `pure-light` | 纯净晨雾（浅色） | 低饱和实底灰白卡片与柔和底色，无光斑与玻璃折射，最克制、低干扰 |
| `liquid-dark` | 暗夜琉璃（深色） | 深色不透明实底内容卡片 + 深色星云光斑 + 顶栏/登录框/浮层深色玻璃 |

- **内容区实底原则（Content De-Glassification）**：全部内容面板（`.panel` / `.kk-card` / `.kk-section` / `.settings-section` / `.kk-group`）、表格、列表、抽屉（`.kk-drawer` / `.drawer`）、模态框（`.modal-dialog`）与表单控件在 5 套主题下统一使用不透明实底令牌（`--content-bg` / `--content-border` / `--content-shadow`），禁用 `backdrop-filter` 与多层玻璃内高光（`inset 0 1px 0 ...`），保障文本与边框对比度。
- **玻璃材质作用域**：`backdrop-filter: var(--glass-blur)` 仅保留在登录弹窗（`.login-dialog`）、黏性顶栏（`.topbar`）、移动端底部 Dock（`.dock`）与悬浮弹层（`.pop` / `.cmdk` / `.more-sheet`），以及模态/抽屉遮罩的轻度背景模糊（`blur(4px)`）。玻璃透明度滑块（`0.35`–`0.95`，默认 `0.56`）仅调节**顶栏、登录框与浮层的玻璃通透度**。
- 组件使用 `--accent`、`--ink`、`--surface-*` 等语义令牌。预设名称、预览与默认值集中维护。[主题预设](frontend/src/lib/theme-presets.ts)

## 样式文件职责边界

- [tokens.css](frontend/src/styles/tokens.css)：基础设计令牌（字阶、间距阶梯、圆角、全局重置）。
- 5 套主题色板定义内容区实底、顶栏与浮层材质。[themes.css](frontend/src/styles/themes.css)
- 登录页、侧栏收起状态与顶栏响应式布局共用一套外壳样式。[studio.css](frontend/src/styles/studio.css)
- 工作台样式覆盖湖景操作区、统计、入库趋势、快捷操作、最近入库与服务状态。[overview.css](frontend/src/styles/overview.css)
- [layout.css](frontend/src/styles/layout.css)：壳层结构（`.rail` / `.topbar` / `.workspace` / `.cmdk` / `.dock` / `.more-sheet`）。
- [components.css](frontend/src/styles/components.css)：公共组件样式与 `.u-*` 语义布局工具类。
- [liquid-glass.css](frontend/src/styles/liquid-glass.css)：登录框、顶栏、移动 Dock 与悬浮弹层的玻璃模糊材质及无障碍降级策略。
- [motion.css](frontend/src/styles/motion.css)：过渡、关键帧与 `prefers-reduced-motion` 无障碍降级策略。

## 禁止

- 卡片套卡片（面板内不再嵌套带边框 / 阴影的卡片，用分隔线与留白分组）。
- 侧边彩条（`border-left` 强调条）作为导航激活、状态或装饰。
- 渐变文字（`background-clip: text`）。
- 在内容区面板、表格、列表或表单上堆叠玻璃模糊或内发光高光。
- 低于 12px 的正文与标签。常规列表和表单优先使用基础字阶。

## 交互与可访问性

- 状态色必须配文字 / 图标（Badge、StatusDot 与文案内联），不只靠颜色区分。
- 焦点环可见；对比度满足 WCAG AA；尊重 `prefers-reduced-motion` 与 `prefers-reduced-transparency`。
- 危险操作（删除、查重删冗、存量回洗、有限回滚、数据库恢复、含凭据导出、全量配置导入）必须经确认弹窗二次确认；空状态与错误状态给出明确中文下一步指引。
