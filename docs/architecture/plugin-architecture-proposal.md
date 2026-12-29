# Ardea 插件架构设计提案（草案 v0.1）

> 状态：草案，供评审。本提案不改动现行架构规范（`docs/architecture/design.md`）与任何代码；定稿后再回写规范。
>
> 阅读提示：文中第一次出现的外文词或专有名词都用白话说清楚它指什么。

## 摘要

主程序守住四样东西：真相文件、原文溯源（锚点）、本地存储与检索、知识编译流程。这四样不拆成插件。

其余"跟外部世界打交道、而且又大又重"的能力，交给独立的插件程序来做，按需启动，用完退出：

| 角色 | 干什么 | 现在的状态 |
| :--- | :--- | :--- |
| 解析插件（parser） | 把一个输入文件（PDF、扫描版 PDF、docx……）变成内核能读的结构化文本 | 已有协议和一个 Python 参考实现；本次扩展"能力标签 + 自动路由" |
| 产物插件（producer） | 把内核准备好的、已核对过出处的内容排成成品文件（如 `.pptx`） | 新增 |
| 阅读插件（viewer） | 在桌面端一个通用画面区里把某类文件画出来（PPT、PDF、docx、音视频……） | 新增 |

主程序里不内置 PPT、PDF、音视频的渲染器，只保留一个能显示图像帧并转发鼠标键盘事件的通用画面区。不装插件时，主程序体积和内存不变；装了插件不打开就不跑，删掉插件目录即卸载。

---

## 1. 现在是什么样：哪里已经有边界，哪里还写死

### 1.1 已经存在的解析插件协议

`internal/parser/plugin_host.go` 已经实现了一条外部插件通道：

- 插件是**独立可执行程序**（任意语言），宿主（Ardea 主程序）用标准输入/输出按行收发 JSON-RPC 2.0 消息，插件的标准错误输出当进度信息；
- 插件实现两个方法：`plugin.describe`（自我介绍）和 `plugin.parse`（把源文件转成规范文档 IR）；
- 宿主给每次调用设超时（`timeout_sec`，默认 5 分钟，见 `internal/parser/plugin_host.go`），插件返回的文档或文件大小上限 256 MiB（`maxPluginOutputBytes`）；
- 宿主校验插件交回的文档结构（块、节、脚注引用一致性），并调用 `anchor.Normalize` 归一化文本；
- 配置写在 `ardea.toml` 的 `[plugins.<名字>]` 段，字段为 `command`、`args`、`extensions`、`timeout_sec`（`internal/model/config.go` 的 `PluginEntry`）；
- 参考实现在 `plugins/parser-docling/`（Python）。

规范文档 IR（Intermediate Representation，中间表示，下文简称"文档 IR"）定义在 `internal/model/document.go` 的 `CanonicalDocument`：书、修订（同一本书的某一次解析结果）、节、块、脚注、警告，带稳定 ID 和原文位置映射。

### 1.2 四处写死的地方

1. **扫描版 PDF 的补救只认 `docling` 这个名字**。`internal/service/service.go:389-393`：内置解析器 `pdfium` 发现文字太少后，代码显式去找名字叫 `docling` 的插件再解析一遍。判断依据是 `hasLowTextWarning`（`internal/service/service.go:1276`），对警告文字做字符串包含匹配 `"Little text extracted"`；警告文案本身（`internal/parser/pdfium.go:233`）写着 `Try --parser docling.`。
2. **`plugin.describe` 里的 `capabilities`（能力标签）字段宿主没有读**。宿主只解析了 `name`、`version`、`extensions`（`internal/parser/plugin_host.go`）。
3. **"产出"页的 PPT 只是占位**。`ui/views/store.go` 的 `OutputDoc` 只有三种写死的类型：`md`、`ppt`、`outline`。`ui/app.go:1051-1071` 生成 PPT 产出时只放一张幻灯片，内容是把回答按行切分成要点。导出时（`ui/app.go:1121`，`views.ExportOutputFile`）一律写成 Markdown 文本，PPT 写成 Marp 格式的 Markdown。
4. **桌面端没有按文件类型显示原件的能力**。`ui/views/outputs_view.go` 右侧面板只有写死的三种文本渲染分支；`ui/views/reader_view.go` 只显示解析后的文本段落。`internal/export` 也只有 HTML 和 Obsidian 两种导出。

---

## 2. 目标与非目标

### 目标

