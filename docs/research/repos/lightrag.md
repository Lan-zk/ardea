# LightRAG 深度分析（快照 7ac5775，2026-12-17）

## 0. 分析基准与覆盖范围

| 项 | 值 |
|---|---|
| 仓库 URL | https://github.com/HKUDS/LightRAG.git |
| 默认分支 / 分析分支 | main / main |
| HEAD | 7ac5775d59574887c4b7b71d43a8ffae84288a42（短 hash `7ac5775`） |
| HEAD 提交时间 | 2026-12-17T03:01:41+08:00 |
| 提交总数 | 14264 |
| 首个提交 | 25df09a8a 2024-10-07 "first commit" |
| 克隆方式 | `git clone --filter=blob:none`（完整提交历史，非浅克隆；工作区 = HEAD） |
| 克隆开始时间 | 2026-12-17 01:41:05 UTC |
| 分析日期 | 2026-12-17 |

**实际读取的范围**

- 核心代码：`lightrag/lightrag.py`（类字段与默认值、`__post_init__`、`initialize_storages`、`ainsert`、`aquery`/`aquery_llm`、`_process_extract_entities`、`_index_storages`、`_insert_done`、`_purge_kg_contributions` 等）、`lightrag/operate.py`（抽取、合并、查询、重排、上下文预算）、`lightrag/pipeline.py`（入队、调度、单文档状态机、多模态分析）、`lightrag/utils.py`（`EmbeddingFunc`、`process_chunks_unified`、`_rerank_documents`、source_id/tracking 工具）、`lightrag/base.py`（`QueryParam`、`DocStatus`、`DocProcessingStatus`、向量存储基类）、`lightrag/constants.py`（全量默认值）、`lightrag/prompt.py`（模板键位）、`lightrag/chunker/registry.py` 与 `token_size.py`、`lightrag/parser/registry.py` 与 `routing.py`、`lightrag/llm_roles.py`、`lightrag/config_store.py`、`lightrag/query_doc_scope.py`、`lightrag/rerank.py`、`lightrag/kg/networkx_impl.py`/`nano_vector_db_impl.py`/`neo4j_impl.py`/`postgres_impl.py` 与 `shared_storage.py` 的函数索引、`lightrag/multimodal_context.py` 函数索引、`lightrag/api/lightrag_server.py` 函数索引与各路由端点、`lightrag/api/auth.py` 与 `config.py` 头部、`pyproject.toml` 脚本入口。
- 文档：`docs/design/` 下 20 份契约文档列出并深读 `PipelineConcurrencyContract.md`、`PurgeRecoveryContract.md`、`VectorSpaceProvenance.md`、`ServerInstanceContract.md`、`DocIdsGraphQueries.md`、`PdfExtractionBudget.md`、`BackendTestingGuide.md`、`ConfigurationStorageDesign.md`、`FileBackedSnapshotContract.md` 的关键章节；`docs/FileProcessingPipeline.md`、`docs/ParagraphSemanticChunking.md` 关键章节；`README.md` 特性、配置、引用段落。论文 arXiv:2410.05779 仅作为外部一手文献引用，不由本文核验其内容。
- Git 历史：最老 30 个提交、子系统引入（API/WebUI/Neo4j/kg 目录/workspace/rerank/mixin 拆分/config store/vector_space/chunk_kg_refs/doc_ids/chunk tracking）、近期 `operate.py` 历史、若干 `git log --grep`（delete/rerank/workspace/gleaning/keyword）。

**抽样与边界**：未安装依赖、未运行服务或测试。`tests/` 只抽样结构（804 个 `test_*.py`）与测试指南，未逐文件阅读；`lightrag_webui/`、`lightrag-cli/`、`examples/`、`reproduce/`、`evaluation/` 仅目录与体量抽样。

**未覆盖**：约 2/3 的存储后端完整实现（Mongo/Redis/Qdrant/Milvus/OpenSearch/Memgraph/Faiss/PGTable 仅由注册表与契约侧面确认）、大部分设计文档全文（`LatexEscapeRepairContract`、`OpenSearchDegreeRanking`、`PgVectorFilteredSearch`、`PostgresLegacyVectorMigration`、`StreamingTeardown`、`LLMContentModeration`、`ContentHashHolderSelection`、`SvgRasterizationBudget`、`WebUITestingGuide`、`NetworkXSingleWriterContract`）、多数 Python 与 React 测试用例、具体 LLM 绑定实现（`lightrag/llm/*` 仅目录）。

## 1. 一页速览

LightRAG 是一个异步 Python 的知识图谱 RAG 框架：摄取文档后由 LLM 抽取实体与关系，维护一张带 chunk 归属的图、三组向量（实体/关系/chunk）与多组 KV 状态，查询时用“低层/高层关键词 + 图 + 向量”混合检索并经可插拔重排后生成答案。核心类是 `@final @dataclass class LightRAG(_RoleLLMMixin, _StorageMigrationMixin, _PipelineMixin)`（`7ac5775 lightrag/lightrag.py:876-878`），默认四种存储全是进程内加文件持久化（`7ac5775 lightrag/lightrag.py:890-899`），README 明确它们只适合小规模测试与评估、生产推荐 PostgreSQL 或其它数据库后端（`7ac5775 README.md:302`、`7ac5775 README.md:413`、`7ac5775 README.md:415`）。

技术栈：Python >=3.11、FastAPI、aiohttp、networkx、nano-vectordb、tiktoken、pydantic；入口脚本覆盖服务端（`lightrag-server`）、多进程（`lightrag-gunicorn`）与十余个运维工具（`7ac5775 pyproject.toml:222-237`）。当前版本 1.5.9、API 版本 0363（`7ac5775 lightrag/_version.py:1-4`）。仓库从 2024-10-07 的 2127 行初始提交起步，两年内到 14264 次提交、804 个测试文件、约 13000 个离线用例与 20 份设计契约，维护节奏是高频合并社区 PR 的小步修复（HEAD 即 PR #5323 的合并）。项目同时提供 React WebUI、独立 `lightrag-cli` 发行包（含可选 MCP 适配器）与 FastAPI 服务（`7ac5775 README.md:316`、`7ac5775 lightrag/api/lightrag_server.py:1517`）。

## 2. 架构设计

### 2.1 端到端数据流

**摄取入口有两条。** SDK 的 `ainsert` 总按固定 token 分块（F 策略），而服务端走 `apipeline_enqueue_documents` + `apipeline_process_enqueue_documents`，按文档 `process_options` 选择 F/R/V/P/C 分块与解析选项（`7ac5775 lightrag/lightrag.py:3363-3420`、`7ac5775 lightrag/lightrag.py:3372-3390`）。

**入队与调度。** `apipeline_enqueue_documents` 校验输入、去重、保留容量，先写 `full_docs` 再写 `doc_status`，并持久化 `process_options` 与 `chunk_options` 快照（`7ac5775 lightrag/pipeline.py:750-811`）。并发由 `pipeline_status` 共享字典协调：`busy` 不阻止入队，只有 `destructive_busy`、`scanning_exclusive`、`manual_freeze_requested` 拒绝（`7ac5775 docs/design/PipelineConcurrencyContract.md:7-12`、`7ac5775 docs/design/PipelineConcurrencyContract.md:23-30`）。工作区 ingress mailbox 是流水线唯一唤醒通道，`doc_status` 是真相源（`7ac5775 docs/design/PipelineConcurrencyContract.md:17`）。

**解析与切分。** 解析引擎为 legacy/native/mineru/docling，由 `LIGHTRAG_PARSER` 规则与文件后缀路由（`7ac5775 lightrag/parser/registry.py:142`、`7ac5775 lightrag/parser/routing.py:151-272`）。文档状态机为 `PENDING → PARSING → ANALYZING → PROCESSING → PROCESSED|FAILED`；multimodal 分析（`i/t/e` 选项 + VLM）在 ANALYZING 阶段执行（`7ac5775 lightrag/base.py:1857-1870`、`7ac5775 lightrag/pipeline.py:4802`、`7ac5775 lightrag/pipeline.py:6906`）。分块策略由 chunker 注册表分发：内置 F/R/V/P 走文件 chunker 合约，未显式指定或 C 走 legacy `LightRAG.chunking_func`（`7ac5775 lightrag/chunker/registry.py:280-318`、`7ac5775 lightrag/lightrag.py:1040-1072`）。P 策略依据解析器产出的 sidecar（`.blocks.jsonl` 标题层级、表格行边界）对齐语义边界（`7ac5775 docs/ParagraphSemanticChunking.md:1-16`）。

