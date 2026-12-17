# Ardea 任务规划与实施路线图（Implementation Plan）

> 状态：已规划，待启动实现。本规划基于 [`docs/architecture/design.md`](../architecture/design.md)（v1.0），遵循**“纵向切分（Vertical Slices）、步步可运行、每阶段可量化验收”**原则，杜绝长时间闭门造水平分层却跑不通端到端闭环。

---

## 1. 里程碑全景与依赖拓扑

整体研发分为三个大阶段，其中 **Phase 1（MVP：CLI + 本地 API 核心闭环）** 拆解为 **M0–M6 七个可独立验收的里程碑**；Phase 2（Viva 原生桌面端 + 复杂 PDF 插件）与 Phase 3（外部 Agent 接入与生态导出）作为后续演进里程碑（M7–M11）。

```mermaid
flowchart TD
    M0["M0：Go 工程脚手架、配置与核心契约 (ardea init)"]
    M1["M1：文本微内核 —— 内置解析器、抗漂移锚点与插件宿主"]
    M2["M2：SQLite + Bleve 词法检索闭环 (add / search / read / reindex)"]
    M3["M3：模型网关、成本护栏与 HNSW 节级混合检索"]
    M4["M4：LLM-Wiki 核心流水线 S1–S4 与人工段落保护 (build / map / wiki)"]
    M5["M5：溯源问答写回、健康体检与本地守护 API (query / lint / serve)"]
    M6["M6：跨体裁黄金评测基准与三平台单二进制构建验收"]

    subgraph P2["Phase 2：原生桌面与重型 PDF"]
        M7["M7：Viva 桌面端基础壳与任务/设置面板"]
        M8["M8：Viva 知识地图、溯源 Wiki 视图与分屏阅读器（共性组件反哺上游）"]
        M9["M9：Python Docling 解析插件与重解析锚点三级自愈迁移"]
    end

    subgraph P3["Phase 3：Agent 生态与导出"]
        M10["M10：薄壳无状态 MCP 网关与 Agent SKILL.md"]
        M11["M11：Obsidian / 静态站点导出与深度立场二次审计"]
    end

    M0 --> M1
    M0 --> M3
    M1 --> M2
    M2 --> M3
    M3 --> M4
    M4 --> M5
    M5 --> M6
    M5 --> M7
    M2 --> M9
    M7 --> M8
    M5 --> M10
    M4 --> M11
```

> [!TIP]
> **可并行推进点**：`M0` 锁定核心数据结构与接口后，**`M1`（文档解析与锚点）** 与 **`M3.1`（LLM / Embedding 客户端、缓存与计费预估）** 互不阻塞，可并行开发；`M5` 的本地 API 跑通后，**`M7/M8`（Viva 桌面 UI）** 与 **`M9`（Python 复杂 PDF 插件）** 亦可完全并行。

---

## 2. Phase 1（MVP）详细任务拆解（M0 – M6）

### M0：工程脚手架、书库目录与核心契约
**目标**：搭好零 CGO 默认路径的 Go 工程骨架，固化所有核心数据结构与存储接口，跑通 `ardea init`。

- [x] **T0.1 Go 工程与构建体系初始化**
  - 建立 `go.mod`、`cmd/ardea`、`internal/{library,model,parser,anchor,storage,llm,pipeline,api}` 目录骨架与构建脚本。
  - 配置 SQLite 驱动适配层：基于标准库 `database/sql` 默认接入免 CGO 驱动（保证 macOS / Linux / Windows `CGO_ENABLED=0` 秒级交叉编译），同时预留 `-tags cgo_sqlite` 可选编译开关切换原生 CGO 驱动（`mattn/go-sqlite3`）。
- [x] **T0.2 核心领域模型与抽象接口定义（`internal/model`, `internal/storage`）**
  - 定义 `CanonicalDocument`（Book / Revision / Section / Block）、`Anchor`、`SectionCard`、`Concept`、`WikiPage` 结构及 JSON / YAML / TOML 序列化校验。
  - 定义 `MetaStore`、`LexicalIndex`、`VectorIndex`、`Parser`、`ModelProvider` 五大核心 Go `interface`。