- 用同一套插件机制（同一份配置、同一套进程管理、同一个描述格式）承载三类角色：解析输入、产出成品、显示文件；以后能加新角色，但加角色要经过设计评审。
- 主程序安装体积与常驻资源占用不随插件数量增长：主程序不加第三方运行时或解码库；插件不装就没有、不用就不跑。
- 不破坏现有行为与数据：老的解析插件不改也能继续用；现有 `md`/`outline`/`ppt` 产出数据照常能打开；现有命令行与接口不删。
- 缺插件时明说原因，不悄悄降级、不假装有能力（延续 `AGENTS.md` 的"禁止静默降级"）。

### 非目标

- 不做"一切皆插件"。内核里的锚点、存储、构建流程、提示词与模板管理不拆成插件（见 §8）。
- 不做插件市场、自动下载或自动安装。插件由用户自己安装并在 `ardea.toml` 里声明；宿主不替用户做"信任这个程序"的决定。
- 不做通用事件钩子或脚本扩展点（比如让插件改界面、改问答流程）。
- 本提案不实现音视频播放，只为它留出位置（见 §7）。

---

## 3. 不变的内核（"底座"）

以下七项是内核不变量；任何插件都不能绕过，改插件也不需要碰它们。

| 内核层 | 内容 | 为什么必须在内核 | 代码位置 |
| :--- | :--- | :--- | :--- |
| 1. 真相目录与缓存分界 | `sources/sha256/…`（原件）、`build/doc-ir/…`（文档 IR）、`wiki/`、`schema/`、`curation/` 是真相文件；`.ardea/`（`meta.sqlite`、`bleve/`、`vectors.hnsw`、锁、墓碑、`workspace.json`）是可丢弃重建的缓存 | 一切可重建才敢放心重构；真相归用户可备份可搬走 | `docs/architecture/design.md` §3.1、`internal/library/` |
| 2. 文档 IR 与解析器接口 | 所有内容先变成带稳定块 ID、可回投原文位置（`NormToRaw`）的 `CanonicalDocument`；内置和外部解析器实现同一个 `Parser` 接口（`internal/parser/parser.go`） | 下游（锚点、卡片、Wiki）只认这一种格式，换解析器不影响下游 | `internal/model/document.go:89`、`internal/parser/parser.go` |
| 3. 锚点与引文 | 每段引文有稳定 `anchor_id`、逐字原文、位置；状态只有 `active`/`needs_review`/`orphaned` 三种；模型写 `{{quote:a_xxx}}` 占位符，由程序按原文回填；`VerifyQuoteInBlock` 校验；失效引文隔离标注 | 溯源防幻觉的根基；不能让模型或插件自己声称"引文正确" | `internal/anchor/`、`docs/architecture/contracts.md` |
| 4. 知识编译与人类主权 | S1 节卡片 → S2 概念合并 → S3 主题图 → S4 Wiki 编译；`section_hashes` 与 `locked` 保护人工编辑段落；页面类型、提示词、别名/合并/置顶规则用文件扩展 | 知识产出质量和人类对 Wiki 的所有权 | `internal/pipeline/`、`internal/wiki/`、`schema/`、`curation/` |
| 5. 存储与检索 | SQLite + Bleve（gse 分词 + 二元组 + 概念）+ 纯 Go HNSW 向量索引，RRF 融合；向量空间元数据校验；真实模型闸门 | 混合检索效果与数据血缘 | `internal/storage/`、`internal/service/service.go` |
| 6. 安全与并发 | `.ardea.lock` 单写入锁、书籍删除墓碑、凭据只存 `.ardea.credentials.toml`（0600）、同源凭据校验、预算与缓存 | 本地单写入者安全与密钥隔离 | `internal/library/`、`internal/service/service.go`、`internal/llm/` |
| 7. 入口壳 | CLI、HTTP/SSE 接口、MCP、Viva 桌面端都只做薄壳，核心逻辑在 `internal/service`；插件协议由内核统一实现，各入口不各自发明插件调用 | 行为一致，不出现四套插件逻辑 | `cmd/ardea/`、`cmd/ardea-desktop/`、`internal/api/`、`internal/mcp/`、`ui/` |

新增的产物目录 `artifacts/` 归属第 1 层（真相数据），见 §6。

---

## 4. 统一的插件模型

### 4.1 什么是插件

- 一个**独立可执行程序**（Python、Node、Go 单文件、原生二进制都可以），装在自己的目录或虚拟环境里，不在 Ardea 安装包内。
- 插件目录根部放一份清单文件 `plugin.json`，写清身份、版本、能干什么、怎么启动。宿主读清单就能知道每个插件能做什么，不必先启动进程。
- 宿主按需启动它，用标准输入/输出按行收发 JSON-RPC 2.0；标准错误输出作为进度和日志（沿用现有解析插件的约定）。解析和产物是一次性进程，干完就退出；阅读会话在文件打开期间保活。
- 插件通过宿主传入的路径和参数工作；不直接打开 `.ardea` 数据库，不拿大模型密钥。宿主校验它交回的每个结果。
- "安装"= 把程序放到自己的目录，并在 `ardea.toml` 里写一段 `[plugins.<名字>]` 配置指向清单；"卸载"= 删目录、删配置。