**抽取与合并。** `extract_entities` 调 `role_llm_funcs["extract"]`，对每个 chunk 做一轮或多轮 gleaning，支持 JSON 与文本两种输出模式，并限制输入 token 与产出条数（`7ac5775 lightrag/operate.py:4646-4770`、`7ac5775 lightrag/operate.py:4689-4726`）。`merge_nodes_and_edges` 分阶段：Phase 0 先把贡献候选写入 `full_entities`/`full_relations` 锚点并 flush，之后才改图；Phase 1 合并节点，Phase 2 合并边（`7ac5775 lightrag/operate.py:4061-4129`）。合并时 chunk tracking 行是权威 chunk 列表，图节点的 `source_id` 只是被 `apply_source_ids_limit` 截断的视图（`7ac5775 lightrag/operate.py:3082-3122`、`7ac5775 lightrag/operate.py:3455-3496`、`7ac5775 lightrag/utils.py:8827-8892`）。描述过长时经 LLM 摘要（`7ac5775 lightrag/operate.py:452`、`7ac5775 lightrag/constants.py:40-46`）。

**落盘。** `_index_storages` 列出一次 flush 的全部对象：full_docs、doc_status、text_chunks、full_entities、full_relations、entity_chunks、relation_chunks、chunk_kg_refs、llm_response_cache、三组 vdb 与图存储（`7ac5775 lightrag/lightrag.py:5182-5202`）。文档先 `_insert_done_retrying_transient` 刷全部派生存储再写 PROCESSED，避免“状态已 PROCESSED 而图/向量未落盘”（`7ac5775 lightrag/pipeline.py:5874-5929`）。

**查询与生成。** `aquery` 是 `aquery_llm` 的兼容包装（`7ac5775 lightrag/lightrag.py:6744-6782`）；`kg_query` 处理 local/global/hybrid/mix，`naive_query` 只做 chunk 向量检索（`7ac5775 lightrag/operate.py:5445`、`7ac5775 lightrag/operate.py:8420`）。`kg_query` 先经 LLM 抽 `hl_keywords`/`ll_keywords`（`7ac5775 lightrag/operate.py:5521-5526`、`7ac5775 lightrag/prompt.py:484`），再由 `_perform_kg_search` 一次批量嵌入不同查询文本并并发跑实体/关系/向量三分支，最后按分支而非完成顺序合并（`7ac5775 lightrag/operate.py:6403-6578`）。chunk 统一经 rerank、阈值过滤、`chunk_top_k` 截断与 token 预算裁剪（`7ac5775 lightrag/utils.py:8560-8710`），`_build_context_str` 按实际渲染模板严格计算 `max_total_tokens` 预算（`7ac5775 lightrag/operate.py:7219-7368`），再用 `role_llm_funcs["query"]` 生成（`7ac5775 lightrag/operate.py:5509-5511`、`7ac5775 lightrag/operate.py:5600-5606`）。

### 2.2 核心模块边界

| 模块 | 职责与关键接口 |
|---|---|
| `lightrag/lightrag.py` | `LightRAG` 门面：配置与默认值、存储初始化/终结、`ainsert`/`aquery`/`aquery_data`/`ainsert_custom_kg`、admin 写闸门、文档/实体删除（`7ac5775 lightrag/lightrag.py:876-899`、`7ac5775 lightrag/lightrag.py:2729`、`7ac5775 lightrag/lightrag.py:9813`） |
| `lightrag/pipeline.py` | `_PipelineMixin`：入队、调度与 worker（parse/analyze/process）、单文档状态机、多模态分析（`7ac5775 lightrag/pipeline.py:750`、`7ac5775 lightrag/pipeline.py:1692`、`7ac5775 lightrag/pipeline.py:4988`） |
| `lightrag/operate.py` | 抽取、合并、查询、上下文构建与预算、重建（`7ac5775 lightrag/operate.py:4646`、`7ac5775 lightrag/operate.py:5445`、`7ac5775 lightrag/operate.py:1300`） |
| `lightrag/base.py` | 四个存储 ABC、`QueryParam`、文档状态机枚举与记录、游标/快照协议（`7ac5775 lightrag/base.py:391`、`7ac5775 lightrag/base.py:1857-1954`、`7ac5775 lightrag/base.py:2103`） |
| `lightrag/kg/` | 后端注册与工厂、12+ 存储实现、共享锁/预留/ingress 基础设施（`7ac5775 lightrag/kg/__init__.py:1-75`、`7ac5775 lightrag/kg/shared_storage.py:2721-3009`） |
| `lightrag/llm/`、`lightrag/llm_roles.py` | provider 绑定与四角色（extract/keyword/query/vlm）路由、超时与并发隔离（`7ac5775 lightrag/llm_roles.py:1-9`、`7ac5775 lightrag/llm_roles.py:42-70`） |
| `lightrag/chunker/`、`lightrag/parser/` | 5 种分块策略 + 插件；4 种解析引擎 + 第三方解析器/分块器入口（`7ac5775 lightrag/chunker/plugins.py:19-61`、`7ac5775 lightrag/parser/registry.py:320-415`） |
| `lightrag/query_doc_scope.py` | `doc_ids` 作用域的 chunk-first 子图与精确打分（`7ac5775 lightrag/query_doc_scope.py:455`、`7ac5775 lightrag/query_doc_scope.py:48-49`） |
| `lightrag/config_store.py` 等 | 配置容器、anchor、分片与身份；`utils.py` 通用工具（`7ac5775 lightrag/config_store.py:1-60`、`7ac5775 lightrag/utils.py:760`） |
| `lightrag/api/` | FastAPI 应用、文档/查询/图路由、认证、准入与 Ollama/OpenAI 兼容端点（`7ac5775 lightrag/api/lightrag_server.py:1517`、`7ac5775 lightrag/api/routers/query_routes.py:441`、`7ac5775 lightrag/api/routers/document_routes.py:4756`） |
| `lightrag-cli/`、`lightrag_webui/` | REST 客户端+CLI+MCP 适配器；React 19 WebUI（`7ac5775 README.md:316`） |

### 2.3 核心数据模型与 Schema

- `QueryParam`：`mode` 为 local/global/hybrid/naive/mix/bypass，默认 mix；`top_k=40`、`chunk_top_k=20`、`max_entity_tokens=6000`、`max_relation_tokens=8000`、`max_total_tokens=30000`、`enable_rerank` 默认开（`7ac5775 lightrag/base.py:96-218`）。
- `DocStatus` 枚举与 `DocProcessingStatus`：含 `content_summary`、`content_length`、`file_path`、`track_id`、`chunks_list`、`metadata`、`content_hash` 等；`content_hash` 在含 sidecar 图片时用 SHA-256，`incomplete:<doc_id>` 不参与去重（`7ac5775 lightrag/base.py:1857-1954`）。
- 抽取 DTO：`ExtractedEntity`、`ExtractedRelationship`、`EntityExtractionResult`、`KnowledgeGraph`（`7ac5775 lightrag/types.py:7-66`）。
- 图模型：实体节点以名称为键，维护 `entity_type`、`description`、`source_id`、`file_path`；关系边维护 `weight`、`source_id`、`file_path`、`description`、`keywords`（`7ac5775 lightrag/operate.py:3047-3077`、`7ac5775 lightrag/operate.py:3417-3448`）。`source_id` 以 `<SEP>` 连接，常量注明插入后不可改（`7ac5775 lightrag/constants.py:59`）。
- 归属账本：`entity_chunks`/`relation_chunks` 存 `chunk_ids` 与 `count`（`7ac5775 lightrag/operate.py:3104-3112`、`7ac5775 lightrag/operate.py:3488-3496`）；`chunk_kg_refs` 每 chunk 一行，保存 `entity_names` 与排序后的 `relation_pairs` 作为查询候选表（`7ac5775 docs/design/PurgeRecoveryContract.md:92-99`）。
- 文档元数据指示键：`kg_write_state`（`pre_graph` → `graph_mutation_started`）单调不可回填，`kg_purge` 四阶段 `prepared/derived_committed/anchors_pending/completed`（`7ac5775 lightrag/constants.py:481-498`、`7ac5775 docs/design/PurgeRecoveryContract.md:20-24`）。
- 向量条目：实体/关系/chunk 分别入各自 vdb；内容先缓冲，flush 时分批嵌入，单批成功即保留（`7ac5775 lightrag/base.py:414`、`7ac5775 lightrag/base.py:391`）。

