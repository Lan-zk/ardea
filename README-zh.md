<div align="center">
  <img src="assets/brand/ardea.svg" alt="Ardea Logo" width="96" />
  <h1>Ardea</h1>
  <p><strong>本地优先的个人藏书知识库：把电子书整理成可持续演进的个人 Wiki，每条观点都能直接定位回原书段落，你亲手写的笔记永远不会被覆盖。</strong></p>

  <p>
    <img src="https://img.shields.io/badge/Go-1.27+-00ADD8?style=flat-square&logo=go&logoColor=white" alt="Go 1.27+" />
    <img src="https://img.shields.io/badge/CLI-Zero--CGO-395d6d?style=flat-square" alt="Zero-CGO CLI" />
    <img src="https://img.shields.io/badge/Storage-SQLite%20%2B%20Bleve-6f978e?style=flat-square" alt="SQLite + Bleve" />
    <img src="https://img.shields.io/badge/Architecture-Local--First-d4944b?style=flat-square" alt="Local-First" />
    <img src="https://img.shields.io/badge/Protocol-HTTP%20%2F%20SSE%20%2B%20MCP-395d6d?style=flat-square" alt="HTTP/SSE + MCP" />
  </p>

  <p>
    <a href="README.md">English</a> | <strong>简体中文</strong>
  </p>

  <p>
    <a href="#为什么用-ardea">为什么用 Ardea</a> ·
    <a href="#核心功能">核心功能</a> ·
    <a href="#整体架构">整体架构</a> ·
    <a href="#快速上手">快速上手</a> ·
    <a href="#命令与-mcp-工具">命令与 MCP</a> ·
    <a href="#更多文档">更多文档</a>
  </p>

  <p>
    <img src="docs/images/hero-banner.png" alt="Ardea — 把个人藏书整理成可核对原文的个人 Wiki" width="880" />
  </p>
</div>

---

**Ardea**（取自苍鹭属的学名 *Ardea*）是一款开源、本地优先的个人藏书知识引擎，适合深度阅读者、研究者和写作者使用。把你的电子书（**EPUB、PDF、Markdown、TXT**）导进来，Ardea 会帮你持续整理出一套**多级知识地图与主题 Wiki**；同时，系统会逐字核对每一条引用，确保 Wiki 和问答里的每句结论，都能直接打开原书对应的段落和前后文。

---

## 为什么用 Ardea？

大多数 RAG 框架或“Chat with PDF”工具，都是为了“临时搜一下文档”设计的，并不适合需要长期积累、跨书对照、反复编辑的个人书库：

| 对比项 | 常见的切块 RAG 工具 | Ardea |
| :--- | :--- | :--- |
| **数据保存方式** | 藏在向量数据库或服务端黑盒里，迁移和备份麻烦 | **普通文件为主，索引随时重建**：原书归档、解析中间文件和 Markdown Wiki 全部以本地文件保存；`.ardea/` 里的索引删掉也能一键重建 |
| **引用是否可靠** | 多靠提示词拼 `[1]` 编号，或按切块 ID 粗略猜测 | **逐字核对原文**：每条引文都会与原书正文和脚注逐字比对，重解析时如原文有变动，会自动标为待核查，而不是悄悄指错地方 |
| **区分作者立场** | 容易把作者批驳或转述的观点，直接当成作者本人的主张 | **明确标注立场**：区分作者是在赞同、反驳、转述还是反讽，结合上下文做二次检查，尽量避免把立场说反 |
| **保护手动编辑** | 重新生成内容时，很容易覆盖掉自己改过的笔记 | **你的笔记归你掌控**：支持锁定整页、手写章节与脚注；后续自动更新和问答保存都会绕开你改过的内容，不会覆盖 |
| **部署与依赖** | 往往需要整套 Python 环境、Docker 或外部数据库服务 | **单个 Go 可执行文件，零外部服务**：内置 `SQLite` 与 `Bleve`，无需 CGO、零向量库与零 Embedding 依赖；复杂 PDF 可按需接解析插件，另配有原生 GPU 桌面端（`viva`） |

