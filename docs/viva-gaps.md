# Viva v0.7.1 能力缺口与 Ardea 适配记录

本文档记录在基于 **Viva `v0.7.1`** 构建 **Ardea Desktop** 过程中，产品与交互层面期望实现、但 Viva 当前尚未原生提供的能力、对体验造成的影响、Ardea 本次采用的工程绕过方案，以及建议向上游推进的能力清单。

> **对比基线**：`github.com/vivaui/viva@v0.7.1`

---

## 1. 字体与排版系统

### 1.1 `ui.Box` 缺少局部 `FontFace(...)` 比例字体修饰器
- **现象与源码依据**：
  - Viva `v0.7.1` 为 `gfx.TextStyle.Face` 与 `components.MarkdownStyle.Face` 新增了 `gfx.FontFace`（通过 `gfx.FontFamily` / `gfx.FontStack` 构建）。
  - 但声明式容器 `base.Box`（`base/box.go`）只提供 `MonoFace(gfx.MonoFace)`，没有对称的 `FontFace(gfx.FontFace)`；比例字体切换 `app.SetInterfaceFontFamily`（`app/fonts.go`）是**进程全局唯一字体**。
- **影响**：
  - 普通声明式 `ui.Text` / `ui.Wrap` 无法在同一个窗口内让“侧栏/工具栏保持系统无衬线”，同时让“散落在容器里的普通 `ui.Wrap` 阅读文本使用衬线阅读体”。
- **Ardea 绕过方案**：
  - 将 Wiki 正文、Markdown 预览、对话 AI 回答正文、产出 MD 报告与原典精读段落统一迁入 `components.MarkdownView`（使用 `MarkdownStyle.Face = tok.ReadingFace`），从而在保持界面无衬线 UI 的同时独立应用 Waitforit 衬线阅读栈（`ET Book` / `Newsreader` + `Noto Serif SC`）；全局界面字体另提供独立开关。
- **期望上游支持**：
  - `base.Box.FontFace(gfx.FontFace)`，使声明式 `ui.Text` / `ui.Wrap` 也能局部指定比例字体栈。

### 1.2 `app.RegisterFont` 不支持 `.woff2` 网页字体
- **现象与源码依据**：
  - `app/fonts.go` 文档明确说明仅接受 `.ttf` / `.otf` / `.ttc`，且注明 `WOFF data is not read`。
- **影响**：
  - 无法直接复用 Obsidian 主题生态常见的 `.woff2` 压缩子集字体（Waitforit 原主题多数中文字体与斜体变体为 `.woff2` 分发）。
- **Ardea 绕过方案**：
  - 挑选许可证宽松（MIT / SIL OFL）的原始 `.ttf` 文件随二进制打包（`ET Book` + `Newsreader` + `Noto Serif SC` 合计约 14.3 MB，隔离在 `assets/fonts` 中避免进入纯 Go CLI）。
- **期望上游支持**：
  - 支持内存解压或直接注册 `.woff2`（或在工具链提供按需子集化方案）。

### 1.3 系统字体枚举缺少符号/非正文过滤与元数据
- **现象与源码依据**：
  - `app.FontFamilies()`（`app/fonts.go`）注释说明包含符号字体与图标字体，且每次调用实时扫描系统字体（耗时数十毫秒，不可在绘制期调用）。
- **影响**：
  - 直接暴露给“阅读字体 / 界面字体”选择器会导致列表中出现 `Apple Symbols`、`Webdings`、`LastResort` 等干扰项，且必须在应用层自行 `sync.Once` 缓存。
- **Ardea 绕过方案**：
  - 在 `ui/views/fonts.go` 中通过 `sync.Once` 缓存列表，并按名称前缀（`.` / `@`）和关键字（`symbol`、`dingbat`、`emoji`、`wingdings`、`lastresort` 等）做启发式过滤，同时优先展示常见中英混排正文家族。
- **期望上游支持**：
  - 在字体枚举 API 中暴露基本属性标签（如 `IsSymbol`、`SupportsCJK`、`IsMonospace`）。

---

## 2. Markdown 渲染、扩展语法与编辑器