### 2.4 存储与索引后端

四类存储：KV（缓存、`text_chunks`、`full_docs` 等）、Vector（实体/关系/chunk）、Graph、DocStatus，均由 `lightrag/kg/__init__.py` 的 `STORAGE_IMPLEMENTATIONS` 注册（`7ac5775 lightrag/kg/__init__.py:1-75`）。后端覆盖 JSON/NetworkX/NanoVectorDB/Faiss（内存+文件）、Neo4j、PostgreSQL（KV/Vector/DocStatus/Graph/PGTable）、MongoDB、Redis、Milvus、Qdrant、Memgraph、OpenSearch（`7ac5775 lightrag/kg/__init__.py:1-75`）。文件后端与数据库后端不是同一种一致性模型：NetworkX 单写者且提交整图，Nano/Faiss 重载重放，JsonKV/JsonDocStatus 多进程共享同一 `Manager().dict()`（`7ac5775 lightrag/kg/networkx_impl.py:62-108`、`7ac5775 docs/design/FileBackedSnapshotContract.md:7-25`）。向量空间身份由“命名容器（{model}_{dim}d）+ marker/adoption（Nano/FAISS/Mongo/OpenSearch）”共同保证，缺失证据不拒绝、已有证据不一致则拒绝（`7ac5775 docs/design/VectorSpaceProvenance.md:31-48`、`7ac5775 docs/design/VectorSpaceProvenance.md:101-111`）。

配置存储独立于业务 workspace：它是代码命名的 `config` KV 命名空间，只接受 Json/PG/Mongo/OpenSearch 四种 KV（`7ac5775 lightrag/config_store.py:1-60`），每 workspace 记录三个 embedding baseline 与 query-answer cache 的 corpus version（`7ac5775 lightrag/config_store.py:125-129`）。

### 2.5 扩展点、插件与部署形态

- 分块器插件经 entry-point `lightrag.chunkers` 发现，内置 F/R/V/P 走注册表，C 走用户回调（`7ac5775 lightrag/chunker/plugins.py:19-61`、`7ac5775 lightrag/chunker/registry.py:175-382`）。
- 解析器可扩展后缀与外部引擎（MinerU/Docling 经 HTTP 适配器），并有每后缀能力表（`7ac5775 lightrag/parser/registry.py:102-415`）。
- 角色化 LLM：`ROLES` 注册 extract/keyword/query/vlm 四个角色，新增角色只需追加一行 `RoleSpec`（`7ac5775 lightrag/llm_roles.py:42-70`）。
- 部署：单进程 `lightrag-server`、Gunicorn 多 worker、同主机多实例共享 `WORKING_DIR`（受五条件约束，首个启动由 anchor 锁串行）（`7ac5775 pyproject.toml:222-237`、`7ac5775 docs/design/ServerInstanceContract.md:12-60`）；另有 k8s/compose 与 setup wizard 产出。

## 3. 决策记录

### D1 双层关键词 + 图/向量双通道检索，不做社区摘要

- **决策**：查询前用 LLM 抽低层（具体实体）与高层（主题）关键词，分别驱动实体向量/图邻域与关系向量/边，按 local/global/hybrid/mix 组合；不构建图社区报告。
- **证据锚点**：`7ac5775 lightrag/prompt.py:484`、`7ac5775 lightrag/operate.py:6361-6384`、`7ac5775 lightrag/operate.py:6403-6578`、`7ac5775 lightrag/base.py:96-99`。
- **作者声明理由**：README 称双层检索整合细节事实与抽象概念（`7ac5775 README.md:297`），并明确不依赖社区报告与多跳推理、减少索引与查询阶段 LLM 调用（`7ac5775 README.md:298`）；论文 arXiv:2410.05779 作为外部一手文献提出该设计。
- **推断理由**：省掉社区划分与社区摘要这一级昂贵的离线 LLM 工作，查询侧按需从实体/关系两级摘要扩展；代码中 `_resolve_kg_search_queries` 对只给一类关键词的弱模型做单向回退，说明关键词质量是实际运行中的薄弱点（`7ac5775 lightrag/operate.py:6348-6384`）。
- **保证的效果**：索引增量性好、查询模式可选、无需社区划分与全局重算。
- **弱化的效果**：放弃社区级全局摘要与显式多跳链路；全局问题依赖高层关键词与关系向量召回。
- **证据强度**：直接（README 明述 + 代码结构 + 历史调研无社区模块）。
- **反证检查**：在 `lightrag/` 内检索 “community” 仅命中 Neo4j Community 版注释与无关文件，无社区实现；未见反证。

### D2 无跨存储事务，显式记录“可接受的残差”

- **决策**：图、KV、向量、doc-status 独立写入，不引入跨存储事务；以“会自愈或方向无害”的残差换取可用性，并要求把残差写入契约。
- **证据锚点**：`7ac5775 docs/design/PipelineConcurrencyContract.md:14-15`、`7ac5775 docs/design/PipelineConcurrencyContract.md:41`、`7ac5775 docs/design/PurgeRecoveryContract.md:101-107`、`7ac5775 docs/design/FileBackedSnapshotContract.md:54-61`。
- **作者声明理由**：仓库根 `AGENTS.md` 将其列为一致性总则（写入顺序只能选择保留哪种残差，丢失数据不可接受，文档化残差是决策、未记录是缺陷）；`PipelineConcurrencyContract.md` 用两个 “Accepted residue” 段落逐项说明窗口与自愈路径（`7ac5775 docs/design/PipelineConcurrencyContract.md:14-15`）。
- **推断理由**：12+ 异构后端（含无事务的活动存储/文件）无法统一事务，显式残差+恢复路径是成本最低的可维护折中。
- **保证的效果**：写入路径简单、不长时间持跨存储锁、故障语义可审计。
- **弱化的效果**：崩溃/并发窗口存在中间态，依赖重试、重建或扫描恢复；部分修复被明确留作后续（Faiss 两文件不一致仅告警）。
- **证据强度**：直接。
- **反证检查**：未发现事务封装或两阶段提交实现；相反多处显式 `Accepted residue` 与 fail-loud 恢复代码印证。

### D3 chunk tracking 为权威，图 `source_id` 为截断视图

- **决策**：实体/关系的完整 chunk 列表以 `entity_chunks`/`relation_chunks` 行为准；写入图边的 `source_id` 仅是受 `max_source_ids` 限制的视图，更新 tracking 只追加真实新增、不回升被剪除 id。
- **证据锚点**：`7ac5775 lightrag/utils.py:8827-8892`、`7ac5775 lightrag/operate.py:3082-3122`、`7ac5775 lightrag/operate.py:3455-3496`、`7ac5775 docs/design/PurgeRecoveryContract.md:84-90`。
- **作者声明理由**：设计文档指出图 `source_id` 可合法含已删 chunk，tracking 缺行才允许回退；`compute_incremental_chunk_ids` 文档解释授权模型（`7ac5775 lightrag/utils.py:8827-8856`）。
- **推断理由**：图的 `source_id` 被截断且被其它写者编辑，不能作为删除依据；独立 tracking 行让删除能精确收回归属。
- **保证的效果**：删除/重建归属准确、source_id 上限不丢归属信息。
- **弱化的效果**：多一份需要同步的 KV 状态与离线修复工具。
- **证据强度**：直接。
- **反证检查**：检查 `has_tracking_row` 以“行存在”而非列表真值判断（`7ac5775 lightrag/operate.py:3084-3088`），与文档一致。

