# RAG / 知识库开源项目研究报告索引

> 分析日期：2026-12-17 ｜ 分析对象：5 个仓库在固定快照上的源码、git 历史与自带文档
> 规范：[METHODOLOGY.md](METHODOLOGY.md) ｜ 锚点校验：`verify_anchors.py`

本目录是对 5 个开源知识库 / RAG 项目的逐项深度分析，以及只做汇总的横向对比。
所有结论锚定在下表快照的 commit 上；克隆方式为 `git clone --filter=blob:none`（完整提交历史，blob 按需拉取，非浅克隆），
因此 git 决策记录类结论基于完整历史。

## 分析基准

| 项目 | 仓库 | 默认分支 | HEAD commit | HEAD 时间 | 提交数 | 首个提交 | 标签 / 最近版本 | 协议 | 分析文档 |
| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |
| RAGFlow | https://github.com/infiniflow/ragflow.git | main | `692a5a950a5791b2ea9e34fd4ee91314d546f63c`（`692a5a9`） | 2026-12-16 19:54:21 +08:00 | 11864 | 93f90bad6 2023-12-12 | 350 tags；nightly（dev-20261216-5） | Apache-2.0 | [ragflow.md](ragflow.md) |
| LightRAG | https://github.com/HKUDS/LightRAG.git | main | `7ac5775d59574887c4b7b71d43a8ffae84288a42`（`7ac5775`） | 2026-12-17 03:01:41 +08:00 | 14264 | 25df09a8a 2024-10-07 | 107 tags；v1.5.8（v1.5.9rc2 在途） | MIT | [lightrag.md](lightrag.md) |
| RAG-Anything | https://github.com/HKUDS/RAG-Anything.git | main | `5971421423a58a1c6d8eadee8dd4bfcbb10e6726`（`5971421`） | 2026-12-16 16:28:26 +08:00 | 633 | 01bd14b 2025-06-06 | 25 tags；v1.4.4 | MIT | [rag-anything.md](rag-anything.md) |
| GraphRAG | https://github.com/microsoft/graphrag.git | main | `9f837908c0cac04e3673f52db5f64800ac1cadb9`（`9f83790`） | 2026-12-14 11:07:11 -06:00 | 504 | 81b81cf 2024-07-01 | 47 tags；v3.3.0 | MIT | [graphrag.md](graphrag.md) |
| Open Notebook | https://github.com/lfnovo/open-notebook.git | main | `109b137aed1385e4a0d2de691b9f725d7d75c16e`（`109b137`） | 2026-12-16 20:55:09 -03:00 | 1241 | bcd260a 2024-10-21 | 47 tags；v1.16.0 | MIT | [open-notebook.md](open-notebook.md) |

克隆命令（可复现）：

```bash
mkdir -p repos && cd repos
git clone --filter=blob:none https://github.com/infiniflow/ragflow.git
git clone --filter=blob:none https://github.com/HKUDS/LightRAG.git
git clone --filter=blob:none https://github.com/HKUDS/RAG-Anything.git
git clone --filter=blob:none https://github.com/microsoft/graphrag.git
git clone --filter=blob:none https://github.com/lfnovo/open-notebook.git
```

锚点校验（可复现）：

```bash
python docs/research/repos/verify_anchors.py --repos-dir repos docs/research/repos/*.md
```

## 报告阅读顺序

1. [ragflow.md](ragflow.md)
2. [lightrag.md](lightrag.md)
3. [rag-anything.md](rag-anything.md)
4. [graphrag.md](graphrag.md)
5. [open-notebook.md](open-notebook.md)
6. 本文件末尾的「横向对比小结」

## 横向对比小结

> 本节只汇总上述 5 份项目文档的第 1、4、5、6、7 节，不新增分析；每条判断的锚点见各项目文档。

### 一览

