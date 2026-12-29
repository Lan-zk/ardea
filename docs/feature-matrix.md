# Ardea 功能矩阵与功能关系详解

> 基线：当前 `main` 分支代码、`docs/` 规范与 `CHANGELOG`（2026-12-28 整理）。
> 本文描述**已实现并可运行**的功能及其相互关系；尚处于提案或未启用状态的能力在文末“现状边界”中单独标注。

---

## 0. 速览：Ardea 是什么

Ardea 是**本地优先的个人藏书知识引擎**：把 EPUB / PDF / Markdown / TXT（以及插件解析的 DOCX 等）文件解析为可逐字溯源的 Canonical Doc-IR，在零向量、零模型调用的前提下建立 SQLite + Bleve 双层词法索引；在有可用大模型时，通过 S1–S4 四阶段编译生成带引文锚点的 Wiki 页面与主题概念图，并在此基础上提供精读、检索、有据问答、研究 Agent、整书导图/矩阵、跨书主题矩阵、可核验的结构化产出与多格式导出。

### 0.1 六条贯穿全部功能的设计前提

| 前提 | 含义 | 对功能关系的直接约束 |
| :--- | :--- | :--- |
| **效果优先于指标** | 知识产出准确、溯源可靠、立场归属清晰优先于工程指标 | 大概念按语义子维度拆 `_d1/_d2` 子页，不做有损压扁；覆盖不足如实报告为 gap |
| **文件为真相，数据库为缓存** | 原文、用户编辑、Schema、Curation、工作区资产是真相；`.ardea/` 索引可删除重建 | `reindex` 必须严格离线可恢复全部索引；Wiki/workspace 不依赖索引存在 |
| **零向量架构** | 无 Embedding、无 HNSW、无向量分片 | 检索 = 词法 + 概念桥接 + 可选有界 LLM 扩词；`build`、`query`、`lint --deep`、`search --expand` 才用模型 |
| **禁止静默降级与幻觉补白** | 不能逐字回投的引文不得为 `active`；未抽样的内容不得判“空白” | 锚点三态 + 引文白名单 + 覆盖状态五维 + 失锚隔离标注 |
| **人工编辑主权** | 用户写过的 Wiki/批注/规则不可被构建覆盖或清除 | `locked`、`section_hashes=="human"`、`curation/*.yaml`、`pins.yaml`、删书仅归档无人工编辑页面 |
| **凭据与执行隔离** | API Key 只存在于书库凭据文件或本机受控存储；插件授权只在本机 | `ardea.toml` 无明文密钥；插件从本机 `~/.config/ardea/plugins.toml` 授权，不被书库配置触发执行 |

### 0.2 三层数据真相等级（理解功能关系的关键）

| 层级 | 内容 | 能否重建 | 兼容承诺 |
| :--- | :--- | :--- | :--- |
| **真相层** | `sources/sha256/` 原文件、`ardea.toml`、`.ardea.credentials.toml`、`curation/`、`schema/`、`wiki/`（含人工编辑）、`workspace/` | 否（用户/原文资产） | 永久向后兼容；高版本格式明确报错 |
| **构建产物层** | `build/doc-ir/`、`cards/`、`anchors/`、`map.json`、`reading/`、`revisions.json`、`pending-alignment.json`、`tombstones/`、`llm-cache/` | 可由原文 + 模型重算（除重建代价） | 只增字段、不改语义 |
| **索引层** | `.ardea/meta.sqlite`、`.ardea/bleve/`、`.ardea/generation.json` | 是，`ardea reindex` 严格离线重建 | 可随时丢弃重建 |

临时运行态：`.ardea.lock`（跨进程写互斥）、后台 job 进度（HTTP/SSE）、插件本机数据目录 `ARDEA_PLUGIN_DATA_DIR`。

---

## 1. 总体架构与入口

### 1.1 架构总图

```mermaid
flowchart TB
  subgraph 入口层["入口层"]
    UI["桌面端 Viva（工作台 · 11 类视图）"]
    CLI["CLI（ardea / ardea-desktop）"]
    HTTP["本地 HTTP + SSE API"]
    MCP["stdio MCP Server"]
  end

  subgraph 服务层["服务层（统一 Service）"]
    SVC["书库/分类/Scope · 检索 · 读写 · Wiki · 插件 · OCR 升级 · 产出 · 查询引用"]
  end

  subgraph 内核["知识内核"]
    PARSE["解析器 Registry（内置 + 插件 file-batch）"]
    ANCHOR["锚点与溯源（a_xxxx / active·needs_review·orphaned）"]
    IDX["存储双引擎（SQLite meta + Bleve 词法）"]
    PIPE["知识编译 S1→S2→S3→S4 / 深度阅读 / Query / Lint / Agent"]
    AGENT["研究 Agent + PostAnswerVerifier"]
    EXPORT["导出与产出（Obsidian / HTML / PPTX / Marp / 导图 / 矩阵）"]
  end

  subgraph 数据层["书库资产"]
    TRUTH["真相层：sources / curation / schema / wiki / workspace"]
    BUILD["构建产物层：build/*"]
    INDEX["索引层：.ardea/*（可 reindex）"]
    REG["本机插件注册与授权 ~/.config/ardea/plugins.toml"]
  end

  LLM["Chat / Reasoning 模型（Fast · Strong · Audit）"]

  UI --> SVC
  CLI --> SVC
  HTTP --> SVC
  MCP --> SVC
  SVC --> PARSE
  SVC --> IDX
  SVC --> PIPE
  SVC --> ANCHOR
  SVC --> EXPORT
  PIPE --> AGENT
  PARSE --> TRUTH
  PARSE --> BUILD
  PIPE --> BUILD
  ANCHOR --> BUILD
  IDX --> INDEX
  PARSE -. 插件进程 .-> REG
  PIPE -. 仅在需要时 .-> LLM
  AGENT -.-> LLM
```

### 1.2 四类入口的能力边界

| 入口 | 形态 | 典型使用 | 能力特点 |
| :--- | :--- | :--- | :--- |
| **桌面端** | `vivaui/viva` 原生 GPU 应用（`cmd/ardea-desktop`） | 日常阅读、整理、编研、维护 | 全部交互能力的图形化：书架、精读器、Wiki、知识地图、导图/矩阵、问答线程、产出、校对与维护、设置、更新 |
| **CLI** | `bin/ardea`（纯 Go，`CGO_ENABLED=0`） | 脚本化、批处理、自动化 | 覆盖全部核心能力（含 `plugins` 管理、`mindmap/matrix/syntopical/impact`），全部支持 `--json` |
| **HTTP + SSE API** | `ardea serve`，默认 `127.0.0.1:7331`，亦支持 Unix socket | 外部工具集成、前端扩展 | 与桌面端同源的 API；异步 `build` 任务 + SSE 事件；仅本地来源与本地 CORS |
| **MCP** | `ardea mcp`，stdio JSON-RPC 2.0（无状态） | 外部 AI 客户端接入书库 | 5 个只读/问答工具：`search_library`、`get_knowledge_map`、`read_wiki_page`、`read_anchor_window`、`query_library` |

### 1.3 桌面端导航与工作台布局

- **左侧边栏**（232px）：品牌栏 → 醒目「新建问答」→ 核心导航（书库、Wiki、知识地图、产出）→ 对话线程列表（筛选/归档分组）→ 底部工具（命令面板、深浅主题切换、设置中心）。
- **顶部多标签栏**：按 `kind:id` 开标签页（如 `wiki:<slug>`、`reader:<bookID>`、`thread:<threadID>`），支持历史后退/前进、关闭、循环切换。
- **可达入口**：设置中心、校对与维护（通过状态告警、命令面板、快捷键）、单书导图/矩阵（从书库书籍或精读器进入）、精读器（从书库/搜索/引文条进入）、搜索（命令面板或侧栏搜索触发）。
- **命令面板**（`Cmd/Ctrl+K`）与约 20 个可重绑定语义动作快捷键（新建问答、关闭标签、切换侧栏/Inspector、切换各主视图、阅读器查找/上下章、保存 Wiki、发送问答等）。

---

## 2. 功能矩阵总览

### 2.1 功能域总表