---

## 核心功能

- **零 Token 导入，装好就能搜**：导入 Markdown、TXT、EPUB 和文字版 PDF 完全不调用大模型，不花任何额度。导入后即可使用双引擎词法与概念桥接检索（`SQLite` + `Bleve` `gse` 中文分词、CJK Bigram、`CanonicalKey`/别名桥接与 1-hop 人工 SKOS），通过 `--explain` 查看命中证据（`exact_phrase`、`heading_match`、`concept_bridge`、`lexical_bm25`），按需开启 `--expand` 做有界权重的 Fast LLM 词项扩展，随时用 `ardea read` 查看原书对应段落的前后文与脚注。
- **四步整理成书库 Wiki（`S1`–`S4`）**：
  - `S1` 按章节提炼结构化摘录卡片，保留原句并输出可选的 `CanonicalKey`/`Aliases` 桥接术语（零向量计算，中断后可继续）。
  - `S2` 通过领域拆分 LLM 裁决与四通道候选发现（双语词对、`CanonicalKey`/别名桥接、词法形态相似度与分桶 Fast LLM 发现）合并同义概念，并支持通过 `curation/merges.yaml` 拆分同名不同义的词条。
  - `S3` 基于按作品饱和的共现边、有界结构亲和边（次级标签 / 人工 SKOS 关系）与 Fast LLM 孤立概念归簇运行 Louvain 聚类，生成多级主题目录并按本地实际存在的页面更新 `wiki/index.md`。
  - `S4` 仅基于核实有效的引文，生成书目页、概念页与主题页；内容较长的大概念通过一次性结构化 Fast LLM 子维度分组命名（附 Go 侧无损覆盖与 `maxCards` 兜底）拆出专题子页（`_d1`、`_d2`…），而不是硬压缩丢掉细节。