### D4 文档删除 fail-closed：四证明 + 恢复日志 + 锚点

- **决策**：`_purge_kg_contributions` 仅在 anchors/pre_graph/journal/empty_scope 四种证明之一成立时删除，否则抛 `RecoveryAnchorMissingError`（HTTP 409）且什么都不删；删除前置 `DELETING` 状态与 `kg_purge` 四阶段日志。
- **证据锚点**：`7ac5775 docs/design/PurgeRecoveryContract.md:7-42`、`7ac5775 lightrag/lightrag.py:8043`、`7ac5775 lightrag/lightrag.py:8895`、`7ac5775 lightrag/constants.py:481-498`。
- **作者声明理由**：契约写明旧“无 anchor 当空候选”正是 silent-skip 缺陷；绝不删除携带归属的 chunk/anchor 却留下对象（`7ac5775 docs/design/PurgeRecoveryContract.md:7-11`、`7ac5775 docs/design/PurgeRecoveryContract.md:32-42`）。
- **推断理由**：增量删除无法回滚，失败必须可停可查；以日志与锚点换取“拒绝删除”而不是“静默漏删”。
- **保证的效果**：不会静默留下孤儿对象，删除可重试、可审计。
- **弱化的效果**：缺证明时删除拒绝、需要人工/离线修复；删除链路明显变重。
- **证据强度**：直接。
- **反证检查**：`kg_write_state` 明确不可回填（`7ac5775 docs/design/PurgeRecoveryContract.md:20`），`_purge_stale_extraction_if_resuming` 复用同一日志（`7ac5775 docs/design/PurgeRecoveryContract.md:26`），自洽。

### D5 文档级可组合处理选项与可插拔解析/分块

- **决策**：入队时冻结 `process_options`（i/t/e/!/F/R/V/P/C）与 `chunk_options` 快照；解析引擎可切换，分块器按 F/R/V/P 文件合约或 C 用户回调分发。
- **证据锚点**：`7ac5775 lightrag/pipeline.py:750-811`、`7ac5775 lightrag/parser/routing.py:151-272`、`7ac5775 lightrag/chunker/registry.py:280-318`、`7ac5775 docs/FileProcessingPipeline.md:124-130`。
- **作者声明理由**：README 把 1.5.0 的卖点列为多解析引擎、多分块策略、可关抽取与多模态（`7ac5775 README.md:300-301`）；流水线文档称选项在 enqueue 冻结、未配置时保持 legacy 行为（`7ac5775 docs/FileProcessingPipeline.md:112-118`）。
- **推断理由**：解析/切分质量因文档而异，按文件选策略并把配置快照进存储，保证重试与离线重建可复现。
- **保证的效果**：可按文档类型取最优、保留 legacy 兼容、第三方可扩展。
- **弱化的效果**：策略组合与状态机复杂度上升；`chunk_token_size` 下限校验只拦新配置不拦旧快照（`7ac5775 lightrag/parser/routing.py:292`）。
- **证据强度**：直接。
- **反证检查**：契约与代码一致；未见回到全局单一分块配置的趋势。

### D6 SDK `ainsert` 固定 F 分块，服务端走流水线选项

- **决策**：Python 便捷入口 `ainsert` 始终走默认 token 分块；需要按文档选策略只能走 `apipeline_enqueue_documents`（服务端 REST/扫描）。
- **证据锚点**：`7ac5775 lightrag/lightrag.py:3363-3430`、`7ac5775 lightrag/lightrag.py:3372-3390`。
- **作者声明理由**：docstring 明确“SDK 路径不走它；要 per-document process_options 先用 enqueue”（`7ac5775 lightrag/lightrag.py:3372-3390`）。
- **推断理由**：为保持 SDK 简单与历史行为，将复杂选项留在服务端/流水线层。
- **保证的效果**：SDK 一行代码可用、旧脚本行为稳定。
- **弱化的效果**：SDK 用户无法直接享受 P/R/V 与多模态选项，存在能力落差。
- **证据强度**：直接。
- **反证检查**：未发现 SDK 内选择 chunker 的公开参数路径。

### D7 文件后端仅用于小规模，并给出显式单写者/重载协议

- **决策**：默认四个内存+文件存储定位为测试/调试；NetworkXStorage 声明 `requires_single_writer`，提交整图；Nano/Faiss 重载重放；损坏文件 fail-loud 不自动重建。
- **证据锚点**：`7ac5775 lightrag/kg/networkx_impl.py:62-108`、`7ac5775 docs/design/FileBackedSnapshotContract.md:20-25`、`7ac5775 docs/design/FileBackedSnapshotContract.md:63-85`、`7ac5775 README.md:413`。
- **作者声明理由**：README 直说容量受 RAM 限制、不适合生产；契约写明“no change may be justified by write throughput”（`7ac5775 docs/design/FileBackedSnapshotContract.md:20-25`）。
- **推断理由**：避免为文件存储过度优化而掩盖数据库后端的定位，同时用单写者约束防止静默丢写。
- **保证的效果**：零外部依赖开箱即用、默认路径行为可预测。
- **弱化的效果**：并发写/多实例场景受限；损坏修复需人工或离线工具。
- **证据强度**：直接。
- **反证检查**：`requires_single_writer` 仅 NetworkX 声明（`7ac5775 lightrag/kg/networkx_impl.py:103-108`），与文档一致。

### D8 配置存储与向量空间 provenance 双向校验

- **决策**：配置独立放在 `config` KV 命名空间并按容器身份绑定 anchor；向量基线按 workspace/target 存 `{model, dim, origin}`；需 marker 的后端无证据不拒、有证据不一致则拒绝/需 adoption。
- **证据锚点**：`7ac5775 lightrag/config_store.py:1-60`、`7ac5775 lightrag/config_store.py:121-147`、`7ac5775 docs/design/VectorSpaceProvenance.md:7-18`、`7ac5775 docs/design/VectorSpaceProvenance.md:101-111`、`7ac5775 docs/design/ConfigurationStorageDesign.md:18-38`。
- **作者声明理由**：设计文档解释容器名只是断言而非记录，换模型会静默出现空容器或错邻；核心目标是 fail closed on evidence never on absence、绝不把不可达当空（`7ac5775 docs/design/ConfigurationStorageDesign.md:42-58`）。
- **推断理由**：多后端、多模型环境下“配置—数据空间”漂移是隐蔽且高代价故障，必须在启动时核对。
- **保证的效果**：模型/维度切换被显式发现并可迁移；配置不随业务 workspace 丢失。
- **弱化的效果**：启动路径更重、增加 anchor/身份文件与人工迁移工具；JSON 配置只适合小规模（`7ac5775 docs/design/ConfigurationStorageDesign.md:60-73`）。
- **证据强度**：直接。
- **反证检查**：`VectorSpaceProvenance.md:88-96` 明示缺证据不拒绝，与“fail-closed on evidence”表述一致，非无条件拒绝。

### D9 同主机多实例共享 `WORKING_DIR` 的显式条件

- **决策**：允许同主机多实例共享工作目录，条件是各自 workspace、同一配置容器、各自端口、首启由 anchor bind lock 串行；同 workspace 双实例与跨主机共享文件系统不支持。
- **证据锚点**：`7ac5775 docs/design/ServerInstanceContract.md:12-60`、`7ac5775 docs/design/ServerInstanceContract.md:72-108`。
- **作者声明理由**：契约逐后端列出可检测的 workspace 冲突（Neo4j 全索引碰撞、OpenSearch 所有权 marker 拒绝启动）与安全命名规则（`7ac5775 docs/design/ServerInstanceContract.md:72-94`）。
- **推断理由**：在不引入中央协调服务前提下，把“可检测的碰撞”变成启动失败，把不可检测的写入合同约束。
- **保证的效果**：多 server 可共享一目录且避免静默数据混写。
- **弱化的效果**：不支持同 workspace 多实例与网络文件系统；部分后端冲突无法检测。
- **证据强度**：直接。
- **反证检查**：`docs/design/ServerInstanceContract.md:66-70` 明列不支持项，无夸大保证。