| 域 | 功能域 | 核心能力摘要 | 主要入口 | 关键产物 |
| :--- | :--- | :--- | :--- | :--- |
| D1 | 书库与导入治理 | 初始化书库、导入/归档原文件、书目列表、元数据编辑、删书与墓碑 | 桌面书库/向导；CLI `init/add/books`；HTTP | `sources/sha256/`、`revisions.json`、`curation/books.yaml` |
| D2 | 解析与文字识别 | EPUB/PDF/MD/TXT 解析、解析插件、DOCX/学术 PDF/OCR、低文本识别升级 | 导入、插件设置、精读器引导；CLI `add --parser` | `build/doc-ir/`、`build/cards/` 基础、解析质量报告 |
| D3 | 分面分类与 Scope | 多标签 + Profile 双分面、书架 Shelf、概念关系、人工 Curation、统一 Scope 过滤 | 书库筛选条/整理书架/设置；CLI flags | `curation/{books,taxonomy,aliases,merges,pins}.yaml` |
| D4 | 离线检索与原文读取 | 双引擎词法+概念桥接检索、证据解释、LLM 有界扩词、原文窗口阅读、离线 reindex | 桌面搜索/精读器；CLI `search/read/reindex`；HTTP；MCP | `.ardea/{meta.sqlite,bleve}`、检索结果/证据等级 |
| D5 | 知识编译与 Wiki | 三档构建模式、S1 节卡片、S2 概念归并、S3 主题地图、S4 页面编译、增量维护、人工编辑保护、Schema/提示词定制 | 校对与维护/设置；CLI `build/map/wiki`；HTTP | `build/{cards,anchors,map.json}`、`wiki/` |
| D6 | 锚点与引文溯源 | 五元组锚点、三态迁移、重解析级联重绑、引文白名单、失锚隔离、qref 晋升、批注抗漂移 | 贯穿所有读/写/产出流；体检视图 | `build/anchors/`、SQLite anchors/backlinks、标注文本 |
| D7 | 深度阅读与多视图 | 六种体裁棱镜、BookXRay、EvidenceUnit/Edge、五维状态、单书导图/矩阵、跨书主题矩阵、影响报告 | 单书导图页/问答线程/CLI | `build/reading/<book>/<rev>/*.json`、`pending-alignment.json` |
| D8 | 研究问答 Agent | 多轮对话线程、8 工具研究循环、范围限定、引文白名单、二次核验、QueryRef、保存为 Wiki 页 | 对话线程；CLI `query`；HTTP `/query`；MCP `query_library` | `workspace/threads/*`、QueryRef、Wiki synthesis/question 页 |
| D9 | 结构化产出与导出 | MD/PPT/大纲产出、证据板生成、引文核验、PPTX/Marp、Obsidian/HTML、导图/矩阵导出 | 产出、Wiki、精读器；CLI `export/mindmap/matrix`；HTTP | `workspace/outputs/*`、导出的 vault/site/pptx/md |
| D10 | 体检、审计与维护 | Lint、深度审计、反事实核验、覆盖缺口、复核队列、重建索引、删除/归档、任务与锁 | 校对与维护；CLI `lint/reindex`；HTTP | Lint 报告、覆盖 gap、复核状态、`.archive/` |
| D11 | 插件体系 | 本机插件注册/授权、`.ardea-plugin` 安装、解析路由、声明式配置与密钥隔离、Doctor | 设置·文档解析与识别；CLI `plugins`；HTTP | `~/.config/ardea/plugins.toml`、插件数据目录 |
| D12 | 工作台、配置、更新与发布 | 多标签/命令面板/快捷键、主题字体密度、7 类设置、Magpie 配置导入、双源签名更新、三端发布 | 桌面端；CLI `config` | 偏好设置、`ardea.toml`、签名更新 feed |

---

## 3. 各功能域详解

### D1 书库与导入治理

| 功能 | 说明 | 入口 | 数据/产物 | 依赖与约束 |
| :--- | :--- | :--- | :--- | :--- |
| 初始化书库 `init` | 创建自包含书库目录与模板：`ardea.toml`、`.gitignore`、`curation/*.yaml`、`schema/`、`wiki/index.md`、`log.md` | CLI `init [dir]`；桌面端首次三步向导（选目录） | 书库骨架 | 之后所有功能的前提 |
| 导入书目 `add` | 归档原文件到 `sources/sha256/`，解析为 Doc-IR，分节、建锚点、入索引；支持 `--reparse` 重解析、`--parser` 指定解析器、批量路径、拖放导入（桌面） | CLI `add`；桌面书库导入/拖放；HTTP `POST /books`（`FromAPI=true`） | 新 revision、`doc-ir`、anchors、索引记录、`revisions.json` | 零模型零联网（插件自身联网行为取决于插件 processing 声明）；全文写操作持 `.ardea.lock` |
| 书目列表与检索 | 书架网格/列表、按导入时间/书名/作者/节数/锚点数排序、标签树筛选、标签+Profile+Shelf 联合聚焦、封面绘制 | 桌面书库；CLI `books ls`；HTTP `GET /books` | 派生视图 | 书籍记录来自 `sources` + `revisions.json` + SQLite |
| 元数据与分面编辑 | 编辑标题/作者/体裁/Profile/标签、采纳 AI 建议标签/Profile、重置解析器偏好 `parser_hint` | 书库整理/编辑；HTTP `PUT /books/{id}/classification`；CLI `books tag` | `curation/books.yaml` 或书籍记录 | `tag_source` 区分人工/AI 来源；与 Scope 联动 |
| 整理书架/合并同名作品 | 「整理书架」模态、未匹配 `work_id` 书籍归组、同名作品人工裁决 | 桌面书库；`curation/books.yaml` 的 `work_id`/`index_only` | `curation/books.yaml` | S3/S4 与跨书矩阵按 `work_id` 聚合 |
| 删除书籍 | 幂等墓碑删除：移除该书派生产物与索引；保留人工编辑页面（移至 `wiki/.archive/`）；写 `build/tombstones/<book_id>.json` | CLI `books rm`；桌面删书确认；HTTP `DELETE /books/{id}` | 墓碑、归档页 | 不删除 `workspace/` 用户资产中的批注记录（按锚点漂移处理） |

### D2 解析与文字识别

| 功能 | 说明 | 入口 | 数据/产物 | 依赖与约束 |
| :--- | :--- | :--- | :--- | :--- |
| 内置解析器 | Markdown、TXT、EPUB（带资源限制：≤4096 条目/单条目 64MiB/总计 256MiB/压缩比炸弹防护）、PDF（pdfium，带跨页续接 PageLabel 如 `p.1-2`） | `add --parser auto|markdown|txt|epub|pdfium`；桌面导入 | Canonical Doc-IR：正文块流 + 脚注流、TOC 层次、`raw_text`/`norm_text`、位置定位 | 纯本地、零模型 |
| 解析插件 | 仅开放 `parser` 角色；统一 `file-batch` v1 协议：宿主建私有 `jobDir`（文件副本 + `request.json`），插件输出结构化提取 JSON，内核独占 IR 构造、ID 分配、规范化与质量校验；stdout/stderr 只作日志 | 设置·文档解析与识别安装插件；CLI `plugins ...`；`add --parser <id>` | Doc-IR、`parser_name`/版本记录 | 插件需本机注册与授权；stdout 与 Doc-IR 均 ≤256MiB 上限；超时清理 |
| 内置/社区插件 | `parser-docling`（复杂学术 PDF/多栏/OCR，Python）；`parser-docx-go`（DOCX，Go）；测试夹具 `plugins/testdata/scan_parser.py` | 插件设置/导入路由 | 同解析插件 | 按能力分项 Doctor；退出码 0/1/2 区分健康/失败/未就绪 |
| 解析路由 | 按扩展名 `by_ext`、Profile `by_profile`、扫描件 `ocr_parser`/`ocr_fallback(off|prompt|auto)` 决定内置或插件；书库级逻辑偏好 + 本机级执行授权双层 | `ardea.toml [parsers]`；设置插件页；HTTP `PUT /config` 等 | 解析器选择结果 | 书库配置只表达逻辑偏好，不授予执行权限（防止打开陌生书库触发 RCE） |
| 解析质量与覆盖 | 解析质量评估（文本量/结构），低文本/扫描件识别引导；`Coverage`/`BookNavAssets`（目录、书签、封面、页面渲染）；缺失覆盖如实报告 | 精读器低文本引导、Library 标记；HTTP `GET /books/{id}/pages/{page}`（PNG，默认 150dpi） | `ParseQuality`、覆盖率、页面图 | 不把“解析失败/低文本”伪装成“库中空白” |
| OCR 升级 | 对低文本书籍用 OCR 插件重新识别：先给**影响预览**（新增页数/可准确保留/需复核/无法定位批注），再确认采用新版本或保留当前版本 | 精读器「重新识别文字」；服务 `PreviewBookOCR`/`CommitBookOCR` | 新 revision + 锚点迁移报告 | 不静默丢引文与批注；跨 revision 走锚点重绑定与三态结果 |
| 分节与分区 | 按 TOC 层次或 3000–6000 字逻辑节切分；章节分区 `ClassifySectionZone`（正文/参考文献/索引/目录）；`index_only` 闭架书只入词法索引、不参与自动 Wiki 构建 | 解析后自动；`curation/books.yaml` 的 `index_only` | `sections`、`HeadingPath`、分区标签 | S1 会跳过 bibliography/index/TOC 区段 |

### D3 分面分类与 Scope

| 功能 | 说明 | 入口 | 数据/产物 | 依赖与约束 |
| :--- | :--- | :--- | :--- | :--- |
| 正交双分面 | `tags[]`（层级式标签，支持前缀）与 `profile`（文档类型/体裁画像），跨书库统一使用 | 书库整理、书籍卡、设置 | 书籍分类字段 | 单主书库 + 分面多标签，不按书库硬切 |
| Shelf 书架 | 命名 Scope：`tags_all`、`tags_any`、`exclude_tags`、`profiles`，保存在 taxonomy | 书库 focus bar/书架编辑器；HTTP `PUT /library` 相关 | `curation/taxonomy.yaml` 的 `shelves` | 书架即保存后的 Scope，供全部链路复用 |
| 概念知识关系 | `subject` / `broader` / `narrower` / `related` / `source` 人工 SKOS 关系；`narrower` 1-hop 上限 8 词、仅 `source==""|"human"` 用于检索扩展 | 概念/设置；`curation/taxonomy.yaml` | 关系边 | 仅 1-hop 进入概念桥接，防无界扩散 |
| 人工 Curation 规则 | `aliases.yaml` 别名；`merges.yaml` 强制合并/禁止合并/同名异义 `disambiguate(senses slug+context)`；`pins.yaml` 置顶页/隐藏节点/书籍元数据覆盖 | 设置/体检视图；服务 API | `curation/*.yaml` | `disambiguate` 规则在 S2 及后续全链路一致生效；人工规则优先于模型裁决 |
| 统一 Scope | 范围结构：`tags_all`(AND)、`tags_any`(OR)、`exclude_tags`、`profiles`、以及命令行的 `--tag/--any-tag/--exclude-tag/--profile`，并可叠加 `book_ids` | CLI flags；HTTP 请求体 `scope`；桌面 focus bar；Agent 线程 | `model.Scope` | 作用于 `search`、`build`、`query`、`export`、`syntopical`、`agent`、UI 过滤；无范围的查询为全库 |
| AI 分类建议 | 构建/解析阶段由 Fast LLM 建议 tags/profile，用户可一键采纳 | 书库卡片/设置 | `suggested_tags`、`suggested_profile` | 建议不等于事实，需人工采纳才写为 book 分类 |

### D4 离线检索与原文读取

