# Ardea 架构设计规范（v1.1）

> **配套工程契约**：[docs/architecture/contracts.md](contracts.md)（锚点生命周期、离线双引擎重建、人工锁、隔离标注与删除语义的单一事实源）

## 1. 产品定位与设计原则

### 1.1 产品定位

**Ardea** 是一个开源、本地优先（Local-first）的个人藏书知识引擎。用户导入个人藏书（PDF、EPUB、Markdown、TXT）后，系统自动完成结构化解析、跨书概念对齐与主题聚类，构建一套**持续生长的知识地图与主题 LLM-Wiki**，并确保 Wiki 中的每一条核心论断都能一键跳回原书的精确原文与上下文。

产品演进分两步走：
1. **内核先行（CLI + 本地 API）**：先把文本微内核、混合检索与 LLM-Wiki 构建流水线通过命令行与本地服务跑通并完成评测。
2. **原生桌面与生态接入**：基于 Go 原生 GPU 桌面框架 **[`vivaui/viva`](https://github.com/vivaui/viva)** 构建桌面交互界面（知识地图、溯源 Wiki 视图、分屏原书阅读器），并在后期按需暴露薄壳 MCP / CLI Skill 供外部编码或对话 Agent 接入。

### 1.2 核心设计原则（按优先级排序）

1. **原文是唯一事实来源**：所有卡片、概念表、知识地图与 Wiki 页面均为可重建或可校验的派生物，任何高层综合结论的证据链末端必须指向不可变原典。
2. **文件是真相，数据库是缓存**：凡需人阅读、编辑、备份与版本控制的内容（原书、Schema、Wiki 页面、人工裁定）一律采用普通文件存储；所有数据库与检索索引均属于可随时通过 `ardea reindex` 从文件重建的派生缓存。
3. **确定性溯源与立场归因**：所有引用绑定抗漂移文本锚点；LLM 严禁凭记忆默写引号原文，必须输出锚点占位符由程序确定性回填；中间层显式区分“本书作者观点”与“作者转述/反驳的他人观点”，并区分“原文明示 / 跨书归纳 / 库中空白”。
4. **人工主权永不丢失**：用户的术语纠错、合并约束与直接修改过的 Wiki 段落享有最高优先级，任何重算或增量更新不得覆盖人工成果。
5. **增量演进与成本可控**：支持“全量精读”与“快速预览”双模式；以结构化“节卡片”作为中间层隔离大规模重算；运行前预估费用，支持预算熔断、响应缓存与断点续跑。
6. **语言无关与组件可插拔**：中文体验优先，但底层架构不绑定单一自然语言（支持多语藏书、跨语种概念归并与可配置输出语言）；解析器、分词器、存储索引与 LLM 提供方全部通过接口解耦。
7. **低运维与弹性规模**：拒绝需手工维护的重型常驻数据库/中间件；允许宿主自动托管的按需子进程扩展重型能力（用完即退）；从几本书到上千本书均可在单机平滑运行。

---

## 2. 总体架构与低运维多进程拓扑

### 2.1 语言分工与进程模型

- **核心主体（Go，默认纯 Go 无 CGO 路径）**：
  - 承担 CLI、本地守护 API、书库文件系统管理、内置轻量解析（MD / TXT / EPUB / 原生数字 PDF）、双引擎存储与检索（SQLite + Bleve，零向量库与零 Embedding 依赖）、并发 LLM 知识构建编排、锚点校验与引文回填。
  - 编译秒级、构建缓存极小（彻底规避 Rust 巨量编译产物占满磁盘的问题），编译产物为十余 MB 级独立二进制。
- **桌面前端（Go + `vivaui/viva`，第二阶段接入）**：
  - 采用 Metal / Direct3D 11 / Vulkan 原生 GPU 直绘，零 WebView 运行时开销，自带 `Tree`、`Canvas`、中日韩输入法（CJK IME）支持与双向链接图等源码级组件。
  - 与内核同为 Go 语言，既可在同进程直接调用 `ardea` 核心包，也可通过本地 API 通信；开发过程中沉淀的通用富文本/图谱 UI 能力可直接向上游 `vivaui/viva` 社区贡献。
- **按需插件进程（任意语言，主要是 Python，用完即退）**：
  - 复杂双栏学术 PDF、密集页底脚注与扫描版 OCR（如 Docling、MinerU）依赖数 GB 的 Python 视觉模型生态。通过 **`stdio` JSON-RPC 子进程协议**将其彻底隔离：日常检索、浏览 Wiki、导入普通格式书籍时**无需安装 Python**；仅当导入复杂 PDF 时由 Go 主进程按需拉起插件进程，输出规范文档 JSON 后立即退出，零后台常驻开销。

```mermaid
flowchart TB
    subgraph CLIENT["交互入口层"]
        CLI["ardea CLI"]
        VIVA["Viva 原生 GPU 桌面端（Go，Phase 2）"]
        EXT["外部 Agent / MCP 薄壳（Phase 3）"]
    end

    subgraph CORE["Ardea Go 核心（单一轻量二进制）"]
        API["统一服务层 & 本地 HTTP / Unix Socket API"]
        PIPE["LLM-Wiki 引擎（Ingest / Query / Lint & 任务断点调度）"]
        KERNEL["文本微内核（Canonical IR / 抗漂移锚点 / 确定性引文回填）"]
        STORE["检索与缓存抽象层（Storage Interfaces）"]
    end

    subgraph DATA["本地书库文件夹（Library Directory）"]
        TRUTH["真相文件层：sources/ · schema/ · wiki/*.md · curation/*.yaml"]
        BCACHE["构建资产层：build/cards/*.jsonl · build/llm-cache/"]
        ICACHE["可删索引层（.ardea/）：SQLite · Bleve 全文"]
    end

    subgraph EXTERNAL["外部按需依赖"]
        PLUG["解析扩展子进程（Python Docling / MinerU 等，stdio JSON-RPC）"]
        MODEL["模型服务（OpenAI 兼容云端 API / Anthropic / Gemini / 本地 Ollama）"]
    end

    CLI --> API
    VIVA --> API
    EXT -.-> API
    API --> PIPE
    API --> KERNEL
    PIPE --> KERNEL
    PIPE --> STORE
    KERNEL --> STORE
    PIPE --> TRUTH
    PIPE --> BCACHE
    STORE --> ICACHE
    KERNEL <-- "按需拉起，用完即退" --> PLUG
    PIPE -- "HTTP / JSON Schema" --> MODEL
```

### 2.2 开源许可证合规边界

作为开源产品，核心默认依赖严格限定为**宽松开源协议**，杜绝传染性协议进入主干：

| 模块 | 默认选型 | 协议 | 说明 |
|---|---|---|---|
| 桌面 UI 框架 | `vivaui/viva` | Apache-2.0 | Go 原生 GPU UI |
| 嵌入式关系库 | `modernc.org/sqlite`（可选 `-tags cgo_sqlite` 切 `mattn/go-sqlite3`） | BSD-3-Clause / MIT | 基于标准库 `database/sql`：默认免 CGO 保持与 Viva 一致的纯 Go 跨平台构建，亦可按需编译切换原生 C 驱动 |
| 嵌入式全文检索 | `blevesearch/bleve/v2` | Apache-2.0 | 纯 Go 全文搜索引擎 |
| 多语/中文分词 | `go-ego/gse` + 内置 CJK Bigram | Apache-2.0 | 纯 Go 分词，支持动态挂载书库自定义词典 |
| 内置 PDF 文本提取 | `klippa-app/go-pdfium` (`wazero`) | MIT / Apache-2.0 / BSD | 通过纯 Go WebAssembly 运行时执行 PDFium，免 CGO |
| 内置 EPUB / MD / TXT | Go 标准库 + `golang.org/x/net/html` + `goldmark` | BSD / MIT | 严禁默认引入 AGPL 的 `ebooklib` 或 `PyMuPDF` |
| 可选高级 PDF 插件 | `ardea-plugin-docling`（MIT）/ 用户自装插件 | 插件独立隔离 | PyMuPDF（AGPL）、MinerU（自定义协议）仅允许用户自行作为外部独立进程配置，不随主仓库分发 |

---

## 3. 书库目录结构与存储检索架构

### 3.1 书库文件夹布局（“一个书库即一个目录”）

```text
my-library/
├── ardea.toml                   # 【配置】单一 Chat/Reasoning 模型接口、默认输出语言、插件声明（零 Embedding 配置）
├── schema/                      # 【真相 / Git 追踪】LLM-Wiki 规则与页面模板
│   ├── wiki.toml                #   全局写作红线、认知标注规范、引用格式约定
│   ├── page-types/              #   可扩展页面类型定义（source/concept/entity/topic/synthesis/question...）
│   └── prompts/                 #   S1 抽卡、S2 归并、S3 命名、S4 编译/修补、Query、Lint 提示词模板
├── wiki/                        # 【真相 / Git 追踪】人机共写的 Markdown 知识库
│   ├── index.md                 #   全库层级主题地图与目录骨架
│   ├── log.md                   #   追加式演进日志（记录每次 ingest / query 写回 / lint / 新类型提议）
│   ├── topics/                  #   按页面类型分目录存放（目录结构跟随 schema/page-types/）
│   ├── concepts/
│   ├── entities/
│   ├── sources/
│   └── syntheses/
├── curation/                    # 【真相 / Git 追踪】人工主权裁定
│   ├── aliases.yaml             #   跨译本/跨语种概念别名绑定
│   ├── merges.yaml              #   强制合并与禁止合并（do_not_merge）约束
│   └── pins.yaml                #   钉选页面、隐藏噪音节点、书目元数据覆写
├── sources/                     # 【真相 / 独立备份】不可变原书文件（sha256/<前2位>/<完整哈希>.<ext>）
├── build/                       # 【贵缓存 / 建议保留】重算需消耗 LLM Token 的结构化中间产物
│   ├── doc-ir/                  #   各书解析出的规范文档 JSON（按 book_id + revision_id 存放）
│   ├── cards/                   #   每本书的节卡片（<book_id>.jsonl）
│   └── llm-cache/               #   按请求指纹寻址的 LLM 响应缓存
└── .ardea/                      # 【便宜缓存 / 随时可删】一条离线零调用 ardea reindex 即可完整重建
    ├── generation.json          #   同代清单与原子切换标识
    ├── meta.sqlite              #   SQLite：书目版本、节点树、锚点坐标、概念关系边、任务断点队列
    └── bleve/                   #   Bleve v2：gse + CJK Bigram + 概念桥接 ID 倒排与正排高亮索引
```

### 3.2 `.ardea/` 两大存储引擎职责切分（`SQLite + Bleve` 零向量双引擎）

两类存储全部封装在清晰的 Go 接口（`MetaStore`、`LexicalIndex`）之后，协调写入按 `revision_id` 幂等执行，并通过 `.ardea/generation.json` 维护同代一致性：

1. **SQLite（`meta.sqlite`）—— 精确关系与状态引擎**
   - 存放：`books`、`revisions`、`sections`、`blocks`（元数据与文件偏移，大段正文按需从 `doc-ir` 或压缩列读取）、`anchors`（五元组抗漂移锚点）、`concepts`、`links`（Wiki 双链与概念共现边）、`backlinks`（原文段落被哪些 Wiki 页引用）、`jobs`（构建断点与预算账本）。
   - 开启 `WAL` 模式，满足 CLI / API 并发读与后台增量任务写。
2. **Bleve v2（`bleve/`）—— 独立嵌入式全文与概念桥接引擎**
   - 索引粒度：`Section`（节摘要与卡片特征）与 `Block`（原文段落与脚注）两类文档。
   - **突破中文 2 字词与译名盲区的三通道字段设计**：
     - `text_seg`：多语言词法切分（中文采用 `gse` 搜索模式 + 书库自动挖掘/人工配置的术语词典；英文/西文走标准词干/小写归一化）。
     - `text_bi`：对连续中日韩字符额外生成 **CJK Bigram（二字滑窗）** 索引列——即使遇到词典未收录的古籍双字词、生僻音译人名，也能 100% 召回，不退化为全表扫描。
     - `concept_ids`：入库时命中 `curation/aliases.yaml`、已归并概念表或 `S1` 产出的可选 `CanonicalKey`/`Aliases` 桥接术语，统一注入规范概念 ID，并叠加仅人工确认的 **1-hop narrower SKOS** 关系，解决跨译本/跨语种与稀有旧译名排序倒挂。
   - 原生提供短语查询（Phrase）、词距邻近查询（Proximity）、按书/体裁分面统计（Facets）以及搜索结果上下文高亮。
   - **可解释证据与可选有界词项扩展**：每次检索返回 `SearchHit.Evidence`（`exact_phrase`、`heading_match`、`concept_bridge`、`lexical_bm25`）并支持 `--explain`；可选 `--expand`（默认关闭）经 Fast LLM 执行有界词项扩展，走 `InterleavedMultiTermSearch` 与**有界权重 RRF**（原始查询权重 `1.0`，扩展词总权重 `0.45`）融合排序后返回原文归因窗口。

---

## 4. 核心数据模型与契约

### 4.1 规范文档中间表示（Canonical Document IR）

所有内置解析器与外部解析插件都必须输出统一版本的 Canonical Document IR（存为 `build/doc-ir/<book_id>@<rev>.json`）：

- **双流分离**：正文块流（`heading` / `paragraph` / `quote` / `table` / `entry`）与注释块流（`footnote`）显式分离，通过 `footnote_refs` 双向关联，严禁页底脚注在物理分页处劈开跨页正文句子。
- **逻辑节规整（Sectioning）**：优先采用原书 TOC 层级树；当原书无目录或单章超长（如 > 1.5 万字的小说/史书）时，按标题启发式与段落词汇内聚度自动切分为约 **3,000–6,000 字的逻辑节（Section）**，作为抽卡片与知识编译的标准单元。
- **双文本视图**：每个 `Block` 保存原始展示文本 `raw_text` 与确定性清洗后的寻址文本 `norm_text`（NFKC 归一化、去空白换行、剥离孤立上标引注符），支撑跨版本抗漂移比对。

### 4.2 抗漂移复合锚点（Resilient Anchor）

系统对外（在卡片与 Wiki 中）一律暴露稳定的 `anchor_id`（如 `a_8f31c29b`），绝不裸露易变的段落序号 `seq`：

```json
{
  "anchor_id": "a_8f31c29b",
  "book_id": "b_city_of_god_zh",
  "revision_id": "rev_20261215_pdfium_v1",
  "section_path": ["第十四卷", "第二十八章"],
  "page_label": "p. 412",
  "exact": "两座城是由两种爱建立的：地上之城由爱自己到蔑视上帝的程度而建立",
  "prefix": "于是我们可以看到，在人类社会中，",
  "suffix": "；天上之城则由爱上帝到蔑视自己的程度而建立。",
  "norm_offset_hint": 384920
}
```

- **重解析自愈原则（Phase 2 完整落地迁移器，MVP 先固化完整锚点数据）**：当某书更换更强解析器生成新 `revision` 时，按 `精确子串匹配 → 前缀后缀夹击模糊对齐 → 失败则标记 orphaned` 级联重绑；**宁可诚实标记“孤立待核对”，绝不强行吸附到低相似度错误段落**。
- **确定性引文回填**：LLM 在生成 Wiki 页面时，若需直接引用原话，只能书写 `{{quote:a_8f31c29b}}`，若是论断尾注则写 `[^a_8f31c29b]`；落盘渲染器根据 `anchor_id` 从原典记录中字节级回填原文与页码出处，把“引文篡改率”压至 0%。

### 4.3 节卡片（Section Card —— 隔离原文规模与 Wiki 的核心中间层）

存放在 `build/cards/<book_id>.jsonl`，每节对应一条结构化记录：

```json
{
  "card_id": "card_b_city_of_god_zh_s0142",
  "book_id": "b_city_of_god_zh",
  "revision_id": "rev_20261215_pdfium_v1",
  "section_id": "s0142",
  "heading_path": ["第十四卷", "第二十八章"],
  "summary": "界定地上之城与天上之城的根本分野在于“爱自己”与“爱上帝”两种终极之爱。",
  "mentions": [
    {"surface": "地上之城", "kind": "concept", "canonical_key": "earthly city", "aliases": ["city of earth"]},
    {"surface": "天上之城", "kind": "concept", "canonical_key": "heavenly city", "aliases": ["city of god"]}
  ],
  "claims": [
    {
      "claim": "人类社群的终极分野取决于爱的指向：自爱至蔑视上帝构成地上之城，爱上帝至舍己构成天上之城。",
      "speaker": "奥古斯丁（本书作者）",
      "author_stance": "endorse",
      "modality": "certain",
      "anchor_id": "a_8f31c29b"
    }
  ],
  "model": "qwen-plus",
  "prompt_hash": "sha256:4d1e..."
}
```

- **程序准入门槛**：LLM 输出每条 `claim` 时须给出原节内的逐字证据片段；Go 内核在 `norm_text` 中执行确定性查找并生成 `anchor_id`，**查找不到原文的断言直接剔除或触发单次重试**，绝不带病入库。
- **立场五态（`author_stance`）**：强制区分 `endorse`（作者主张）、`report`（中立转述）、`refute`（作者批驳的靶子）、`ironic`（反讽/不可靠叙述）、`uncertain`（存疑），从源头拦截“把论敌观点当作者观点”。

### 4.4 Schema 驱动的 Wiki 页面与人工段落保护

1. **可扩展页面类型（`schema/page-types/*.toml`）**
   - 默认预置 6 类模板：`source`（单书导读与结构脉络）、`concept`（核心概念跨书考辨）、`entity`（人物/学派/作品）、`topic`（聚类生成的宏观/中观主题）、`synthesis`（由深度问答沉淀的跨书专题比较）、`question`（争议焦点与藏书覆盖空白）。
   - 用户可自由修改或新增 `.toml` 类型模板；LLM 在 `ingest` 时若发现高频异质结构，可在 `wiki/log.md` 中写入类型或新页提议。
2. **三类认知边界显式标注**
   - Wiki 正文通过统一语法块/徽章区分：**原文明示**（必带 `[^a_xxxx]` 锚点）、**跨书归纳**（综合多条不同书锚点得出的对比判断）、**库中空白（Coverage Gap）**（明确指出当前藏书未涉及某关键脉络，默认禁止用大模型外部常识静默填补）。
3. **人工直接编辑保护（段落级哈希锁，`D5 = c`）**
   - 每篇 Wiki 页的 YAML Frontmatter 记录上次机器生成时的 `section_hashes`（按二级标题或自然段计算内容指纹）以及整页开关 `locked: false`。
   - 用户用任意编辑器直接改写某段 Markdown 后，下次增量构建检测到该段当前哈希 ≠ 上次生成哈希，即自动将该段识别为**人工接管段落（Human-Owned）**，后续修补与重编译均原样保留该段。

---

## 5. LLM-Wiki 知识构建与演进流水线

系统围绕 **`ingest` / `query` / `lint`** 三大循环运转：

### 5.1 `ingest` 构建流水线（拆分为确定性入库 `add` 与知识编译 `build`）

| 阶段 | 执行内容 | LLM 消耗 | 关键机制 |
|---|---|---|---|
| **S0 解析与建索引** (`ardea add`) | 原书哈希存档 → 路由内置解析器或外部插件 → 产出 Canonical IR → 写入 SQLite、Bleve 全文索引 | **0 Token** | 即使不配任何 API Key，此时已具备完整的毫秒级本地搜书与原文阅读能力 |
| **S1 节卡片抽取** (`ardea build`) | 遍历新增/变更书籍的逻辑节抽取 `Section Card`，可选产出标准化英文/原语学术词 `CanonicalKey` 与 0–2 个公认译名/缩写 `Aliases` 用于跨语桥接（严禁编造、严禁写回 `curation/aliases.yaml`；零向量计算）；支持 `--mode full` 与 `--mode inspect`（兼容 `preview` 别名） | 低价高吞吐模型 | 执行前可 `--dry-run` 输出精确 Token 与金额预估；支持 `--budget` 硬上限、goroutine 并发限流与逐节落盘断点续跑 |
| **S2 概念归并** | 先执行领域拆分 LLM 裁决与 `curation/` 硬约束（`aliases.yaml` / `merges.yaml`）→ 通过四通道发现候选对（`bilingualPairs`、`CanonicalKey`/`Aliases` 桥接、词法形态 Jaccard/包含度、分桶 Fast LLM 发现）→ 经带领域标签与上下文的统一 `s2_merge.md` 裁定等价概念 → 回刷 Bleve `concept_ids` | 极低（仅候选对） | 人工一旦在 `curation/` 声明 `do_not_merge`，系统永久遵守 |
| **S3 主题地图构建** | 在内存中基于按作品饱和的 `cooccur` 边与有界结构亲和边（次级标签 / 人工 SKOS 关系）构建加权图 → 运行 Louvain 社区发现 → Fast LLM 归置孤立概念簇并生成简明命名与导语 → 更新 `wiki/index.md`（知识地图骨架） | 极低（仅簇命名与孤立概念归置） | 无需图数据库，万级节点内存聚类毫秒至秒级完成 |
| **S4 Wiki 编译与更新** (`W1 = c`) | **混合更新策略**：<br>1. **首次生成 / 强制重建**：按书目与 `author_stance` 均衡配额召回关联卡片与关键原文窗口，由较强模型编译页面并由程序回填引文；大概念拆分改由一次性结构化 Fast LLM 子维度分组命名（附 Go 侧无损覆盖与 `maxCards` 兜底）。<br>2. **日常新增书目（增量修补）**：仅对受波及概念/主题页传入“旧页面（保护人工段）+ 新书增量卡片”做局部增补，省钱且保留既有洞见。<br>3. **防漂移重置**：当 `lint` 检出该页存在锚点失真/逻辑冲突，或用户执行 `ardea wiki rebuild <slug>` 时，自动回退至从全量底层卡片全新重编译（保留人工段）。 | 较强推理模型（支持惰性按需或批量预热） | 每次变更追加一行结构化记录到 `wiki/log.md` |

### 5.2 `query`（溯源问答与复利写回）

- 用户通过 `ardea query "<问题>"` 提问时，系统通过 Bleve 双语概念桥接与可选有界词项扩展（`InterleavedMultiTermSearch` + 有界权重 RRF：原查询 `1.0`，扩展词总权重 `0.45`）同时检索已有 `wiki/` 页面、`Section Cards` 与原典 `Blocks`；研究 Agent 则通过多词词法检索、双语桥接工具与结构导航回读原典。
- 读取原文时强制执行**归因扩窗（Attribution Window）**：自动附带命中段的前后相邻段上下文及本页关联脚注，使转折词（“虽然……然而……”“某派宣称……实则不然”）完整进入上下文。
- 若回答具有长期参考价值，附加 `--save`（或交互确认）即可按 `synthesis` 或 `question` 模板落盘为新 Wiki 页，并自动织入 `index.md` 双链网络，实现 LLM-Wiki 的“越问越厚（Compounding）”。

### 5.3 `lint`（知识库健康体检）

分为**零 Token 确定性检查**与**可选 LLM 语义审计**两档：
- **确定性检查（秒级全库扫描）**：`[^a_xxxx]` 锚点是否存在或已孤立、`{{quote:...}}` 与原典是否一致、是否存在无任何锚点支撑的裸论断段落、双链死链、孤立概念页、底层卡片已更新但页面尚未刷新的 `stale` 状态。
- **语义审计（`ardea lint --deep`）**：针对跨页同名概念说法矛盾、高风险反驳语境（命中转折/批驳词的引文）抽样核查立场是否倒置，并汇总“高频提及但藏书缺乏专论”的**库中空白清单**。

---

## 6. 插件协议、接口面与代码仓库规划

### 6.1 外部解析器插件协议（`stdio` JSON-RPC 2.0）

任何可执行文件（如 `ardea-parser-docling` 或通过 `uv run` 封装的 Python 脚本）只需实现两条标准输入输出方法即可挂载到 `ardea.toml`：
1. `plugin.describe` → 返回插件名称、版本、支持的扩展名（如 `[".pdf"]`）与能力标签（`["layout", "ocr", "footnotes"]`）。
2. `plugin.parse` → 入参 `{source_path, book_id, options}`，通过 `stderr` 或 JSON-RPC notification 流式上报页级进度，最终返回符合 §4.1 规范的 Canonical Document IR JSON 文件路径。

### 6.2 CLI 命令面与本地 API

所有 CLI 命令均原生支持 `--json` 结构化输出，底层与 `ardea serve` 复用同一套 Go Service 层：

```text
ardea init [dir]                                             # 初始化书库目录、配置与默认 schema/
ardea add <path...> [--parser auto|pdfium|docling]           # 解析书籍并建立 SQLite / Bleve 索引（0 LLM）
ardea build [--mode full|preview] [--budget USD] [--dry-run] # 运行 S1–S4 构建卡片、知识地图与 Wiki
ardea search <query> [--expand] [--explain] [--book ID] [--stance ...]
ardea read <anchor_id|book_id:seq> [--window 1]              # 查看原文归因窗口、页码与关联脚注
ardea map [--depth 2]                                        # 在终端浏览层级知识地图与关联桥接
ardea wiki ls | show <slug> | rebuild <slug>                 # 查看或单页重编译 Wiki（自动回填引文）
ardea query "<question>" [--save [slug]]                     # 基于书库带锚点问答，可选沉淀为新 Wiki 页
ardea lint [--deep]                                          # 运行确定性锚点/双链体检（及可选深度立场审计）
ardea reindex                                                # 销毁 .ardea/ 并离线零调用从真相文件与 build/ 无损重建全部索引
ardea serve [--addr 127.0.0.1:7331 | --unix .ardea/api.sock] # 启动本地 HTTP JSON + SSE 任务流接口
```

### 6.3 Go 代码仓库目录规划

```text
ardea/
├── cmd/
│   ├── ardea/                   # CLI 与 serve 守护入口
│   └── ardea-desktop/           # Phase 2：基于 vivaui/viva 的原生 GPU 桌面应用入口
├── internal/
│   ├── library/                 # 书库目录生命周期、ardea.toml、curation/ 与 schema/ 加载器
│   ├── model/                   # 核心领域类型：Canonical IR、Anchor、SectionCard、WikiPage
│   ├── parser/                  # 解析器接口、路由策略、内置实现（md/txt/epub/pdfium）与 stdio 插件宿主
│   ├── anchor/                  # 规范化投影（norm_text）、锚点生成、确定性引文回填与重解析重绑器
│   ├── storage/
│   │   ├── store.go             # MetaStore / LexicalIndex 抽象接口与有界权重 RRF 融合器
│   │   ├── sqlite/              # modernc.org/sqlite 元数据、关系边与任务断点实现
│   │   └── bleve/               # Bleve v2 + gse 多语分词 + CJK Bigram + 概念桥接 ID 实现
│   ├── llm/                     # 统一 Chat / Structured Output 客户端、计费预估与文件缓存
│   ├── pipeline/                # S1 抽卡、S2 概念归并、S3 内存图聚类与地图生成、S4 Wiki 混合更新、Query、Lint
│   └── api/                     # 本地 HTTP / Unix Socket 路由与 SSE 进度推送
├── ui/                          # Phase 2：Viva 视图与组件（知识地图、溯源 Markdown 视图、阅读器）
├── plugins/                     # 官方可选外部插件示例（如 Python parser-docling 封装脚本与协议文档）
├── assets/
│   └── brand/                   # 品牌视觉标识（ardea.svg）
└── docs/
    ├── architecture/            # 正式架构设计规范（本文档）
    └── research/                # 前期深度调研归档
```

---

## 7. 分阶段落地路线图

### Phase 1：MVP —— 内核、双引擎检索与 LLM-Wiki 命令行闭环
- 完成 `ardea init / add / search / read / reindex`：打通 MD、TXT、EPUB 与 `go-pdfium`（`wazero`）解析，落地 Canonical IR、复合锚点、`SQLite + Bleve(gse + bigram + 概念桥接)` 零向量双引擎检索。
- 完成 `ardea build / map / wiki / query / lint / serve`：打通 S1（`full`/`preview` 双模式 + 预算预估 + 断点续跑）→ S2 概念归并 → S3 主题聚类与 `index.md` → S4 混合编译与确定性引文回填 + 段落哈希人工保护。
- **验收基准**：使用约 10 本跨体裁样书（含人文、神学、历史、小说、工具书）建立自动化回归评测集，单独验收中文 2 字核心词召回率、异译概念对齐、引文 0 篡改回填，以及反驳语境下的 `author_stance` 准确率。

### Phase 2：Viva 原生 GPU 桌面端与重型 PDF 插件
- 基于 `vivaui/viva` 构建跨平台桌面应用：交互式层级知识地图 + 局部关系图、支持行内悬停预览与认知边界分色的 Wiki 阅读/编辑视图、支持反向引用高亮的分屏原书阅读器、导入进度与成本仪表盘（共性基础组件回馈 Viva 上游）。
- 提供开箱即用的 `parser-docling`（及可选 MinerU）Python 插件脚本，重点攻克双栏排版与复杂页底脚注重组；上线重解析后的三级锚点自愈迁移器。

### Phase 3：外部 Agent 生态与高级审计
- 在 `ardea serve` 之上提供极简无状态 MCP 适配器与本地 `SKILL.md`，让 Claude Code、Codex 等外部 Agent 能直接消费已验证的 LLM-Wiki 与原典锚点。
- 丰富一键导出能力（标准 Obsidian 双链库导出、静态 HTML 知识站点导出）及高风险论战文本的触发式反事实立场二次审计。

---

## 8. 与通用 RAG 框架的核心差异

通用 RAG 框架聚焦于“给定提问，按相似度召回若干文本块并生成即时回答”，容易丢失立场归属（如把作者引述并批驳的观点当成作者主张），且无法区分原典缺席与抽样未覆盖。

Ardea 将双引擎词法与概念桥接检索作为底层底座，在其上构建了可审计、可增量演进的**结构化知识编译层**：
- **逐字原典锚点（W3C TextQuote + `needs_review` 保护）**：所有论断绑定精确块级引用，修订重解析发生文本漂移时进入 `needs_review` 候选复核，绝不静默篡改原典引文。
- **立场与认识论显式建模**：SectionCard 记录 `proposer`、`author_stance`、`modality` 与校验状态，Wiki 编译对高风险立场注入归因窗口，对失锚论断自动追加 `【待核实：原引用无效】` 隔离标记。
- **段落级人工主权与复利沉淀**：`wiki.HasHumanEdits` 保护用户精修段落不被机器覆盖，`query --save` 与 `lint` 形成“问答沉淀 → 一致性体检 → 再演化”的闭环。