### D10 流水线并发：预留状态机 + 唯一 ingress mailbox + admin 写闸门

- **决策**：所有并发写经 `pipeline_status` 预留；`busy` 不拦入队而三类独占状态拦；ingress 三通道 mailbox 为唯一唤醒；admin 图写按固定顺序 admin lock → busy 预留 → per-entity keyed locks，并在持有时限内失败。
- **证据锚点**：`7ac5775 docs/design/PipelineConcurrencyContract.md:5-17`、`7ac5775 docs/design/PipelineConcurrencyContract.md:32-39`、`7ac5775 lightrag/kg/shared_storage.py:2721-3009`、`7ac5775 lightrag/pipeline.py:1692-1840`。
- **作者声明理由**：契约详述 rename/merge 不锁远端端点会互相删边、OpenSearch 每进程缓冲导致追踪行互相覆盖等具体竞态，并记录被拒备选方案（每对象 flush、客户端限速）（`7ac5775 docs/design/PipelineConcurrencyContract.md:32-41`）。
- **推断理由**：多个独立存储没有事务，只能把互斥尽量前移到预留，并让通知通道可丢（doc_status 兜底）。
- **保证的效果**：并发上传/处理/删除/管理员编辑不会静默覆盖；超时可收敛。
- **弱化的效果**：状态与锁复杂度高、存在明示残差窗口与 409 拒绝；不跨主机。
- **证据强度**：直接。
- **反证检查**：`PipelineConcurrencyContract.md:13-15` 主动记录 slot 窗口与 fence 残差，未掩盖。

### D11 角色化 LLM（EXTRACT/KEYWORD/QUERY/VLM）

- **决策**：把抽取、关键词、查询、视觉四阶段拆成独立角色配置，各有绑定、并发与超时；未设置时回退基座配置。
- **证据锚点**：`7ac5775 lightrag/llm_roles.py:1-9`、`7ac5775 lightrag/llm_roles.py:42-70`、`7ac5775 lightrag/llm_roles.py:114-137`、`7ac5775 lightrag/operate.py:4689`、`7ac5775 lightrag/operate.py:5509-5511`。
- **作者声明理由**：README 给出角色选型建议：抽取用便宜的非思考模型、查询用更强模型、关键词用低延迟非思考模型、VLM 用多模态（`7ac5775 README.md:337-345`）。
- **推断理由**：四阶段延迟/成本/能力需求差异大，单一模型要么贵要么慢或抽取不稳。
- **保证的效果**：成本与质量解耦、可逐角色调并发/超时。
- **弱化的效果**：配置面增大、需要用户理解多模型组合。
- **证据强度**：直接。
- **反证检查**：`role_llm_configs` 默认 None 且 RoleLLMConfig 回退基座（`7ac5775 lightrag/llm_roles.py:114-137`），不影响旧配置。

### D12 答案缓存按语料版本失效，rerank 缓存键按实际是否重排

- **决策**：query-answer 缓存使用 `corpus version` 令牌（语料变更即移动）；KG 答案缓存键包含实际 `rerank_applied`、min_rerank_score、阈值与内容标题设置等输入。
- **证据锚点**：`7ac5775 lightrag/config_store.py:125-129`、`7ac5775 lightrag/operate.py:5366-5395`、`7ac5775 lightrag/operate.py:5725-5728`、`7ac5775 lightrag/operate.py:8675`。
- **作者声明理由**：`_rerank_cache_key` 注释说明不用“是否配置 reranker”（异常/空结果会回退）而传实际结果，且无 reranker 时保持旧键以保留已有缓存（`7ac5775 lightrag/operate.py:5388-5395`）；提交 f21d017e5 “corpus version answer cache invalidation”与 997d8b669 “key KG answers on the content-heading setting”体现该方向。
- **推断理由**：缓存命中必须等价于相同检索输入，否则返回陈旧/错误答案。
- **保证的效果**：避免跨语料/配置的脏缓存；无需手动清缓存。
- **弱化的效果**：键更复杂、rerank 不可复现时会漏缓存（注释自认）。
- **证据强度**：直接。
- **反证检查**：注释明示不可复现 reranker 的漏缓存残差（`7ac5775 lightrag/operate.py:5388-5392`），无相反实现。

### D13 多模态走 sidecar 中间格式与引用标记保留

- **决策**：解析产物落 sidecar（blocks/tables/equations/assets），抽取前去掉 `<cite>/<drawing>/<equation>` 标记但存储 chunk 保留标记；`i/t/e` 选项决定 VLM 分析对象。
- **证据锚点**：`7ac5775 lightrag/pipeline.py:6906`、`7ac5775 lightrag/operate.py:4797-4834`、`7ac5775 lightrag/constants.py:545-575`、`7ac5775 lightrag/multimodal_context.py:106`。
- **作者声明理由**：流水线文档称中间格式支持表格/图像多模态并保留章节/段落元数据便于溯源（`7ac5775 docs/FileProcessingPipeline.md:3-9`）；代码注释说明抽取前 strip 标记、存储保留以便引用（`7ac5775 lightrag/operate.py:4808-4811`）。
- **推断理由**：多模态引用需要稳定标记贯穿 chunk 与答案，而抽取 prompt 不应被 XML 标记干扰。
- **保证的效果**：图像/表格可被检索、引用与 VLM 描述；解析与分块解耦。
- **弱化的效果**：依赖 parser sidecar 与额外 VLM 调用；legacy 解析无 sidecar 时功能退化。
- **证据强度**：直接。
- **反证检查**：`VLM_PROCESS_ENABLE` 默认关闭（`7ac5775 lightrag/lightrag.py:1317`），未默默增加成本。

### D14 解析安全预算：子进程 + OS 级限额

- **决策**：PDF 文本抽取放到独立子进程按 CPU/内存/字符预算终止；DOCX/PPTX/SVG/结果包设压缩比、解压总量与体积预算。
- **证据锚点**：`7ac5775 docs/design/PdfExtractionBudget.md:8-79`、`7ac5775 lightrag/constants.py:233-320`、`7ac5775 lightrag/constants.py:265-279`。
- **作者声明理由**：设计文档解释进程内镜像 pypdf 预算因“预测 pypdf”不可靠且无法中止字体/非内容流工作而被弃用，只有 OS 能停止；并引用 GHSA-2wpj-ffvv-2pq8 解压炸弹实例（`7ac5775 docs/design/PdfExtractionBudget.md:34-55`、`7ac5775 lightrag/constants.py:233-246`）。
- **推断理由**：文档解析是外部不可信输入面，必须在进入 LLM 前设硬上限。
- **保证的效果**：恶意/畸形文件不会拖垮服务；失败可分类报告。
- **弱化的效果**：每个 PDF 约 0.2s 启动开销；预算可能截断合法超长文档。
- **证据强度**：直接。
- **反证检查**：文档记录被替换的第一版实现及其失败原因（`7ac5775 docs/design/PdfExtractionBudget.md:34-55`），证据链完整。

### D15 `doc_ids` 图查询采用 chunk-first funnel