- [x] **T0.3 书库生命周期与 `ardea init`（`internal/library`）**
  - 实现 `ardea init [dir]`：自动生成默认 `ardea.toml`、内置 `schema/wiki.toml`、6 类起始页面模板（`schema/page-types/*.toml`）与各阶段提示词模板（`schema/prompts/*.md`）、空 `curation/{aliases,merges,pins}.yaml`、初始 `wiki/{index,log}.md` 以及 `sources/`、`build/`、`.ardea/` 目录（附带书库级 `.gitignore` 忽略 `.ardea/` 与按需忽略 `sources/`）。

**验收标准**：
- 执行 `ardea init ./test-lib` 生成完整且自解释的书库文件夹；所有配置与 Schema 模板可通过加载器无报错解析；`CGO_ENABLED=0 go test ./...` 全绿。

---

### M1：确定性文本微内核 —— 轻量解析器、抗漂移锚点与插件宿主
**目标**：把异构电子书稳定转换为正文与脚注分离的 Canonical IR，并跑通抗漂移锚点生成与确定性原文回填。

- [x] **T1.1 源文件哈希寻址归档（Source CAS）**
  - 计算导入文件 SHA-256，按 `sources/sha256/<前2位>/<hash>.<ext>` 只读归档；支持重复导入幂等识别，生成稳定 `book_id` 与每次解析独立的 `revision_id`。
- [x] **T1.2 规范化文本投影、锚点铸造与确定性引文回填（`internal/anchor`）**
  - 实现 `raw_text → norm_text` 四步清洗（Unicode NFKC、去空白换行、剥离孤立引注上标符、生成 `norm_to_raw` 偏移映射）。
  - 实现 W3C TextQuote 风格复合锚点生成与精确校验（`exact` + 前后 32–48 字 `prefix/suffix` + `page_label` + `section_path` + `norm_offset_hint`）。
  - 实现 Markdown 引文回填渲染器：扫描 `{{quote:a_xxxx}}` 与 `[^a_xxxx]`，从原典字节级回填原文与页码出处。
- [x] **T1.3 逻辑节切分器（Sectionizer）与 MD / TXT 内置解析器**
  - 解析标题层级树与 `[^n]` 脚注语法；对无目录或单章超长文本（> 1.2–1.5 万字）按段落词汇内聚度与自然边界规整为 **3,000–6,000 字的逻辑节（Section）**。
- [x] **T1.4 EPUB 内置解析器（纯 Go 宽松协议）**
  - 基于 `archive/zip` 与 XML/HTML 解析器读取 `container.xml` → OPF 清单 → Spine 阅读顺序与 NCX/Nav 目录树。
  - 识别 EPUB 3 `epub:type="noteref"` / `"footnote"` 及常见页内锚点跳转，将注释抽离为独立 `footnote` Block 并建立双向引用指针。
- [x] **T1.5 原生数字 PDF 内置解析器（`go-pdfium` + `wazero`）**
  - 提取书签大纲（Outlines）、各页文本流与印刷页码标签；实现基础页眉页脚重复行剔除与跨页断句拼接（检测到扫描无文本层 PDF 时给出清晰提示，引导使用外部版面/OCR 插件）。
- [x] **T1.6 外部解析插件宿主（`stdio` JSON-RPC 2.0）**
  - 实现子进程按需拉起、超时控制、进度日志转发、退出回收与输出 Canonical IR JSON Schema 校验，为后续 Python Docling / MinerU 插件提供零耦合挂载点。

**验收标准**：
- 分别用 MD、TXT、含脚注 EPUB、单栏原生 PDF 跑通解析，落盘 `build/doc-ir/<book>@<rev>.json`；跨页正文不被页眉页脚撕裂，脚注独立关联；任意抽取 50 处原句生成锚点后，回填渲染器还原准确率达 **100%**。

---

### M2：确定性存储与词法检索闭环（零 LLM 可用里程碑）
**目标**：在不接入任何大模型的前提下，完成 SQLite 与 Bleve 落地，让 Ardea 先成为一个极快的本地跨书检索引擎与终端阅读器。

- [x] **T2.1 SQLite `MetaStore` 实现（`internal/storage/sqlite`）**
  - 开启 WAL 模式；建表并封装 `books`、`revisions`、`sections`、`blocks`、`anchors`、`concepts`、`links`、`backlinks`、`jobs` 的事务读写与按 `revision_id` 幂等覆盖。
