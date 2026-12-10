# DESIGN.md

register=product · platform=web · version=v1.0.0

## 字阶（四级，固定）

根字号固定 **16px**，不随视口缩放。所有正文与标签不得低于 `0.75rem`（12px）。

| 级别 | 令牌 | 用途 | 尺寸 |
| --- | --- | --- | --- |
| 页面标题 | `--fs-page` | 每个板块顶部唯一标题 | `1.5rem` (24px) |
| 区块标题 | `--fs-section` | 面板 / 分组标题 | `0.9375rem` (15px) |
| 条目 | `--fs-item` | 列表行、表单标签、按钮 | `0.875rem` (14px) |
| 元信息 | `--fs-meta` | 时间、路径、徽标、辅助说明 | `0.78125rem` (12.5px) |

## 布局

- **桌面端左侧栏**：固定宽度 **16.75rem**（`--rail-w`），承载 **8 个扁平一级板块**（`概览` / `待整理` / `媒体库` / `治理` / `云盘浏览器` / `刮削实验室` / `日志与体检` / `设置`），无嵌套分组树与展开收起切换；多子页板块统一在 `<PageHeader>` 下方通过水平 `SectionTabs`（`role="tablist"`，窄屏支持横向平滑滚动）切换。内容区自适应，最大宽度 `128rem`。
- **黏性顶栏**：展示 **1–2 级面包屑**（`板块` 或 `板块 / 子页签`）、`Ctrl+K`（macOS `⌘K`）全局命令面板（覆盖 8 个一级板块与全部子页签、5 套主题切换与高频运行操作）、主题快捷弹窗与状态条。
- **移动端（`<= 900px`）**：隐藏侧栏，底部提供固定 **4 项玻璃 Dock**（`概览` / `待整理` / `媒体库` / `更多`），点击「更多」唤起底部抽屉直接复用同一份 `NAV_SECTIONS` 列表直达全部 8 个板块。
- **间距刻度**：统一使用 `--sp-1` ~ `--sp-8`（4 / 8 / 12 / 16 / 20 / 24 / 32px）。

## 主题与材质（OKLCH，5 套）

| 主题 ID | 名称 | 说明 |
| --- | --- | --- |
| `liquid-glass` | 液态琉璃（默认，浅色） | 浅色实底内容卡片 + 蓝紫青光斑背景 + 顶栏/登录框/浮层半透明玻璃 |
| `liquid-aurora` | 极光薄荷（浅色） | 浅色实底内容卡片 + 极光青绿光斑 + 顶栏/登录框/浮层半透明玻璃 |
| `liquid-dusk` | 暮光蜜桃（浅色） | 浅色实底内容卡片 + 暖粉橙调光斑 + 顶栏/登录框/浮层半透明玻璃 |
| `pure-light` | 纯净晨雾（浅色） | 低饱和实底灰白卡片与柔和底色，无光斑与玻璃折射，最克制、低干扰 |
| `liquid-dark` | 暗夜琉璃（深色） | 深色不透明实底内容卡片 + 深色星云光斑 + 顶栏/登录框/浮层深色玻璃 |

- **内容区实底原则（Content De-Glassification）**：全部内容面板（`.panel` / `.kk-card` / `.kk-section` / `.settings-section` / `.kk-group`）、表格、列表、抽屉（`.kk-drawer` / `.drawer`）、模态框（`.modal-dialog`）与表单控件在 5 套主题下统一使用不透明实底令牌（`--content-bg` / `--content-border` / `--content-shadow`），禁用 `backdrop-filter` 与多层玻璃内高光（`inset 0 1px 0 ...`），保障文本与边框对比度。
- **玻璃材质作用域**：`backdrop-filter: var(--glass-blur)` 仅保留在登录弹窗（`.login-dialog`）、黏性顶栏（`.topbar`）、移动端底部 Dock（`.dock`）与悬浮弹层（`.pop` / `.cmdk` / `.more-sheet`），以及模态/抽屉遮罩的轻度背景模糊（`blur(4px)`）。玻璃透明度滑块（`0.35`–`0.95`，默认 `0.56`）仅调节**顶栏、登录框与浮层的玻璃通透度**。
- 所有颜色以 CSS 变量（OKLCH）定义于 [themes.css](frontend/src/styles/themes.css) 与 [tokens.css](frontend/src/styles/tokens.css)；组件与页面只引用语义令牌、公共组件（[ui.tsx](frontend/src/components/ui.tsx)）与工具类（[components.css](frontend/src/styles/components.css)），切换主题不改组件代码。

## 样式文件职责边界

- [tokens.css](frontend/src/styles/tokens.css)：基础设计令牌（字阶、间距阶梯、圆角、全局重置）。
- [themes.css](frontend/src/styles/themes.css)：5 套 OKLCH 主题色板（内容区实底令牌与顶栏/浮层玻璃令牌）。
- [layout.css](frontend/src/styles/layout.css)：壳层结构（`.rail` / `.topbar` / `.workspace` / `.cmdk` / `.dock` / `.more-sheet`）。
- [components.css](frontend/src/styles/components.css)：公共组件样式与 `.u-*` 语义布局工具类。
- [liquid-glass.css](frontend/src/styles/liquid-glass.css)：登录框、顶栏、移动 Dock 与悬浮弹层的玻璃模糊材质及无障碍降级策略。
- [motion.css](frontend/src/styles/motion.css)：过渡、关键帧与 `prefers-reduced-motion` 无障碍降级策略。

## 禁止

- 卡片套卡片（面板内不再嵌套带边框 / 阴影的卡片，用分隔线与留白分组）。
- 侧边彩条（`border-left` 强调条）作为导航激活、状态或装饰。
- 渐变文字（`background-clip: text`）。
- 在内容区面板、表格、列表或表单上堆叠玻璃模糊或内发光高光。
- 与字阶之外的字号并存或低于 12px 的微缩文本；强调靠字重与语义颜色，不靠盲目放大字号。

## 交互与可访问性

- 状态色必须配文字 / 图标（Badge、StatusDot 与文案内联），不只靠颜色区分。
- 焦点环可见；对比度满足 WCAG AA；尊重 `prefers-reduced-motion` 与 `prefers-reduced-transparency`。
- 危险操作（删除、查重删冗、存量回洗、有限回滚、数据库恢复、含凭据导出、全量配置导入）必须经确认弹窗二次确认；空状态与错误状态给出明确中文下一步指引。