| 功能 | 说明 | 入口 | 数据/产物 | 依赖与约束 |
| :--- | :--- | :--- | :--- | :--- |
| 双引擎词法检索 | SQLite `meta.sqlite`（元数据/关系/作业）+ Bleve v2（Section 与 Block 文档）；`text_seg` 使用 gse 分词、`text_bi` CJK bigram；短语/邻近/分面/高亮 | CLI `search`；HTTP `GET/POST /search`；桌面搜索；MCP `search_library`；Agent `search_passages` | 命中列表 + 证据等级 | 严格零模型调用、零联网 |
| 概念桥接 | 命中卡片中的 `CanonicalKey`/`Aliases` 与人工 SKOS 1-hop `narrower`；证据等级区分 `exact_phrase` / `heading_match` / `concept_bridge` / `lexical_bm25` | `search --explain`；HTTP `explain=true` | 解释性证据分解 | 桥接术语上限受控，结果可解释 |
| 有界 LLM 扩词 | `--expand`：Fast LLM 生成受限扩展词（最多 12 个），多词交错检索，受限 RRF 融合（原始查询权重 1.0，扩展词总权重 0.45） | CLI `search --expand`；HTTP `expand=true`；MCP | 带权重融合的排序 | 唯一需要模型的搜索路径；无模型时显式报错不降级伪装 |
| 多词交错检索 | `InterleavedMultiTermSearch`：多个专名/异译/原文词逐一检索并交错返回，避免单一词垄断 | Agent `search_passages(terms)`；内部检索 | 交错结果 | 最多 12 个不同词 |
| 结果范围与排序 | `--book`/`--genre`/`--limit`、Scope、标签过滤；`max_per_book`、`rrf_k`、`default_window`、`bigram` 配置 | CLI/HTTP/配置 | SearchConfig | 覆盖不足通过 `BuildBookChannelCoverage` 如实报告，不冒充“无资料” |
| 原文精读 `read` | 支持 `anchor_id`、`book_id:seq`、`block_id`；显示前后块（`--window`）、脚注、被 Wiki 引用的反链 | CLI `read`；HTTP `GET /read`、`GET /anchors/{id}`；桌面精读器；MCP `read_anchor_window` | 精读窗口 | 只读锚点窗口不改锚点；脚注与正文一致性质检 |
| 离线重建索引 `reindex` | 迁移旧 workspace 后，从 Doc-IR/原文件离线重建 SQLite + Bleve；staging 构建，校验通过后以 `generation.json` 同代原子交换，失败可回滚；锚点校验失败降级为 `orphaned` 而非丢弃 | CLI `reindex`；HTTP `POST /reindex`；维护页 | 新 generation 的 `.ardea/` | 零模型调用、零联网；需持写锁；与全部读入口的代际一致 |
| 可选检索实验 | `[experiments] subgraph_ppr`（有界子图个性化 PageRank）与 `rerank_enabled`（可选重排）；默认关闭 | `ardea.toml` | — | 关闭为默认稳定形态；开启不影响事实链 |

### D5 知识编译（S1–S4）与 Wiki

| 功能 | 说明 | 入口 | 数据/产物 | 依赖与约束 |
| :--- | :--- | :--- | :--- | :--- |
| 构建模式三档 | `inspect`（快速预读，旧名 `preview`）：抽样骨架与待验证假设，不覆盖已有笔记；`full`（整理成库）：S1–S4 完整编译；`deep`（后台深研）：逐章深读、跨章核对、导图/矩阵生成，可暂停续跑 | CLI `build --mode inspect|full|deep`；HTTP `POST /build`（异步 job）；维护视图 | `build/reading/`、`pending-alignment.json`（inspect/deep） | 正式构建需已配置真实模型；`--dry-run` 仅估算 token/费用，不调用模型；`--budget` 硬上限；`--book`、`--concurrency`、`--force`、Scope |
| S1 节卡片 | 抽取节级 Claim 卡片：命题、说话者（`speaker`）、作者立场五态（endorse/report/refute/ironic/uncertain）、`anchor_id`、可选 `canonical_key`/`aliases`；跳过参考文献/索引/目录；支持断点续跑；按体裁使用不同提示词模板 | `build` 的一部分 | `build/cards/`（SQLite 派生表可无损重建） | 零向量；引文必须在原典逐字回投；缓存按 BaseURL+Model+指纹隔离 |
| S2 概念归并 | 四通道候选发现 + 术语拆分/合并裁决 + `merges.yaml` 同名异义拆分规则；人工 `disambiguate` 优先 | `build` 的一部分 | 概念集合、归并决策、`alias` 记录 | 与 S3/S4 及检索桥接使用同一消歧规则 |
| S3 主题地图 | Louvain 聚类（按作品饱和共现）+ 结构亲和边（二级标签/人工 SKOS）+ Fast LLM 孤立簇归置命名；输出多层主题/概念图 | `build`、`map --depth 1-3`、HTTP `GET /map`、MCP `get_knowledge_map`、知识地图视图 | `build/map.json`、SQLite concepts/links | 概念/主题聚类只基于已建卡片；数据不足如实稀疏 |
| S4 页面编译 | 仅使用已核实（active）引文编译 `source` / `concept` / `entity` / `topic` / `synthesis` / `question` / `work` 页面；高风险断言注入证据上下文（超限点名 omitted）；`s4_patch` 增量修补；大概念按子维度拆分为 `_d1/_d2` 子页并原子发布（`PagePartitionManifest`）；`max_auto_concept_pages` 默认 24（置顶页与 `wiki rebuild` 绕过，`index.md` 透明标注未生成页） | `build`、`wiki rebuild <slug>`、HTTP `POST /wiki/{slug}/rebuild` | `wiki/**/*.md`（frontmatter 含 `section_hashes`）、`build/llm-cache`、`index.md`、`log.md` | 断言必须有 active 锚点；非 active 断言被过滤隔离；人工页跳过或增量融合 |
| Wiki 阅读与编辑 | 阅读 / 分栏 / 源码三种模式；引文 Strip 与 `[^anchor]` 渲染成引用 chip；`[[wikilink]]`、callout、代码高亮；Backlinks、标题大纲；页面菜单（新建/重命名/删除/锁定/重建/导出）；编辑保存时保留手写导言/小节/编号脚注 | 桌面 Wiki 视图；HTTP `GET/PUT /wiki/{slug}`；服务 API | 人工编辑后的 Wiki 页 + `section_hashes` / `locked` | 人工所有权：`locked:true`、`section_hashes=="human"`、无基线非空段、哈希偏离均视为人类所有 |
| 人工 Curation 反馈 | aliases / merges / pins / taxonomy / books 覆盖规则参与后续构建与检索；置顶页强制生成；隐藏节点从地图隐藏 | `curation/*.yaml`、设置、体检视图 | 规则文件 | 无需改代码即可纠正概念切分；重跑 `build`/`wiki rebuild` 生效 |
| Schema 与提示词 | 页面类型 TOML（`type/directory/title_prefix/description/sections/prompt_file`）、提示词模板 Markdown、`schema/wiki.toml`（引文校验开关、立场枚举、认识论标签、最大卡片数、置顶页）；支持重置为内置模板与热重载 | 设置·Wiki 模板与提示词（进阶分类）；HTTP `PUT /config` 相关 | `schema/` 文件 | 未知/非法 Schema 明确报错；默认 6 类 + `work` 模板 |

### D6 锚点与引文溯源（贯穿全应用的“信任底座”）

| 功能 | 说明 | 入口 | 数据/产物 | 依赖与约束 |
| :--- | :--- | :--- | :--- | :--- |
| 抗漂移锚点 | 五元组定位：`exact` / `prefix` / `suffix` / `norm_offset_hint` + 稳定 `anchor_id (a_xxxx)`；覆盖正文与脚注 | 解析阶段自动生成 | `build/anchors/`、SQLite `anchors` 表 | 引文以原典逐字回投为 `active` 的唯一条件 |
| 三态生命周期 | `active`（可编译、可建正式反链）/ `needs_review`（重解析后正文漂移或仅模糊匹配，保留原引文并给候选）/ `orphaned`（低于阈值失锚）；SQLite CHECK + 触发器保证仅 active 建正式 backlinks；新写入须经三态判定 | 重解析、OCR 升级、reindex、体检复核 | anchors 状态、候选、`backlinks` | 任何环节不得把失锚引文标为 active；复核可单条/批量接受候选 |
| 重解析迁移 | 重新导入（`--reparse`/换解析器/OCR 升级）后级联重绑：Tier1 逐字相等保持 active；归一化漂移与模糊匹配置 `needs_review` 给候选；低于阈值 `orphaned`；正文与脚注一致 | `add --reparse`、OCR 提交、`reindex` | 迁移统计（桌面/CLI 输出） | 失败降级而非丢弃；旧引文保留以供核对 |
| 编译与产出防幻觉 | 非 active 断言过滤；高风险断言注入 `evidence_contexts`；引文白名单隔离（`quarantineInvalidAnchors` 追加 `【待核实：原引用无效】` 并产生 `lint quarantined_claim`）；导出时缺锚标 `[原典引用缺失]` | S4 编译、Query/Agent、产出、导出 | 页面/回答/产出中的引文状态 | 模型不能凭空造锚点；回答前核验；输出后核验 |
| QueryRef 临时引用 | 问答中引用临时 `qref_*` 不写共享 `build/anchors`；仅当保存为 Wiki 页/笔记时经晋升流程转为永久 `a_*`；实时复验 | 对话线程、`query --save`、产出 | `qref_*` → `a_*`、pinned 证据板 | 临时引用不入正式反链；保存前复验 |
| 批注与书签抗漂移 | 批注保存原文快照与锚点；重解析/OCR 升级后按同一锚点算法重新定位，无法定位则进入影响预览的“无法定位批注” | 精读器批注、书签；`workspace/` | `workspace/annotations/*`、`bookmarks.json` | 批注存储与索引隔离；不随 reindex 丢失 |
| 人工编辑保护 | 判定函数 `IsPreambleHumanOwned`/`IsSectionHumanOwned` 统一口径（locked、human 哈希、无基线非空段、哈希偏离）；保留手写编号脚注；删书只归档无人工编辑机器页 | `build`、`wiki rebuild`、`RemoveBook` | 保留页/段、`wiki/.archive/` | 任何自动写入都必须先经过人工所有权判定 |

