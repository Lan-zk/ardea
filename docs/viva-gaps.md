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
