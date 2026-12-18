<div align="center">
  <img src="assets/brand/ardea.svg" alt="Ardea Logo" width="96" />
  <h1>Ardea</h1>
  <p><strong>本地优先（Local-first）的个人藏书知识引擎：原典逐字溯源 + 人类主权 LLM-Wiki。</strong></p>

  <p>
    <img src="https://img.shields.io/badge/Go-1.27+-00ADD8?style=flat-square&logo=go&logoColor=white" alt="Go 1.27+" />
    <img src="https://img.shields.io/badge/CLI-Zero--CGO-395d6d?style=flat-square" alt="Zero-CGO CLI" />
    <img src="https://img.shields.io/badge/Storage-SQLite%20%2B%20Bleve%20%2B%20HNSW-6f978e?style=flat-square" alt="SQLite + Bleve + HNSW" />
    <img src="https://img.shields.io/badge/Architecture-Local--First-d4944b?style=flat-square" alt="Local-First" />
    <img src="https://img.shields.io/badge/Protocol-HTTP%20%2F%20SSE%20%2B%20MCP-395d6d?style=flat-square" alt="HTTP/SSE + MCP" />
  </p>

  <p>
    <a href="README.md">English</a> | <strong>简体中文</strong>
  </p>

  <p>
    <a href="#为什么需要-ardea">为什么需要 Ardea</a> ·
    <a href="#核心特性">核心特性</a> ·
    <a href="#内核架构">内核架构</a> ·
    <a href="#快速上手">快速上手</a> ·
    <a href="#cli-与-mcp-参考">CLI 与 MCP</a> ·
    <a href="#文档导航">文档导航</a>
  </p>

  <p>
    <img src="docs/images/hero-banner.png" alt="Ardea — 从个人藏书到可逐字溯源的知识维基" width="880" />
  </p>
</div>

---

**Ardea**（苍鹭属学名 *Ardea*）是一个面向深度阅读者、研究者与写作者的开源、本地优先个人藏书知识引擎。导入个人电子书（**EPUB、PDF、Markdown、TXT**）后，它会自动构建一套持续生长的**分层知识地图与主题 LLM-Wiki**，并从程序契约层保证：**Wiki 与问答中的每条论断都能逐字回投回原书精确段落与上下文窗口。**

---

## 为什么需要 Ardea？

绝大多数开源 RAG 框架或“Chat with PDF”工具面向的是瞬时文档检索，而不是需要长期沉淀、跨书综合与人工共治的个人知识库：

| 维度 | 传统切块 RAG 工具 | Ardea |
| :--- | :--- | :--- |
| **真相来源（Source of Truth）** | 隐含在向量库或服务端黑盒状态中 | **明文文件为真相**：原书 CAS、Doc-IR、卡片/锚点 JSONL 与 `wiki/*.md`；`.ardea/` 衍生索引可随时一键重建 |
| **引文可信度** | 依赖 Prompt 编号 `[1]` 或 chunk ID 拼接 | **程序级逐字回投**：所有锚点具备 `active` / `needs_review` / `orphaned` 三态，覆盖正文块与脚注并校验原文匹配 |
| **立场与归因** | 容易把“作者批驳/转述”压扁成作者本人观点 | **显式立场归因**（`endorse` / `refute` / `report` / `ironic`），配合高风险归因窗口与反事实立场倒置审计 |
| **人类编辑主权** | 重新生成直接覆盖人工笔记与结构 | **人类主权合并**：支持页面锁定、章节/导言接管与人工编号脚注保护，增量构建与问答写回绝不静默覆盖 |
| **运行时与依赖** | 依赖庞大的 Python / Docker 或外部数据库集群 | **纯 Go 零 CGO 单二进制**（内置 `SQLite + Bleve + HNSW`），支持按需解析插件与原生 GPU 桌面端（`viva`） |

---

## 核心特性

- **零 Token 导入与混合检索**：导入 Markdown、TXT、EPUB 与原生 PDF 无需任何大模型 Token，即可通过 **SQLite + Bleve（`gse` + CJK Bigram）+ HNSW** 混合召回（RRF）与 `ardea read` 归因窗口精读原典。
- **四阶段知识编译流水线（`S1`–`S4`）**：
  - `S1` 抽取带逐字引文与向量的结构化节卡片（支持断点续传）。
  - `S2` 概念归并，支持 `curation/merges.yaml` 同名异义词拆分与多义项两两互斥。
  - `S3` 基于 Louvain 聚类构建多级主题树，并基于磁盘真实页面维护 `wiki/index.md`。
  - `S4` 仅喂入 `AnchorActive` 活跃证据编译来源页、概念页与主题页；超容大概念自动按语义子维度拆分为 Hub + 子页（`_d1`、`_d2`…），拒绝有损压缩。