### 4.2 角色（role）

**角色**是"插件替宿主干哪一类活"。每类活由内核定义一份契约：方法名、入参、出参、校验规则。同一个插件可以在清单里声明多个角色（常见情况是一个插件只做一种）。

| 角色名 | 契约方法 | 生命周期 |
| :--- | :--- | :--- |
| `parser` 解析 | 启动握手 `plugin.initialize`（旧插件为 `plugin.describe`）、`plugin.parse` | 一次导入一个进程，完成即退 |
| `producer` 产物 | `plugin.initialize`、`artifact.produce` | 一次生成一个进程，完成即退 |
| `viewer` 阅读 | `plugin.initialize`、`viewer.open`、`viewer.event`、`viewer.frame`、`viewer.close` | 打开文件期间保活，关闭或闲置超时退出 |

以后要加新角色（例如"整库导出器"），只需新增一份契约和宿主里的挂点，已有三种角色不受影响。但新角色要经过评审，不是开放任意钩子。

### 4.3 插件清单与启动握手

新版插件目录根部放一份 `plugin.json`，`ardea.toml` 里只需指向这份清单：

```toml
[plugins.producer-pptx]
manifest = "plugins/producer-pptx/plugin.json"
```

`manifest` 可以是相对 `ardea.toml` 所在目录的路径，也可以是绝对路径；插件进程的工作目录固定为清单所在目录，`command`、`args` 里的相对路径都相对它解析。配置段名必须等于清单里的 `id`，不一致时拒绝加载并说明原因。

清单内容示例（一个 PPT 产物插件）：

```json
{
  "manifest_version": 1,
  "id": "producer-pptx",
  "name": "PPT 产物生成",
  "version": "0.1.0",
  "api_version": 1,
  "protocol_version": 2,
  "entrypoint": {
    "command": "uv",
    "args": ["run", "--project", ".", "ardea-producer-pptx"],
    "timeout_sec": 300
  },
  "roles": [
    {
      "kind": "producer",
      "outputs": [
        {
          "format": "pptx",
          "media_type": "application/vnd.openxmlformats-officedocument.presentationml.presentation",
          "accepts": ["slide-deck@1"]
        }
      ],
      "capabilities": ["layout"]
    }
  ],
  "permissions": []
}
```

另外两种角色的写法：

- 解析角色：`{"kind": "parser", "extensions": [".pdf", ".docx"], "capabilities": ["ocr", "layout", "footnotes", "tables"]}`
- 阅读角色：`{"kind": "viewer", "media_types": ["application/vnd.openxmlformats-officedocument.presentationml.presentation"], "extensions": [".pptx"], "capabilities": ["frames"]}`（`anchors`、`playback` 为可选能力）

字段含义：

- `id`：小写标识，配置里唯一；`name`：显示名；`version`：插件自身版本，会记进修订信息和产物清单，便于追溯。
- `manifest_version`：清单格式版本，仅当清单结构出不兼容变化时才加 1。
- `protocol_version`：进程间通信协议版本。新插件为 `2`；没有清单的旧插件按 `1` 处理。
- `api_version`：宿主接口主版本。同一主版本内只允许向后兼容的新增（新方法、新可选字段）；宿主遇到自己不认识的主版本，拒绝加载并明确提示"该插件需要更新版本的 Ardea"，不做半懂不懂的尝试。
- `entrypoint`：启动命令、参数、超时（秒）。
- `roles`：角色列表，每项写明角色类型和能力标签。能力标签是短词，词表由内核按角色维护（解析：`ocr`、`layout`、`footnotes`、`tables`；产物：`layout` 等；阅读：`frames` 必选，`anchors`、`playback` 可选）。不认识的标签忽略，不报错。
- `permissions`：插件要用的宿主特权接口名列表。本提案第一版没有开放特权宿主接口，先约定为空数组（见 4.6）。

**启动握手 `plugin.initialize`**：每次真正启动新版插件进程后，宿主先发这个请求，再做该角色的具体工作：

```json
{
  "jsonrpc": "2.0",
  "id": 1,
  "method": "plugin.initialize",
  "params": {
    "host": {"ardea_version": "0.9.0", "api_version": 1, "protocol_version": 2},
    "plugin": {"id": "producer-pptx", "version": "0.1.0"},
    "cache_dir": "/abs/path/<库根>/.ardea/plugin-data/producer-pptx"
  }
}
```

插件应答：

```json
{"id": "producer-pptx", "version": "0.1.0", "api_version": 1, "protocol_version": 2}
```