- [x] **T2.2 Bleve v2 多通道 `LexicalIndex` 实现（`internal/storage/bleve`）**
  - 配置三通道索引映射：`text_seg`（集成 `go-ego/gse` 多语分词，支持动态加载书库术语词典）、`text_bi`（中日韩连续字符 **CJK Bigram 二字滑窗**兜底列）、`concept_ids`（受控概念规范 ID 列）。
  - 实现查询侧清洗（剥离标点与保守疑问虚词、特殊符号安全转义）、短语查询、按 `book_id` / 体裁分面过滤与命中片段高亮。
- [x] **T2.3 CLI 查书四原语：`ardea add`、`search`、`read`、`reindex`**
  - `ardea add`：串联 CAS 归档 → 解析 → SQLite & Bleve 入库，显示吞吐进度。
  - `ardea search`：支持 `--mode lexical`、`--book`、`--json` 输出。
  - `ardea read`：支持传入 `anchor_id` 或 `book_id:seq`，**默认执行归因扩窗**（返回前后相邻段上下文 + 本段关联脚注全文 + 页码章节面包屑）。
  - `ardea reindex`：安全删除 `.ardea/` 并从 `sources/`、`build/`、`wiki/`、`curation/` 一键全量重建索引。

**验收标准**：
- **零 API Key 状态**下导入 5 本不同格式中文/英文书：搜中文 2 字核心词（如“恩典”“理性”“隐喻”）与未登录人名无漏检、延迟达毫秒级；`rm -rf .ardea && ardea reindex` 后检索与 `read` 结果逐字节一致。

---

### M3：模型网关、成本护栏与节级混合检索
**目标**：打通云端/本地可插拔模型调用、响应缓存与预算控制，上线纯 Go HNSW 节级向量与 RRF 混合检索。

- [x] **T3.1 统一模型客户端、缓存与成本账本（`internal/llm`）**
  - 实现 OpenAI 兼容接口（覆盖主流云厂商、Ollama、LM Studio、vLLM）及原生 JSON Schema 结构化输出约束。
  - 实现 `build/llm-cache/`（按 `model + prompt_hash + schema_hash + temperature` 内容寻址缓存，重复构建零花费）。
  - 实现 Token 估算器、`--dry-run` 成本预演报表与 `--budget` 累计金额硬熔断。
- [x] **T3.2 纯 Go HNSW `VectorIndex` 实现（`internal/storage/hnsw`）**
  - 集成 `coder/hnsw`，对逻辑节（Section 构造结构化前缀 `[书名 | 章节路径] + 正文/摘要`）及概念节点做向量持久化与毫秒级近邻查询。
- [x] **T3.3 RRF 混合检索与跨书多样性配额**
  - 并行召回 Bleve 词法 Top-K 与 HNSW 语义 Top-K，按 $k=60$ 执行 RRF 融合，并支持单书最高占比限制（抑制单本厚书高频词刷屏）；开放 `ardea search --mode hybrid|semantic`。

**验收标准**：
- **通道隔离测试**：在关闭向量通道时单独验收词法通道召回，在关闭词法通道时单独验收语义通道对“无字面重合隐喻/主题描述”的节级召回，混合模式下两类查询均表现稳健；重复运行相同 Embedding/LLM 请求 100% 命中本地文件缓存。

---

### M4：LLM-Wiki 核心构建流水线（S1–S4）与人工主权保护
**目标**：跑通从“原书章节”自动生长出“节卡片 → 归并概念表 → 知识地图 → 溯源主题 Wiki”的核心产品闭环。

- [x] **T4.1 S1 节卡片抽取流水线（`full` / `preview` 双模式）**
  - 实现 `--mode full`（全节通读）与 `--mode preview`（仅抽章首尾与代表节）；基于 `errgroup` 并发限流 + SQLite `jobs` 表记录每节完成状态，随时 `Ctrl+C` 中断后重跑可无缝续传。
  - **程序准入硬门槛**：校验 LLM 返回的每条 `claim` 的原文证据句是否在原节 `norm_text` 中精确存在，存在则自动铸造 `anchor_id` 写入 `build/cards/<book>.jsonl`，不存在则单次重试或剔除；强制校验五态 `author_stance`（`endorse / report / refute / ironic / uncertain`）。