- **抗漂移三态锚点生命周期**：重解析书籍时通过三级迁移管线追踪锚点（仅逐字完全一致保持 `active`，位置/文本漂移保留原引文并标为 `needs_review` 给出候选，缺失则降级 `orphaned`），覆盖正文与脚注。
- **人类编辑主权保护**：支持 `locked: true` 锁页、任意导言/章节人工接管以及手写编号脚注（`[^1]`），构建、单页重编与 `query --save` 均原样保留人工成果。
- **书目隔离问答与反事实审计**：`query` 支持 `--book` 严格书目隔离，仅从检索证据上下文授权锚点，自动隔离无效或越界引用（`【待核实：原引用无效】`），并按完整 Wiki 章节单元供证不截断正文；`lint --deep --counterfactual` 专门排查立场倒置与隐性缺陷。
- **崩溃安全与单写入者互斥**：进程内通道 + 跨进程 OS 文件锁（`.ardea.lock`），`reindex` 采用唯一 staging 目录原子交换与启动自动恢复，删除支持幂等墓碑与失败回滚，API 密钥隔离于 `.ardea.credentials.toml`（`0600`）且切换端点自动清除环境变量继承。
- **开放生态与多端形态**：内置 **HTTP/SSE 本地 API**、**MCP Server**（5 个标准工具）、**Obsidian / 离线 HTML 导出**、可选 **Docling** 复杂 PDF 插件，以及基于 [`vivaui/viva`](https://github.com/vivaui/viva) 的跨平台原生 GPU 桌面端。

---

## 内核架构

Ardea 坚持 **“文件为真相、数据库为缓存”** 的双层存储分离设计：

<div align="center">
  <img src="docs/images/architecture.png" alt="Ardea 内核架构图" width="880" />
</div>

- **权威真值层（Plain Files，可备份 / 可纳入 Git）**：原书 CAS（`sources/sha256/`）、规范化文档 IR（`build/doc-ir/`）、节卡片（`build/cards/`）、锚点真值（`build/anchors/`）、概念地图（`build/map.json`）与人机共治 Wiki（`wiki/**/*.md`）。
- **可重建衍生索引层（`.ardea/`，可随时通过 `ardea reindex` 重建）**：`SQLite`（书目、块、带触发器约束的三态锚点、仅 `AnchorActive` 正式回链、任务状态）、`Bleve`（`gse` + CJK Bigram + 消歧感知概念索引）与 `HNSW`（含内容摘要 `.manifest.json` 与 5 元向量血缘校验）。

<details>
<summary>可编辑 Mermaid 架构图</summary>

```mermaid
flowchart TB
    subgraph Entry["1. 接入层"]
        CLI["CLI (cmd/ardea)"]
        HTTP["HTTP / Unix Socket + SSE (internal/api)"]
        MCP["MCP Server (internal/mcp)"]
        UI["桌面端 UI (cmd/ardea-desktop)"]
        UI --> HTTP
    end

    subgraph Control["2. 控制与溯源层"]
        SVC["Service 协调器 (internal/service)\nAddBook / RemoveBook / Search / Read / Reindex"]
        LIB["Library & 单写入者锁 (internal/library)\n.ardea.lock (进程内+OS Flock/LockFileEx)\nCAS 原典归档 / 凭据隔离"]
        PARSER["多格式解析器 (internal/parser)\nEPUB / PDF / MD / TXT / Stdio 插件"]
        ANCHOR["原典锚点 (internal/anchor)\n逐字回投 / 三态迁移"]
        WIKI["人工主权 (internal/wiki)\n锁页 / 人工章节合并"]
        SVC --> LIB
    end

    subgraph Engine["3. 知识编译与问答引擎 (internal/pipeline)"]
        S1["S1 节卡片与向量化"] --> S2["S2 概念归并与消歧"] --> S3["S3 主题地图与磁盘真值首页"] --> S4["S4 仅活跃证据 Wiki 编译"]
        QUERY["范围隔离问答 (query.go)\n完整 Wiki 证据单元 + 卡片 + 归因窗口"]
        LINT["质量审计 (lint.go)\n静态 / Deep / 反事实立场检查"]
        LLM["模型与预算底座 (internal/llm)\n真实模型门禁 / 同源凭据 / v2 缓存"]
    end

    subgraph Storage["4. 双层存储"]
        Truth["权威真值层（明文文件）\nsources/sha256 · build/{doc-ir,cards,anchors,map.json} · wiki/*.md"]
        Derived["衍生索引层（.ardea/，可一键重建）\nSQLite + 触发器 · Bleve (gse+Bigram) · HNSW + SHA256 Manifest"]
        Truth -. "ardea reindex" .-> Derived
    end

    Entry --> Control
    Control --> Engine
    Engine --> Storage
```

</details>

---

## 快速上手

### 环境要求

- **Go 1.27+**（核心 CLI 支持 `CGO_ENABLED=0` 静态交叉编译）
- 执行 `build`、`query`、`lint --deep` 与语义检索时需配置可用的 OpenAI 兼容 **Chat + Embedding** 模型。
  *（零 Token 导入 `add`、`books`、`read`、`export` 与词法检索 `--mode lexical` 可完全离线运行。）*

### 1. 编译并初始化书库

```bash
# 编译纯 Go 单二进制（零 CGO）
CGO_ENABLED=0 go build -o bin/ardea ./cmd/ardea

# 初始化独立个人书库目录
./bin/ardea init ./my-library
```

### 2. 零 Token 导入书籍与离线检索

```bash
# 导入 EPUB、PDF、Markdown 或 TXT
./bin/ardea -L ./my-library add /path/to/book1.epub /path/to/book2.pdf

# 查看书目、词法检索与精读原文归因窗口
./bin/ardea -L ./my-library books ls
./bin/ardea -L ./my-library search --mode lexical "恩典"
./bin/ardea -L ./my-library read <anchor_id_or_book:seq>
```

### 3. 配置模型并构建 LLM-Wiki

在 `my-library/ardea.toml` 中配置 `[llm]` 与 `[embedding]`（真实密钥请写入 `0600` 权限的 `my-library/.ardea.credentials.toml` 或使用环境变量，也可从 Magpie 一键导入）：

```bash
# 查看脱敏配置并测试模型连通性
./bin/ardea -L ./my-library config show
./bin/ardea -L ./my-library config test

# 预演 Token 与费用预算
./bin/ardea -L ./my-library build --mode preview --dry-run

# 执行带硬预算上限的完整 S1–S4 构建
./bin/ardea -L ./my-library build --mode full --budget 2.0

# 查看知识地图与已生成 Wiki 页面
./bin/ardea -L ./my-library map --depth 2
./bin/ardea -L ./my-library wiki ls
```

### 4. 溯源问答、体检、服务与导出

```bash
# 限定书目问答并沉淀至 wiki/syntheses/
./bin/ardea -L ./my-library query --book <book_id> --save "grace-and-freedom" "恩典与自由的关系是什么？"

# 运行静态、深度与反事实立场倒置体检
./bin/ardea -L ./my-library lint
./bin/ardea -L ./my-library lint --deep --counterfactual

# 启动本地 HTTP/SSE 服务或 stdio MCP 服务
./bin/ardea -L ./my-library serve --addr 127.0.0.1:7331
./bin/ardea -L ./my-library mcp

# 导出为 Obsidian 仓库或独立离线 HTML 站点
./bin/ardea -L ./my-library export --format obsidian --out ./vault-out
./bin/ardea -L ./my-library export --format html --out ./site-out

# 从明文真值层原子重建全部衍生索引（.ardea/）
./bin/ardea -L ./my-library reindex
```

### 可选：原生 GPU 桌面端与复杂 PDF 插件

```bash
# 启动基于 vivaui/viva 的原生 GPU 桌面端
go run ./cmd/ardea-desktop -L ./my-library

# 一键打包 macOS Dev 应用并链接 ~/.local/bin/ardea
bash scripts/install_dev_app.sh
```

如需解析扫描版或复杂多栏学术 PDF，可按需启用 Docling 子进程插件，详见 [plugins/parser-docling/README.md](plugins/parser-docling/README.md)。

---

## 书库目录结构

```text
my-library/
├── ardea.toml                # 无明文密钥的书库、模型、检索与构建配置
├── .ardea.credentials.toml   # 隔离存放的 API Key（0600 权限，不入库）
├── .ardea.lock               # 跨进程单写入者 OS 锁文件（不入库）
├── sources/sha256/           # 基于内容哈希的原书 CAS 归档
├── build/                    # 明文中间真值（doc-ir、cards、anchors、map.json）
├── wiki/                     # 人机共治 Markdown Wiki（index.md、concepts/、sources/...）
├── schema/                   # 页面类型、提示词与 Wiki 编译规则
├── curation/                 # 人工策展：aliases.yaml、merges.yaml（消歧）、pins.yaml
└── .ardea/                   # 可一键重建的衍生索引（meta.sqlite、bleve/、vectors.hnsw）
```

---

## CLI 与 MCP 参考

<details>
<summary>CLI 子命令一览（cmd/ardea）</summary>

| 命令 | 说明 |
| :--- | :--- |
| `init [dir]` | 初始化独立的 Ardea 书库目录 |
| `add <path...>` | 原书 CAS 归档并零 Token 解析入库（支持 `--reparse`、`--parser`） |
| `books ls \| rm <book_id>` | 查看已入库书籍或幂等删除书目及其衍生索引 |
| `search <query>` | 执行 `lexical` / `semantic` / `hybrid` RRF 检索（`--book`、`--genre`、`--limit`） |
| `read <ref>` | 按 `anchor_id`、`book_id:seq` 或 `block_id` 精读原文归因窗口与脚注 |
| `build` | 运行 S1–S4 知识构建流水线（`--mode full\|preview`、`--budget`、`--dry-run`、`--force`） |
| `map` | 展示多级主题与概念地图 |
| `wiki ls \| rebuild <slug>` | 列出 Wiki 页面或按需重编指定页面（自动标记 `OnDemand` 保留） |
| `query <question>` | 基于 Wiki、卡片与归因窗口的溯源问答（`--book`、`--save`） |
| `lint` | 检查引文、死链、过期页面与立场倒置（`--deep`、`--counterfactual`） |
| `reindex` | 从明文真值层原子重建 `.ardea/`（`SQLite + Bleve + HNSW`） |
| `serve` | 启动本地 HTTP / Unix Socket API 与 SSE 进度流服务 |
| `mcp` | 启动面向外部 Agent 的 stdio MCP Server |
| `export` | 导出为 Obsidian Markdown 或单页离线 HTML |
| `config show \| import-magpie \| test` | 查看脱敏配置、从 Magpie 导入端点或探测模型连通性 |

</details>

<details>
<summary>MCP 工具列表（internal/mcp）</summary>

| 工具名 | 用途 |
| :--- | :--- |
| `search_library` | 混合 / 词法 / 语义检索书库 |
| `get_knowledge_map` | 获取多级主题与概念地图 |
| `read_wiki_page` | 按 slug 读取已编译 Wiki 页面 |
| `read_anchor_window` | 读取原典逐字段落、前后上下文、脚注与反链 |
| `query_library` | 执行带引文校验与可选 `--book` 隔离的溯源问答 |

</details>

---

## 工程契约与本地验证

所有核心不变量均沉淀在 [docs/architecture/contracts.md](docs/architecture/contracts.md)：

- **禁止静默降级**：生产构建与语义检索必须使用真实 Chat 与 Embedding 模型；本地哈希向量仅用于离线单测或显式 `ARDEA_ALLOW_LOCAL_EMBED=1`。
- **禁止编造引用或脑补空白**：未通过逐字回投的引文不得标为 `active`；未检索/未覆盖的内容明确提示库中空白。
- **书目与凭据严格隔离**：`--book` 限定同时约束模型上下文与最终引文回填；切换 `provider` 或 `base_url` 时自动清除旧密钥与环境变量绑定。

本地运行全量测试与竞态检测：

```bash
CGO_ENABLED=0 go test -count=1 ./cmd/ardea ./internal/...
go test -race -count=1 ./internal/anchor ./internal/api ./internal/export ./internal/library ./internal/llm ./internal/parser ./internal/pipeline ./internal/service ./internal/storage/... ./internal/wiki ./internal/eval
```

---

## 文档导航

- **正式架构设计规范（v1.1）**：[docs/architecture/design.md](docs/architecture/design.md)
- **核心工程契约**：[docs/architecture/contracts.md](docs/architecture/contracts.md)
- **Schema 与人工主权指南**：[docs/guides/schema-customization.md](docs/guides/schema-customization.md)
- **任务规划与路线图**：[docs/plan/implementation-plan.md](docs/plan/implementation-plan.md)
- **开源 RAG / 知识库项目深度调研**：[docs/research/repos/README.md](docs/research/repos/README.md)
- **外部 Agent Skill**：[skills/ardea/SKILL.md](skills/ardea/SKILL.md)
- **Docling PDF 插件说明**：[plugins/parser-docling/README.md](plugins/parser-docling/README.md)
- **文档总索引**：[docs/README.md](docs/README.md)