### D7 深度阅读、多视图与跨书编研

| 功能 | 说明 | 入口 | 数据/产物 | 依赖与约束 |
| :--- | :--- | :--- | :--- | :--- |
| 体裁阅读棱镜 | 6 种视角（+自动建议）：论说/学术、实用/工程、小说/戏剧、历史/传记、文集/散文、参考/手册；决定导图/矩阵的轴与提示词；可按节覆盖 `section_lens_overrides` | 书库/导图视图；`PUT /books/{id}/lens`；`curation` | `primary_lens`/`secondary_lenses`/节级覆盖 | 棱镜是“观察视角”，不改写原文；自动模式由体裁与预读建议 |
| 深度阅读流水线 | `deep` 模式：Pass1 BookXRay（书籍透视）→ Pass2A/2B 有界关联判读（默认 2000 tokens）→ Pass3 反向收束 → Pass4 结构核验与差异报告 | `build --mode deep`、后台任务（可暂停续跑） | `build/reading/<book>/<rev>/{xray,mindmap,matrix}.json` | 有界预算；读取原文确定性、解释层模型只产出结构化结论；模型不写稳定 ID |
| 证据图与五维状态 | 持久 ID：`ClaimID` / `EvidenceUnit` / `EvidenceEdge`（支撑/反驳/限定/修正/解析/伏笔/定义/回答/引用/互参）；五维正交状态：锚点状态、支持与归属（含 `AttributionSnapshot`、归属漂移）、覆盖与通道（Parsed/LexicalIndexed/Interpreted/Citable）、适用性与可比性、发布状态；`SynthesizeReaderDisplay` 合成读者文案与徽章 | 导图/矩阵/详情面板；服务与模型层 | `EvidenceUnit`/`EvidenceEdge`、状态投影 | 仅 active 且无归属漂移的引文建立正式判断回链；展示口径统一 |
| 单书导图 BookMindmap | 按棱镜生成结构导图（题材轴：核心问题×主张/条件限定/反论等）；XMind 风格画布：展开/折叠、缩放平移、拖拽、minimap、碰撞避免布局、节点详情；子视图「导图 / 矩阵 / XRay」切换；筛选与 lens 切换 | 单书导图页（从书库/精读器进入）；HTTP `GET /books/{id}/mindmap`；CLI `mindmap --format summary|markmap|canvas` | `mindmap.json`、导出 markmap/canvas | 基于 deep 阅读产物；无 deep 产物时提示而非伪造 |
| 单书矩阵 BookMatrix | 二维矩阵（如“问题 × 立场/论证要素”），单元格含主张、证据缩略、五维状态与归属提示；导出 Markdown/HTML | 单书导图页矩阵子视图；HTTP `GET /books/{id}/matrix`；CLI `matrix --format markdown|html`；`export book_views` | `matrix.json`、md/html | 单元格引文同样受 active 约束；空单元格不补白 |
| 跨书主题矩阵 Syntopical | 议题 × 作品（`work_id` 去重、译本下钻）生成跨书比较矩阵；临时中立词不写回 Schema/地图 | 对话线程模式/页面；CLI `syntopical <question>`；HTTP `POST /syntopical` | 矩阵结果页/文件 | 需模型；按作品聚合避免同书多版本重复计权；关注 Scope |
| 变更影响报告 Impact | 检查 deep/重建前后差异：受影响页面、归属漂移、缺口候选、反证据候选；无参时列出待处理对齐（`pending-alignment.json`）；只读不改数据 | CLI `impact [book_id]`；HTTP `GET /impact` | `ImpactReport`、pending alignments | 只读操作；用于决定是否复核/重建，不自动覆盖人工页 |
| 页面子维度拆分 | `PagePartitionManifest` 持久化 `partition_id → _dN` 子页映射，原子发布，保证重复构建稳定 | S4 编译内部 | `_d1/_d2` 子页与 manifest | 避免大概念超页容量时丢失语义；子页与主页互相链接 |

### D8 研究问答 Agent

| 功能 | 说明 | 入口 | 数据/产物 | 依赖与约束 |
| :--- | :--- | :--- | :--- | :--- |
| 对话线程 Thread | 多轮研究对话：输出模式 `chat`（问答）/`md`（Markdown 综述）/`ppt`（制作 PPT）/`outline`（对比大纲）；思考深度、模型选择、成本预检、范围（标签/书/Shelf/Scope 专注范围）、越界提示、引用标签、Markdown 渲染、产出归档 | 桌面端对话线程；HTTP `POST /query`；CLI `query`；MCP `query_library` | `workspace/threads/*.json`、消息、QueryRef、归档 | 有据回答：仅引用检索证据白名单内的锚点；`--book` 严格单书且排除跨书页并校验证据归属 |
| 研究 Agent 循环 | Pi 风格流式工具驱动循环（`internal/agent`）：`list_books`、`search_passages`（词/最多 12 词交错/短语/去重已读/限书/条数1-16）、`read_section`（目录/分段读块+脚注，偏移续读）、`get_attribution_window`（上下文/分区/贡献者/脚注）、`read_wiki`（列页/读页）、`list_claims`（按概念或节，≤15）、`read_book_structure`（只读 XRay/导图/矩阵/证据元数据导航线索，不产出引文） | 桌面端深研线程；CLI `query`/`agent` | `AgentTraceStep`、临时证据账本 | 工具返回进入 `turnLedger` 可见证据；写入答案前做锚点白名单校验 |
| 二次核验 PostAnswerVerifier | 在线按风险选择性核验回答：请求级预算（`maxRereads`/`maxClaims`），模型核验 + 确定性核验，可触发补充阅读提示 | 问答结束后自动 | 核验记录、修正文案 | 不通过的断言不呈现为已证实；核验需模型 |
| QueryRef 与证据板 | 回答中的临时引用、可固定的证据单元；收集到证据板 `pinboard.json`；支持基于证据板生成综述/大纲/PPT | 对话/Inspector/产出 | `workspace/pinboard.json`、QueryRef 列表 | 证据板只存引用元数据，不复制原文；临时引用保存前复验 |
| 保存为 Wiki 页 | `query --save --slug ... --type synthesis|question` 或桌面按钮：将回答沉淀为 Wiki synthesis/question 页，提升引文为永久锚点 | CLI `query --save`；HTTP `POST /query`（save）；服务 `PromoteQueryRefsAndSaveNote` | 新 Wiki 页 + 永久锚点 | 保存前提升与复验；遵守人工编辑保护（不覆盖人工页） |

### D9 结构化产出与导出

| 功能 | 说明 | 入口 | 数据/产物 | 依赖与约束 |
| :--- | :--- | :--- | :--- | :--- |
| 产出工作室 | 统一管理 MD / PPT / Outline 产出：来源为线程回答或证据板；Markdown 编辑、PPT 幻灯片编辑器、大纲行编辑器；类型筛选、导出反馈；基于证据板生成综述/大纲 | 桌面端产出视图；HTTP `POST /export` 相关端点 | `workspace/outputs/*`（`OutputDoc`/`OutputSlide`/`OutlineRow`） | 产出内容不绕过引文白名单 |
| 引文核验 | 导出前 `VerifyOutputCitations`：逐引文核验仍 active 且与来源一致；生成 `CitationCheckItem` 状态与 `OutputVerificationReport` | 产出视图「校验」；服务/管线 | 核验状态徽章、报告 | 核验失败会显著提示；不静默修正事实 |
| 格式导出 | PPTX、Marp（PPT 模式）、Markdown 文件；线程 Markdown（含引文）、批注 Markdown、Wiki 页面 Markdown | 产出/Wiki/精读器；CLI `export`；HTTP | 导出文件 | 导出仅读真相/构建产物，不改动书库 |
| 书库导出 | Obsidian Vault（`--format obsidian --out`）与离线独立 HTML 站点（`--format html --out`）；支持 Scope 过滤；安全 slug 防覆盖 `sources`、缺锚标 `[原典引用缺失]`、review/missing citations 汇总 | CLI `export`；HTTP `POST /export/{format}` | vault / 静态站点 | 缺锚引文按契约显式标注，不删除也不伪装 |
| 多视图导出 | 单书导图 `markmap`/`canvas`，单书矩阵 `markdown`/`html`，思维导图/矩阵/知识地图投影 | CLI `mindmap/matrix`；桌面导出按钮；HTTP 相关端点 | `.md` / `.canvas` / `.html` | 基于已生成的 reading 产物 |

### D10 体检、审计与维护

| 功能 | 说明 | 入口 | 数据/产物 | 依赖与约束 |
| :--- | :--- | :--- | :--- | :--- |
| 全库 Lint | 检查坏锚点（`broken_anchor`）、待复核（`needs_review`）、孤儿（`orphan`）、未链接（`unlinked`）、失效引用/死链/过期页/立场反转等；输出问题与覆盖率缺口；有 error 时非零退出 | CLI `lint`；HTTP `POST /lint`；维护视图「运行全库检查」 | Lint 报告、覆盖 gap | `--deep` 需真实模型（深度语义审计）；普通 lint 离线可跑 |
| 深度与反事实审计 | `lint --deep --counterfactual`：对断言做证据充分性/必要性反事实核验，发现立场或归属问题 | CLI `lint --deep --counterfactual` | 深度审计问题列表 | 需模型与预算；对每条结论给出证据说明 |
| 复核队列 | 列出 `needs_review` 锚点及候选；单条接受候选、批量接受、跳转到原文位置；列出 curation 规则条目便于复核 | 维护视图；服务 `ResolveNeedsReviewAnchor`；CLI/API 对应端点 | 锚点状态更新（仅用户确认后提升为 active） | 不自动接受候选；人工确认是状态升级的唯一路径 |
| 维护控制台 | 触发 build（三档模式与预算）、reindex、lint；查看进度、阶段、消耗、取消/暂停；显示覆盖缺失与提取不完整书籍 | 维护视图；HTTP job/SSE；CLI | job 记录、状态事件 | 写操作互斥；构建在后台持锁，冲突返回 409 |
| 一致性与容错 | 文件锁 `.ardea.lock` 跨进程互斥；`reindex` staging 原子交换与失败回滚；`revisions.json` 作导入逻辑提交点；`tombstones` 幂等删书；`wiki/.archive/` 保留人工页；`generation.json` 代际校验 | 内核自动执行 | 锁/代际/墓碑/归档 | 任何阶段中断不得污染既有有效索引 |
| 质量评测 | 离线 mock 管线评测、质量基线（Waves S1–S3）、盲评（`blind_eval`）、书籍试金石（`book_litmus`）、真实模型回归（`ARDEA_REAL_EVAL=1` 才运行） | `go test ./internal/eval/...` | 评测报告 | 默认测试不联网不调用真实模型 |