- [x] **T4.2 S2 概念跨书/跨语种归并器与 `curation/` 约束**
  - 先加载 `curation/aliases.yaml` 与 `merges.yaml`（含 `do_not_merge` 禁令）；再通过字面归一化 + HNSW 近邻召回跨书/跨语言同义候选对（如 `Augustine ↔ 奥古斯丁 ↔ 奥古斯汀`），批量交由 LLM 判别归并，并回刷 Bleve `concept_ids` 消除同义词 IDF 排序倒挂。
- [x] **T4.3 S3 内存图社区发现与知识地图生成（`wiki/index.md` & `ardea map`）**
  - 基于概念共现频次与节向量近邻边在内存中构图，纯 Go 实现 Louvain / Leiden 社区聚类生成“大主题 → 子主题 → 核心概念”层级结构。
  - 调用 LLM 为主题簇生成简明标题与一句话导语，写出结构化 `wiki/index.md`，并提供 `ardea map` 终端树状/关联预览。
- [x] **T4.4 S4 Schema 驱动的 Wiki 编译器、混合更新器与段落哈希锁**
  - 读取 `schema/page-types/*.toml` 动态驱动页面生成；召回卡片时按**书目多样性 + `author_stance` 正反立场配额**均衡采样；显式区分渲染“原文明示 / 跨书归纳 / 库中空白”。
  - 实现 **`W1=c` 混合演进**：首次编译或 `ardea wiki rebuild <slug>` 从全量卡片重编；新增书籍时仅向受影响页面注入旧页与新卡片做增量修补；落盘前执行**段落哈希比对**（跳过用户手改过的 Markdown 段落）与**确定性引文回填**，并在 `wiki/log.md` 追加变更日志与新页/新类型提议。

**验收标准**：
- 先跑 `ardea build --dry-run` 准确输出 Token 与费用预估；正式跑完 3–5 本关联样书后生成完整的 `wiki/index.md` 与多类型 Wiki 页面；手动编辑某篇 Wiki 的一段文字并在 `curation/` 拆分一对概念后，再导入第 6 本书增量 `build`，验证：**手改段落分字未丢、人工拆分约束生效、所有引用锚点可回跳原文**。

---

### M5：问答复利沉淀、健康体检与本地守护 API
**目标**：补齐 LLM-Wiki 的 `query`（写回复利）与 `lint`（防漂移护栏），并暴露稳定的本地 API 供桌面前端与外部工具消费。

- [x] **T5.1 `ardea query` 溯源问答与 `--save` 页面沉淀**
  - 联合检索已有 Wiki、节卡片与原典归因窗口回答复杂跨书提问；支持 `--save [slug]` 将优质回答转换为 `synthesis` 或 `question` Wiki 页面，自动补齐 Frontmatter、回填引文并挂入 `wiki/index.md` 与 `log.md`。
- [x] **T5.2 `ardea lint` 双档健康体检**
  - 默认零 Token 秒级扫描：校验全库 Wiki 中的 `[^a_xxxx]` 有效性、引文文本一致性、无锚点裸断言段落、`[[wikilink]]` 死链、孤立概念以及底层卡片更新导致的 `stale` 页。
  - 可选 `--deep` 语义抽检：重点针对原典含转折/批驳标记词（“虽然……但……”“某氏谓……谬矣”）的高风险引证做独立上下文立场复核，并输出“高频提及但藏书未覆盖”的库中空白报告。
- [x] **T5.3 `ardea serve` 本地 HTTP / Unix Socket API（`internal/api`）**
  - 提供干净的 REST/JSON 接口 + SSE（Server-Sent Events）任务进度流：覆盖书目管理、知识地图树与邻居边查询、Wiki 页面读取/编辑保存/重编译、阅读器分段拉取与反向引用查询、全局混合搜索以及 `add / build / lint` 异步任务控制。

**验收标准**：
- `query --save` 生成的新页面可直接通过 `ardea lint` 零告警校验；人为篡改某篇 Wiki 锚点 ID 后 `lint` 精确报出文件行号；通过 `curl` 调用 `ardea serve` 接口可完整走通未来 UI 所需的全部读写流。

---

### M6：MVP 黄金评测集与跨平台交付验收
**目标**：用真实跨体裁藏书量化检验检索、归因与防漂移质量，打通开源发布构建。

