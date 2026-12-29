---
name: Ardea Desktop — Apple Books × Vibrancy Study
description: Local-first personal book knowledge workbench combining calm porcelain paper reading surfaces, optical frosted chrome, micro-3D hardcover books, and strict verbatim provenance.
colors:
  bg-light: "#F2F1EC"
  paper-light: "#FCFBF8"
  elevated-light: "#FFFFFF"
  text-light: "#1C1D20"
  text-muted-light: "#686B72"
  text-faint-light: "#94979E"
  primary-light: "#2B4C6F"
  active-light: "#2E7D60"
  review-light: "#B87A24"
  orphan-light: "#B5454E"
  bg-dark: "#111215"
  paper-dark: "#181A1F"
  elevated-dark: "#1E2027"
  text-dark: "#EAE8E2"
  text-muted-dark: "#9B9DA5"
  text-faint-dark: "#6C6F78"
  primary-dark: "#86A8CC"
  active-dark: "#54A887"
  review-dark: "#D49C49"
  orphan-dark: "#D46C75"
typography:
  sans: "-apple-system, BlinkMacSystemFont, SF Pro Text, PingFang SC, Noto Sans SC, sans-serif"
  serif: "ET Book, Newsreader, Noto Serif SC, Songti SC, Georgia, serif"
  mono: "SF Mono, ui-monospace, Menlo, Consolas, monospace"
rounded:
  control: "8px–10px"
  card: "14px–16px"
  stage: "20px–22px"
  pill: "999px"
---

# Design System: Ardea Desktop

> **基准**：Apple Books 质感 × Apple Vibrancy 光学柔玻 × 微 3D 精装书工艺  
> **目标**：彻底告别运维后台感与框中套框，打造沉静、通透、高对比、可久读的私人数字书房与知识编研工作台。

## 1. 设计哲学

1. **90 / 10 材质分工（工具走玻璃，读写归纸面）**
   - 磨砂玻璃（`GlassSidebar` / `GlassBar` / `GlassDrawer` / `GlassCard` / `GlassPill`）仅用于空间导航、顶栏、伴读/维护抽屉与浮层。
   - 精读器、Wiki 正文、产出文稿严格落在**不透明温润纸面（`Paper`）**上，保障长文阅读零眩光、高对比。
2. **渐进披露（Progressive Disclosure）**
   - 首屏聚焦书封、章节正文与核心概念，底层校对状态（锚点 diff、S1–S4 编译进度、离线重建索引、全库 Lint）收口到右侧滑出式**维护与校准**抽屉；段落操作（页标、摘录）在悬停或选中时才显现。
3. **去框线化与单一抬升**
   - 避免连续堆叠多层硬描边大框。优先通过基底明暗差、`BorderSub` 极细分割线、`BorderSpec` 1px 顶部受光高光线与克制的 `ShadowSM` / `ShadowMD` 拉开景深。