| 项目 | 形态与主栈 | 摄取 / 切分 | 知识结构 | 查询模式 | 存储 / 索引 | 引用与溯源 | 增量 / 删除 | 多模态 | 成本取向 |
| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |
| [RAGFlow](ragflow.md) | Go-only 服务端（Gin/GORM/eino，CGO）+ React/TS；Apache-2.0 | DeepDoc 进程内页级解析 → Parser 分派 → GeneralChunker（512 token）→ Canvas DSL 模板 | KnowledgeCompiler 编译图/树/维基；在线图 Pipeline；agentic `KgService` | 混合召回（向量 0.3 + 词项 + rank_feature，rerank 可选）、子块回父块、图、联网、1–4 级 harness 与 5 级 eino-ADK agent | `DocEngine` 8 引擎（默认 ES，桌面仅 Infinity）、MySQL/PG、Kvrocks、NATS JetStream、MinIO | prompt `[ID:i]` 编号 + `citation_prompt.md` 规则 + 服务端 `decorateAnswer` / `ResolveCitations` | 按文档加锁重跑、`content_hash`、Syncer 检查点 + 对账器 | 图像/表格/音频解析器、媒体物化/OCR 组件、Vision 提示词 | 默认并发极保守（ingestor 1、页 2、推理 1）；1024/2048/10000 与 rerank top-64 上限 |
| [LightRAG](lightrag.md) | Python 单包（≥3.11）+ WebUI/CLI；MIT | 服务端状态机 `process_options` 入队冻结；legacy/native/mineru/docling；F/R/V/P/C 分块 | 低层+高层关键词驱动实体/关系双通道；不做社区摘要；tracking 账本为准 | local/global/hybrid/naive/mix/bypass；chunk 统一 rerank/阈值/裁剪；`doc_ids` 走 chunk-first 子图 | 四类存储抽象 + 12+ 后端；默认全内存 + 文件 | chunk 保留 `<cite>/<drawing>/<equation>`，抽取前 strip；`include_references`；对象级 source_id 与全量锚点 | 归属账本 + 删除 fail-closed（四证明、恢复日志、`kg_purge` 四阶段）；`corpus version` 失效缓存 | VLM 角色与 `ANALYZING` 阶段，`VLM_PROCESS_ENABLE` 默认关 | 抽取用独立 EXTRACT 角色、gleaning 默认 1 轮、`max_parallel_insert=3` |
| [RAG-Anything](rag-anything.md) | Python 库，寄生 LightRAG 之上；MIT | 扩展名路由解析器 → MinerU `content_list` 统一 IR；切分委托 LightRAG，多模态一项一 chunk | caption 主实体 + `belongs_to` 边，复用 LightRAG 抽取与合并；vector-only 文档屏蔽图谱写入 | 完全复用 LightRAG 查询；本层仅拼多模态 query 描述与 VLM 直接问答 | 复用 LightRAG 存储；另用 `parse_cache`、`multimodal_status` KV；媒体落盘 | `page_idx` 页锚与 `_annotate_text_chunk_pages`；query 用正则从文本抽图片/表格路径 | 文件指纹 + parser 参数解析缓存、增量 manifest、按 doc_id 级联删除、caption 归属刷新 | 图像/表格/公式/音频/视频处理器，`ModalCaptionError` 拒占位 | 每模态一次 VLM 调用；`multimodal_kg_extraction_mode` 可降 KG 调用；重依赖懒加载 |
| [GraphRAG](graphrag.md) | Python monorepo 8 包；MIT；维护模式 | MarkItDown → text_units；TokenChunker（1200/100，o200k_base） | LLM 抽取 + gleaning → 层次 Leiden 社区 → 预摘要社区报告；也支持 NLP 共现 Fast 图 | local（实体 kNN + 三路预算 0.15/0.5/其余）、global（社区报告 map-reduce）、DRIFT、basic；动态社区选择默认关 | 工厂注册存储/表/向量/缓存；默认 File + Parquet + LanceDB + JsonCache | `human_readable_id` + `text_unit_ids`；prompt 强制 `[Data: ...]` 限 5 id，无程序级校验 | `graphrag update` 按 title delta，`child()` 隔离 previous/delta，输出 `update_output`，degree 不重算 | 仅文本：MarkItDown 转 Markdown；无原生多模态向量 | graph extraction 约占索引成本 75%；固定 seed/LCC、缓存、并发 25 |
| [Open Notebook](open-notebook.md) | Python FastAPI + Next.js + SurrealDB；MIT | Content Core 引擎（auto/docling/simple，链接 auto/firecrawl/jina/crawl4ai/simple）；类型感知切分 400 token / 15% | 无 KG：知识对象 `source`/`source_insight`/`note`，仅 `reference`/`artifact`/`refers_to` 归属边 | Search（BM25 全文 / 向量余弦）；Ask 三阶段（策略→逐 term 向量 top-10→综合）；Chat 不检索，用显式上下文级别 | 单 SurrealDB 实例（文档 + 边 + 向量 + 全文 + 任务队列），SQLite 存聊天检查点 | prompt 要求 `[source:id]`/`[note:id]`/`[insight:id]`，record ID 粒度，无引文回投校验 | 嵌入先删后写幂等；source 显式触发/rebuild，note 保存自动重嵌；先占位落库再处理，可 retry | 经 Content Core Docling vision/STT/播客 TTS；无原生多模态向量 | 上下文级别 + Insights-only + >105k 切 `large_context`；无缓存/rerank/配额 |