宿主拿应答和清单、自己的协议版本逐项核对；不一致就结束进程并报错（防止配置指到了别的可执行文件）。`cache_dir` 是宿主给每个插件准备的可丢弃缓存目录（`.ardea/plugin-data/<id>/`），插件想存缩略图或转换中间文件可以放这里，宿主清理 `.ardea` 时一并清掉，不算真相数据。

**兼容旧插件**：不要求清单。`[plugins.docling] command/args/extensions/timeout_sec` 写法保持原样；宿主启动后调用旧的 `plugin.describe`，没有 `roles` 就按 `protocol_version: 1` 的解析插件对待（顶层 `extensions` 是支持的扩展名，`capabilities` 缺省为空），自述结果缓存到 `.ardea/plugin-cache.json`。新版插件的能力直接来自清单，不需要这份缓存。`plugin.parse` 的请求、返回格式和现有文档 IR 都不变。

### 4.4 宿主怎么选插件

1. 用户明确指定时永远优先（如 `--parser <名字>`、用户手动选择产物格式）。
2. 否则按角色 + 类型匹配（扩展名、媒体类型或产物格式），再按所需能力标签收窄；多个候选时匹配标签多者优先，其次按配置声明顺序。
3. 一个都匹配不上时，明确说明缺什么能力、可以怎么补（例如"未安装能显示 PPTX 的阅读插件"），不悄悄换成别的，也不假装成功。

### 4.5 信任边界

插件是用户自己安装的普通程序，以当前用户权限运行，操作系统层面没有沙箱。宿主能保证的是：

- 不向插件提供大模型密钥或凭据文件；
- 不提供绕过锁和校验、直接修改真相层的接口；
- 校验插件交回的每个结果（文档 IR 结构、产物路径不能越出指定目录、大小上限、帧大小上限）；
- 不自动下载、自动安装任何插件。

宿主不能阻止一个恶意插件直接去写磁盘上的文件——**装插件就等于信任这个插件**。这一点要说清楚，不靠"签名"或"权限列表"制造虚假的安全感。

### 4.6 本版不开放的宿主接口

契约上只允许插件应答宿主请求，第一版不开放"插件反过来请求宿主"的调用（比如让插件弹窗问用户问题、让插件让宿主打开某个界面）。将来确实需要时，按两个规矩加：方法名必须在清单的 `permissions` 里声明、宿主核对后才响应；插件发起的请求用字符串 ID，与宿主发起的数字 ID 请求分行，老宿主能忽略而不出错。原生进程的文件和网络访问本来也无法由宿主完全限制，这一点沿用 §4.5 的诚实说明。

---

## 5. 角色一：解析插件（扩展现有协议）

`plugin.parse` 的请求和返回格式保持不变（`source_path`、`book_id`、`revision_id`、`options` 入参；返回文档 IR、内联 JSON 或 `doc_ir_path`）。本次改两处：

### 5.1 用机器可读的标记代替字符串匹配

`CanonicalDocument` 增加可选字段 `quality_flags`（字符串列表，`omitempty`，不改现有 `schema_version: "1"`，旧文档照常读）。内置 `pdfium` 在提取字数过少时写入 `"low_text"`，同时保留现有警告文案（文案改为不点名具体插件）。`service` 判断是否需要补救解析时改查这个标记，删掉 `hasLowTextWarning` 对 `"Little text extracted"` 的字符串包含匹配。

### 5.2 用能力标签路由代替写死的 `docling`

自动导入流程改为：

1. 按扩展名用内置解析器解析（现有逻辑不变）；
2. 若结果带 `low_text` 标记：在已配置插件里找声明了 `parser` 角色、支持该扩展名、带 `ocr` 标签的候选；按 §4.4 规则选一个；
3. 用它重新解析成新修订（沿用现有"新修订 ID + 字符数更多才采纳"的规则）；采纳后记录该插件的名字和版本为修订的解析器信息；
4. 若没有候选：保留原结果和原警告（提醒用户可配置带 OCR 能力的解析插件）。

插件自己的解析结果若也带 `low_text`，只保留警告，不再自动换下一个插件重试，避免循环。这样无论插件叫 `docling`、`mineru` 还是别的名字，只要清单里声明了 `parser` 角色、对应扩展名和 `ocr` 标签，写进 `ardea.toml` 就能被自动选中，内核不用改代码。

---

## 6. 角色二：产物插件

### 6.1 产物是什么、放在哪

**产物**是用户要拿走的成品文件（如 `.pptx`），外加一份同目录的清单 `artifact.json`，记录它由哪次问答、引用了哪些原文锚点生成。

产物放在库根目录的 `artifacts/<产物 ID>/`，与 `sources/`、`wiki/` 同级，属于真相数据：