- **决策**：给定 `doc_ids` 时先过滤 chunk 向量搜索得池子，再用 `chunk_kg_refs` 正排索引取子图，在子图上跑 local/global 精确余弦；无索引则拒绝而不回退全库。
- **证据锚点**：`7ac5775 docs/design/DocIdsGraphQueries.md:13-94`、`7ac5775 lightrag/query_doc_scope.py:45-49`、`7ac5775 lightrag/query_doc_scope.py:125-126`、`7ac5775 lightrag/query_doc_scope.py:455`、`7ac5775 lightrag/operate.py:6500-6556`、`7ac5775 lightrag/operate.py:5500-5505`。
- **作者声明理由**：设计文档列出 read 次数、text_chunks 整行读取成本、以及“不做什么”（描述不按文档过滤、不是访问控制）（`7ac5775 docs/design/DocIdsGraphQueries.md:70-94`）；代码在缺存储时抛 `QueryDocFilterError`。
- **推断理由**：图本身不携带文档归属行，直接用图遍历再过滤代价高且可能泄漏跨文档对象，从 chunk 正向进入最省且可控。
- **保证的效果**：按文档限定检索、候选规模有上限（2000 对象）、结果确定（同分按 id 定序）。
- **弱化的效果**：额外 KV 索引需维护；描述仍跨文档；非访问控制。
- **证据强度**：直接（设计文档 + 代码 + 提交 0161649f7/02c28b8c8）。
- **反证检查**：文档自列“不做什么”与残差，未见矛盾。

## 4. 统一维度分析

1. **文档摄取与理解**：服务端以 `PENDING→PARSING→ANALYZING→PROCESSING→PROCESSED|FAILED` 状态机驱动解析、多模态分析与抽取，`process_options` 在入队冻结（`7ac5775 lightrag/base.py:1857-1870`、`7ac5775 lightrag/pipeline.py:750-811`）。解析引擎可选 legacy/native/mineru/docling，经 `LIGHTRAG_PARSER` 规则与后缀路由（`7ac5775 lightrag/parser/routing.py:82-140`）。PDF/DOCX 等有子进程与解压预算护城河（`7ac5775 docs/design/PdfExtractionBudget.md:57-79`、`7ac5775 lightrag/constants.py:233-320`）。SDK `ainsert` 是简化路径（`7ac5775 lightrag/lightrag.py:3363-3390`）。整体偏向“服务端完整文档智能、SDK 仅文本”的双档设计。

2. **切分策略**：内置 F（固定 token 窗口，默认）/R（递归字符）/V（语义向量）/P（段落语义）+ C 自定义；`chunking_by_token_size` 声明为默认策略，P 依赖解析 sidecar 的标题/表格边界（`7ac5775 lightrag/chunker/token_size.py:1`、`7ac5775 lightrag/chunker/token_size.py:220-305`、`7ac5775 docs/ParagraphSemanticChunking.md:1-16`、`7ac5775 docs/ParagraphSemanticChunking.md:87-107`）。P 有“章节边界不重叠、表格行不重叠”等不变量与降级规则（`7ac5775 docs/ParagraphSemanticChunking.md:42-49`）。选项字符由 `ProcessOptions` 解析，单文件只允许一种分块方法（`7ac5775 lightrag/parser/routing.py:151-221`）。默认未配置时维持 legacy 行为（`7ac5775 docs/FileProcessingPipeline.md:112-118`）。

3. **实体/关系/图构建**：`extract_entities` 按角色调用抽取 LLM，gleaning 默认 1 轮、支持 JSON/文本模式与条数/token 上限（`7ac5775 lightrag/operate.py:4646-4770`、`7ac5775 lightrag/constants.py:27-48`）。合并阶段先写 `full_entities/full_relations` 锚点再改图，tracking 为准、`source_id` 截断，描述经 LLM 摘要并保留实体类型投票（`7ac5775 lightrag/operate.py:4061-4129`、`7ac5775 lightrag/operate.py:3166-3180`）。图在 `NetworkX`/`Neo4j`/`PG`/`Mongo`/`Memgraph`/`OpenSearch` 等后端间可插拔（`7ac5775 lightrag/kg/__init__.py:1-75`）。不做社区摘要（见 D1）。

4. **检索与查询模式**：`QueryParam.mode` 支持 local/global/hybrid/naive/mix/bypass（`7ac5775 lightrag/base.py:96-99`）；`_perform_kg_search` 一次批量嵌入查询、实体、关系文本并并发三分支，关键词缺失时单向回退（`7ac5775 lightrag/operate.py:6403-6578`、`7ac5775 lightrag/operate.py:6348-6358`）。chunk 统一经 rerank（超长文档按 480/32 token 窗口切分聚合）、阈值、top-k 与 token 裁剪（`7ac5775 lightrag/utils.py:8560-8710`、`7ac5775 lightrag/rerank.py:33-93`）。`doc_ids` 查询走 chunk-first 子图，缺索引拒绝（`7ac5775 lightrag/operate.py:5500-5505`）。答案缓存按实际 rerank 与否和语料版本建键（`7ac5775 lightrag/operate.py:5366-5395`）。

5. **存储与索引**：四类存储抽象 + 12+ 后端，文件后端单写者/重载协议与 DB 后端明确分级（`7ac5775 lightrag/kg/__init__.py:1-75`、`7ac5775 docs/design/FileBackedSnapshotContract.md:7-25`、`7ac5775 lightrag/kg/networkx_impl.py:62-108`）。向量空间由命名容器 + marker/adoption 把关，维度只是下界不是身份（`7ac5775 docs/design/VectorSpaceProvenance.md:31-72`）。配置存储独立、有容器身份与 anchor，baseline 缺失时原子认领（`7ac5775 lightrag/config_store.py:1-60`）。文档删除有 fail-closed 账本（`7ac5775 docs/design/PurgeRecoveryContract.md:7-42`）。成本是运维复杂度与启动检查增多。

6. **引用与溯源**：chunk 保留 `<cite>/<drawing>/<equation>` 标记，抽取前 strip 但存储保留（`7ac5775 lightrag/operate.py:4797-4834`）；`include_references` 与 `generate_reference_list_from_chunks` 生成引用列表（`7ac5775 lightrag/base.py:186`、`7ac5775 lightrag/utils.py:9283`）。查询结果附带 references 与 retrieval 诊断字段（`7ac5775 lightrag/operate.py:7219-7368`）。实体/关系 source_id 与 full_entities/full_relations 锚点构成对象级归属，删除与重建据此执行（`7ac5775 docs/design/PurgeRecoveryContract.md:84-99`）。README 2025.03 起将 citation 列为功能（`7ac5775 README.md:76`）。这些机制支撑原典回投的工程基础，但引用准确性仍取决于抽取与 chunk 生成质量。

7. **增量更新**：新增文档按 chunk 合并到既有实体/关系，gleaning 仅合入新实体/边，source_id 上限可配置（`7ac5775 lightrag/operate.py:3019-3112`、`7ac5775 lightrag/utils.py:8731-8824`）。删除文档走 journal 与重建，删除实体/合并实体在 admin 写闸门内重写邻边（`7ac5775 docs/design/PurgeRecoveryContract.md:26-42`、`7ac5775 docs/design/PipelineConcurrencyContract.md:32-39`）。但文档自认多条边界的残差：崩溃丢未刷行、admin edit 不更新 chunk_kg_refs、删除重建不重写行（`7ac5775 docs/design/PurgeRecoveryContract.md:101-107`）。`corpus version` 使查询缓存随语料失效（`7ac5775 lightrag/config_store.py:125-129`）。总体是“可增量、需谨慎、带修复工具”的定位。

8. **成本与可扩展性**：默认 `max_parallel_insert=3`、`MAX_ASYNC=4`、embedding 并发 8/批 10，抽取用独立 EXTRACT 角色压低成本（`7ac5775 lightrag/constants.py:113-114`、`7ac5775 lightrag/constants.py:827-828`、`7ac5775 lightrag/llm_roles.py:42-70`）。gl​​eaning 默认 1 轮、摘要阈值与 token 上限明确（`7ac5775 lightrag/constants.py:27-48`）。默认内存存储决定单机 RAM 上限，README 推荐 PostgreSQL（`7ac5775 README.md:413-415`）。flush 失败时仅对可重放瞬态做 15/30/60s 重试，否则快速中止整批（`7ac5775 lightrag/lightrag.py:5784-5828`、`7ac5775 docs/design/PipelineConcurrencyContract.md:41`）。WebUI/服务端与 CLI 分离，CLI 仅依赖 aiohttp（`7ac5775 README.md:316`）。