### 保证什么、弱化什么

- **RAGFlow**：保证结构感知解析质量、可调混合召回与引用可审计、单进程/桌面自托管；弱化旧行为兼容（删 Python 服务端、旧 parser 仅别名、移除旧 API 别名）、运行时开关（用 build tag）、rerank 时分页、引擎间打分统一（ES 融合权重硬编码）。
- **LightRAG**：保证增量维护与删除一致性（归属账本、fail-closed）、多后端可插拔、默认路径向后兼容；弱化开箱生产性（默认内存存储）、全局预摘要（不做社区摘要）、强一致（显式接受残差、多条修复边界）、`doc_ids` 作为访问控制。
- **RAG-Anything**：保证多模态统一摄取与失败可诊断/可重试（不写占位）；弱化与上游的独立性（永久 pin `lightrag-hku<1.5`、直接改私有方法）、模态感知重排（README 宣称与代码有落差）、轻量核心依赖（默认含 `mineru[core]`）。
- **GraphRAG**：保证全局/主题型问题的预摘要能力与可复现性（固定 seed、确定性过滤、版本化缓存）；弱化索引成本、增量完整性（degree 不重算）、引用程序校验、多模态原生支持；项目已转入维护模式。
- **Open Notebook**：保证自托管极简（单库、单镜像）与用户对上下文/成本的控制权（显式上下文、Chat/Ask 二分、insight 中间层）；弱化检索深度（无 rerank/混合融合、引用无回投）、多用户/RBAC、水平扩展（无连接池、进程内单例与会话锁；不跑 worker 时长任务静默排队）。

### 灵魂一句话

- **RAGFlow**：文档结构感知解析 + 模板化组件摄取流水线；可调权重混合召回 + 块编号引用溯源。
- **LightRAG**：带归属账本、可增量维护、可反演重建的图谱持久化；用显式状态机与可审计契约驯服多存储、多后端、多进程的不确定性。
- **RAG-Anything**：`content_list` 统一 IR + 模态处理器把非文本物化为描述 chunk 与 caption 实体，再寄生进 LightRAG 管线；显式所有权与可重试失败语义。
- **GraphRAG**：语料 → LLM 摘要图 → 层次社区 → 预摘要社区报告的两段式知识蒸馏；图结构 + 三路上下文预算让图成为查询期可直接消费的结构化上下文。
- **Open Notebook**：单 SurrealDB 承担文档+边+向量+全文+任务队列，长出其上的 record-ID 引用与 notebook 范围检索；显式上下文 + 无检索 Chat 的 Chat/Ask 二分与可定制 insight 中间层。

### 共同点与分歧

- **共同点**：五者都把决策依据显式写进仓库（RAGFlow 的 `AGENTS.md`/`release_notes.md`、LightRAG 的 `docs/design/*Contract`、GraphRAG 的 `docs/index/*`、Open Notebook 的 ADR/VISION）；新能力普遍 opt-in 并保留默认旧语义；都把增量/删除一致性当作难题，只是解法不同。
- **引用机制分歧**：RAGFlow 是 prompt 编号 + 服务端解析映射，GraphRAG 是 prompt `[Data: ...]` 且无程序校验，LightRAG 是 chunk 标记保留 + references，RAG-Anything 是文本路径正则抽取，Open Notebook 是 record-ID 且无回投校验；五者都没有达到“引文逐字回投原典”的程序级保证。
- **知识表示分歧**：GraphRAG / LightRAG 建实体关系图（前者另有社区报告，后者明确不做社区摘要）；RAGFlow 用 KnowledgeCompiler 产出图/树/维基；RAG-Anything 寄生 LightRAG 图谱；Open Notebook 不建图，以 `source_insight`/`note` 为语义单元。
- **多模态分歧**：RAG-Anything 专职多模态层；RAGFlow 有 DeepDoc + 媒体组件 + Vision 提示词；LightRAG 以 VLM 角色接入且默认关；GraphRAG 仅 MarkItDown 转文本；Open Notebook 依赖 Content Core/Docling/播客外部库，无原生多模态向量。
- **证据与覆盖边界**：五份文档均为静态阅读（未运行测试或服务），各有抽样边界与未验证项，见各文档 §0、§7、§9；各判断的证据强度（直接/强推断/弱推断）均在正文标注。