4. **品牌承诺**
   - 保留 Ardea 正式苍鹭图标（[assets/brand/ardea.svg](file:///Users/linzhikai/Dev/Github/ardea/assets/brand/ardea.svg) / `views.BrandBitmap()`），全界面配色统一遵循深普鲁士蓝（Light `#2B4C6F`）/ 雾钢蓝（Dark `#86A8CC`）体系。

## 2. 色彩系统与 Design Tokens

所有颜色、圆角、材质与动效 Token 均定义于 [theme.go](file:///Users/linzhikai/Dev/Github/ardea/ui/views/theme.go)，**禁止在视图文件中手写 `gfx.RGB(...)` 固定颜色**。

### 基础表面与玻璃层级

| Token | 浅色模式（白瓷柔玻） | 深色模式（深焙黑曜石） | 用途 |
| :--- | :--- | :--- | :--- |
| `Bg` | `#F2F1EC` | `#111215` | 窗口底层画布 |
| `Paper` | `#FCFBF8` | `#181A1F` | 精读器、Wiki、产出纸面 |
| `Elevated` | `#FFFFFF` | `#1E2027` | 激活态导航胶囊、分段控件滑块 |
| `GlassSidebar` | `rgba(248, 247, 243, 0.72)` | `rgba(24, 26, 32, 0.74)` | 左侧边栏与内目录 |
| `GlassBar` | `rgba(248, 247, 243, 0.76)` | `rgba(24, 26, 32, 0.78)` | 顶部 56px 悬浮栏 |
| `GlassDrawer` | `rgba(250, 249, 245, 0.82)` | `rgba(26, 28, 34, 0.84)` | 右侧 380px 滑出抽屉 |
| `GlassCard` | `rgba(255, 255, 255, 0.68)` | `rgba(34, 37, 45, 0.68)` | 「正在精读」展台、证据卡、图谱悬浮卡 |
| `Border` / `BorderSub` | `rgba(28, 29, 32, 0.08 / 0.05)` | `rgba(255, 255, 255, 0.08 / 0.05)` | 外轮廓与内部分割线 |
| `BorderSpec` | `rgba(255, 255, 255, 0.88)` | `rgba(255, 255, 255, 0.11)` | 玻璃顶缘 1px 受光高光线 |

### 文字、主色与知识真相语义色

| Token | 浅色模式 | 深色模式 | 语义映射 |
| :--- | :--- | :--- | :--- |
| `Text` / `TextMuted` / `TextFaint` | `#1C1D20` / `#686B72` / `#94979E` | `#EAE8E2` / `#9B9DA5` / `#6C6F78` | 正文主字、次级说明、辅助信息 |
| `Accent` | `#2B4C6F` | `#86A8CC` | 主 CTA、焦点环、引文角标 |
| `Green` (`DirectFg`) | `#2E7D60` | `#54A887` | `active` 锚点、原典逐字回投通过、索引正常 |
| `Amber` (`WarnFg` / `GapFg`) | `#B87A24` | `#D49C49` | `needs_review` 待复核、扫描件提示 |
| `Red` (`DangerFg`) | `#B5454E` | `#D46C75` | `orphaned` 失锚隔离、待核实无效引用 |
| `HighlightWarm` | `rgba(214, 173, 108, 0.24)` | `rgba(204, 166, 102, 0.20)` | 精读器暖金原文高亮 |
| `HighlightFocus` | `rgba(43, 76, 111, 0.14)` | `rgba(134, 168, 204, 0.18)` | 引文回溯光学对焦底色 |

### 动态环境漫射（Ambient Vibrancy）

[ambient.go](file:///Users/linzhikai/Dev/Github/ardea/ui/views/ambient.go) 在进程内预生成一次 `96×96` 高斯模糊径向 Alpha 遮罩（`gfx.GaussianBlurBitmap`），按当前精读/选中书封主色（`BookCoverStyle.AmbientC1` / `AmbientC2`）着色并缓存为 GPU 位图。切换书籍时以 `900ms`（`EaseCurveEmphasized`）平滑过渡，静止后**零分配、零帧请求**。

## 3. 空间骨架（三域一抽屉）

- **左侧磨砂边栏（`224px`，`Primary+B` 可收起）**：
  - 顶部 56px 品牌栏（苍鹭图标 + `Ardea` + 跨端 `TitlebarInsets` 避让；Windows/Linux 同行放置 `⌘K` 触发键，macOS 在品牌栏下方放置轻盈搜索条以避免与红绿灯拥挤）。
  - 5 大主导航：`书库`、`精读`、`Wiki`、`图谱`、`产出`（激活态使用 `Elevated` 胶囊与柔和投影，无左侧竖条）。
  - 书架列表（Scope 入口）：`全部藏书`、自定义书架、`扫描待识别`（有低文本书时自动显现）；多书库时显示切换浮层。
  - 对话列表：扁平 `对话` 标题 + `+` 新建问答 + 搜索筛选 + 可折叠 `已归档 (N)`。
  - 单行底部页脚：健康状态点（`索引正常 · N 锚点` / `N 处引文待复核`，点击滑出**维护与校准**抽屉）+ 深浅模式切换 + 设置图标。
- **顶部 56px 悬浮栏（`TitlebarHeight: 56`）**：
  - 左侧：侧栏展开键、后退/前进、视图标题与激活 Scope 胶囊（带清除按钮）。
  - 右侧：仅保留当前视图最核心的 2–3 个操作（书库：`书架/列表` + `导入电子书`；精读：`AA` 排版浮层 + `单书导图` + `证据与问答`；Wiki：锁状态 + `编辑/完成保存` + `从原典重建`；图谱：`全库主题图谱` / `单书棱镜导图` / `跨书主题矩阵`；产出：`核验全部引文` + `导出文稿`）。
- **右侧滑出式磨砂抽屉（`v.Drawer`, `380px`, `Inset{Top: 56}`）**：
  - **伴读抽屉**（`NonModal: true`，不挤压精读纸面）：精读器内提供 `溯源与批注` / `研究问答` 分段切换。
  - **维护与校准抽屉**：集成 S1–S4 编译进度、待复核锚点队列一键采纳、离线重建索引、全库 Lint 体检及完整维护页入口。

## 4. 字体排版与动效

- **字体栈**：界面无衬线跟随系统；长文阅读支持打包的开源衬线字体（[assets/fonts](file:///Users/linzhikai/Dev/Github/ardea/assets/fonts/fonts.go)：`ET Book` / `Newsreader` + `Noto Serif SC`）；ID、页码、计数使用等宽字体。
- **精读正文**：默认 `16.5px` / 行高 `1.92`，支持顶栏 `AA` 浮层（`14–20px` 字号与 `1.70 / 1.92 / 2.05` 行距），单栏阅读宽限制在 `720px`。
- **动效物理**：统一使用 Viva 原生 `gfx.EaseEmphasized`（即 `cubic-bezier(0.22, 1, 0.36, 1)`）：
  - `MotionMicro`: `170ms`（按钮、胶囊、悬停与显隐）
  - `MotionPanel`: `300ms`（抽屉与浮层）
  - `MotionCover`: `420ms`（3D 书封悬停抬升 `Box.Pose`）
  - 三项标志性单次反馈动画（结束后停止 `RequestFrame`）：书封悬停斜向流光 `650ms`、原典跳转光学对焦 `2.2s`、产出引文核验翠绿光扫 `900ms`。

## 5. 关键视图规范

- **书库（[library_view.go](file:///Users/linzhikai/Dev/Github/ardea/ui/views/library_view.go)）**：顶部「正在精读」展台 + 去外框微 3D 精装书封网格（`146×210`，多段书脊折痕、右侧竖纹书页叠层、悬停抬升与流光、扫描件胶囊直达 OCR 预览）；空状态居中展示虚线热区 + 3D 叠放书封轮廓 + 单一主按钮。
- **精读（[reader_view.go](file:///Users/linzhikai/Dev/Github/ardea/ui/views/reader_view.go)）**：左可折叠磨砂目录 + 居中 `720px` 温润纸面 + 悬停渐显段落操作 + `AA` 浮层。
- **Wiki（[wiki_view.go](file:///Users/linzhikai/Dev/Github/ardea/ui/views/wiki_view.go)）**：左磨砂目录 + 右温润纸面；引文胶囊接入 `ui/hovercard` 悬停微缩预览卡（含微型精装书封、状态点与原典摘录）。
- **图谱与多视图（[map_view.go](file:///Users/linzhikai/Dev/Github/ardea/ui/views/map_view.go) / [book_mindmap_view.go](file:///Users/linzhikai/Dev/Github/ardea/ui/views/book_mindmap_view.go)）**：支持 `全库主题图谱`（同心虚线轨道 + 3D 光学玻璃球节点 + 右下角悬浮详情卡）、`单书棱镜导图`（保留 XMind 画布与 6 种阅读棱镜）与 `跨书主题矩阵`（学术表格 + 溯源弹窗）。
- **产出工作室（[outputs_view.go](file:///Users/linzhikai/Dev/Github/ardea/ui/views/outputs_view.go)）**：左栏集成 `产出列表 / 证据板` 切换，右栏纸面在核验引文时触发 `900ms` 翠绿光扫。

关于当前在 Viva `v0.7.1` 上遇到的真实框架边界与上游增强建议，详见 [docs/viva-gaps.md](file:///Users/linzhikai/Dev/Github/ardea/docs/viva-gaps.md)。