### 2.1 `ui/markdown.State` 的 `layoutKey` 遗漏 `Style.Face` 与 `Style.CodeSize`，且必须显式指定 `Height`
- **现象与源码依据**：
  - `ui/markdown/markdown.go` 第 134–140 行 `layoutKey` 仅包含 `width, size, line, inset, fillTables, face(MonoFace), highlight, imageSet`，**遗漏了 `Style.Face`、`Style.CodeSize` 与 `canvas.FontGeneration()`**。
  - 同时 `markdown.View(...)` 注释明确要求调用方必须自行传入固定 `Height(...)`，不会在父级 `ui.Scroll()` 内按测量内容高度自动撑开。
- **影响**：
  - 直接使用 `ui/markdown.View` 时，在设置中热切换阅读字体（`Style.Face` 改变）不会触发重新排版；此外将其嵌入 `Wiki`、多轮对话列表 `Thread` 等外层 `Scroll` 时，无法自然随正文长度自适应高度。
- **Ardea 绕过方案**：
  - 在 `ui/views/markdown_render.go` 中基于 `viva/markdown.Document` + `viva/components.MarkdownView` + `ui.CustomLayout` 实现 `RenderMarkdownBlock`：`PlaceWidth` 时用包含 `Style.Face`、`CodeSize` 与 `canvas.FontGeneration()` 的完整 `mdLayoutKey` 触发布局，`MeasureHeight` 直接返回 `MarkdownView.Height()`，使多块 Markdown 可无缝嵌入外层 `ui.Scroll()` 并支持字体热切换。
- **期望上游支持**：
  - 修复 `ui/markdown/markdown.go` 中的 `layoutKey`（补全 `Face`、`CodeSize`、`FontGeneration`），并为 `ui/markdown.View` 提供自适应内容高度模式（类似 `ui/textview` 的 `Wrap` 模式）。

### 2.2 `viva/markdown` 尚未内置知识库扩展语法
- **缺失语法**：
  - 学术脚注 `[^id]` 与文末脚注定义 `[^id]: ...`；
  - Obsidian 双向链接 `[[slug]]` / `[[slug|别名]]`；
  - Callout 语法 `> [!gap]` / `> [!warning]` / `> [!note]` 等卡片化块；
  - YAML Frontmatter (`--- ... ---`) 元数据剥离；
  - LaTeX 数学公式（`$...$` / `$$...$$`）；
  - 行内混排自定义徽章/Pill 组件（如在正文任意位置行内嵌入 `CiteChip`）。
- **Ardea 绕过方案**：
  - 通过 `PreprocessArdeaMarkdown` 在送入 `viva/markdown.Document` 前将 `[^anchor_id]` 与 `[[slug]]` 重写为可点击的 `https://ardea.local/cite/<id>` / `https://ardea.local/wiki/<slug>` 链接（注：`viva/markdown/inline.go` 的 `safeLink` 仅放行 `http://`/`https://`/`mailto:`，会静默丢弃 `ardea://` 等自定义 URI Scheme，因此需借用 `https://ardea.local/` 作为内部路由前缀），将 `[!callout]` 转为语义加粗引用块，剥离 YAML frontmatter，并通过 `MarkdownView` 链接点击回调路由到伴读检视器与 Wiki 跳转；并在文末保留一行 `CiteChip` 快捷索引。
- **期望上游支持**：
  - `components.MarkdownView` 支持自定义 inline widget / badge 回调或 inline link pill 渲染，以及可插拔块级 Callout / 脚注渲染钩子。

### 2.3 缺少 Obsidian Live Preview（即时所见即所得）与富文本编辑能力
- **现象与源码依据**：
  - `v0.7.1` 提供纯文本多行输入框 `ui.TextArea`（`base/textarea.go`）和只读渲染器 `components.MarkdownView`，尚无“同一编辑器内按光标行切换语法折叠与实时渲染”的 Live Preview 控件，也未对应用暴露 `Caret` 光标字节偏移的外部读写插入接口与 Enter 提交拦截。
- **影响**：
  - Wiki 编辑器无法像 Obsidian 编辑视图那样在单栏内即时折叠 `#`/`**`/`[[`；格式工具栏点击 `H2` / `双链` / `引文` 时只能追加或规范插入，难以精准插入至用户当前光标位置；`TextArea` 单独按 Enter（不带 `Primary` 修饰）提交消息的拦截也受限。