- 用户可以自由复制、备份、删除；`ardea reindex` 不清理它，`.ardea/` 只按需保存可重建的查找索引；
- 宿主先让插件写到暂存目录 `.ardea/staging/artifacts/<ID>/`，全部校验通过后写清单并整体改名到 `artifacts/<ID>/`；失败则删掉暂存目录，不留半成品。

```
artifacts/art_20261218_7f3a/
  artifact.json
  deck.pptx
```

`artifact.json` 示例：

```json
{
  "schema_version": 1,
  "artifact_id": "art_20261218_7f3a",
  "title": "奥古斯丁论爱的秩序",
  "media_type": "application/vnd.openxmlformats-officedocument.presentationml.presentation",
  "primary_file": "deck.pptx",
  "files": [
    {
      "path": "deck.pptx",
      "media_type": "application/vnd.openxmlformats-officedocument.presentationml.presentation"
    }
  ],
  "producer": {"plugin": "ardea-producer-pptx", "version": "0.1.0"},
  "content_schema": "slide-deck@1",
  "sources": {
    "thread_id": "thr_…",
    "wiki_slugs": ["concept/爱的秩序"],
    "anchor_ids": ["a_8f31c29b", "a_51c0e7d2"]
  },
  "created_at": "2026-12-18T10:00:00Z"
}
```

- 宿主生成清单，插件不写清单。
- `sources.anchor_ids` 在生成时由宿主核对存在且为 `active`；之后锚点若迁移为 `needs_review` 或 `orphaned`，清单不改写历史，界面可据此提示"引文已变化，建议复核"（沿用锚点三态语义）。

### 6.2 分工：内核准备已校验的内容包，插件只负责排版

插件不调用大模型，不读库，不拿密钥。原因：

- 问答流程本身已经产出答案和合法引用（`active` 锚点）；内容里若出现直接引文，也由内核按 `{{quote:a_xxx}}` 占位符**按原文逐字回填**再由程序核对；
- 插件只把内核交来的内容包排成文件，换插件只是换版式和视觉模板，不换知识内容，出处链条不断；
- 排版是确定性的，不需要联网，不产生额外模型费用。

内容包是带版本号的 JSON（如 `slide-deck@1`）：

```json
{
  "title": "奥古斯丁论爱的秩序",
  "slides": [
    {
      "title": "核心命题",
      "bullets": ["爱是朝向某物的运动", "秩序源于爱的排序"],
      "notes": "讲者备注……",
      "cites": ["a_8f31c29b"]
    }
  ],
  "sources": [
    {"anchor_id": "a_8f31c29b", "book_title": "上帝之城", "page_label": "p. 412"}
  ]
}
```

要点和备注是模型写的归纳（与现有问答行为一致）；直接引文则来自内核回填的原文。内核不改现有引用链。

### 6.3 协议：`artifact.produce`

启动进程后先按 §4.3 完成 `plugin.initialize` 握手，再发任务请求。宿主请求：

```json
{
  "jsonrpc": "2.0",
  "id": 1,
  "method": "artifact.produce",
  "params": {
    "artifact_id": "art_20261218_7f3a",
    "format": "pptx",
    "content_schema": "slide-deck@1",
    "out_dir": "/abs/path/<库根>/.ardea/staging/artifacts/art_20261218_7f3a",
    "options": {"locale": "zh-CN", "theme": "default"},
    "content": { "title": "…", "slides": ["…"], "sources": ["…"] }
  }
}
```

进度通知（插件发给宿主）：`artifact.progress`，参数 `{"percent": 40, "message": "排版第 3/8 页"}`。

插件返回：

```json
{
  "files": [
    {
      "path": "deck.pptx",
      "media_type": "application/vnd.openxmlformats-officedocument.presentationml.presentation",
      "primary": true
    }
  ],
  "warnings": []
}
```

宿主校验：文件路径必须是 `out_dir` 内的相对路径（不能是绝对路径、不能有 `..`），文件确实存在，至少有一个 `primary`；总大小有上限（可配置，例如 512 MiB）。通过后写 `artifact.json` 并整体原子改名。

### 6.4 与现有"产出"页的关系

- `md`、`outline` 两种文本产出保持现状（内置渲染和编辑）。
- 问答结果选择"PPT"产出时：若清单里有能接收 `slide-deck@1`、输出 `pptx` 的产物插件，就调用它生成真实 `.pptx` 产物，产出页显示该产物；点击打开走 §7 的阅读插件。
- 若没装这样的插件：保留今天的 Marp Markdown 文本产出，但界面明确标注"已生成 Markdown 版（未安装 PPT 产物插件）"，不假装有 `.pptx`。
- 参考实现：`plugins/producer-pptx`（Python，使用 `python-pptx`，MIT 许可；只装在插件自己的环境里，不进主程序）。