- [x] **T6.1 建立跨体裁回归评测套件**
  - 准备 8–10 本涵盖人文社科、历史、神学、小说、工具书的中英样书切片与 50–100 条人工标注评测集（覆盖：中文 2 字词、异译人名、小说意象隐喻、作者引述并反驳对手观点的“立场陷阱”、引文回填零误差校验），固化为自动化评测命令。
- [x] **T6.2 三平台构建、许可证审计与快速上手文档**
  - 验证 macOS（arm64/amd64）、Linux（amd64/arm64）、Windows（amd64）下 `CGO_ENABLED=0` 单二进制编译体积与冷启动耗时；检查第三方依赖许可证清单；完善开源用户 Quickstart 与 `schema/` 自定义指南。

---

## 3. 后续阶段规划大纲（Phase 2 & Phase 3）

MVP（M0–M6）跑通并验证底层数据流可靠后，进入桌面交互与生态扩展阶段：

### Phase 2：Viva 原生 GPU 桌面端与复杂 PDF 版面插件
- **M7：Viva 桌面应用底座（`cmd/ardea-desktop`, `ui/`）**
  - 基于 [`vivaui/viva`](https://github.com/vivaui/viva) 搭建多工作区书库加载、全局快捷键命令面板、书籍导入/构建 SSE 实时进度条、模型接口与预算配置界面。
- **M8：三大核心知识视图（含共性能力回馈 Viva 上游）**
  - **知识地图视图**：左侧多级主题树 / Treemap + 右侧当前焦点节点的局部力导向关系图（避免全库乱麻大图）。
  - **溯源 Wiki 阅读与编辑视图**：支持认知边界分色样式（原文明示 / 跨书归纳 / 库中空白）、行内锚点悬停原文卡片预览、段落人工接管状态徽章与一键单页重编。
  - **分屏原书阅读器**：按 Canonical IR 渲染干净正文与页底/侧栏脚注，高亮跳转锚点，并反向列出“本段被哪些 Wiki 页面引用”。
  - *开源协同*：将开发过程中打磨成熟的富文本排版、悬浮卡片或图谱交互等通用框架级组件抽离贡献回 `vivaui/viva`。
- **M9：Python 复杂 PDF 插件与重解析锚点三级自愈（已落地核心能力）**
  - 在 `plugins/parser-docling` 提供通过 `uv` 一键托管运行的版面解析插件，攻克双栏学术排版与页底/章末脚注重组；解析宿主与 EPUB 解析器均已加上解压与输出上限防护。
  - 在 `internal/anchor` 上线跨 `revision` 三级级联锚点迁移器（Tier 1 精确回投保持 `active`；Tier 2/3 文本漂移保存候选信息并标为 `needs_review`；低于阈值标为 `orphaned`），严守 [工程契约规范](../architecture/contracts.md) 不静默改写原引文。

### Phase 3：外部 Agent 生态、多形态导出与工程加固
- **M10：薄壳无状态 MCP 服务与本地 `SKILL.md`（已落地）**
  - 复用 `ardea serve` 接口封装总 Schema 极度精简的只读优先无状态 MCP 适配器及 CLI `SKILL.md`，让外部 Agent 即插即用地查阅已编译的 LLM-Wiki 与原典证据窗。
- **M11：多形态导出、深度审计与生命周期闭环（已落地）**
  - 支持标准 Obsidian 双链库导出（含 `[已失效引用]` / `[待复核引用]` 标注）及静态 HTML 知识站点导出；支持触发式反事实立场二次审计、向量空间血缘校验、`ardea books rm` / `DELETE /api/v1/books/{id}` 全链路清理，以及 `ARDEA_REAL_EVAL=1` 实模对比评测入口。

---

## 4. 建议的起步动作（进入实现阶段的第一步）

当你决定开始写代码时，建议严格从 **M0 + M1（最小闭环切片）** 切入：
1. 初始化 Go Module 与 `ardea init` 书库模板；
2. 先只实现 **Markdown + EPUB** 两个最快落地的纯 Go 解析器与 **复合锚点 + 引文回填器**；
3. 接通 **SQLite + Bleve（`gse` + Bigram）** 跑通 `ardea add / search / read`。

这一刀能在极短周期内拿到一个“不花一分钱 Token 就能毫秒级搜书、精准带脚注读原文”的坚实内核，随后再往上叠 M3/M4 的 LLM-Wiki 流水线会非常顺畅。