9. **多模态**：v1.5 把 VLM 做成 `VLM` 角色与 `ANALYZING` 阶段，`i/t/e` 按文件选择分析图像/表格/公式（`7ac5775 lightrag/pipeline.py:4802`、`7ac5775 lightrag/pipeline.py:6906`、`7ac5775 lightrag/constants.py:545-575`）。解析结果落 sidecar 与资源目录，多模态描述可与 chunk 上下文互相补全（`7ac5775 lightrag/multimodal_context.py:106`、`7ac5775 docs/FileProcessingPipeline.md:92-108`）。`VLM_PROCESS_ENABLE` 默认关闭（`7ac5775 lightrag/lightrag.py:1317`）。DOCX 智能标题有独立模型与全局开关（`7ac5775 README.md:257-265`）。

10. **部署与依赖**：单包 `lightrag-hku`（Python≥3.11，MIT）按 extras 分层安装 api/test/offline-storage/offline-llm 等（`7ac5775 pyproject.toml:6-64`）。`lightrag-server` 与 `lightrag-gunicorn` 入口 + 十余运维 CLI（`7ac5775 pyproject.toml:222-237`）。Gunicorn master 在 fork 前取 anchor 锁与目录 claim（`7ac5775 docs/design/ConfigurationStorageDesign.md:77-91`）。同主机多实例共享 `WORKING_DIR` 有契约约束（`7ac5775 docs/design/ServerInstanceContract.md:12-60`）。README 提醒默认绑定 0.0.0.0 且默认未开认证，需配置 `LIGHTRAG_API_KEY` 或账号+TOKEN_SECRET；`AuthHandler` 对 TOKEN_SECRET 默认值有启动拒绝（`7ac5775 README.md:108`、`7ac5775 lightrag/api/auth.py:59-70`）。依赖较重（文档解析、向量库、LLM SDK 均按 extras 拆分）。

## 5. 设计哲学

以下部分为**分析者判断**，均有锚点支撑而非 README 口号的复述。

- **把“状态与归属”当一等公民**：仓库大量代码不用于检索本身，而用于记账——`full_entities/full_relations` 锚点、`entity_chunks/relation_chunks`、`chunk_kg_refs`、`kg_write_state`/`kg_purge`、`corpus version`（`7ac5775 lightrag/operate.py:4061-4129`、`7ac5775 lightrag/utils.py:8827-8892`、`7ac5775 lightrag/constants.py:481-498`、`7ac5775 lightrag/config_store.py:125-129`）。分析者判断：它把“知识”看成可追溯、可回收的多源派生数据，而非一次性索引。
- **正确性靠显式契约而非隐式默认**：20 份 `docs/design` 契约、每份写明 rejected alternatives、accepted residues、fail-closed 触发点（`7ac5775 docs/design/PipelineConcurrencyContract.md:32-41`、`7ac5775 docs/design/PdfExtractionBudget.md:34-55`、`7ac5775 docs/design/VectorSpaceProvenance.md:7-18`）。分析者判断：项目实际治理方式是“把不可消除的分布式中间态写进文档再写进测试”，这让大规模社区贡献下仍能维持一致性语义。
- **渐进增强、向后兼容**：默认路径保持 legacy 行为（未配置解析器/分块器时回退、默认内存存储），新能力全部以可选开关/角色/后端接入（`7ac5775 docs/FileProcessingPipeline.md:112-118`、`7ac5775 lightrag/llm_roles.py:114-137`、`7ac5775 lightrag/lightrag.py:890-899`）。分析者判断：这服务于快速扩张的开源生态——用户可零配置起步，再逐项打开生产特性。
- **把安全与资源边界前移**：解析器用子进程/压缩比/体积上限，认证对默认密钥拒绝启动，向量空间 marker 防止错配（`7ac5775 lightrag/constants.py:233-320`、`7ac5775 lightrag/api/auth.py:59-70`、`7ac5775 docs/design/VectorSpaceProvenance.md:39-60`）。分析者判断：项目把不可信输入与配置漂移视为常态故障，而非异常情况。

## 6. 项目灵魂（分析者判断）

**灵魂一：把“知识图谱 + 向量检索”做成带归属账本、可增量维护、可反演重建的持久化系统。** 它不是把图当作一次性索引，而是为每个实体/关系记录“由哪些 chunk 贡献”（`7ac5775 lightrag/operate.py:3082-3122`、`7ac5775 lightrag/operate.py:3455-3496`），并把删除设计成 fail-closed 的可恢复日志流程（`7ac5775 docs/design/PurgeRecoveryContract.md:7-42`），使“加文档/删文档”与“重建”成为同一套归属账本上的操作（`7ac5775 lightrag/utils.py:8827-8892`）。一句话理由：检索框架里少见把删除一致性、归属反演和重建做到这个细度的。

**灵魂二：用“显式状态机 + 可审计契约”驯服多存储、多后端、多进程的不确定性。** 从 `pipeline_status` 预留/ingress mailbox（`7ac5775 docs/design/PipelineConcurrencyContract.md:5-17`）到配置容器身份与向量空间 provenance（`7ac5775 lightrag/config_store.py:1-60`、`7ac5775 docs/design/VectorSpaceProvenance.md:7-18`），再到服务器实例契约（`7ac5775 docs/design/ServerInstanceContract.md:12-60`），项目把每个可能出错的中间态显式化、命名化、测试化。一句话理由：它真正独特的地方不是算法创新，而是把检索系统的运维与一致性工程化到了契约级别。

## 7. 补充分析

### 7.1 定位与适用边界

LightRAG 是面向“需要跨文档综合又要求可增量维护”的 KG-RAG 框架与自托管服务。适合：中小到大规模文档集的实体/关系抽取、图谱+向量混合问答、需要引用溯源与文档级删除、希望用 PostgreSQL 等现有数据库而不引入专用图库的团队（`7ac5775 README.md:292-302`、`7ac5775 README.md:415`）。不擅长/不承诺：依赖社区摘要的宏观主题归纳（D1）、无需图结构的纯向量 RAG（`naive` 可退化但成本更高）、同 workspace 多活高可用（`7ac5775 docs/design/ServerInstanceContract.md:66-70`）、将默认内存存储直接用于生产（`7ac5775 README.md:413`）、文档过滤不是访问控制（`7ac5775 docs/design/DocIdsGraphQueries.md:86-94`）。

### 7.2 版本与维护节奏

首提交 2024-10-07（2127 行、18 文件），2024-12 引入 API、2025-01 引入 `kg/` 目录与 Postgres、2025-07 引入 workspace/rerank、2025-08 引入 chunk tracking、2026-05 拆分单体 `lightrag.py` 为 mixin 并引入段落语义分块与 parser 子包、2026-07 引入 pipeline ingress、2026-09 引入配置存储/身份锚定/vector space 门禁、2026-12 引入 `chunk_kg_refs` 与 `doc_ids` 图查询（对应 `7ac5775 pyproject.toml:222-237`、`7ac5775 lightrag/lightrag.py:876-878`）。版本标签从 v1.4.8.2（2025-09-16）密集演进到 v1.5.9rc2（2026-12-09），期间 v1.5.0 于 2026-06-03 发布。提交以小型修复与 PR 合并为主（HEAD 即 PR #5323 合并，近期多为 fix/test/docs 主题）；重大架构改动配有设计文档提交（如 config storage、purge contract、vector provenance）。分析者判断：这是一个高吞吐、强契约、以社区 PR 为主要增量来源的活跃开源项目。

### 7.3 关键取舍矩阵