---

## 7. 角色三：阅读插件

### 7.1 为什么需要

桌面端不内置 PPT、PDF、docx、音视频的解码与渲染器。主程序只保留一个**通用画面区**：它显示插件送来的一帧位图图像，并把用户的鼠标、键盘、滚轮和大小变化事件转发给插件。解码、翻页、缩放、绘制全部在插件里。

没装对应阅读插件时：界面直说"该文件类型需要安装阅读插件"，并给一个"用系统默认程序打开"的按钮（交操作系统打开，主程序不嵌入任何解码器）。

### 7.2 会话生命周期

- 用户打开产物或文件时启动插件的阅读进程，先完成 §4.3 的握手，再打开文件；查看期间保持存活。
- 切换文档、关闭面板、闲置超时（如 10 分钟，可配置）、退出应用时结束进程；结束后先发关闭请求，超过宽限时间（如 2 秒）强杀。
- 插件崩溃时界面报错，允许重试或重新打开；不影响库数据和主程序。

### 7.3 消息约定

宿主发 `viewer.open` 请求：

```json
{
  "jsonrpc": "2.0",
  "id": 1,
  "method": "viewer.open",
  "params": {
    "path": "/abs/path/artifacts/art_20261218_7f3a/deck.pptx",
    "media_type": "application/vnd.openxmlformats-officedocument.presentationml.presentation",
    "viewport": {"width": 760, "height": 480, "scale": 1},
    "options": {"theme": "dark", "locale": "zh-CN"},
    "locate": {"page_label": "", "anchor_id": ""}
  }
}
```

插件返回基本信息：`{"title": "奥古斯丁论爱的秩序", "pages": 8}`（`pages` 可省略）。

插件发 `viewer.frame` 通知（每次重绘送一整帧）：

```json
{
  "jsonrpc": "2.0",
  "method": "viewer.frame",
  "params": {
    "seq": 1,
    "width": 760,
    "height": 480,
    "image_base64": "iVBORw0KGgo…"
  }
}
```

- 帧是 PNG 位图，单条消息上限 16 MiB，超限帧被拒收并报错。
- 文档类内容翻页频率低，按行 JSON + base64 图像足够简单可靠。
- 视频等高频画面留一个可选能力 `binary_frames` 做二进制帧通道，本期不实现。

宿主发 `viewer.event` 通知，转发输入：

```json
{
  "jsonrpc": "2.0",
  "method": "viewer.event",
  "params": {"type": "pointer", "action": "click", "x": 120, "y": 340, "button": "left"}
}
```

事件类型：`resize`、`pointer`（`move`/`down`/`up`/`click`/`wheel`）、`key`。插件自己在画面里画工具栏、处理翻页缩放，宿主只在外面提供标题栏和关闭按钮，避免每个插件都要和宿主约定一套控件。

宿主结束会话时发 `viewer.close` 请求；插件应答后退出。

可选能力 `anchors`：如果阅读插件能识别文档里的锚点标记，用户点击后可给宿主发 `viewer.anchor_click`（参数 `anchor_id`），宿主打开原典阅读窗口跳到对应引文。首期可不实现。

插件拿到的是只读文件路径，没有写回接口。以后看原书 PDF 页面（阅读器的"原页"视图）也可复用这个角色，不影响现有锚点流程。

### 7.4 音视频等媒体（本期只留位置）

同一角色下，后续可以有两种扩展方式，由清单里声明的 `playback` 能力区分：

- 插件自己播放，宿主发 `play/pause/seek` 控制事件并显示插件送来的画面/状态；
- 或由宿主用系统默认程序打开。

具体协议等要做时再定，不提前写死。

### 7.5 与桌面端界面衔接

- `ui/views/outputs_view.go` 右侧：选中的产出若是带非文本媒体类型的产物，挂通用画面区并启动阅读插件；`md`/`outline` 仍走现有内置分支。
- 桌面端基于 Viva 构建，Viva 本身已有图像显示能力（`ui/elements.go`、`ui/frame.go` 提供图像元素），通用画面区在此基础上加一层输入事件转发。
- `ardea` 命令行或 HTTP 接口产生产物时不需要阅读插件；阅读插件只服务于桌面端显示。

---

## 8. 刻意不做成插件的东西

判断标准：只有当一项能力**体积大、可选、多由第三方提供、需要独立运行时或不同许可证**时，才值得拆成外部进程插件。仅仅为了让代码"看起来模块化"不拆。因此以下保持内核内置或配置化：