- **Ardea 绕过方案**：
  - 在 Wiki 页面提供 `阅读` / `分栏 (源码+实时预览)` / `源码` 三模切换（参考 Obsidian 早期双栏预览经典工作流），并在“源码/分栏”上方配备语法插入工具栏与 `Cmd/Ctrl+S` 保存；在对话 Composer 支持 `Cmd/Ctrl+Enter` 快捷发送。
- **期望上游支持**：
  - 为 `TextArea` 暴露光标与选区字节位置（用于工具栏在光标处插入/包裹选中文本）及 `OnKeyDown` 拦截（支持 `Enter` 发送 / `Shift+Enter` 换行）。

---

## 3. 桌面系统集成（跨端）

### 3.1 `SetMenuBar` 目前仅支持 macOS
- **现象与源码依据**：
  - `app/menu_bar.go` 文档注明 Windows 与 Linux 暂未实现系统菜单栏（返回 `ErrUnsupported`），需应用内自绘 `components.Menubar`。
- **Ardea 绕过方案**：
  - 核心操作均保留在跨端一致的顶部标签栏、命令面板 (`Cmd/Ctrl+K`) 与视图工具栏中；Windows / Linux 下仍依赖 `WindowCustomTitlebar` + `app.WindowControlsStyle` + `app.WindowBorderColor` + `ui.TitlebarInsets()` 保证原生窗体体验。
- **期望上游支持**：
  - Windows / Linux 原生或一致的菜单栏抽象。

### 3.2 自定义画布控件对标准右击菜单事件流
- **现象**：
  - `ui.ContextMenuAt(target, &open, pt, body)`（`ui/facade.go`）能够基于已计算的窗口坐标展示菜单，但对于自绘 `ui.Control`（如知识地图画布），是否命中节点、区分“节点菜单”与“空白画布菜单”需在 `Handlers.Pointer` 中手动处理 `gfx.PointerButtonSecondary` 与坐标命中后再触发。
- **Ardea 绕过方案**：
  - 在 `MapViewState.handlers.Pointer` 中拦截 `PointerButtonSecondary` + `PointerDown`，先做节点圆形碰撞检测 (`hitTestNode`) 再设置 `ctxMenuSlug` 与 `ctxMenuPos` 打开 `v.ContextMenuAt`。

---

## 4. 2D 交互画布与思维导图（XMind 级体验）

### 4.1 macOS 触控板原生双指捏合缩放未接入，且缺少控件级 `Pinch` 回调
- **现象与源码依据**：
  - `app/app.go:280-285` 定义了窗口级 `app.Config.OnPinch`，但目前仅由 `app/touch.go:139-141`（Windows/Linux 触屏 `WM_POINTER`）触发。
  - `internal/platform/darwin/native.m` 尚未实现 `magnifyWithEvent:`，因此 macOS 触控板双指捏合手势不会派发 `gfx.PinchEvent`。
  - 控件级 `base/control.go:18-48` 的 `Handlers` 结构体仅含 `Key` / `Pointer` / `Scroll` / `Text`，缺少控件级 `Pinch` 回调。
- **影响**：
  - macOS 触控板无法像 XMind / Figma 一样在单书思维导图画布上原生双指捏合缩放。
- **Ardea 绕过方案**：
  - 在 `ui/views/book_mindmap_canvas.go` 的 `Scroll` 回调中区分 `ev.Precise` 与修饰键：精密触控板无修饰双指滑动平滑平移画布，`Cmd/Ctrl + 双指滑动` 或传统鼠标滚轮以光标为中心缩放，同时提供底部缩放控件（`−` / `百分比重置` / `＋` / `适应画布`）与快捷键 `+`/`-`/`0`。
- **期望上游支持**：
  - 在 macOS 后端接入 `magnifyWithEvent:` → `gfx.PinchEvent`，并在 `ui.Handlers` 中新增控件级 `Pinch func(gfx.PinchEvent) gfx.EventResult`。

### 4.2 `gfx.Canvas` 缺少 2D 仿射变换矩阵栈与缩放容器内原生控件嵌入
- **现象与源码依据**：
  - `gfx/canvas.go` 无 `PushTransform(scale, translate)` / `PopTransform()` 变换栈。
  - `gfx.Canvas.LabelQuad`（`gfx/quad.go`）仅 macOS 后端支持透视变形，Windows 会退回轴对齐绘制。
  - 声明式控件（`ui.Button` / `ui.TextField`）无法放入缩放容器内跟随画布无级缩放。