| 取舍轴 | 选择 | 收益 | 代价/放弃 | 锚点 |
|---|---|---|---|---|
| 查询全局性 vs 索引成本 | 双层关键词替代社区摘要 | 增量索引、少 LLM 调用 | 弱化社区级/多跳全局归纳 | `7ac5775 README.md:297-298` |
| 一致性 vs 可用性 | 无跨存储事务、文档化残差 | 路径简单、可恢复 | 崩溃窗口与人工修复 | `7ac5775 docs/design/PurgeRecoveryContract.md:101-107` |
| 安全 vs 兼容 | 解析预算、fail-closed、marker | 恶意输入与错配被拦 | 启动更重、旧行为受限 | `7ac5775 docs/design/PdfExtractionBudget.md:34-79` |
| 通用性 vs 复杂度 | 12+ 后端、4 解析引擎、5 分块 | 适配广、生态大 | 运维/测试面巨大 | `7ac5775 lightrag/kg/__init__.py:1-75` |
| 开箱即用 vs 生产 | 默认内存文件存储 | 零依赖体验 | 容量/并发受限 | `7ac5775 README.md:413` |
| 自动恢复 vs 显式操作 | FAILED 不自动重试，需手动/strict scan | 避免毒文档循环 | 需人工或 API 重试 | `7ac5775 docs/design/PipelineConcurrencyContract.md:19` |
| 成本 vs 质量 | 四角色 LLM 拆分 | 逐阶段调优 | 配置组合增多 | `7ac5775 README.md:337-345` |

### 7.4 已知局限（带锚点）

- 默认四类存储均为内存数据库加文件持久化，容量受 RAM 限制，不适合生产（`7ac5775 README.md:413`）。
- OpenSearch 作为统一后端已弃用，计划在 LightRAG 2.0 移除（`7ac5775 README.md:415`）。
- 文档过滤查询不做描述级过滤、也不是访问控制；text_chunks 需整行读取导致成本随关系候选与 source_id 长度放大（`7ac5775 docs/design/DocIdsGraphQueries.md:77-94`）。
- Purge 的若干接受残差：`kg_write_state` 不可回填、admin edit 不更新 `chunk_kg_refs`、删除重建不重写行、崩溃可丢未刷行（`7ac5775 docs/design/PurgeRecoveryContract.md:101-107`）。
- 多主机共享存储、同 workspace 多实例不支持；部分后端的 workspace 冲突无法检测（`7ac5775 docs/design/ServerInstanceContract.md:66-88`）。
- JSON 配置存储每 flush 重写全快照，仅适合小规模；不支持多主机并发（`7ac5775 docs/design/ConfigurationStorageDesign.md:60-73`）。
- rerank 不可复现时缓存键会漏缓存，且 rerank 增加 1-2 秒延迟（`7ac5775 lightrag/operate.py:5388-5392`、`7ac5775 README.md:369`）。
- 测试套件约 13000 个离线用例、全量串行约 5 分钟（AGENTS.md 明言“still too slow for the edit loop”、依赖 `-n auto`/分片），维护成本高（`7ac5775 docs/design/BackendTestingGuide.md:9-11`）。
- 解析器 smart heading 等高级能力依赖额外模型并默认关闭，开启前需校验模型存在（`7ac5775 README.md:257-265`、`7ac5775 lightrag/constants.py:336`）。

### 7.5 可借鉴 / 不可照搬

**可借鉴**：
- “失败即拒绝、缺证据不拒绝”的 provenance 设计（marker 仅记录正面证据，adoption 才能结束沉默）（`7ac5775 docs/design/VectorSpaceProvenance.md:88-111`）。
- 用归属账本（tracking + 锚点 + 正排索引 + recovery journal）支撑增量删除与重建（`7ac5775 docs/design/PurgeRecoveryContract.md:7-42`、`7ac5775 docs/design/PurgeRecoveryContract.md:84-99`）。
- 把“可接受的中间态”写进契约并点名 rejected alternatives 的工程治理（`7ac5775 docs/design/PipelineConcurrencyContract.md:13-15`、`7ac5775 docs/design/PipelineConcurrencyContract.md:32-41`）。
- 解析安全预算用子进程而非进程内镜像（`7ac5775 docs/design/PdfExtractionBudget.md:34-55`）。
- 角色化 LLM 按阶段拆成本/质量/延迟（`7ac5775 lightrag/llm_roles.py:42-70`）。
- 文档冻结处理选项到 full_docs，保证重试可复现（`7ac5775 lightrag/pipeline.py:750-811`）。

**不可照搬**：
- 默认内存文件存储只适合小规模，直接用于生产会受 RAM 与并发限制（`7ac5775 README.md:413`）。
- 12+ 后端 × 多解析器 × 多分块策略的矩阵带来巨大的测试与契约维护面（约 13000 离线用例），小团队照搬会压垮维护（`7ac5775 docs/design/BackendTestingGuide.md:9-11`）。
- 无社区摘要的设计对需要跨文档主题归纳的场景并非最优，需按问题选择（`7ac5775 README.md:297-298`）。
- 服务端默认绑定 0.0.0.0 且认证默认关闭，直接暴露有风险，必须配置 API key/账号（`7ac5775 README.md:108`）。

## 8. 证据索引

- 核心文件：`lightrag/lightrag.py`、`lightrag/operate.py`、`lightrag/pipeline.py`、`lightrag/utils.py`、`lightrag/base.py`、`lightrag/constants.py`、`lightrag/types.py`、`lightrag/prompt.py`、`lightrag/llm_roles.py`、`lightrag/config_store.py`、`lightrag/query_doc_scope.py`、`lightrag/rerank.py`、`lightrag/chunker/registry.py`、`lightrag/chunker/token_size.py`、`lightrag/parser/registry.py`、`lightrag/parser/routing.py`、`lightrag/kg/networkx_impl.py`、`lightrag/kg/nano_vector_db_impl.py`、`lightrag/kg/neo4j_impl.py`、`lightrag/kg/postgres_impl.py`、`lightrag/kg/shared_storage.py`、`lightrag/kg/__init__.py`、`lightrag/multimodal_context.py`、`lightrag/api/lightrag_server.py`、`lightrag/api/auth.py`、`lightrag/api/config.py`、`lightrag/api/routers/query_routes.py`、`lightrag/api/routers/document_routes.py`、`lightrag/api/routers/graph_routes.py`、`pyproject.toml`、`README.md`。
- 设计文档：`docs/design/PipelineConcurrencyContract.md`、`docs/design/PurgeRecoveryContract.md`、`docs/design/VectorSpaceProvenance.md`、`docs/design/ServerInstanceContract.md`、`docs/design/DocIdsGraphQueries.md`、`docs/design/PdfExtractionBudget.md`、`docs/design/BackendTestingGuide.md`、`docs/design/ConfigurationStorageDesign.md`、`docs/design/ConfigurationStorageContract.md`、`docs/design/FileBackedSnapshotContract.md`、`docs/design/NetworkXSingleWriterContract.md`、`docs/FileProcessingPipeline.md`、`docs/ParagraphSemanticChunking.md`。
- 提交（非锚点，供回溯）：25df09a8a（2024-10-07 首提交）、9951f8584（2024-12-24 API）、e966a1441（2024-11-01 Neo4j）、56e9c9f4d（2025-01-27 kg 目录）、033098c1b（2025-07-07 workspace）、75dd4f349（2025-07-07 rerank）、4a19d0de2（2025-08-14 chunk tracking）、f4ab30892（2026-05-04 mixin 拆分）、abdd5af62（2026-09-22 配置基线）、bc57201cb（2026-09-16 vector_space）、02c28b8c8（2026-12-15 chunk_kg_refs）、0161649f7（2026-12-16 doc_ids KG 查询）、7ac5775d5（HEAD，PR #5323 合并）。
- 外部文献：LightRAG 论文 arXiv:2410.05779（仓库 README 第 23 行链接，引用格式见 `7ac5775 README.md:715-726`）。

## 9. 自检记录

- 校验命令：`python E:\File\self\github\ardea\docs\research\repos\verify_anchors.py --repos-dir E:\File\self\github\ardea\repos E:\File\self\github\ardea\docs\research\repos\lightrag.md`
- 校验结果：anchors=194 ok=194 fail=0（TOTAL: ok=194 fail=0）；正文 354 行。
- 语义自查：所有锚点均使用快照短 hash `7ac5775`；每条锚点指向该句最小支撑行/区间；判断句已标“分析者判断”；历史提交以纯文本列出，不混入锚点。
- 覆盖缺口见第 0 节。