- **锚点、引文回填、校验、失锚隔离**：内核不变量，插件不能参与。
- **存储与检索**（SQLite、Bleve、HNSW、RRF 融合、向量空间校验）：数据结构与库目录约定绑在一起，拆出去只增加进程开销和一致性风险。
- **知识编译 S1–S4、页面类型、提示词、别名/合并/置顶规则**：本来就用 `schema/`、`curation/` 下的文件扩展，改文件即可，不需要启动进程。
- **大模型与向量模型提供方**：已是配置驱动的 HTTP 接口，换服务商改配置即可；插件反而拿不到密钥（见 §4.5）。
- **Markdown/大纲的内置渲染、HTML 与 Obsidian 导出**：纯 Go 小功能，保留内置。

---

## 9. 对安装体积与资源占用的影响

- **主程序**：不新增任何第三方 Go 依赖。协议结构体、进程管理、校验都是标准库代码；解析插件宿主已经做了同一套 JSON-RPC 进程通信。桌面端只增加一个通用画面区（Viva 图像元素 + 事件转发）。主程序安装包大小与常驻内存基本不变。插件能力写在清单里，宿主判断"该用哪个插件"时不需要为此启动任何插件进程。
- **插件**：各自装在独立目录/虚拟环境中，主程序不携带；不安装就不存在；安装后不使用就不启动进程；解析与产物插件用完即退；阅读插件只在文档打开期间存在，关闭或闲置即退，并限制同时存在数量（例如每个打开的文档一个）。
- **上限**：沿用并补齐——调用超时、输出与文件大小上限（256 MiB / 512 MiB）、帧大小上限（16 MiB）、插件写入路径限定在暂存目录内。

---

## 10. 实施顺序（每步可单独验收）

**P0 插件清单、握手与解析路由**

- 读取 `plugin.json` 清单（`[plugins.<id>] manifest = "…"` 配置），校验身份、版本与兼容性；实现 `plugin.initialize` 握手；旧式 `command/args` 配置继续走 `plugin.describe` 并缓存自述结果。
- 读取并使用 `capabilities` 标签；加诊断命令（如 `ardea plugins` 列出各插件的角色、能力、版本与兼容状态）。
- `CanonicalDocument` 加 `quality_flags`；`pdfium` 写入 `low_text`；`service` 去掉 `hasLowTextWarning` 字符串匹配；警告文案不再点名 `docling`。
- 用能力标签路由替换写死的 `docling` 分支（候选来自清单；旧插件来自缓存的自述）。
- 验收：现有 `docling` 配置一词不改仍能自动补救扫描版 PDF；换一个名字不同、清单带 `ocr` 的假插件也能被自动选中；旧格式插件仍可用；清单与运行进程身份不符时被拒绝。

**P1 产物**

- `artifacts/` 目录、清单、暂存与原子落盘、宿主机校验。
- 插件宿主支持 `artifact.produce`；问答流程生成 `slide-deck@1` 内容包；产出页展示产物条目；无产物插件时保留并明确标注 Marp Markdown 兜底。
- 参考产物插件 `plugins/producer-pptx`。
- 验收：从一次带引用的问答生成 `.pptx`，清单记录其锚点；卸载插件后产出页明确回到标注了原因的 Markdown 版。

**P2 阅读**

- 阅读会话协议（`viewer.open`/`viewer.event`/`viewer.frame`/`viewer.close`）、闲置超时、崩溃处理；
- 桌面端通用画面区（Viva 图像 + 输入事件转发）；按媒体类型选阅读插件；"用系统默认程序打开"兜底；
- 参考阅读插件 `plugins/viewer-pptx`（具体渲染方案另定，可选用外部转换工具或插件环境内的库）。
- 验收：点击 `.pptx` 产物能翻页查看、鼠标键盘有响应；关闭或闲置后进程退出；未装阅读插件时给出明确提示。

**P3 以后**

- 音视频、原书页面查看、PDF/docx 阅读插件按需增加；出现明确需求再评审新角色。

---

## 11. 需要你拍板的几个选择

1. **产物目录**：`artifacts/` 与 `sources/`、`wiki/` 平级、算库内真相（`reindex` 不动、可备份、可删），是否符合你对库目录的预期？还是希望放到别的位置？
2. **阅读插件首期形态**："位图帧 + 输入事件转发"对文档类阅读够用；没有阅读插件时允许"用系统默认程序打开"作为兜底，可以接受吗？
3. **产物从哪里发起**：首期是否就按"一次问答的产出按钮 → 内容包 → 产物插件"来做，同时让内容包结构保留以后从选定 Wiki 页面/锚点单独生成的可能？
4. **先做哪条线**：先做 P0（改动内核最少，马上让扫描版 PDF 不再写死 `docling`），还是先做 P1+P2 端到端 PPT（更早看到产物与阅读插件的闭环效果）？