- **影响**：
  - 思维导图节点卡片、折叠徽章、连线与文字必须全部通过 `gfx.Canvas` 原语自绘；若每帧按连续小数缩放字号直接重新换行，容易出现文本抖动和字形缓存膨胀。
- **Ardea 绕过方案**：
  - 在 `ui/views/book_mindmap_canvas.go` 中以世界坐标（`zoom = 1`）通过 `Canvas.WrapLines` 一次性测量并缓存多行排版结果；绘制期对缩放后字号按 `0.5pt` 量化，并启用缩放 LOD（`zoom < 0.42` 切紧凑单行/色块概览），右侧详情抽屉仍使用原生 Viva 控件。
- **期望上游支持**：
  - 为 `gfx.Canvas` 提供轻量的 2D 变换矩阵栈（至少包含平移与等比缩放）或 GPU 缩放层。

### 4.3 `gfx.PointerCursor` 缺少开放抓手光标 (`PointerCursorGrab`)
- **现象与源码依据**：
  - `gfx/canvas.go:481-501` 的 `PointerCursor` 枚举仅提供 `PointerCursorHand` 与 `PointerCursorGrabbing`（握紧手），没有悬停在可拖拽空白画布上的张开抓手光标。
- **影响**：
  - 思维导图画布空闲悬停时无法原生显示“开放抓手”光标，仅能在拖拽过程中切为握紧手。
- **Ardea 绕过方案**：
  - 空闲空白画布使用 `PointerCursorDefault`，悬停可点击节点 / 折叠徽章 / 跨枝标签时切为 `PointerCursorHand`，拖动画布或拖动节点时动态切为 `PointerCursorGrabbing`。
- **期望上游支持**：
  - 新增 `gfx.PointerCursorGrab`，映射至各平台原生开放抓手光标（如 macOS `openHandCursor`）。

### 4.4 缺少公开的 `gfx.Canvas` 离线矢量/位图导出 API
- **现象与源码依据**：
  - Viva 当前未公开将 `gfx.Canvas` 或自定义画布离线光栅化为 PNG 或导出 SVG 的 API。
- **影响**：
  - 思维导图无法直接将当前画布渲染结果另存为高清 PNG 或 SVG 图片。
- **Ardea 绕过方案**：
  - 继续通过纯 Go 导出器输出 Obsidian `.canvas` 与 Markmap `.markmap.md`（`internal/export/book_views.go`）；如需图片导出，后续可补纯 Go SVG 生成器。
- **期望上游支持**：
  - 提供离屏 `gfx.Canvas` 导出 PNG 或 SVG 的标准接口。

---

## 5. 光学材质、3D 书封与动效（Apple Books × Vibrancy 重构）

本节记录按 `ardea_design_md.md` 的「Apple Books 质感 × Vibrancy 光学玻璃 × 微 3D 精装书」重构 UI 时，Viva 页面层实际无法原生提供的视觉效果、当前 Ardea 的近似方案，以及其中属于“Viva 已有但本次未采用”的能力，避免把实现取舍误记为框架缺失。

| 设计稿效果 | Viva v0.7.1 原生支持 | 当前 Ardea 处理 |
| :--- | :--- | :--- |
| 面板级 `backdrop-filter: blur(28px) saturate(185%)` | 缺失（无跨端半透明背景采样/模糊/饱和度滤镜） | 半透明 Token + 细边框/内高光/投影近似 |
| `blur(95px)` 超大半径环境光球 | 缺失（仅有位图离线高斯模糊，无矢量/区域实时模糊） | `FillGradient` 透明度衰减光斑近似 |
| 600ms 环境光随当前书封 900ms 平滑过渡 | 无主题/渐变自动补间 | 按深浅主题静态取色，书封联动过渡未实现 |
| 3D 书封 `perspective + rotateY/rotateX` 侧转与悬停抬升 | 缺失（仅有 2D `Pose.Rotate` + 等比 `Scale`） | 2D 自绘书脊/页边条纹/高光 + 悬停斜向流光 |
| 书页切面 `rotateY(72deg)` 真实厚度面 | 缺失（同上） | 右侧 9px 静态竖纹条近似 |
| `box-shadow: inset 0 1px 0` 与多层自定义外阴影 | 部分缺失（Box 只有四档 elevation；`Canvas.Shadow` 支持单层外阴影，无 inset） | Draw 中画 1px 顶部高光线 + `ShadowSM/MD` |
| 引文核验翠绿光扫 | 可用 `Canvas.PlayOnce`/`RequestFrame` 自绘，无内置现成组件 | 未接入产出核验流程 |
| 滑出式磨砂抽屉、绝对定位悬浮顶栏 | **已有** `ui.Drawer`（`base/drawer.go:30-59`）、`Box.Absolute`、`Box.Pose/Glide` | 沿用 Inspector Splitter 分栏与普通 Row 顶栏（实现取舍，非框架缺失） |