### D11 插件体系

| 功能 | 说明 | 入口 | 数据/产物 | 依赖与约束 |
| :--- | :--- | :--- | :--- | :--- |
| 插件包安装与管理 | `.ardea-plugin`（ZIP：`plugin.toml` + 各平台二进制 + 源码）安装到本机插件目录；安装确认卡显示名称/作者/支持格式/数据处理方式（本地离线/本机服务/远端）；启用/停用/卸载（可选清除数据）；原子替换与垃圾回收 | 设置·文档解析与识别；CLI `plugins install/uninstall/enable/disable/remove/list/register`；HTTP `/plugins` | `~/.config/ardea/plugins.toml`、本机插件目录、`ARDEA_PLUGIN_DATA_DIR` | 仅 `parser` 角色；书库配置不能授予执行权限；安装时校验 ID/平台目标/签名清单 |
| 授权与配置 | 每书库独立授权（`allow_auto` 与 OCR fallback 可单独确认）；声明式 `[[settings]]` 配置页（字段、条件显示、`secret` 类型）；`secret` 仅存宿主本机受控存储（Unix 0600 / Windows 私有 ACL），执行时经任务私有 0600 临时文件 `ARDEA_PLUGIN_SETTINGS_FILE` 注入；不写日志/配置文件/HTTP 响应 | 设置插件页；HTTP 配置路由；`plugins config` | 本机配置/密钥存储 | 修改联网目标地址或模式后自动撤销旧书库自动授权并需重新填密钥；凭据隔离红线 |
| Doctor 与路由 | 按能力分项诊断（静态诊断，HTTP `POST /plugins/{id}/doctor` 禁止 `?run=true` 直接执行）；CLI `plugins doctor [id] --run` 可运行夹具测试；退出码 0/1/2；按 `by_ext`/`by_profile`/`ocr_parser` 路由 | 设置插件页/CLI；HTTP | 诊断结果 | 书库内 `[plugins]` 字段仅保留迁移，不再授权执行 |
| 插件运行协议 | `file-batch` v1：宿主建私有工作目录，附文件副本与 `request.json`；插件输出结构化提取；宿主校验 `ExtractedDocument`（字段/大小/编码），内核独占 Canonical IR 构造；环境变量白名单；超时强制清理 | 解析/OCR 升级触发 | 解析结果、日志 | 插件输出与 stdout 均受 256MiB 上限；核心解析器不依赖插件 |
| 现状边界 | 仅支持 `parser` 角色；草案 `plugin-architecture-proposal.md` 展望 `artifact`（产物排版）与 `reading`（阅读视图）角色但**尚未实现** | — | — | 不要据此宣称存在产物/阅读插件 |

### D12 工作台、配置、更新与发布

| 功能 | 说明 | 入口 | 数据/产物 | 依赖与约束 |
| :--- | :--- | :--- | :--- | :--- |
| 桌面工作台 | 多标签、侧栏、Inspector（反链/批注/原文/观点）、命令面板、快捷键、Markdown 渲染、主题/字体/密度、字体缩放 | 桌面端 | 用户偏好 | 依赖 Viva v0.7.1 GPU 渲染；macOS 需 CGO |
| 设置中心 7 分类 | 通用与外观；AI 模型；整理与维护；文档解析与识别；导出与备份；Wiki 模板与提示词（进阶）；外部接入与命令行（进阶） | 桌面端设置 | `ardea.toml`/偏好 | 密钥字段隐藏；保存并测试模型连接 |
| 模型配置与导入 | 主模型（知识编译/深度问答）、快速模型（抽取/轻任务/扩词）、独立审计模型（可选，默认沿用主模型）；温度、并发、缓存开关；从 Magpie 本机配置一键导入；`config show/test` | 设置·AI 模型；CLI `config`；HTTP `GET/PUT /config`、`/config/test`、`/config/magpie` | `ardea.toml [llm]`、`.ardea.credentials.toml`（0600） | 切换 provider/base_url 须同源校验并清除旧密钥绑定；`config show` 永远脱敏 |
| 文本与模型角色 | `fast_model` 用于 S1 抽取、搜索扩词、S3 命名等轻任务；`strong_model` 用于编译、深度问答；`audit_model` 用于深度审计；未配快速/审计模型时回退主模型 | 配置；构建/问答内部 | — | 真实模型门禁：未配置时构建/问答明确失败，不假装执行 |
| 双源签名更新 | 检查更新：CNB 镜像优先、GitHub 回退（可配置更新源策略）；Ed25519 签名校验 feed；启动自动检查、跳过版本、取消下载、更新日志 | 桌面端设置/弹窗 | 更新 feed/安装包 | 只能更新到签名验证通过的版本；本地私钥不参与 |
| 打包与发布 | GitHub Actions：CI、Release（macOS/Windows/Linux 安装包 + 多架构 CLI + SHA256SUMS + 签名 feed）、同步 CNB Release、镜像同步；CNB 手动 Linux 构建（`.deb`/`.tar.gz`/CLI）；`make check`/`check-cross` | CI/发布脚本 | 发布物 | CLI 纯 Go `CGO_ENABLED=0`；桌面端各平台打包 |
| 开发与协作资产 | `skills/ardea`（Agent 使用技能）、`skills/building-with-viva`（Viva 开发技能）、`plugins/*` 示例、`tools/` 脚本、`Makefile`、`internal/eval`、`testdata` | 开发者 | — | 不引入 GPL/AGPL 依赖；仓库卫生禁提交密钥/个人书 |

---

## 4. 功能关系详解

### 4.1 端到端主数据流

```mermaid
flowchart LR
  A["原文件\nEPUB / PDF / MD / TXT / 插件格式"] --> B["解析层\n内置 + parser 插件"]
  B --> C["Canonical Doc-IR\nbuild/doc-ir"]
  C --> D["分节 · 锚点 a_xxxx\nbuild/anchors"]
  C --> E["SQLite meta + Bleve\n.ardea/"]
  D --> E
  E --> F["离线检索 / 精读\n零模型"]
  C --> G["S1 节卡片（需模型）"]
  G --> H["S2 概念归并 → S3 主题地图 → S4 Wiki 编译\n需要模型 + 预算"]
  H --> I["Wiki 页面 + map.json\nbuild/reading/*"]
  I --> J["精读 Views / BookXRay / 导图 · 矩阵"]
  I --> K["研究问答 Agent\nquery · --book · 线程"]
  F --> K
  D --> K
  K --> L["QueryRef / 证据板 pinboard"]
  L --> M["结构化产出 MD/PPT/Outline"]
  M --> N["引文核验 VerifyOutputCitations"]
  N --> O["导出 PPTX / Marp / Markdown"]
  I --> P["导出 Obsidian / HTML / 导图 / 矩阵"]
  M --> P
  Q["人工 Curation\nschema · aliases · merges · pins · shelves"] -.反馈.-> H
  Q -.过滤.-> F
  R["重解析 / OCR 升级"] --> S["锚点迁移\nactive · needs_review · orphaned"]
  S --> T["影响报告 Impact → 复核队列 → 重建/对齐"]
  T --> H
```

一句话概括功能关系：**解析与锚点是所有能力的地基；索引层只服务检索与阅读；S1–S4 把“已核实引文”提升为结构化知识；深度阅读把知识投影为多视图；问答/产出/导出消费知识但同样受锚点白名单约束；Curation/Schema 与锚点状态构成两条反馈回路。**

### 4.2 功能依赖层次（不可绕过的顺序）

| 层次 | 功能 | 上游依赖 | 下游被依赖 | 失败/不可用时的退化 |
| :--- | :--- | :--- | :--- | :--- |
| L0 真相与配置 | 原文件、`ardea.toml`、Schema、Curation、`workspace/` | 无 | 全部 | 缺配置需初始化；Schema 非法明确报错 |
| L1 解析与锚点 | 解析器、OCR 升级、Doc-IR、锚点、覆盖质量 | L0 | 索引、编译、阅读、批注 | 解析失败/低文本如实告知并引导 OCR 插件 |
| L2 索引 | SQLite + Bleve、`reindex` | L1（可从原文重建） | 检索、精读、卡片、问答检索 | 索引丢失可严格离线重建；重建失败保留旧代 |
| L3 离线工作流 | 搜索、精读、书库管理、分类、Scope、导出 | L2 + L0 | 全部 UI/CLI/API | 完全离线可用，无需模型 |
| L4 知识编译 | S1→S2→S3→S4、Wiki、地图 | L1/L2 + 模型 | 问答/精读视图/导出 | 无模型时不可构建；已有 Wiki 仍可读；inspect 不覆盖已有笔记 |
| L5 深度阅读 | deep 模式、XRay、EvidenceUnit/Edge、导图/矩阵、Syntopical、Impact | L4（或部分基于原文/L3） | 单书多视图、问答工具 `read_book_structure` | 无 deep 产物时视图提示未生成；Impact 只读 |
| L6 研究问答 | Agent、QueryRef、保存 Wiki、核验 | L2+L4+模型（+L5 线索） | 产出/导出/证据板 | 无模型不可用；任何回答必须带有效锚点 |
| L7 产出与导出 | 产出工作室、引文核验、Obsidian/HTML/PPTX/Marp/导图矩阵 | L3/L4/L6 | 用户交付 | 核验失败显式标注；缺锚标注而非编造 |