---

## 附录：参考 dbx 插件平台的借鉴与取舍

参考对象：本地 `E:\File\self\github\dbx` 仓库的上游 `main`（`t8y2/dbx`，已拉取到提交 `66b089cb0`，2026-12 查看），主要阅读 `plugins/README.md`、`plugins/manifest.schema.json` 和 `crates/dbx-plugin-runtime/src/plugins/` 模块说明。

dbx 是一个数据库桌面工具，它的插件平台规模较大：插件打成带签名和校验和的 `.dbxp` 压缩包（内含清单、可执行程序、图标和网页界面资源），从插件市场安装；插件可以贡献连接类型、工作台页面、结果视图、右键菜单、文件系统、MCP 工具等；后端是常驻子进程（sidecar），前端运行在受限制的内嵌网页框（iframe）里，通过宿主提供的桥接对象调用宿主功能；宿主按清单里的权限声明逐项放行，安装、升级、回滚共用文件锁；官方仓库用 Ed25519 签名（一种公钥数字签名）保证包确实经过仓库审核发布。

Ardea 不需要做到这个规模，但其中几项做法值得拿来：

| 设计点 | dbx 的做法 | 本提案的取舍 |
| :--- | :--- | :--- |
| 先声明、后启动 | 每个插件带一份 `manifest.json`，静态写清身份、版本、贡献点、权限、引擎版本；宿主读清单即可展示和路由，不必先启动插件 | **借鉴**：插件目录放 `plugin.json` 清单，宿主不启动进程就知道角色与能力；暂不做打包，清单和程序都由用户自己放在目录里 |
| 贡献点/角色 | 贡献点很多：连接提供方、工作台、结果视图、右键菜单、文件系统、MCP 工具、命令、菜单等 | **只取三种角色**：解析、产物、阅读；不做菜单注入、不做网页工作台；桌面端只给一块通用画面区 |
| 进程模型 | 每个插件一个常驻子进程，跨标签页共享；宿主与插件双向 JSON-RPC（插件也能回调宿主方法）；支持并发请求、单请求超时、崩溃传播、事件缓冲上限；普通消息按行 JSON（8 MiB 上限），二进制走带 5 字节帧头的独立通道（64 MiB/帧） | **部分借鉴**：保留按行 JSON、标准错误当日志、超时与大小上限；解析与产物坚持"一次性进程，用完即退"以省内存；阅读插件只在文件打开期间存活；第一版不开放插件回调宿主；二进制帧通道留给音视频阶段 |
| 握手与版本 | 启动先 `plugin/initialize`，核对协议版本、插件身份、权限和宿主接口版本；清单格式、通信协议、宿主接口三个版本分开；同一主版本只做可选新增 | **借鉴**：同样分清单格式、通信协议、宿主接口三个版本；启动先 `plugin.initialize`，与清单不一致就结束进程；不兼容主版本直接拒绝并提示 |
| 权限边界 | 细粒度权限（如读连接摘要、只读查询、指定域名联网），特权桥接调用必须声明后才放行；同时明说原生子进程按当前用户权限运行，签名不等于沙箱 | **借鉴其诚实**：第一版不开放特权宿主接口，`permissions` 先留空表；保留声明机制，将来加宿主接口时先声明后放行；不向插件提供密钥 |
| 插件缓存目录 | 宿主给插件自己的数据目录，并给网页界面一个限额的小型键值存储 | **部分借鉴**：只给一个可丢弃的 `cache_dir`（`.ardea/plugin-data/<id>/`），随 `.ardea` 清理；不提供持久键值存储 |
| 安装、升级、卸载 | 安装到插件库，版本不可变，有激活记录可回滚；卸载前销毁插件持有的连接，仍被已保存连接引用时拒绝卸载 | **不照搬**：Ardea 不做安装器，插件由用户自己的工具管理；依赖只做记录（修订记解析器名与版本，产物清单记产生插件），卸载不破坏已有数据，界面只提示哪些能力会因此不可用 |
| 完整性与分发 | 校验和、Ed25519 签名、插件市场目录、开发模式才允许未签名包 | **暂不做**：不在本提案范围内；将来若需要分发，再按"审核与签名分开"的思路设计，本地可信插件始终可用 |
| 开发者工具 | Rust/Go SDK、项目脚手架命令、打包与签名工具、完整示例工程 | **暂不做**：协议很小，照参考插件实现即可；只加 `ardea plugins` 诊断命令 |

一句话总结：借它的"清单静态声明 + 启动握手核对 + 版本分层 + 权限声明诚实 + 插件缓存目录"；不借它的市场、签名包、安装器、网页工作台、双向宿主回调和大规模贡献点。