### 5.1 逐面板背景滤镜（`backdrop-filter: blur(...) saturate(...)`）
- **现象与源码依据**：
  - Viva 没有 `backdrop-filter`、面板级背景采样模糊或底层像素饱和度滤镜。
  - `gfx.GaussianBlurBitmap`（`gfx/bitmap_blur.go:19`）只对离线 `Bitmap` 做高斯模糊；`gfx.Canvas.DrawBackdrop`（`gfx/canvas.go:1432-1468`）只是把位图垫在所有图元下方，不做实时背景模糊。
  - 系统材质仅 Windows 专属的整窗 `app.Config.WindowBackdrop`（`app/app.go:147-174`、`app/backdrop.go:11-39`：`BackdropMica` / `BackdropMicaAlt` / `BackdropAcrylic`），非跨平台、不能作用于单个面板，也不支持 `saturate(185%)` 一类的色彩矩阵调节。
- **影响**：
  - `--glass-sidebar`、`--glass-bar`、`--glass-drawer`、模态框与引文预览卡无法对下方滚动内容做真实模糊透底；顶栏下方滚过的内容、滑出抽屉下的正文都不会产生「玻璃透底景深」；玻璃后方的颜色不会被提亮饱和。
  - 3D 光学玻璃图谱节点同样无法折射后方的连线与背景光球。
- **Ardea 绕过方案**：
  - `GlassSurface` / `DrawAmbient`：半透明 RGBA 底色 + 1px 边框 + Draw 顶部 1px 内高光线 + `ShadowSM/MD`，并在根画布绘制两团 `FillGradient` 环境光晕提供视觉景深。
  - 不采样真实背景像素，因此滚动内容在玻璃下方时只是颜色叠加而非模糊。
- **期望上游支持**：
  - 为 `base.Box` 提供 `BackdropFilter(blur, saturation)`，或在 `gfx.Canvas` 提供跨端的区域背景模糊/颜色矩阵滤镜原语（macOS `NSVisualEffectView` / Windows backdrop / Linux 合成回退）。

### 5.2 超大半径 `blur(95px)` 高斯环境光球
- **现象与源码依据**：
  - Viva 没有对任意矢量图形/区域施加 `filter: blur(95px)` 的实时高斯模糊图层；`GaussianBlurBitmap` 只作用于离线位图，`gfx.Canvas.Shadow` 只生成圆角矩形的投影，均不能给大尺寸彩色渐变形状做 95px 级柔化。
  - 主题 Token 是 `BuildTheme` 生成的静态调色板快照，`Box.Transition()` 只过渡 `Look` 的状态属性（Background / Border / Color / Ring / Opacity / Shadow，见 `base/style.go:218-236`）；Canvas 渐变与主题 Token 不会自动随选中书封做 `900ms` 补间。
- **影响**：
  - 两团环境光球无法获得真正高斯衰减的光学扩散，只能用渐变透明度衰减近似，边缘观感偏硬。
  - 选中/正在精读书籍的封面主色变化时，环境光无法自动在 `900ms` 内平滑过渡到对应 `--ambient-c1/--ambient-c2`。
- **Ardea 绕过方案**：
  - `ui/views/ambient.go` 用两次 `Canvas.FillGradient`（大半径圆角填充 + 透明度衰减）模拟光晕；当前按深浅主题取固定环境色，书封联动过渡尚未实现（后续可用 `Canvas.Animate` + `RequestFrame` 手动补间）。
- **期望上游支持**：
  - 提供 Canvas 区域高斯模糊，或对渐变停靠色/主题色做可动画过渡的辅助 API。