### 4.3 数据资产职责与读写关系

| 路径 | 层 | 写入方（生产者） | 读取方（消费者） | 可重建 | 人工所有 |
| :--- | :--- | :--- | :--- | :--- | :--- |
| `sources/sha256/` | 真相 | `init/add` | 解析、reparse、reindex | 否 | 原文（不可改） |
| `ardea.toml` | 真相 | `init`、设置、`config`、分类编辑 | 全部内核/UI/CLI | 否 | 是 |
| `.ardea.credentials.toml` | 真相（隔离） | 设置/`config`/magpie 导入 | 模型调用层 | 否 | 是（0600） |
| `curation/{aliases,merges,pins}.yaml` | 真相 | 用户/体检视图/设置 | S2/S3/S4、检索桥接、删除归档 | 否 | 是 |
| `curation/{books,taxonomy}.yaml` | 真相 | 导入建议 + 用户采纳、整理书架、概念关系编辑 | Scope、S3/S4、导图/矩阵、检索 | 否 | 是 |
| `schema/**` | 真相 | 用户/模板初始化/设置 | S1–S4、query、lint、导出 | 否（可重置为模板） | 是 |
| `wiki/**/*.md` | 真相+构建 | S4 编译、用户手动编辑 | 精读/Wiki/问答/导出 | 否（丢失需重建） | 部分（`locked`/人工哈希/手写段） |
| `workspace/{threads,outputs,pinboard.json,bookmarks.json,annotations,...}` | 真相（用户资产） | 问答、产出、批注、书签、Inspector | 对应视图、导出、批注抗漂移 | 否 | 是 |
| `build/doc-ir/` | 构建产物 | 解析器 | S1、卡片、reindex、检索索引 | 是（需原文件） | 否 |
| `build/cards/`（SQLite 派生表 + 文件） | 构建产物 | S1 | S2/S3/S4、query、MCP | 是（需模型） | 否 |
| `build/anchors/` | 构建产物 | 解析/迁移 | 编译、问答、产出、导出、锚点 API | 是（需原文+迁移） | 状态由用户复核变更 |
| `build/map.json` | 构建产物 | S3 | 地图视图、CLI/HTTP/MCP、导图/矩阵 | 是 | 否 |
| `build/reading/<book>/<rev>/{xray,mindmap,matrix}.json` | 构建产物 | deep 模式 | 单书视图、`read_book_structure`、导出 | 是（需模型） | 否 |
| `build/revisions.json` | 构建产物（提交点） | 导入事务 | 列表、重解析、迁移、删除 | 是（历史重建困难） | 否 |
| `build/pending-alignment.json` | 构建产物 | inspect/deep/impact | `impact`、维护视图 | 可重建 | 否 |
| `build/tombstones/`、`wiki/.archive/` | 构建/归档 | 删除书籍 | 幂等清理、人工页恢复 | 否（审计痕迹） | 归档页保留 |
| `build/llm-cache/` | 缓存（可重建） | 所有模型调用 | 重试/增量构建 | 是 | 否 |
| `.ardea/{meta.sqlite,bleve,generation.json}` | 索引 | add/reindex/构建回填 | 检索/精读/统计/全部查询 | 是（严格离线） | 否 |
| `.ardea.lock` | 运行态 | 写操作 | 写互斥 | — | — |
| `~/.config/ardea/plugins.toml` | 本机真相（跨书库） | 插件安装/授权/注册 | 解析路由、授权判定 | 否 | 是 |
| `ARDEA_PLUGIN_DATA_DIR` | 插件数据 | 插件 | 该插件 | 否 | 插件 |

### 4.4 横切机制：连接各功能的八条“隐形线”

| 横切机制 | 作用 | 涉及功能 |
| :--- | :--- | :--- |
| **统一 Scope** | `tags_all/any/exclude + profiles + books` 在 UI 聚焦、搜索、构建、问答、导出、跨书矩阵、Agent、AI 分类建议中一以贯之；`--book` 更严格（单书且排除跨书页） | D1/D3/D4/D5/D8/D9 |
| **锚点 ID 链** | `block ↔ anchor_id ↔ card/claim ↔ wiki 引文 ↔ qref ↔ 回答 ↔ 产出 ↔ 批注/书签` 全链路只认真实锚点 | D2/D4/D5/D6/D7/D8/D9/D10 |
| **引文白名单** | 模型只能引用工具/检索返回且已登记的 `anchor_id`；回答与产出在写出前校验；失锚隔离并标注 | D5/D6/D8/D9 |
| **人工主权判定** | 同一组判定函数用于构建跳过、页面重建、保存 Wiki、删书归档，保证任何自动流程都不覆盖用户内容 | D5/D6/D10 |
| **模型角色与预算** | Fast / Strong / Audit 三档；dry-run 估算；硬预算上限；响应缓存（按 BaseURL + Model + 指纹隔离）；真实模型门禁 | D5/D7/D8/D10/D12 |
| **离线/在线边界** | 零模型路径（导入/解析/默认检索/精读/reindex/导出）与需模型路径（build、deep、query/agent、search --expand、lint --deep、产出生成、syntopical）清晰分离 | D2/D4/D5/D7/D8/D9/D10 |
| **并发与世代一致性** | `.ardea.lock` 写互斥、后台 job + SSE、`reindex` staging 原子交换、`revisions.json` 逻辑提交点、HTTP 忙时 409 | D1/D4/D5/D10/D12 |
| **诚实覆盖与认识论状态** | 五维状态、立场五态、认识论标签（原文明示/跨书归纳/库中空白）、`BuildBookChannelCoverage`、`omitted` 证据提示、未生成页标注、失效锚点降级不丢弃 | D4/D5/D6/D7/D10 |

### 4.5 典型联动场景

#### 场景 A：初始化 → 离线可用的最小闭环（零模型、零联网）

1. `ardea init ./my-library` 或桌面向导第 1 步生成书库骨架与模板。
2. `ardea add book.epub`（或拖放/设置 OCR 插件后导入扫描 PDF）→ 归档原文、解析 Doc-IR、分节、生成锚点、写入 SQLite + Bleve。
3. `ardea search "概念"` 默认纯词法 + 概念桥接检索；`search --explain` 查看证据来源；`ardea read a_xxxx` 读原文窗口与脚注。
4. 桌面书库/精读器可直接阅读、批注、加书签；`reindex` 可随时离线恢复索引。
> 此闭环完全不触碰模型与网络；后续所有 AI 功能都建立在这份稳定索引与原典之上。

#### 场景 B：配置模型 → 全量知识编译 → Wiki 与地图

1. 设置·AI 模型（或 `config import-magpie`）配置端点与模型；`config test` 验证连通。
2. `build --mode inspect --dry-run` 先估算 token/费用（不调用模型）。
3. `build --mode full --budget 2.0`（或桌面「整理成库」）→ S1 节卡片 → S2 概念归并/消歧 → S3 主题地图/Louvain → S4 页面编译/子页拆分。涉及的书可用 Scope（标签/Profile/Shelf/书）限定。
4. 产出：`wiki/` 页面（带 active 引文）、`build/map.json`、`build/anchors/`；地图视图 `map --depth 2`、Wiki 视图/`wiki ls|show` 浏览。
5. 人工纠偏：在 `curation/merges.yaml` 加 `disambiguate`、`pins.yaml` 置顶或隐藏节点，`wiki rebuild <slug>` 或重新 `build` 即生效。

#### 场景 C：精读 → 有据问答 → 证据板 → 产出 → 核验 → 导出

1. 精读器中阅读原文、查看脚注/Wiki 反链/批注；对疑问开新对话线程。
2. 线程设置范围（全库/标签/Shelf/单书）、输出模式（chat/md/ppt/outline）、思考深度，发送问题。
3. Agent 通过检索/读节/归属窗口/Wiki/Claim/书籍结构等工具取证，写出带 `qref_*` 的回答，自动触发二次核验；越界证据触发范围提示。
4. 将关键引文固定到证据板（`pinboard.json`）；可一键「基于证据板生成综述/大纲」，或在产出工作室编辑 MD/PPT/Outline。
5. 导出前运行引文核验（active 校验）；导出 PPTX/Marp/Markdown；或保存回答为 Wiki synthesis/question 页（QueryRef 晋升永久锚点）。
6. `wiki` 页与线程/批注也可导出 Markdown；整库可导出 Obsidian Vault 或离线 HTML（缺锚显式标注）。

#### 场景 D：重新解析 / OCR 升级 → 锚点迁移 → 影响面 → 复核

1. 用户替换解析器（如从内置 PDF 切到 Docling/OCR）或对低文本书执行「重新识别文字」。
2. 系统先生成 OCR 预览：新增页数、可保留引用/批注、需复核、无法定位数量。
3. 提交后生成新 revision，旧引文走锚点级联迁移：逐字命中保持 `active`；归一化漂移/模糊匹配变 `needs_review`（附候选）；低于阈值 `orphaned`；无法定位的批注在影响中列出。
4. 维护视图复核队列单条/批量接受候选；`impact <book_id>` 查看受影响页面/归属漂移/缺口候选/反证据候选（`pending-alignment.json`）。
5. 按需 `wiki rebuild` 或重跑 `build`；人工编辑段落与页面受保护。

#### 场景 E：插件安装与解析路由

1. 设置·文档解析与识别安装 `.ardea-plugin`；安装确认卡展示来源与数据处理方式；Doctor 静态诊断，需要时 `plugins doctor <id> --run`。
2. 在书库层配置解析偏好：`by_ext`（Word）、`by_profile`（学术 PDF）、扫描件策略「保留原文件 / 每次询问 / 自动识别」。
3. 导入时按路由调用插件；或对已导入低文本书触发 OCR 升级（走场景 D）。
4. 修改插件联网目标会自动撤销旧书库自动授权；凭据仅在执行时以 0600 临时文件注入。