- **重新解析也不丢引用**：以后换更好的解析器重解析同一本书时，Ardea 会自动比对新旧原文——正文未变的引用直接续上（`active`）；排版或 OCR 略有变动的会保留原句并标出候选位置等你确认（`needs_review`）；确实找不到的会明确标为失效（`orphaned`），正文和脚注都能覆盖到。
- **放心修改 Wiki，不怕被覆盖**：在页面头部加上 `locked: true` 即可锁住整页，也可以在任意页面直接改写导言、小节或手写脚注（`[^1]`）。无论后续增量构建、重编单页还是把问答保存进 Wiki，都会原样保留你手写的部分。
- **限定书目问答与书库体检**：提问时可用 `--book` 把回答范围锁在指定几本书里，给模型提供完整的 Wiki 章节上下文而不是粗暴截断；回答中查无实据或超出范围的引用会被标出（`【待核实：原引用无效】`）。运行 `lint --deep --counterfactual` 还能排查死链、过期页面，以及可能把作者立场写反的段落。
- **本地可靠与密钥隔离**：通过文件锁（`.ardea.lock`）避免多进程同时写入冲突；重建索引先在临时目录完成再切换，异常退出后启动会自动恢复；删书支持断点续删。API 密钥单独存放在权限受限的 `.ardea.credentials.toml`（`0600`）中，切换接口地址时会自动清理旧密钥绑定，防止误发。
- **开放接口与多端协作**：内置本地 **HTTP/SSE 接口**和 **MCP Server**（提供 5 个书库工具，方便接入外部 AI 客户端）；支持一键导出为 **Obsidian 笔记库**或**离线 HTML 站点**；扫描版或多栏学术 PDF 可按需接入 **Docling** 插件；另外提供基于 [`vivaui/viva`](https://github.com/vivaui/viva) 的跨平台原生 GPU 桌面端。

---

## 整体架构

Ardea 把**原始文件与笔记**和**本地搜索索引**彻底分开存放：

<div align="center">
  <img src="docs/images/architecture.png" alt="Ardea 架构图" width="880" />
</div>

- **核心文件层（纯文本与原文件，方便备份和 Git 管理）**：按内容哈希保存的原书（`sources/sha256/`）、解析后的结构化文档（`build/doc-ir/`）、章节卡片（`build/cards/`）、引文记录（`build/anchors/`）、知识地图（`build/map.json`）以及 Markdown Wiki 页面（`wiki/**/*.md`）。
- **本地索引层（`.ardea/`，删掉后运行 `ardea reindex` 即可离线零调用一键重建）**：`SQLite`（书目、段落、引文状态、反向链接与任务进度）和 `Bleve`（全文检索，支持 `gse` + CJK Bigram、概念 ID、别名桥接与 1-hop 人工 SKOS）；零向量索引、零向量分片。

<details>
<summary>可编辑 Mermaid 架构图</summary>

```mermaid
flowchart TB
    subgraph Entry["1. 接入层"]
        CLI["CLI (cmd/ardea)"]
        HTTP["HTTP / Unix Socket + SSE (internal/api)"]
        MCP["MCP Server (internal/mcp)"]
        UI["桌面端 (cmd/ardea-desktop)"]
        UI --> HTTP
    end

    subgraph Control["2. 核心服务与原文核对"]
        SVC["服务调度 (internal/service)\n导入 / 删书 / 检索 / 精读 / 重建索引"]
        LIB["书库与并发保护 (internal/library)\n文件锁 (.ardea.lock) · 原书归档 · 密钥隔离"]
        PARSER["文档解析 (internal/parser)\nEPUB / PDF / MD / TXT / 外部解析插件"]
        ANCHOR["引文定位 (internal/anchor)\n逐字比对 / 重解析迁移"]
        WIKI["手写笔记保护 (internal/wiki)\n页面锁定 / 增量合并"]
        SVC --> LIB
    end

    subgraph Engine["3. 知识整理与问答引擎 (internal/pipeline)"]
        S1["S1 章节摘录与桥接术语"] --> S2["S2 四通道概念合并与消歧"] --> S3["S3 主题聚类与目录更新"] --> S4["S4 生成与更新 Wiki"]
        QUERY["范围限定问答 (query.go)\n完整 Wiki 章节 + 摘录卡片 + 原文上下文"]
        LINT["书库体检 (lint.go)\n引文核对 / 死链排查 / 立场复核"]
        LLM["模型调用与预算控制 (internal/llm)\n真实模型校验 / 密钥隔离 / 请求缓存"]
    end

    subgraph Storage["4. 双层存储"]
        Truth["核心文件层（纯文本与原文件）\nsources/sha256 · build/{doc-ir,cards,anchors,map.json} · wiki/*.md"]
        Derived["本地索引层（.ardea/，离线随时重建）\nSQLite · Bleve 中文全文索引"]
        Truth -. "ardea reindex (离线零调用)" .-> Derived
    end

    Entry --> Control
    Control --> Engine
    Engine --> Storage
```

</details>

---

## 快速上手

### 运行环境

- **Go 1.27+**（核心 CLI 支持 `CGO_ENABLED=0` 静态编译）
- 使用 `build`、`query`、`lint --deep` 或可选 `search --expand` 时，仅需配置一个兼容 OpenAI 接口的 **Chat/Reasoning** 模型（零 Embedding 模型依赖）。
  *（导入书籍 `add`、查看书目 `books`、精读原文 `read`、导出 `export`、默认检索 `search` 以及离线 `reindex` 均不消耗模型额度，可完全离线使用。）*

### 1. 编译并创建书库

```bash
# 编译单个纯 Go 可执行文件（无需 CGO）
CGO_ENABLED=0 go build -o bin/ardea ./cmd/ardea

# 初始化一个独立的个人书库目录
./bin/ardea init ./my-library
```

### 2. 零 Token 导入书籍并离线搜索

```bash
# 导入 EPUB、PDF、Markdown 或 TXT
./bin/ardea -L ./my-library add /path/to/book1.epub /path/to/book2.pdf

# 查看书目、离线检索并查看命中证据、精读原书对应段落与前后文
./bin/ardea -L ./my-library books ls
./bin/ardea -L ./my-library search --explain "恩典"
./bin/ardea -L ./my-library read <anchor_id_or_book:seq>
```

### 3. 配置模型，生成个人 Wiki

在 `my-library/ardea.toml` 中配置 `[llm]`（仅需单一 Chat/Reasoning 模型，无需 `[embedding]`）；真实密钥请放在权限为 `0600` 的 `my-library/.ardea.credentials.toml` 或环境变量中，也可以直接从 Magpie 导入：

```bash
# 查看配置（自动隐藏密钥）并测试模型连通性
./bin/ardea -L ./my-library config show
./bin/ardea -L ./my-library config test

# 先预估 Token 用量与费用
./bin/ardea -L ./my-library build --mode preview --dry-run

# 设置费用上限，运行完整构建（S1–S4）
./bin/ardea -L ./my-library build --mode full --budget 2.0

# 查看主题地图和已生成的 Wiki 页面
./bin/ardea -L ./my-library map --depth 2
./bin/ardea -L ./my-library wiki ls
```

### 4. 问答、书库体检、本地服务与导出

```bash
# 限定在指定书籍内提问，并将回答保存进 wiki/syntheses/
./bin/ardea -L ./my-library query --book <book_id> --save "grace-and-freedom" "恩典与自由的关系是什么？"

# 检查引文、死链以及可能写反作者立场的内容
./bin/ardea -L ./my-library lint
./bin/ardea -L ./my-library lint --deep --counterfactual

# 启动本地 HTTP/SSE 服务或 stdio MCP 服务
./bin/ardea -L ./my-library serve --addr 127.0.0.1:7331
./bin/ardea -L ./my-library mcp

# 导出为 Obsidian 笔记库或独立离线 HTML 站点
./bin/ardea -L ./my-library export --format obsidian --out ./vault-out
./bin/ardea -L ./my-library export --format html --out ./site-out

# 离线零模型调用，根据本地文件重新生成全部索引（.ardea/）
./bin/ardea -L ./my-library reindex
```

### 可选：原生桌面端与复杂 PDF 插件

```bash
# 启动基于 vivaui/viva 的原生 GPU 桌面端
go run ./cmd/ardea-desktop -L ./my-library

# 打包 macOS Dev 应用并链接 ~/.local/bin/ardea
bash scripts/install_dev_app.sh
```

如果需要解析扫描版或复杂多栏学术 PDF，可按需启用 Docling 插件，详见 [plugins/parser-docling/README.md](plugins/parser-docling/README.md)。

---

## 书库目录结构

```text
my-library/
├── ardea.toml                # 书库、模型、检索与构建配置（不含明文密钥）
├── .ardea.credentials.toml   # 单独存放的 API 密钥（0600 权限，默认忽略不入库）
├── .ardea.lock               # 防止多进程同时写入的锁文件（默认忽略不入库）
├── sources/sha256/           # 按内容哈希保存的原书文件
├── build/                    # 解析与构建产物（文档结构、章节卡片、引文记录、知识地图）
├── wiki/                     # 生成的 Wiki 页面与个人笔记（index.md、concepts/、sources/...）
├── schema/                   # 页面模板、提示词与生成规则
├── curation/                 # 手动整理的规则：aliases.yaml、merges.yaml（消歧）、pins.yaml
└── .ardea/                   # 本地搜索与元数据索引（可删除后通过 reindex 重建）
```

---

## 命令与 MCP 工具

<details>
<summary>CLI 子命令一览（cmd/ardea）</summary>

| 命令 | 说明 |
| :--- | :--- |
| `init [dir]` | 初始化一个新的独立书库目录 |
| `add <path...>` | 归档原书并零 Token 解析入库（支持 `--reparse`、`--parser`） |
| `books ls \| rm <book_id>` | 查看书库里的书籍，或安全删除某本书及其关联数据 |
| `search <query>` | 执行词法与概念桥接检索，可选 `--expand`（Fast LLM 有界权重词项扩展）与 `--explain`（命中证据说明）（`--book`、`--genre`、`--limit`） |
| `read <ref>` | 按 `anchor_id`、`book_id:seq` 或 `block_id` 查看原书对应段落、前后文与脚注 |
| `build` | 运行四阶段构建流程（`--mode full\|preview`、`--budget`、`--dry-run`、`--force`） |
| `map` | 查看多级主题与概念地图 |
| `wiki ls \| rebuild <slug>` | 列出 Wiki 页面，或单独重编某一页（手动重编页会自动保留） |
| `query <question>` | 结合 Wiki、摘录卡片与原文上下文进行问答（`--book`、`--save`） |
| `lint` | 检查失效引用、死链、过期页面与立场偏差（`--deep`、`--counterfactual`） |
| `reindex` | 严格离线、零模型调用重建 `.ardea/` 里的双引擎索引（`SQLite + Bleve`） |
| `serve` | 启动本地 HTTP / Unix Socket 接口与 SSE 进度推送服务 |
| `mcp` | 启动供外部 AI 客户端接入的 stdio MCP 服务 |
| `export` | 导出为 Obsidian 笔记库或独立离线 HTML 站点 |
| `config show \| import-magpie \| test` | 查看脱敏配置、从 Magpie 导入模型配置，或测试接口连通性 |

</details>

<details>
<summary>MCP 工具列表（internal/mcp）</summary>

| 工具名 | 用途 |
| :--- | :--- |
| `search_library` | 在书库中执行词法与概念桥接检索（支持可选有界词项扩展与证据说明） |
| `get_knowledge_map` | 获取多级主题与概念目录树 |
| `read_wiki_page` | 按 slug 读取指定 Wiki 页面 |
| `read_anchor_window` | 读取原书逐字段落、前后文、脚注及反向引用 |
| `query_library` | 执行带引文核对的问答，支持按书目限定范围 |

</details>

---

## 设计原则与本地测试

Ardea 在设计上坚持几条底线，详细规范见 [docs/architecture/contracts.md](docs/architecture/contracts.md)：

- **不拿假结果凑数**：正式构建、深度审计、研究问答与可选 `search --expand` 必须连接真实的 Chat/Reasoning 模型；项目为零向量架构，不依赖任何 Embedding 服务，导入、解析、默认检索、精读与离线 `reindex` 均零模型调用。
- **不编造引用，也不替原书补白**：没能和原书逐字对上的引文不会当作有效引用；书库里没收录或没覆盖到的内容会直接说明，而不是让模型凭空发挥。
- **书目范围与密钥严格分开**：使用 `--book` 限定书目时，无论模型输入还是最终引用回填都不会越界到其他书；切换模型服务商或接口地址时，会自动清理旧的密钥与环境变量绑定。

在本地运行核心测试与竞态检查：

```bash
CGO_ENABLED=0 go test -count=1 ./cmd/ardea ./internal/...
go test -race -count=1 ./internal/anchor ./internal/api ./internal/export ./internal/library ./internal/llm ./internal/parser ./internal/pipeline ./internal/service ./internal/storage/... ./internal/wiki ./internal/eval
```

---

## 更多文档

- **架构设计文档（v1.1）**：[docs/architecture/design.md](docs/architecture/design.md)
- **核心行为约定**：[docs/architecture/contracts.md](docs/architecture/contracts.md)
- **页面模板与手写笔记保护指南**：[docs/guides/schema-customization.md](docs/guides/schema-customization.md)
- **开发规划与路线图**：[docs/plan/implementation-plan.md](docs/plan/implementation-plan.md)
- **开源 RAG / 知识库项目调研笔记**：[docs/research/repos/README.md](docs/research/repos/README.md)
- **外部 Agent Skill 说明**：[skills/ardea/SKILL.md](skills/ardea/SKILL.md)
- **Docling PDF 解析插件**：[plugins/parser-docling/README.md](plugins/parser-docling/README.md)
- **全部文档索引**：[docs/README.md](docs/README.md)