### 5.3 真正的 CSS 3D 透视变换（`perspective` + `rotateY` / `rotateX` / `preserve-3d`）
- **现象与源码依据**：
  - `gfx.Pose`（`gfx/pose.go:10-22`）与 `Box.Pose`（`base/style.go:~267`）仅支持 `Offset`、等比 `Scale`、`Fade` 与平面 Z 轴 `Rotate`（弧度）；没有 X/Y 轴旋转、透视投影矩阵或非等比缩放。
  - `gfx.LabelQuad` 的透视变形仅在 macOS 后端支持，Windows 会退回轴对齐绘制（参见本文 §4.2）。
- **影响**：
  - 设计稿的展台书封 `154×220 rotateY(-12deg) rotateX(2deg)`、网格书封 `146×210 rotateY(-5deg) rotateX(1deg)`、悬停 `translateY(-7px) rotateY(-12deg) rotateX(2.5deg)`、右侧书页切面 `rotateY(72deg)` 无法以真实 3D 透视渲染。
  - 书本缺少真正的透视缩短、厚度面与悬停侧转抬升过渡。
- **Ardea 绕过方案**：
  - `drawBookCoverDepth` 在 `DrawOver` 中 2D 自绘：14px 书脊渐变、9px 书页竖纹、顶部高光、底部圆角阴影；悬停时用 `Canvas.Now()` 驱动 650ms 斜向光泽扫过并调用 `RequestFrame()`（仅悬停扫光期间请求帧）。
  - 未实现真实位移抬升；Viva 的 `Box.Pose` 可做 2D 位移与轻微平面旋转，本次未接入。
- **期望上游支持**：
  - `Pose` / Canvas 支持 3D 透视变换（至少 `RotateX` / `RotateY` + perspective，或完整 3D 矩阵）。

### 5.4 CSS `inset` 内阴影与自由多层投影参数
- **现象与源码依据**：
  - `Box.Shadow(level)`（`base/box.go:349`）只接受四档 `gfx.ShadowLevel` 预设（`gfx/canvas.go:99-125`）。
  - `gfx.Canvas.Shadow`（`gfx/canvas.go:1496`）可以传单层 `ShadowStyle{OffsetX, OffsetY, Blur, Spread}`，但仍是外阴影，`ShadowStyle` 没有 `inset` 参数；声明式 Box 不能直接声明多层自定义外阴影，只能手动在 Draw 里多次调用。
- **影响**：
  - 设计稿要求的 `inset 0 1px 0` 玻璃边缘内高光、多层柔和长投影（如 `0 12px 32px + 0 2px 6px`）无法作为真实内阴影/多层阴影渲染；内壁缺少柔和下沉渐变。
- **Ardea 绕过方案**：
  - `GlassSurface` / `PaperSurface` 在 `Draw` 中画 1px 顶部 `BorderSpec` 高光线并叠加 `ShadowSM` / `ShadowMD` 档位；卡片内边高光为硬 1px 线而非内阴影渐变。
- **期望上游支持**：
  - `Box.InsetShadow(...)` 或多层/自定义 `ShadowStyle` 列表；支持 inset 阴影绘制。

### 5.5 需应用层手动补间、本次未实现的效果（非底层缺失）
- **环境光 900ms 随书封平滑过渡**：需在应用层做颜色混合 + `Canvas.Now()`/`RequestFrame()` 补间；当前 Token 按深浅主题静态取值。
- **引文核验翠绿柔光带从左向右扫过纸面**：可用 `Canvas.PlayOnce`（`gfx/motion.go:737`）或 `Now()/RequestFrame()` 自绘，当前未接入「核验全部引文」流程。
- **Viva 已有但本次重构未采用的能力**（属于实现取舍，不是框架缺失）：
  - `ui.Drawer`（`ui/facade.go:333`、`base/drawer.go:30-59`）原生支持侧边覆盖式抽屉、遮罩与滑入动画；当前检视器仍使用分栏 Splitter，右侧面板会压缩正文宽度而非覆盖滑出。
  - `Box.Absolute`（`base/absolute.go:30`）支持绝对定位悬浮顶栏；当前顶栏位于正常布局行中，主画布内容从其下方开始而非滚动穿过玻璃栏下方。
  - `Box.Pose` / `Box.Glide`（`base/style.go`）可用于悬停抬升与布局变动滑动；当前未用于书封悬停位移。
  - `Box.TransitionWith(gfx.Motion)` + `gfx.CubicBezier(0.22,1,0.36,1)` 可统一设计稿缓动曲线与时长分级；当前 `Interactive()` 使用默认主题 Transition 时长。