#### 场景 F：Scope / 书架驱动的全链路聚焦

1. 给书打标签/设 Profile（或采纳 AI 建议）；在书库用标签树筛选并保存为 Shelf。
2. 该 Scope 可用于：`search --tag ...`、`build --tag ...`（只为选中的书编译/重建）、`query`/Agent 范围、`export`、`syntopical`、桌面 focus bar 与书籍过滤。
3. 范围口径在 CLI/HTTP/桌面统一为 `model.Scope`；`--book` 比 Scope 更严格，保证单书问答不泄漏跨书页面。

#### 场景 G：跨书综合与深度编研

1. 对多本相关书运行 `build --mode deep` → 每本生成 BookXRay / EvidenceUnit / EvidenceEdge / 导图 / 矩阵（按阅读棱镜组织）。
2. 单书导图页切换「导图 / 矩阵 / XRay」查看结构，按 lens 切换观察视角；导出 markmap/canvas 或矩阵 md/html。
3. 在对话线程或 `syntopical <question>` 中基于 Scope 生成跨书议题矩阵（按 `work_id` 去重、译本下钻）。
4. 用 `impact` 评估结构变更对页面/归属/缺口的影响，再决定重建。

#### 场景 H：审计与维护闭环

1. 常规 `lint`：坏锚点、待复核、孤儿、未链接、死链；`lint --deep --counterfactual` 做深度语义/反事实审计。
2. 对无效引文隔离并追加 `【待核实：原引用无效】`；复核队列处理候选；`pending-alignment` 跟踪结构变化。
3. `reindex` 离线重建索引并原子切换 generation；`books rm` 幂等删除并写墓碑，人工页归档保留。

### 4.6 功能耦合与变更影响矩阵（维护者视角）

| 变更对象 | 直接影响 | 需同步/重建 | 不需要动 |
| :--- | :--- | :--- | :--- |
| 替换解析器 / 重解析书籍 | 新 Doc-IR、新节划分、锚点迁移三态、批注复定位 | 迁移报告、复核队列、`impact`、相关 Wiki 重建 | 其他书、`workspace/` 中人工资产主体、模型配置 |
| 对书籍执行 OCR 升级 | 新 revision（旧版本可保留/回退对比）、页数与文本覆盖变化 | 锚点迁移、引文/批注影响预览、`build` 重跑 | 其他书、Curation 规则 |
| 修改 `curation/merges.yaml` / `aliases.yaml` | S2 归并/消歧与检索概念桥接变化 | 受影响概念页重建、`build` | 原文、既有章节卡片可保留 |
| 修改 `pins.yaml` / Taxonomy / Shelves | 置顶页、隐藏节点、Scope 分类与书架 | 相关 build/rebuild；Scope 过滤即时生效 | 解析与索引 |
| 修改 `schema/page-types` / prompts / `wiki.toml` | 页面结构、提示词、编译规则 | `build` 或 `wiki rebuild`（可 `--force`） | 原文/锚点/索引 |
| 修改 `curation/books.yaml`（如 `index_only`、`work_id`） | 是否参与自动编译、跨书作品聚合 | S3/S4 与 Syntopical 重跑 | 离线索引仍可检索书目 |
| 切换模型 provider/base_url | 缓存命名空间隔离、密钥绑定清除、成本变化 | 重新配置密钥并测试；旧缓存不复用 | 原文、锚点、索引、人工资产 |
| 修改单页 Wiki（人工） | 页面 `section_hashes` 变化 → 成为人工所有（或 `locked`） | 后续 build 保留该页/段；`wiki rebuild` 需显式操作 | 其他页面 |
| 修改 `workspace/`（批注/书签/证据板/线程/产出） | 无索引影响；仅引用锚点状态变化时需复核 | 无（随锚点迁移联动） | 全部构建与索引 |
| 修改 `ardea.toml [parsers]` / 插件授权 | 后续导入或 OCR 解析路由变化 | 新导入生效；已导入书需重解析/OCR 才变化 | 既有 Doc-IR/索引 |
| 修改 `[experiments]` 开关 | 检索启用实验性 PPR/重排 | 重启/重新查询生效 | 数据不重写 |
| `reindex` | 重建 `.ardea/` 索引层；校验失败锚点降级 `orphaned` | 索引代际切换；无需模型 | 全部真相层与构建产物 |
| `books rm` | 墓碑删除 + 派生清理 + 无人工编辑页面归档 | 列表/索引/地图/页面更新 | 人工页（归档）、`workspace` 资产记录 |
| 修改 `/api`/契约级行为 | 需同步更新契约文档与测试 | `make check`、`make check-cross` | 用户数据格式（受三层兼容约束） |

### 4.7 入口能力覆盖矩阵

| 能力 | 桌面端 | CLI | HTTP/SSE | MCP |
| :--- | :---: | :---: | :---: | :---: |
| 书库初始化 | ✓（向导） | ✓ `init` | — | — |
| 导入/解析/OCR 升级 | ✓ | ✓ `add` | ✓ | — |
| 书库浏览/分类/删书 | ✓ | ✓ `books` | ✓ | — |
| 离线检索 + 解释 | ✓ | ✓ `search --explain` | ✓ | ✓ `search_library` |
| 原文精读 / 锚点窗口 | ✓ | ✓ `read` | ✓ | ✓ `read_anchor_window` |
| 构建 S1–S4 / 三档模式 | ✓ | ✓ `build` | ✓（job+SSE） | — |
| Wiki 读/写/重建 | ✓ | ✓ `wiki` | ✓ | ✓ `read_wiki_page` |
| 地图 | ✓ | ✓ `map` | ✓ | ✓ `get_knowledge_map` |
| 单书导图/矩阵/XRay | ✓ | ✓ `mindmap/matrix` | ✓（含 lens） | —（Agent 工具可读线索） |
| 跨书主题矩阵 | ✓（线程/视图） | ✓ `syntopical` | ✓ | — |
| 影响报告 | ✓（维护） | ✓ `impact` | ✓ | — |
| 研究问答 Agent / 核验 | ✓（线程） | ✓ `query` | ✓ | ✓ `query_library` |
| 产出工作室/核验 | ✓ | —（CLI 可导出） | ✓ | — |
| 导出 Obsidian/HTML | ✓（Wiki/导出） | ✓ `export` | ✓ | — |
| 导出 PPTX/Marp/MD | ✓ | — | ✓ | — |
| Lint / 深度审计 | ✓ | ✓ `lint` | ✓ | — |
| Reindex | ✓ | ✓ `reindex` | ✓ | — |
| 插件管理/配置/Doctor | ✓ | ✓ `plugins` | ✓（静态 Doctor） | — |
| 模型配置/测试/导入 | ✓ | ✓ `config` | ✓ | — |
| 自动更新 | ✓ | — | — | — |

### 4.8 离线 / 在线边界（模型调用清单）

| 路径 | 是否调用模型 | 是否联网 | 说明 |
| :--- | :---: | :---: | :--- |
| `init`、`books`、`echo` 类管理 | 否 | 否 | 本地文件/DB 操作 |
| `add`（内置解析器） | 否 | 否 | 纯解析 + 建索引 |
| `add`（插件解析/OCR） | 否（Ardea 自身） | 取决于插件声明的 `processing`（本地离线/本机服务/远端） | 宿主只做本地协议与校验 |
| 默认 `search`、`read`、`map`、`wiki ls/show` | 否 | 否 | 词法 + 概念桥接 |
| `reindex` | 否 | 否 | 强制离线重建 |
| `export`（Obsidian/HTML/导图/矩阵） | 否 | 否 | 只读导出 |
| `build --dry-run` | 否 | 否 | 只估算 token/费用 |
| `build`（inspect/full/deep 正式） | 是 | 是 | 真实模型门禁；预算硬上限 |
| `query` / 桌面线程（chat） | 是 | 是 | Agent + 核验 |
| `search --expand` | 是（Fast LLM） | 是 | 有界扩词 + RRF |
| `lint --deep [--counterfactual]` | 是 | 是 | 深度语义审计 |
| 产出生成 / `syntopical` / 保存回答为页 | 是 | 是 | 引文白名单 + 核验 |
| `config test` / `config import-magpie` | 否（test 只测连通） | 是 | 连接验证/读取本机 Magpie 配置 |
| 自动检查更新 | 否 | 是 | 签名 feed |

---

## 5. 现状边界与未实现能力

| 项 | 状态 | 说明 |
| :--- | :--- | :--- |
| 插件角色 | 仅 `parser` 已实现 | `plugin-architecture-proposal.md` 中的 `artifact`（产物排版）与 `reading`（阅读视图）角色为**草案**，未实现；不要按三类角色宣传 |
| 向量检索 | 已移除 | 无 Embedding/HNSW/向量分片；学术调研文档中的向量方案为历史记录 |
| 检索实验 | 默认关闭 | `[experiments] subgraph_ppr`、`rerank_enabled` 存在但默认 false，不影响稳定路径 |
| 旧 `[plugins]` 书库配置 | 仅保留迁移 | 不授权执行；执行授权只认本机 `~/.config/ardea/plugins.toml` + 书库授权记录 |
| 设置中的进阶分类 | 存在 | 「Wiki 模板与提示词」「外部接入与命令行」在设置分类元数据中标记为 ProOnly/进阶分组，界面可编辑但需注意其影响面 |
| 深度阅读依赖 | 需要 `deep` 构建 | 单书导图/矩阵/XRay 依赖 deep 产物，无产物时不应伪造结构 |
| MCP 能力 | 只读+问答 | 5 个工具；不提供写操作/构建/插件管理 |
| 平台 | Windows / macOS / Linux | 桌面端构建在 CI 覆盖三端；macOS 需 CGO；CLI 纯 Go 交叉编译 |

---

## 6. 附录

### 6.1 CLI 命令速查

| 命令 | 主要参数 | 用途 |
| :--- | :--- | :--- |
| `init [dir]` | — | 初始化书库与模板 |
| `add <path...>` | `--parser auto|markdown|txt|epub|pdfium|<plugin>`、`--title/--author/--genre`、`--reparse` | 导入或重解析书籍（零模型） |
| `search <query>` | `--expand`、`--explain`、`--book`、`--genre`、`--limit`；Scope flags | 词法/概念桥接检索，可选 LLM 扩词与证据解释 |
| `read <ref>` | `--window`；`anchor_id` / `book_id:seq` / `block_id` | 读原文窗口、脚注、反链 |
| `books ls|rm <id>|tag <id>` | `--tag`、`--profile`、`--clear-tags` | 书目管理、删书、分类 |
| `build` | `--mode inspect|full|deep`、`--budget`、`--dry-run`、`--book`、`--concurrency`、`--force`；Scope flags | 四阶段知识编译/深度阅读 |
| `map` | `--depth 1-3`；Scope flags | 输出主题/概念地图 |
| `wiki ls|show <slug>|rebuild <slug>` | — | 浏览或重建单页 Wiki |
| `query <question>` | `--book`、`--save`、`--slug`、`--type synthesis|question`、`--window`；Scope flags | 研究问答（Agent + 核验），可保存为 Wiki 页 |
| `lint` | `--deep`、`--counterfactual` | 全库审计，error 非零退出 |
| `reindex` | — | 严格离线重建 SQLite + Bleve 索引 |
| `serve` | `--addr 127.0.0.1:7331`、`--unix` | 本地 HTTP/SSE API 服务 |
| `mcp` | — | stdio MCP Server（5 工具） |
| `export` | `--format obsidian|html`、`--out`；Scope flags | 导出知识库 |
| `config show|test|import-magpie` | `--model`、`--source`、`--fast`、`--strong`、`--dir`、`--list` | 配置查看（脱敏）/连通测试/从 Magpie 导入 |
| `plugins install|uninstall|register|list|enable|disable|remove|doctor|config` | 见 `--help`（`--replace`、`--purge-data`、`--run` 等） | 插件生命周期、路由与诊断 |
| `mindmap <book_id>` | `--format summary|markmap|canvas` | 单书导图（deep 产物） |
| `matrix <book_id>` | `--format markdown|html` | 单书矩阵 |
| `syntopical <question>` | `--book`、`--issue`、`--term`；Scope flags | 跨书主题矩阵 |
| `impact [book_id]` | — | 列出待对齐 / 输出书籍影响报告（只读） |

所有命令支持全局 `-L/--library` 与 `--json`；Scope flags（`--tag`/`--any-tag`/`--exclude-tag`/`--profile`）作用于 `search/build/query/export/syntopical` 等。

### 6.2 HTTP API 速查（`/api/v1` 前缀）

| 分组 | 端点 | 用途 |
| :--- | :--- | :--- |
| 书库 | `GET /library`、`GET/POST /books`、`DELETE /books/{id}`、`PUT /books/{id}/classification`、`GET /books/{id}/pages/{page}?dpi=`、`GET /books/{id}/mindmap`、`GET /books/{id}/matrix`、`PUT /books/{id}/lens` | 书库状态（脱敏）、导入/删除、分类、原页渲染、导图/矩阵、棱镜 |
| 文本与检索 | `GET /map`、`GET /wiki`、`GET/PUT /wiki/{slug}`、`POST /wiki/{slug}/rebuild`、`GET /read`、`GET /anchors/{id}`、`GET/POST /search` | 检索、阅读、Wiki 读写、地图 |
| 智能 | `POST /query`、`POST /build`、`POST /export[/{format}]`、`POST /lint`、`POST /reindex`、`POST /syntopical`、`GET /impact` | 问答/构建（异步 job）/导出/审计/索引/跨书矩阵/影响 |
| 任务 | `GET /jobs`、`GET /jobs/{id}`、`GET /jobs/{id}/events`（SSE） | 后台任务进度与取消 |
| 配置与插件 | `GET/PUT /config`、`GET /config/magpie`、`POST /config/import-magpie`、`POST /config/test`、`GET /plugins`、`POST /plugins/{id}/doctor`、`GET /health` | 配置（脱敏）、模型测试、插件元数据/静态诊断、健康检查 |

约束：写操作互斥（冲突返回 409）；请求体上限 16MiB；CORS 仅允许本地来源；`/plugins/{id}/doctor?run=true` 被禁止（仅静态诊断）；`/config`、`/library`、`/health` 不暴露密钥或插件命令行。

### 6.3 MCP 工具（5 个）

| 工具 | 用途 |
| :--- | :--- |
| `search_library` | 词法 + 概念桥接检索，可选扩词与证据分解 |
| `get_knowledge_map` | 多层主题/概念树 |
| `read_wiki_page` | 按 slug 读取已编译 Wiki 页 |
| `read_anchor_window` | 精确段落的上下文、脚注与反链 |
| `query_library` | 有据问答，可选单书范围 |

### 6.4 关键源码模块地图

| 模块 | 职责 |
| :--- | :--- |
| `cmd/ardea/` | CLI（全部子命令、`--json`）、插件配置命令 |
| `cmd/ardea-desktop/` | Viva 桌面端入口 |
| `internal/model/` | 领域模型：Book/Section/Card/Claim/Anchor/Scope/Curation/EvidenceUnit/Edge/FiveDimStatus/BookXRay/Mindmap/Matrix/PagePartitionManifest 等 |
| `internal/library/` | 书库路径、初始化模板、锁、版本、更新源、凭据 |
| `internal/parser/` | 内置 EPUB/PDFium/MD/TXT 解析、Registry、插件宿主调用、质量评估、分节/分区/覆盖 |
| `internal/storage/{sqlite,bleve}/` | SQLite meta 与 Bleve 词法双引擎、事务、迁移 |
| `internal/anchor/` | 锚点生成、级联重绑、三态迁移、重解析匹配 |
| `internal/pipeline/` | S1–S4 构建、深度阅读（xray/2a-2b/reconcile/mindmap）、Query、Outputs、Lint/Counterfactual、Syntopical、Impact |
| `internal/retrieval/` | 多词交错检索、分段块匹配、覆盖报告、实验性 PPR/重排 |
| `internal/agent/` | 研究 Agent 循环、8 工具、turnLedger、引文白名单、PostAnswerVerifier |
| `internal/llm/` | OpenAI 兼容 Provider、Composite、预算账本、响应缓存 v2 |
| `internal/service/` | 面向所有入口的统一服务层（书库/分类/Scope/Wiki/OCR/产出/QueryRef/插件） |
| `internal/plugins/` | 本机插件注册、包安装、授权、设置 Schema、密钥隔离、数据目录、跨平台租约/ACL |
| `internal/workspace/` | `workspace/` 持久化：线程、产出、证据板、书签、批注、引文、迁移 |
| `internal/export/` | Obsidian / HTML / PPTX / 导图 / 矩阵导出；缺锚与 slug 安全处理 |
| `internal/api/` | HTTP/SSE 服务、路由、中间件、脱敏、异步 job |
| `internal/mcp/` | stdio JSON-RPC MCP Server（5 工具） |
| `internal/wiki/` | Wiki 页面读写、frontmatter、人工编辑保留（`RenderHumanEditedPage`）、渲染辅助 |
| `internal/eval/` | 离线/基线/盲评/试金石/真实模型回归评测 |
| `ui/` + `ui/views/` | Viva 桌面端应用状态、工作台布局、11 类视图、主题/字体/快捷键/调色板、更新器 |
| `schema` 模板（`internal/library/templates/`） | 书库初始化模板：`ardea.toml`、`curation`、`schema`（7 页面类型 + 16 提示词模板）、`wiki/index.md`、`log.md` |

### 6.5 术语表

| 术语 | 含义 |
| :--- | :--- |
| **Canonical Doc-IR** | 解析后的规范文档中间表示：正文块流 + 脚注流、TOC、原文与规范化文本、位置定位 |
| **Anchor（锚点）** | `a_xxxx` 持久引用，五元组定位，状态 `active` / `needs_review` / `orphaned` |
| **Card / Claim（节卡片/断言）** | S1 从原文抽取的带引文、说话者、作者立场五态、概念键/别名的结构化断言 |
| **S1–S4** | 节卡片 → 概念归并 → 主题地图 → Wiki 页面编译四阶段知识编译 |
| **QueryRef（`qref_*`）** | 问答期间临时引用；保存为 Wiki/笔记时才晋升为永久 `a_*` |
| **Pinboard（证据板）** | `workspace/pinboard.json` 中用户收集的引文证据，可生成综述/大纲/PPT |
| **Scope / Shelf** | 统一范围对象（标签/Profile/书）与保存为命名的书架 |
| **Reading Lens（阅读棱镜）** | 6 种体裁观察视角，决定导图/矩阵轴与提示词，不修改原文 |
| **XRay / EvidenceUnit / EvidenceEdge** | deep 模式生成的书籍透视与可追溯的论据单元/关系边（支撑、反驳、限定等） |
| **FiveDimStatus** | 五维正交状态：锚点、支持与归属、覆盖与通道、适用性与可比性、发布状态 |
| **Tier1/Tier2/Tier3** | 重解析锚点匹配层级：逐字命中 → 归一化漂移 → 模糊匹配；决定三态迁移结果 |
| **QueryRef 晋升** | 将临时引用验证并写入永久锚点表，使回答沉淀为可反链的 Wiki 内容 |
| **Generation** | `.ardea/generation.json` 标记的索引代际；`reindex` 通过 staging 原子交换实现一致切换 |
| **Work（作品）** | `curation/books.yaml` 中 `work_id` 聚合的同作品多版本/译本，用于 S3、跨书矩阵与去重 |
| **Index-only（闭架）** | `index_only` 标记的书仅参与词法检索，不进入自动 Wiki 编译 |
