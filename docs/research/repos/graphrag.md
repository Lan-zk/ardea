# GraphRAG（microsoft/graphrag）深度分析

## 0. 分析基准与覆盖范围

| 项目 | 值 |
|---|---|
| 仓库 URL | https://github.com/microsoft/graphrag.git |
| 分支 | main |
| HEAD commit | `9f837908c0cac04e3673f52db5f64800ac1cadb9`（短 hash `9f83790`） |
| HEAD 提交时间 | 2026-12-14T11:07:11-06:00（"Fix accessibility bug (#2666)"） |
| 提交总数 / 首个提交 | 504 / `81b81cf` 2024-07-01 "Initial Release" |
| 克隆方式 | `git clone --filter=blob:none`（完整提交历史，工作区 = HEAD，非浅克隆） |
| 分析日期 | 2026-12-17 |

**读取范围（按数据流主链路，工作区 = HEAD）：**

- 入口：`packages/graphrag/graphrag/cli/main.py`、`cli/`、`api/index.py`、`api/query.py`、`api/prompt_tune.py`。
- 管道：`index/workflows/factory.py`、`index/run/run_pipeline.py`、`index/typing/{pipeline,workflow,context,state}.py`、`index/workflows/`（load_input_documents、create_base_text_units、extract_graph、extract_graph_nlp、extract_covariates、create_communities、create_final_text_units、create_community_reports、create_community_reports_text、generate_text_embeddings、prune_graph、finalize_graph、create_final_documents、load_update_documents）、`index/operations/`（extract_graph/graph_extractor、cluster_graph、summarize_communities 全部、prune_graph、build_noun_graph 接口）、`index/update/{incremental_index,entities,communities}.py`。
- 图算法：`graphs/hierarchical_leiden.py`。
- 查询：`query/factory.py`、`query/structured_search/{local,global,drift,basic}_search/search.py`、`drift_search/{primer,drift_context}.py`、`query/context_builder/{builders,local_context,community_context,source_context,entity_extraction,rate_relevancy,dynamic_community_selection}.py`、`query/structured_search/local_search/mixed_context.py`、`query/indexer_adapters.py`。
- 配置/提示词：`config/defaults.py`、`config/models/graph_rag_config.py`、`config/embeddings.py`、`config/load_config.py`、`prompts/index/*`、`prompts/query/*`、`prompt_tune/defaults.py`、`data_model/schemas.py`。
- 子包：`graphrag-llm`（config/model_config、completion_factory、middleware/with_middleware_pipeline）、`graphrag-storage`（storage_factory、tables/table_provider、table_provider_factory、file_storage）、`graphrag-vectors`（vector_store、lancedb、vector_store_factory、index_schema）、`graphrag-cache`（json_cache）、`graphrag-input`（text、markitdown）、`graphrag-chunking`（chunker/token_chunker、chunking_config）、根 `pyproject.toml`、`packages/graphrag/pyproject.toml`。
- 文档：`README.md`、`docs/index/{architecture,default_dataflow,methods,outputs,inputs,byog}.md`、`docs/query/{overview,global_search,local_search,drift_search}.md`、`breaking-changes.md`、`CHANGELOG.md`、`unified-search-app/README.md`、`LICENSE`。
- 历史：`git log`（全量列表与 `--grep`）、`git show`/`--stat` 重点提交（`4c8ef97` V3/main #2190、`8a6d4e6` DRIFT #1285、`d9a005c` 包重组 #1214、`7235c6f` 增量索引 #1318、`e534223` 动态社区选择 #1396、`d31750f` NLP 抽取 #1652、`7bdeaee` LLM Provider #1724、`2b70e4a` Tokenizer/LiteLLM #2051、`150c697` 新缓存 #2570、`ad2c4f3` Copilot via LiteLLM #2634）、tag 列表。

**抽样方式：** 沿“CLI/API → pipeline 注册 → 各 workflow → 查询引擎”主链路读源码，其余按 provider/配置抽样；文档用于交叉验证作者声明。未逐文件读 `tests/`（仅确认目录结构：fixtures/integration/notebook/smoke/unit/verbs）、`unified-search-app/app`、`prompt_tune/generator|prompt|template` 全部实现、`graphrag-llm` 的 metrics/rate_limit/retry 细节、Azure Blob/CosmosDB 适配器实现、`graphrag-chunking/sentence_chunker.py`、`build_noun_graph` 全部 NLP 抽取器、`docs/examples_notebooks` 内容（只确认命名）。基于抽样的整体判断已在正文标注推断成分。

## 1. 一页速览

- **一句话本质**：把非结构化语料经 LLM 抽成实体—关系图与层次社区，再对“社区报告 / 实体描述 / 文本块”建立可查询索引，用四种查询模式（local/global/DRIFT/basic）服务“局部事实问答”到“全局主题综述”。
- **定位**：微软研究院的方法论参考实现。README 明言是研究项目且"largely in maintenance mode"，只做 bug 修复与 CVE 依赖更新，不再接受新特性 PR `9f83790 README.md:4`；代码是“demonstration and is not an officially supported Microsoft offering” `9f83790 README.md:37`。
- **技术栈**：纯 Python（`requires-python >=3.11,<3.14`）`9f83790 packages/graphrag/pyproject.toml:26`；CLI 用 Typer `9f83790 packages/graphrag/graphrag/cli/main.py:24-27`；数据面 pandas/PyArrow Parquet `9f83790 packages/graphrag/pyproject.toml:58-59`；LLM 经 LiteLLM `9f83790 packages/graphrag-llm/graphrag_llm/config/model_config.py:25-28`；默认向量库 LanceDB `9f83790 packages/graphrag/graphrag/config/defaults.py:337-338`；社区检测用 graspologic-native `9f83790 packages/graphrag/pyproject.toml:46-49`；MIT 许可 `9f83790 LICENSE:1-3`。
- **部署形态**：本地 CLI（`init/index/update/prompt-tune/query`）或 Python API；文件系统 Parquet 为默认存储，可切 Azure Blob/CosmosDB 与 Azure AI Search/LanceDB/CosmosDB 向量库；另有 `unified-search-app` 演示应用（非发布、无支持）`9f83790 unified-search-app/README.md:4`。
- **版本节奏**：2024-07-01 首提交，2024-12-11 v1.0.0，2025-02-25 v2.0.0，2026-01-27 v3.0.0（大重构），至 2026-10-08 v3.3.0；2026-11/12 主要是依赖升级与 Copilot via LiteLLM 接入，进入维护期。
- **默认参数快照**：模型 `gpt-4.1` + `text-embedding-3-large` `9f83790 packages/graphrag/graphrag/config/defaults.py:33`、`9f83790 packages/graphrag/graphrag/config/defaults.py:36`；chunk 1200 tokens/overlap 100 `9f83790 packages/graphrag/graphrag/config/defaults.py:60-64`；实体类型 organization/person/geo/event `9f83790 packages/graphrag/graphrag/config/defaults.py:42`；社区 `max_cluster_size=10`、`use_lcc=True`、固定种子 `0xDEADBEEF` `9f83790 packages/graphrag/graphrag/config/defaults.py:71-73`。

## 2. 架构设计

### 2.1 数据流总览（摄取 → 解析/切分 → 抽取/嵌入 → 存储/索引 → 检索 → 生成）

1. **摄取**：`graphrag index` 默认 `--method standard` 启动注册好的管线：`load_input_documents` + 9 个标准 workflow `9f83790 packages/graphrag/graphrag/index/workflows/factory.py:52-62`、`9f83790 packages/graphrag/graphrag/index/workflows/factory.py:84-86`。`load_input_documents` 通过 `create_input_reader(config.input, input_storage)` 流式读取文件 `9f83790 packages/graphrag/graphrag/index/workflows/load_input_documents.py:25`、`9f83790 packages/graphrag/graphrag/index/workflows/load_input_documents.py:43-52`；输入类型有 text/csv/json/jsonl/markitdown/parquet，由 `InputReaderFactory` 懒注册 `9f83790 packages/graphrag-input/graphrag_input/input_reader_factory.py:44`。
2. **切分**：`create_base_text_units` 以流式读写把 documents 变成 text_units `9f83790 packages/graphrag/graphrag/index/workflows/create_base_text_units.py:65-68`；默认 `TokenChunker`（token 窗口，按 `size-overlap` 步进）`9f83790 packages/graphrag/graphrag/index/workflows/create_base_text_units.py:127-160`、`9f83790 packages/graphrag-chunking/graphrag_chunking/token_chunker.py:45-69`、`9f83790 packages/graphrag/graphrag/config/defaults.py:60-64`；text_unit 的 `id` 是文本内容的 sha512 `9f83790 packages/graphrag/graphrag/index/workflows/create_base_text_units.py:110`。
3. **抽取**：`extract_graph` 用两个独立缓存的 LLM 实例（抽取模型 + 描述摘要模型）`9f83790 packages/graphrag/graphrag/index/workflows/extract_graph.py:41-59`；逐 text unit 用分隔符协议抽取 `entity`/`relationship` 元组 `9f83790 packages/graphrag/graphrag/index/operations/extract_graph/graph_extractor.py:31-33`、`9f83790 packages/graphrag/graphrag/index/operations/extract_graph/graph_extractor.py:146-163`，带 gleaning 续抽循环 `9f83790 packages/graphrag/graphrag/index/operations/extract_graph/graph_extractor.py:101-115`；随后按 title / (source,target) 合并并让 LLM 把多条描述合成一条 `9f83790 packages/graphrag/graphrag/index/workflows/extract_graph.py:61-78`、`9f83790 docs/index/default_dataflow.md:112`；丢弃指向不存在实体的“幻觉关系” `9f83790 packages/graphrag/graphrag/index/operations/extract_graph/utils.py:13-53`。可选 `extract_covariates`（默认关闭）`9f83790 packages/graphrag/graphrag/index/workflows/extract_covariates.py:39`。`finalize_graph` 写最终 entities/relationships 表并计算 degree `9f83790 packages/graphrag/graphrag/index/workflows/finalize_graph.py:62`、`9f83790 packages/graphrag/graphrag/index/workflows/finalize_graph.py:87`。
4. **图/社区**：`create_communities` 调 `cluster_graph` → `hierarchical_leiden` 得到多层社区与父子关系 `9f83790 packages/graphrag/graphrag/index/workflows/create_communities.py:55-192`、`9f83790 packages/graphrag/graphrag/index/operations/cluster_graph.py:51-99`、`9f83790 packages/graphrag/graphrag/graphs/hierarchical_leiden.py:11-25`；`create_community_reports` 组装节点/边/claim 上下文并逐社区生成结构化报告，超长时用子社区已有报告替换局部上下文 `9f83790 packages/graphrag/graphrag/index/workflows/create_community_reports.py:92-140`、`9f83790 packages/graphrag/graphrag/index/operations/summarize_communities/build_mixed_context.py:15-74`；`create_final_text_units` 回填各 text unit 的 entity/relationship/covariate id `9f83790 packages/graphrag/graphrag/index/workflows/create_final_text_units.py:75-114`。
5. **嵌入**：`generate_text_embeddings` 只对 3 个字段做嵌入并直接写入向量库 `9f83790 packages/graphrag/graphrag/index/workflows/generate_text_embeddings.py:52-69`、`9f83790 packages/graphrag/graphrag/index/workflows/generate_text_embeddings.py:101-140`、`9f83790 packages/graphrag/graphrag/config/embeddings.py:6-8`。
6. **检索与生成**：`graphrag query -m {local,global,drift,basic}` 在 CLI 分发 `9f83790 packages/graphrag/graphrag/cli/main.py:439-481`；API 层 `api/query.py` 把 parquet 读成 DataFrame，构造对应引擎并 `stream_search` `9f83790 packages/graphrag/graphrag/api/query.py:127-187`。各模式的上下文由 `context_builder/` 组装，最终由系统提示词要求带 `[Data: ...]` 引用作答 `9f83790 packages/graphrag/graphrag/prompts/query/local_search_system_prompt.py:22-30`。

### 2.2 核心模块、边界与接口（附主要入口与关键类/函数）

| 模块 | 职责 | 入口/关键符号（锚点） |
|---|---|---|
| `cli/` | Typer 命令 `init/index/update/prompt-tune/query` | `9f83790 packages/graphrag/graphrag/cli/main.py:138-193`、`9f83790 packages/graphrag/graphrag/cli/main.py:364-481` |
| `api/` | 稳定边界（semver 覆盖，见 breaking-changes），标注 “under development” | `build_index` `9f83790 packages/graphrag/graphrag/api/index.py:29-95`；`global_search_streaming` 等 `9f83790 packages/graphrag/graphrag/api/query.py:127-187`；`generate_indexing_prompts` `9f83790 packages/graphrag/graphrag/api/prompt_tune.py:52` |
| `index/` | 管线框架 + workflow + 算法操作 + 增量更新 | `PipelineFactory.register/create_pipeline` `9f83790 packages/graphrag/graphrag/index/workflows/factory.py:23-48`；`Pipeline.remove` `9f83790 packages/graphrag/graphrag/index/typing/pipeline.py:25-26`；`WorkflowFunctionOutput(stop)` `9f83790 packages/graphrag/graphrag/index/typing/workflow.py:14-22`；`run_pipeline` `9f83790 packages/graphrag/graphrag/index/run/run_pipeline.py:30` |
| `query/` | 四类搜索引擎 + 四类上下文构建器 + 索引适配器 | `get_local/global/drift/basic_search_engine` `9f83790 packages/graphrag/graphrag/query/factory.py:37`、`9f83790 packages/graphrag/graphrag/query/factory.py:103`、`9f83790 packages/graphrag/graphrag/query/factory.py:183`、`9f83790 packages/graphrag/graphrag/query/factory.py:230`；`ContextBuilderResult` `9f83790 packages/graphrag/graphrag/query/context_builder/builders.py:17-24` |
| `config/` | Pydantic 配置模型与默认值；默认值集中在 `defaults.py` | `GraphRagConfig` `9f83790 packages/graphrag/graphrag/config/models/graph_rag_config.py:40`；`workflows` 覆盖 `9f83790 packages/graphrag/graphrag/config/models/graph_rag_config.py:171-175` |
| `graphs/` | 层次 Leiden、稳定 LCC、模块度等图算法 | `hierarchical_leiden` `9f83790 packages/graphrag/graphrag/graphs/hierarchical_leiden.py:11-25` |
| `prompts/` | 抽取/报告/查询全部提示词模板 | `GRAPH_EXTRACTION_PROMPT` `9f83790 packages/graphrag/graphrag/prompts/index/extract_graph.py:6`；`COMMUNITY_REPORT_PROMPT` `9f83790 packages/graphrag/graphrag/prompts/index/community_report.py:5` |
| `prompt_tune/` | 用样本自动生成领域/角色/实体类型/抽取/摘要提示词 | `generate_indexing_prompts` 返回 3 段提示词 `9f83790 packages/graphrag/graphrag/api/prompt_tune.py:52`；默认抽样参数 `9f83790 packages/graphrag/graphrag/prompt_tune/defaults.py:14-20` |
| 子包 ×7 | 输入/切分/LLM/存储/向量/缓存/公共工厂 | 依赖声明 `9f83790 packages/graphrag/pyproject.toml:39-45` |

**依赖方向（事实）**：`graphrag` 主包以同版本约束依赖 7 个子包，子包之间基本无反向依赖主包；`graphrag-common` 提供 `Factory`/`load_config`/`Hasher` 基座。**分析者判断**：拆分目的是让 LLM/存储/向量等基础设施可被其他项目复用，并允许多后端实现共存；这从 `architecture.md` 的工厂注册模式和 v3 "slim down the core library" 声明可互证 `9f83790 docs/index/architecture.md:39`、`9f83790 breaking-changes.md:17`。

**管线执行边界**：`build_index` 只负责建管线并消费 `run_pipeline` 的异步生成器 `9f83790 packages/graphrag/graphrag/api/index.py:74-86`；`run_pipeline` 负责建 storage/table provider/cache、恢复 `context.json` 状态、备份旧输出、逐 workflow 计时并写 `stats.json`/`context.json` `9f83790 packages/graphrag/graphrag/index/run/run_pipeline.py:117-156`；任何 workflow 抛异常都会以 `PipelineRunResult(error=...)` 终止整个管线 `9f83790 packages/graphrag/graphrag/index/run/run_pipeline.py:156`。

### 2.3 核心数据模型与 Schema

- 七类知识对象：Document、TextUnit、Entity、Relationship、Covariate（claim）、Community、Community Report `9f83790 docs/index/default_dataflow.md:11-12`（对应 `9f83790 docs/index/default_dataflow.md:56`、`9f83790 docs/index/default_dataflow.md:74`）。
- 最终表的列常量定义在 `schemas.py`：entities `[id, human_readable_id, title, type, description, text_unit_ids, frequency, degree]` `9f83790 packages/graphrag/graphrag/data_model/schemas.py:70-79`；relationships 加 `weight/combined_degree` `9f83790 packages/graphrag/graphrag/data_model/schemas.py:81-90`；communities 含 `level/parent/children/title/entity_ids/relationship_ids/text_unit_ids/period/size` `9f83790 packages/graphrag/graphrag/data_model/schemas.py:92-105`；community_reports 含 `title/summary/full_content/rank/rating_explanation/findings/full_content_json/period/size` `9f83790 packages/graphrag/graphrag/data_model/schemas.py:107-123`；text_units 含 `text/n_tokens/document_id/entity_ids/relationship_ids/covariate_ids` `9f83790 packages/graphrag/graphrag/data_model/schemas.py:140-149`；documents `9f83790 packages/graphrag/graphrag/data_model/schemas.py:151-159`。
- ID 约定：每表 `id`（UUID）与 `human_readable_id`（短整数，供引用）并存 `9f83790 docs/index/outputs.md:11`、`9f83790 docs/index/outputs.md:18`；text_unit id 为文本哈希 `9f83790 packages/graphrag/graphrag/index/workflows/create_base_text_units.py:110`；实体合并后的 `frequency` 重算为文本块数 `9f83790 packages/graphrag/graphrag/index/update/entities.py:66`。
- 层次关系：community 通过 `parent/children` 构成严格层级树 `9f83790 docs/index/outputs.md:14`；`level` 由 Leiden 层级决定 `9f83790 packages/graphrag/graphrag/index/workflows/create_communities.py:160-161`；`period` 记录 ingest 日期用于增量合并 `9f83790 docs/index/outputs.md:26`、`9f83790 packages/graphrag/graphrag/index/workflows/create_communities.py:181-182`。

### 2.4 存储 / 索引后端

- **Storage**：`StorageFactory` 懒注册 File/Memory/AzureBlob/AzureCosmos，默认 `StorageType.File` `9f83790 packages/graphrag-storage/graphrag_storage/storage_factory.py:56-73`、`9f83790 packages/graphrag/graphrag/config/defaults.py:216`。FileStorage 以 `base_dir` 为根并提供 `child()` 命名空间 `9f83790 packages/graphrag-storage/graphrag_storage/file_storage.py:131-132`。
- **表（输出）**：默认 Parquet，经 `TableProvider` 读取 DataFrame 或 `open(table_name, transformer, truncate)` 逐行流式读写 `9f83790 packages/graphrag/graphrag/config/models/graph_rag_config.py:142-145`、`9f83790 packages/graphrag-storage/graphrag_storage/tables/table_provider.py:80-102`；`child(name)` 专为增量管线的 delta/previous 命名空间隔离 `9f83790 packages/graphrag-storage/graphrag_storage/tables/table_provider.py:104-107`；`TableProviderFactory` 懒注册 Parquet/CSV/CosmosDB `9f83790 packages/graphrag-storage/graphrag_storage/tables/table_provider_factory.py:61-80`。
- **向量库**：默认 LanceDB，URI `output/lancedb` `9f83790 packages/graphrag/graphrag/config/defaults.py:337-338`；`IndexSchema` 定义 `index_name/id_field/vector_field/vector_size`（默认 3072）与字段表 `9f83790 packages/graphrag-vectors/graphrag_vectors/index_schema.py:10`、`9f83790 packages/graphrag-vectors/graphrag_vectors/index_schema.py:20-42`；`_validate_vector_store` 为 3 个默认 embedding 自动补 schema `9f83790 packages/graphrag/graphrag/config/models/graph_rag_config.py:253-267`；LanceDB 实现用 dummy 行建表并支持 `IvfFlat` 索引 `9f83790 packages/graphrag-vectors/graphrag_vectors/lancedb.py:11`、`9f83790 packages/graphrag-vectors/graphrag_vectors/lancedb.py:42-70`；工厂懒注册 LanceDB/AzureAISearch/CosmosDB 并把 config+schema 合并为 init_args `9f83790 packages/graphrag-vectors/graphrag_vectors/vector_store_factory.py:76-98`。
- **缓存**：默认 `JsonCache` 落在 `cache/`，本质是 `Storage` 上的 JSON 文件，损坏即删 key `9f83790 packages/graphrag/graphrag/config/defaults.py:255`、`9f83790 packages/graphrag-cache/graphrag_cache/json_cache.py:33-55`。缓存 key 带版本号 `_CACHE_VERSION=4`，fnllm→litellm→graphrag-llm 各升一次并以此隔离旧缓存 `9f83790 packages/graphrag/graphrag/cache/cache_key_creator.py:10-23`、`9f83790 packages/graphrag/graphrag/cache/cache_key_creator.py:44`。

### 2.5 扩展点、插件机制与部署形态

- 工厂注册是主扩展机制：LLM、input reader、cache、logger、storage、vector store、pipeline/workflows 都可按任意字符串名注册并覆盖内置实现 `9f83790 docs/index/architecture.md:39`、`9f83790 docs/index/architecture.md:53`。
- LLM：`ModelConfig` 默认 `type=litellm`、`model_provider` 必填、`extra="allow"` 支持自定义 provider，`auth_method` 支持 api_key / azure_managed_identity / provider `9f83790 packages/graphrag-llm/graphrag_llm/config/model_config.py:19-36`、`9f83790 packages/graphrag-llm/graphrag_llm/config/model_config.py:58-61`；`create_completion` 拼 `provider/model` 作为 model_id，注入 tokenizer、可选 rate limiter/retry/metrics 中间件 `9f83790 packages/graphrag-llm/graphrag_llm/completion/completion_factory.py:82`、`9f83790 packages/graphrag-llm/graphrag_llm/completion/completion_factory.py:111-134`；中间件顺序为 request_count → cache → retries → rate_limiting → metrics → errors_for_testing，作者注释说明“retry 放在限流之前，重试会重新排队” `9f83790 packages/graphrag-llm/graphrag_llm/middleware/with_middleware_pipeline.py:51-60`。
- 管线/工作流：`config.workflows` 可列出任意已注册 workflow 名覆盖内置管线 `9f83790 packages/graphrag/graphrag/config/models/graph_rag_config.py:171-175`；BYOG 文档演示只跑 `[create_communities, create_community_reports]` 复用外部已有图 `9f83790 docs/index/byog.md:30`；`PipelineFactory.register` 也允许注册自定义 workflow 与整条 pipeline `9f83790 packages/graphrag/graphrag/index/workflows/factory.py:23-37`。
- 部署形态：本地 CLI/库（默认文件存储）；云上通过输出存储（Blob/CosmosDB）、向量库（Azure AI Search/CosmosDB）、CosmosTableProvider 命名空间隔离 `9f83790 packages/graphrag-storage/graphrag_storage/tables/table_provider_factory.py:88-90`；`unified-search-app` 提供多索引检索演示，声明不受支持 `9f83790 unified-search-app/README.md:4`。

## 3. 决策记录（D1..D15）

### D1. 从单体拆成 8 包 monorepo，用工厂注册串联可替换后端
- **决策**：把核心库拆为 `graphrag` 主包 + `graphrag-{cache,chunking,common,input,llm,storage,vectors}`，各能力以独立包发布并统一工厂注册。
- **证据**：`9f83790 packages/graphrag/pyproject.toml:39-45`、`9f83790 docs/index/architecture.md:39`、`9f83790 docs/index/architecture.md:53`、`9f83790 packages/graphrag-storage/graphrag_storage/storage_factory.py:56-73`、`9f83790 packages/graphrag-vectors/graphrag_vectors/vector_store_factory.py:76-89`；提交 `d9a005c`（2024-10-10 "Reorganize python package structure (#1214)"）与 `4c8ef97`（V3/main #2190 中 "Restructure project as monorepo (#2111)"、"Unified factory (#2105)"）。
- **作者声明的理由**：v3 声明目标是“slim down the core library to minimize long-term maintenance of features ... largely unused or should have been out of scope” `9f83790 breaking-changes.md:17`；architecture.md 声明工厂模式用于“deep customization to support your own implementations” `9f83790 docs/index/architecture.md:39`。
- **从代码与历史推断的理由**：多后端（Blob/CosmosDB/LanceDB/Azure AI Search）与多模型供应商的适配逻辑从索引算法中解耦，避免核心包依赖 Azure SDK；LiteLLM/fnllm 在 `graphrag-llm` 内替换时不必改主包管线（缓存版本注释佐证）`9f83790 packages/graphrag/graphrag/cache/cache_key_creator.py:14-19`。
- **主要保证的效果**：可替换基础设施、可独立测试子包、向其他项目复用 LLM/storage 组件。
- **相对弱化或放弃的效果**：跨包联动改动成本高（缓存 key 版本需人工 bump）、用户需理解多包版本对齐（全部 `==3.3.0`）。
- **证据强度**：直接证据。
- **反证检查**：拆包后仍存在主包依赖 `networkx`、`graspologic-native` 等算法依赖 `9f83790 packages/graphrag/pyproject.toml:49`、`9f83790 packages/graphrag/pyproject.toml:51`，说明“核心瘦身”只拆基础设施而非算法；未发现反对拆包的直接证据。

### D2. LLM 图抽取采用“分隔符元组协议 + gleaning 续抽 + 二次摘要”
- **决策**：每个 text unit 一次抽取实体与关系（`<|>`/`##`/`<|COMPLETE|>` 分隔的自定义文本协议），用 LOOP 提示最多续抽 `max_gleaning=1` 次，再对同名实体/同端点关系做 LLM 摘要合并。
- **证据**：`9f83790 packages/graphrag/graphrag/index/operations/extract_graph/graph_extractor.py:31-33`、`9f83790 packages/graphrag/graphrag/index/operations/extract_graph/graph_extractor.py:101-115`、`9f83790 packages/graphrag/graphrag/index/workflows/extract_graph.py:41-59`、`9f83790 packages/graphrag/graphrag/config/defaults.py:150-152`、`9f83790 docs/index/default_dataflow.md:94-95`、`9f83790 docs/index/default_dataflow.md:112`。
- **作者声明的理由**：default_dataflow 声明实体与关系“extracted at once”，合并后“LLM 生成单个摘要描述” `9f83790 docs/index/default_dataflow.md:112`；prompt 内明确描述元组格式与 3 个 few-shot 示例 `9f83790 packages/graphrag/graphrag/prompts/index/extract_graph.py:6`、`9f83790 packages/graphrag/graphrag/prompts/index/extract_graph.py:15-27`。无直接声明解释为何用文本分隔符而非 JSON structured output。
- **从代码与历史推断的理由**：抽取在 2024 年模型结构化输出尚不普及，自定义分隔符降低模型输出失败率与 token 成本；gleaning 针对单次抽取召回不足；二次摘要把碎片描述合并为单条实体描述以控制表规模与嵌入成本（v3 仅保留 entity_description 嵌入也呼应）。
- **主要保证的效果**：抽取阶段鲁棒（异常捕获后仍返回空表而非崩溃 `9f83790 packages/graphrag/graphrag/index/operations/extract_graph/graph_extractor.py:66-76`）；实体/关系表被压缩到可读规模。
- **相对弱化或放弃的效果**：难解析问题被显式忽略（gleaning 循环后段 `if i >= max_gleanings-1` 直接停止），抽取协议与提示词强耦合，换模型/换语言时脆弱；摘要调用把 LLM 成本翻倍 `9f83790 packages/graphrag/graphrag/index/workflows/extract_graph.py:41-59`。
- **证据强度**：强推断（机制为直接证据，理由为推断）。
- **反证检查**：prompt_tune 生成示例时用 `json_mode=False` 并注明“these prompts are used in non-json mode by the index engine” `9f83790 packages/graphrag/graphrag/api/prompt_tune.py:144`，与自定义分隔符协议一致；未见改用 JSON 的尝试记录。

### D3. 用 Hierarchical Leiden 建多粒度社区，v3 改为 graspologic-native 直接调用
- **决策**：对实体关系图做层次 Leiden 聚类（固定随机种子 `0xDEADBEEF`、`max_cluster_size=10`、默认先取稳定最大连通分量），生成带 `level/parent/children` 的社区树并据此生成分层报告。
- **证据**：`9f83790 packages/graphrag/graphrag/graphs/hierarchical_leiden.py:11-25`、`9f83790 packages/graphrag/graphrag/index/operations/cluster_graph.py:69-70`、`9f83790 packages/graphrag/graphrag/index/operations/cluster_graph.py:86-96`、`9f83790 packages/graphrag/graphrag/config/defaults.py:71-73`、`9f83790 docs/index/default_dataflow.md:138`。
- **作者声明的理由**：default_dataflow 称层次 Leiden 递归直至达到社区大小阈值，以便“在不同粒度上导航和摘要图” `9f83790 docs/index/default_dataflow.md:138`；V3/main 提交 `4c8ef97` 说明“Re-implement hierarchical Leiden (#2049)”并“Remove graspologic dep”、去掉有向图测试。
- **从代码与历史推断的理由**：旧版依赖 graspologic 的 Python 封装与其重型依赖；直接调 graspologic-native 消除 Python 层依赖并保证可复现（seed、LCC、无向化、权重默认 1.0 均在 `_compute_leiden_communities` 内显式固定 `9f83790 packages/graphrag/graphrag/index/operations/cluster_graph.py:60-76`）。
- **主要保证的效果**：社区确定可复现、层级可支撑 global search 的“由粗到细”摘要；社区内边关系只保留同一社区内部边 `9f83790 packages/graphrag/graphrag/index/workflows/create_communities.py:114`。
- **相对弱化或放弃的效果**：放弃有向图语义与 Python 版 graspologic 的灵活性；`max_cluster_size=10` 是硬编码默认值，社区粒度需调参；依赖版本被钉死在 1.2.x，因为 1.3 改动聚类输出会破坏 golden tests `9f83790 packages/graphrag/pyproject.toml:46-49`。
- **证据强度**：直接证据（机制与版本钉死理由均有代码/注释）。
- **反证检查**：社区报告读取时按 `community_level` 过滤并允许实体 roll-up，说明层级语义确被查询侧消费 `9f83790 packages/graphrag/graphrag/query/indexer_adapters.py:82`；未发现回退到 flat clustering 的迹象。

### D4. Global Search：社区报告 map-reduce + 重要性打分过滤，零分时拒答
- **决策**：对某一 community_level 的全部社区报告分批做 map（输出 `{points:[{description,score}]}` JSON），按分数排序过滤后拼入 reduce 上下文；若所有点分数均为 0 且未允许通用知识，直接返回固定拒答句。
- **证据**：`9f83790 packages/graphrag/graphrag/query/structured_search/global_search/search.py:142-154`、`9f83790 packages/graphrag/graphrag/query/structured_search/global_search/search.py:340-353`、`9f83790 packages/graphrag/graphrag/prompts/query/global_search_map_system_prompt.py:19-29`、`9f83790 packages/graphrag/graphrag/prompts/query/global_search_reduce_system_prompt.py:16`、`9f83790 packages/graphrag/graphrag/prompts/query/global_search_reduce_system_prompt.py:83-85`。
- **作者声明的理由**：文档称全局检索“searching over all AI-generated community reports in a map-reduce fashion... often gives good responses for questions that require an understanding of the dataset as a whole” `9f83790 docs/query/overview.md:20`；代码注释警告允许通用知识会“risk of increasing hallucinations” `9f83790 packages/graphrag/graphrag/query/structured_search/global_search/search.py:343`。
- **从代码与历史推断的理由**：基线向量 RAG 对“全数据集聚合型问题”检索不到相关块，作者用社区报告作为预摘要单元 `9f83790 docs/query/global_search.md:5`；打分 map 只保留与问题相关的点，缓解“所有报告塞满上下文”。
- **主要保证的效果**：跨语料主题综述能力；可裁剪的上下文预算 `9f83790 packages/graphrag/graphrag/query/structured_search/global_search/search.py:375`；无证据时宁可拒答 `9f83790 packages/graphrag/graphrag/prompts/query/global_search_reduce_system_prompt.py:83-85`。
- **相对弱化或放弃的效果**：成本高（每个报告都要过一次 LLM）；依赖社区报告质量；map 阶段所有点被过滤时信息全部丢失；`allow_general_knowledge` 默认 False `9f83790 packages/graphrag/graphrag/query/structured_search/global_search/search.py:66`。
- **证据强度**：直接证据（作者声明 + 代码机制）。
- **反证检查**：动态社区选择（D8）被加入用于减少要 map 的报告数，说明固定 level 全量 map 的成本被视为问题 `9f83790 packages/graphrag/graphrag/config/defaults.py:204-208`。

### D5. Local Search：实体向量匹配 + 按比例切分上下文预算的混合上下文
- **决策**：先用问题（可拼接历史）在 `entity_description` 向量库做 kNN 映射到实体，再按 `community_prop=0.15`、`text_unit_prop=0.5`、剩余 `1-两者` 给“社区报告/实体-关系-covariate/原文 text units”三段分配 token 预算，逐段贪心填满。
- **证据**：`9f83790 packages/graphrag/graphrag/query/structured_search/local_search/mixed_context.py:91-222`、`9f83790 packages/graphrag/graphrag/query/structured_search/local_search/mixed_context.py:175-217`、`9f83790 packages/graphrag/graphrag/config/defaults.py:265-270`、`9f83790 packages/graphrag/graphrag/query/context_builder/local_context.py:232-317`。
- **作者声明的理由**：文档称 local search 结合“structured data from the knowledge graph with unstructured data from the input documents”以回答特定实体问题 `9f83790 docs/query/local_search.md:5`；混合上下文 docstring 称按预设比例组合社区报告与 text units `9f83790 packages/graphrag/graphrag/query/structured_search/local_search/mixed_context.py:119`。
- **从代码与历史推断的理由**：百分比预算让三路证据按稳定比例共享 `max_context_tokens=12000`，无需按问题类型动态权衡；关系候选优先“网络内关系”（两端都在选中实体集合），其次按互链数与 rank/weight 排序 `9f83790 packages/graphrag/graphrag/query/context_builder/local_context.py:239-246`，即围绕“查询命中实体”做有限邻域扩展。
- **主要保证的效果**：精确实体问答的召回（图结构 + 原文 + 社区三路互相补足）；上下文可预测、不会溢出 `9f83790 packages/graphrag/graphrag/query/structured_search/local_search/mixed_context.py:448-452`。
- **相对弱化或放弃的效果**：实体匹配失败即退化为空/按 rank 兜底 `9f83790 packages/graphrag/graphrag/query/context_builder/entity_extraction.py:80-82`；只有三层固定比例，难以按查询类型自适应。
- **证据强度**：直接证据。
- **反证检查**：`DRIFTSearch` 复用 `LocalSearch` 但改写比例参数（`text_unit_prop=0.9, community_prop=0.1`）`9f83790 packages/graphrag/graphrag/config/defaults.py:103-104`，说明比例确实可作为调参旋钮而非写死；未发现反对证据。

### D6. DRIFT Search：用社区报告做 primer 分解查询，再用 local search 逐层展开
- **决策**：DRIFT 先用“与查询最相关的社区报告”生成中间答案 + 多条 follow-up 问题（primer），再对每个 follow-up 调 local search 生成子答案与子问题，默认 `n_depth=3` 层、每层取 `drift_k_followups=20` 个动作，最后 reduce 成答案。
- **证据**：`9f83790 packages/graphrag/graphrag/query/structured_search/drift_search/primer.py:33-44`、`9f83790 packages/graphrag/graphrag/query/structured_search/drift_search/search.py:188-311`、`9f83790 packages/graphrag/graphrag/query/structured_search/drift_search/search.py:242-263`、`9f83790 packages/graphrag/graphrag/config/defaults.py:99-102`、`9f83790 docs/query/drift_search.md:15`。
- **作者声明的理由**：DRIFT “combining characteristics of both global and local search... balances computational costs with quality outcomes” `9f83790 docs/query/drift_search.md:7`；文档用三阶段图说明 Primer / Follow-Up / Output Hierarchy `9f83790 docs/query/drift_search.md:15`；提交 `8a6d4e6`（"DRIFT Search (#1285)"）与 `d9f985a`（"Drift Search CLI, API, Docs and Example Notebook (#1348)"）。
- **从代码与历史推断的理由**：local search 的起点完全依赖查询与实体描述的相似度，缺少“查询本身指代不清或需要先概览”的扩展；用社区级 primer 做 HyDE 式查询扩展（`PrimerQueryProcessor` 用随机社区报告模板生成假设答案再嵌入 `9f83790 packages/graphrag/graphrag/query/structured_search/drift_search/primer.py:71-112`）可扩大检索起点。
- **主要保证的效果**：更宽的事实覆盖面（文档称“far higher variety of facts” `9f83790 docs/query/overview.md:26`）；可分级控制深度 `n_depth`。
- **相对弱化或放弃的效果**：每次查询要多次 LLM 调用（primer 多折并行 + 每层多个 local action + reduce），成本远高于 local；primer 响应必须含中间答案与 follow-up，否则直接 `RuntimeError` `9f83790 packages/graphrag/graphrag/query/structured_search/drift_search/search.py:136`、`9f83790 packages/graphrag/graphrag/query/structured_search/drift_search/search.py:146`；需要额外嵌入 `community_full_content` `9f83790 packages/graphrag/graphrag/query/structured_search/drift_search/drift_context.py:122-138`。
- **证据强度**：直接证据。
- **反证检查**：`search()` 提供 `reduce=False` 时返回未归并状态 `9f83790 packages/graphrag/graphrag/query/structured_search/drift_search/search.py:313`，说明中间层级被当作可诊断产物；未见对成本问题的直接声明（推断成分）。

### D7. 保留 Basic Search 作为纯向量 RAG 基线
- **决策**：提供仅基于 `text_unit_text` 向量 k 近邻的 Basic Search（默认 k=10），不做图检索，并作为与 local/global 对照的参照实现。
- **证据**：`9f83790 packages/graphrag/graphrag/query/structured_search/basic_search/search.py:32-53`、`9f83790 packages/graphrag/graphrag/config/defaults.py:50-51`、`9f83790 packages/graphrag/graphrag/api/query.py:530-546`。
- **作者声明的理由**：文档称 Basic Search 是“rudimentary implementation of basic vector RAG to make it easy to compare different search results based on the type of question” `9f83790 docs/query/overview.md:32`；代码 docstring 同称“vector search on raw text chunks” `9f83790 packages/graphrag/graphrag/query/structured_search/basic_search/search.py:28`。
- **从代码与历史推断的理由**：需要对照组来评估图检索的增益；实现刻意最简（无图、无社区、无关系）。
- **主要保证的效果**：低成本基线与接口一致性（与其他搜索共享 `SearchResult`/streaming）。
- **相对弱化或放弃的效果**：能力本身弱于图检索；没有社区/关系信息。
- **证据强度**：直接证据。
- **反证检查**：BasicSearch 也接入了 3 个默认嵌入之一 `text_unit_text` `9f83790 packages/graphrag/graphrag/config/embeddings.py:6-8`，非孤立代码；未发现反对证据。

### D8. 动态社区选择：用 LLM 给社区报告打分，逐层自顶向下剪枝
- **决策**：Global Search 可选 `--dynamic-community-selection`，从 level 0 社区开始打分（阈值默认 1），仅保留 ≥ 阈值的社区并下探其子社区，可保留父级、限制最大层级 2；若队列为空且无相关社区则把下一层全部加入。
- **证据**：`9f83790 packages/graphrag/graphrag/query/context_builder/dynamic_community_selection.py:26-44`、`9f83790 packages/graphrag/graphrag/query/context_builder/dynamic_community_selection.py:123-155`、`9f83790 packages/graphrag/graphrag/config/defaults.py:204-208`、`9f83790 packages/graphrag/graphrag/query/context_builder/rate_relevancy.py:27-86`。
- **作者声明的理由**：无直接声明（提交 `e534223` "Implement dynamic community selection for global search (#1396)" 无说明文字）。代码注释仅描述“rating >= threshold 视为相关” `9f83790 packages/graphrag/graphrag/query/context_builder/dynamic_community_selection.py:29`。
- **从代码与历史推断的理由**：全量社区 map 的成本随语料线性上升，动态选择用少量评分调用换取更少的 map 报告；解析失败时默认评分 1 保底 `9f83790 packages/graphrag/graphrag/query/context_builder/rate_relevancy.py:69-73`，说明设计偏好“宁可多留、不可漏检”；`max_level` 兜底同样防止评估失败导致空结果。
- **主要保证的效果**：降低 global 的 map token 成本并聚焦相关社区；与 `rate_relevancy` 重复投票机制一起缓解单次评分噪声 `9f83790 packages/graphrag/graphrag/query/context_builder/rate_relevancy.py:77-79`。
- **相对弱化或放弃的效果**：引入额外 LLM 调用且结果不稳定（默认阈值 1、max_level 2 是经验常量）；可能剪掉低层但相关的社区；评估失败时退化到下一层全量反而增加成本。
- **证据强度**：强推断。
- **反证检查**：默认配置中该功能关闭（CLI `dynamic_community_selection` 默认 False `9f83790 packages/graphrag/graphrag/cli/main.py:412-416`），说明尚未被当作默认主路径；这与“成本优化”的推断一致而非矛盾。

### D9. FastGraphRAG：用 NLP 名词短语共现图替换 LLM 抽取，并加剪枝
- **决策**：`--method fast` 走另一条管线：`extract_graph_nlp`（NLTK/regex/spaCy 名词短语 + 共现边）→ `prune_graph`（频次/度数/边权百分位/ego 节点过滤）→ `create_community_reports_text`，不做描述摘要与 claim。
- **证据**：`9f83790 packages/graphrag/graphrag/index/workflows/factory.py:63-73`、`9f83790 packages/graphrag/graphrag/index/workflows/extract_graph_nlp.py:29-74`、`9f83790 packages/graphrag/graphrag/index/operations/prune_graph.py:14-106`、`9f83790 packages/graphrag/graphrag/config/defaults.py:286-292`、`9f83790 docs/index/methods.md:18-33`。
- **作者声明的理由**：methods 文档称“graph extraction to constitute roughly 75% of indexing cost... FastGraphRAG is therefore much cheaper, but ... graph tends to be quite a bit noisier”，并建议 global 摘要型问答用之 `9f83790 docs/index/methods.md:44`；default_dataflow 说明 fast 跳过 claim `9f83790 docs/index/default_dataflow.md:106`；提交 `d31750f` "NLP graph extraction (#1652)"。
- **从代码与历史推断的理由**：用确定性 NLP 替换 ~75% 的 LLM 成本，再用 prune 去掉共现噪声；fast 管线不含 `extract_covariates`、也不含 `finalize_graph` `9f83790 packages/graphrag/graphrag/index/workflows/factory.py:63-73`，说明作者接受更粗糙的图模型。
- **主要保证的效果**：索引成本大幅下降（无 LLM 抽取/摘要）；NLP 路径确定性、可缓存 `9f83790 packages/graphrag/graphrag/index/workflows/extract_graph_nlp.py:50`。
- **相对弱化或放弃的效果**：无实体类型、无描述、无关系语义、无 claim；图作为通用知识资产价值弱（作者自述“less directly relevant”）；剪枝可能清空图并直接抛错 `9f83790 packages/graphrag/graphrag/index/workflows/prune_graph.py:69`、`9f83790 packages/graphrag/graphrag/index/workflows/prune_graph.py:74`。
- **证据强度**：直接证据。
- **反证检查**：NLP 依赖版本被钉死在 nltk 3.9.x，注释说明 3.10 会改变 POS 标注导致确定性计数回归 `9f83790 packages/graphrag/pyproject.toml:52-56`，表明 fast 路径确实以确定性为卖点；未发现反对证据。

### D10. LLM 接入选型：fnllm → 自建 Provider 注册 → LiteLLM，并加重试/限流/缓存/指标中间件
- **决策**：模型提供方抽象为 `ModelConfig.type`（默认 litellm），统一 `provider/model` 标识；调用层通过中间件流水线叠加 caching、retries、rate limiting、metrics；缓存 key 按版本号隔离。
- **证据**：`9f83790 packages/graphrag-llm/graphrag_llm/config/model_config.py:25-36`、`9f83790 packages/graphrag-llm/graphrag_llm/completion/completion_factory.py:55-150`、`9f83790 packages/graphrag-llm/graphrag_llm/middleware/with_middleware_pipeline.py:51-60`、`9f83790 packages/graphrag/graphrag/cache/cache_key_creator.py:10-23`；提交 `5ff2d3c`（"Remove graphrag.llm, replace with fnllm (#1315)"）、`7bdeaee`（"Remove fnllm coupling (#1724)"）、`2b70e4a`（"Tokenizer (#2051)"）、`ad2c4f3`（"Add Copilot chat and embeddings via LiteLLM (#2634)"）。
- **作者声明的理由**：breaking-changes 说明 v3 的 LiteLLM “requires a model_provider” `9f83790 breaking-changes.md:37`；缓存版本注释说明 fnllm/litellm/graphrag-llm 缓存对象不同，必须分版本 `9f83790 packages/graphrag/graphrag/cache/cache_key_creator.py:14-22`；architecture.md 称缓存层让流程“more resilient to network issues, to act idempotently” `9f83790 docs/index/architecture.md:33-35`。
- **从代码与历史推断的理由**：经历三次供应商依赖替换（自研→fnllm→自建 provider→LiteLLM）说明团队把“模型供应商”视为易变外围件，用统一工厂 + Tokenizer 接口吸收差异；中间件顺序注释显示对重试与限流相互作用的刻意设计 `9f83790 packages/graphrag-llm/graphrag_llm/middleware/with_middleware_pipeline.py:54-57`。
- **主要保证的效果**：任何 LiteLLM 支持的模型/供应商可零代码接入；可复现/可断点续跑的索引（LLM 结果缓存）；可观测（metrics）。
- **相对弱化或放弃的效果**：升级供应商库会破坏回归（litellm 版本曾被 pin `#2290`）；缓存与模型/配置强绑定，改配置即失效；自定义非 LiteLLM 提供商必须实现整套 Provider 接口。
- **证据强度**：直接证据。
- **反证检查**：根 `pyproject.toml` 使用微软内网包源 `9f83790 pyproject.toml:53-55`，与“开放接入任意模型”有张力：企业内部构建依赖内网镜像，但运行时模型接入仍是公开的 LiteLLM；此为记录性矛盾。

### D11. 配置与破坏性变更策略：语义化版本只保护 CLI/API/数据模型，配置按 minor 重建
- **决策**：承诺 CLI、Python API、输出数据模型遵循 semver，内部模块不保证；`settings.yaml` 每次 minor 用 `graphrag init --force` 重建，重大数据模型变化提供 v1/v2/v3 迁移 notebook 与向后兼容 shim。
- **证据**：`9f83790 breaking-changes.md:7-11`、`9f83790 breaking-changes.md:13`、`9f83790 breaking-changes.md:17`、`9f83790 breaking-changes.md:21`、`9f83790 breaking-changes.md:38-40`、`9f83790 README.md:56`、`9f83790 packages/graphrag/graphrag/api/index.py:7-8`。
- **作者声明的理由**：breaking-changes 明言“Internals ... may change at any time... This is intended to give the research team high flexibility to change our underlying implementation rapidly” `9f83790 breaking-changes.md:9`；v3 目标是移除“never used”的 strategy 配置与 multi-search 带来的复杂度 `9f83790 breaking-changes.md:38-40`。
- **从代码与历史推断的理由**：研究型项目的迭代速度快于公共配置的兼容成本，选择“迁移脚本 + 重新初始化”而非长期维护多套配置；API 文件头部即便标注 “under development / Backwards compatibility is not guaranteed” `9f83790 packages/graphrag/graphrag/api/index.py:7-8`，也说明承诺是有条件的。
- **主要保证的效果**：内部实现可大改（v3 一次删掉 UMAP/图嵌入、多搜索、strategy 等）；用户有一条可执行的升级路径（init --force / notebook）。
- **相对弱化或放弃的效果**：配置 API 稳定性弱，升级摩擦转嫁给用户；破坏性变更频繁（v3 大量重命名与删除）；“semver 仅限边界”在实践中边界本身也在变动。
- **证据强度**：直接证据。
- **反证检查**：README 条目本身警告 `--force` 会覆盖配置与提示词 `9f83790 README.md:56`，属于已声明副作用；v3 保留了 3 个 embedding 名并对旧表做 shim/migration `9f83790 breaking-changes.md:42`，可视为对“数据模型 semver”的兑现。

### D12. 增量更新：按文档 title 做 delta，用 child 命名空间隔离 previous/delta 表，输出到 update_output
- **决策**：`graphrag update` 以文档 `title` 集合比较得出新增/删除文档，只对 delta 重跑管线；把旧输出复制到 `previous` 命名空间备份，delta 写在 `delta`，再按实体 title/社区 id 合并，最终写 `update_output` 目录。
- **证据**：`9f83790 packages/graphrag/graphrag/index/update/incremental_index.py:29-58`、`9f83790 packages/graphrag/graphrag/index/run/run_pipeline.py:58-73`、`9f83790 packages/graphrag/graphrag/index/run/run_pipeline.py:78-86`、`9f83790 packages/graphrag/graphrag/index/update/entities.py:14-74`、`9f83790 packages/graphrag/graphrag/index/update/communities.py:44-48`、`9f83790 packages/graphrag/graphrag/cli/main.py:236`、`9f83790 packages/graphrag/graphrag/index/workflows/factory.py:74-83`。
- **作者声明的理由**：CLI 帮助说明 update 会“Applies a default output configuration... saving the new index to ... update_output folder” `9f83790 packages/graphrag/graphrag/cli/main.py:236`；提交 `7235c6f` "Add Incremental Indexing v1 (#1318)"、"Incremental flow rework (#1696)" 等。无直接声明解释为何按 title 而非内容哈希做 delta（推断）。
- **从代码与历史推断的理由**：title 是文档表已有列、比较成本低；用 TableProvider `child()` 让同一物理后端（Cosmos 命名空间或目录）承载多套表，避免局部覆盖原索引；旧实体合并时 degree 取 `first` 并留 `todo: recompute`，说明增量是工程折中而非完整图重算 `9f83790 packages/graphrag/graphrag/index/update/entities.py:60`。
- **主要保证的效果**：避免全量重索引的 LLM 成本；原索引保持只读安全（previous 备份）；可处理文档删除。
- **相对弱化或放弃的效果**：title 相同但内容变化不会触发更新；跨文档关系/描述级联更新不完整（degree 未重算、社区 id 简单偏移）；新索引写到独立目录而非原子替换原索引；`run_pipeline` 要求旧 `context.json` `9f83790 packages/graphrag/graphrag/index/run/run_pipeline.py:48`。
- **证据强度**：直接证据（机制）/ 强推断（理由）。
- **反证检查**：v3 仍在 `run_pipeline` 中维护 update 分支并新增 `delta/previous` 命名空间（`Storage fixes (#2118)`），说明该设计被延续而非废弃；未发现按内容哈希比较的实现。

### D13. 溯源与引用约定：text_units 作为锚点，提示词强制 `[Data: ...]` 引用且限 5 个 id
- **决策**：所有抽取物携带 `text_unit_ids`（实体/关系/社区/报告），原文 text unit 反链 entity/relationship/covariate id；所有查询提示词要求以 `[Data: <表名> (<id>...)]` 形式引用，单条最多 5 个 id 后加 `+more`，并禁止无证据陈述。
- **证据**：`9f83790 docs/index/default_dataflow.md:56`、`9f83790 packages/graphrag/graphrag/index/workflows/create_final_text_units.py:104`、`9f83790 packages/graphrag/graphrag/prompts/query/local_search_system_prompt.py:22-30`、`9f83790 packages/graphrag/graphrag/prompts/query/global_search_map_system_prompt.py:36`、`9f83790 packages/graphrag/graphrag/prompts/index/community_report.py:39-52`、`9f83790 packages/graphrag/graphrag/data_model/schemas.py:140-149`。
- **作者声明的理由**：default_dataflow 称 text units 被抽取物引用以“providing provenance back to the original source text” `9f83790 docs/index/default_dataflow.md:56`；提示词声明“Do not include information where the supporting evidence for it is not provided” `9f83790 packages/graphrag/graphrag/prompts/query/local_search_system_prompt.py:30`。
- **从代码与历史推断的理由**：LLM 引用 id 而非全文引用便于在答案里做可点击溯源，但受上下文长度限制故限制 5 个；`human_readable_id` 短 id 专为引用设计 `9f83790 docs/index/outputs.md:11`；答案引用由提示词约束而非后处理校验，说明溯源是“提示词级”而非“程序级”。
- **主要保证的效果**：答案中的每点可追溯到具体表记录与 text unit；社区报告也带证据引用，接口一致。
- **相对弱化或放弃的效果**：无程序级引用有效性校验（LLM 可能编造 id）；被截断时 `+more` 丢失其余证据；引用的是短 id 而非 UUID，跨 run 不稳定。
- **证据强度**：直接证据。
- **反证检查**：`read_indexer_report_embeddings` 等适配器会改写 DataFrame 但不校验引用 `9f83790 packages/graphrag/graphrag/query/indexer_adapters.py:106`；未发现引用校验代码。

### D14. 实体/关系合并与“孤儿关系”清洗规则
- **决策**：同名同类型实体合并为多条描述数组，同 source/target 关系合并；摘要后生成单条描述；抽取后过滤 source/target 不存在于实体表的关系；增量合并时按 title 合并并保留旧 id 映射。
- **证据**：`9f83790 docs/index/default_dataflow.md:112`、`9f83790 packages/graphrag/graphrag/index/operations/extract_graph/utils.py:13-53`、`9f83790 packages/graphrag/graphrag/index/workflows/extract_graph.py:61-78`、`9f83790 packages/graphrag/graphrag/index/update/entities.py:39`、`9f83790 packages/graphrag/graphrag/index/update/entities.py:66`。
- **作者声明的理由**：`filter_orphan_relationships` 注释称“the model may hallucinate entity names in relationships”并记录丢弃数量 `9f83790 packages/graphrag/graphrag/index/operations/extract_graph/utils.py:19-20`、`9f83790 packages/graphrag/graphrag/index/operations/extract_graph/utils.py:50`；提交 `bfd42c1` "remove relationships with phantom entities (#2261)"。
- **从代码与历史推断的理由**：LLM 抽取是噪声源，必须做确定性清洗以保证后续 Leiden 与社区报告的图完整；实体以 title 为主键合并是低成本去重（代价是跨类型同名混淆）。
- **主要保证的效果**：无悬空边的整图，利于聚类/度数/报告引用；实体表规模可控。
- **相对弱化或放弃的效果**：同名不同实体被合并、同实体的不同大小写/别名无法合并（仅 `clean_str` + upper `9f83790 packages/graphrag/graphrag/index/operations/extract_graph/graph_extractor.py:146-147`）；丢弃孤儿边会损失部分召回。
- **证据强度**：直接证据。
- **反证检查**：`entities.py` 中 degree 合并保留 `first` 且注释 TODO 说明合并规则并非完备 `9f83790 packages/graphrag/graphrag/index/update/entities.py:60`；这是已知折中而非矛盾。

### D15. 从“积极开发”转为维护模式，保留生态兼容
- **决策**：自 2025 年后主要进行依赖扫新、CVE 修复、小特性（SQLite cache、Cosmos TableProvider、Copilot via LiteLLM），不再接受新特性 PR。
- **证据**：`9f83790 README.md:4`、`9f83790 CHANGELOG.md:6`、`9f83790 CHANGELOG.md:36`；提交 `150c697`（new cache implementation #2570）、`de531f0`（CosmosTableProvider #2354）、`ad2c4f3`（Copilot via LiteLLM #2634）、`bc7c828`（dependency sweep #2636）。
- **作者声明的理由**：README 称“Since our first release in July 2024 the capabilities of frontier models have changed dramatically, and our portfolio of research projects has diversified... largely in maintenance mode” `9f83790 README.md:4`。
- **从代码与历史推断的理由**：2026 年提交以 dependency sweep、accessibility 修复为主，而 v3 的“瘦身”与迁移 notebook 一次性清掉长期维护债，符合“收尾”节奏。
- **主要保证的效果**：API/包生态继续可用、依赖安全；研究代码保持可复现。
- **相对弱化或放弃的效果**：不再吸收社区新算法（如新检索模式），LanceDB/Azure 适配器与弃用风险由用户自担。
- **证据强度**：直接证据。
- **反证检查**：2026 年仍有“feat: native CosmosTableProvider”“new cache implementation”等特性提交，说明维护期并非冻结，而是只做基础设施类增强；此限制已写明。

## 4. 统一维度分析

1. **文档摄取与理解**：`InputReader` 工厂支持 text/csv/json/jsonl/parquet，并用 MarkItDown 把任意格式转 Markdown `9f83790 packages/graphrag-input/graphrag_input/markitdown.py:35-40`、`9f83790 packages/graphrag-input/graphrag_input/input_reader_factory.py:44`；文档 id 基于文本哈希 `9f83790 packages/graphrag-input/graphrag_input/text.py:37`；Documents 表本身不参与检索，只通过 text_units 提供溯源 `9f83790 docs/index/default_dataflow.md:74`。
2. **切分策略**：默认 `TokenChunker` 滑窗（size 1200、overlap 100、`o200k_base`）`9f83790 packages/graphrag/graphrag/config/defaults.py:60-64`、`9f83790 packages/graphrag-chunking/graphrag_chunking/token_chunker.py:65`；支持 `prepend_metadata` 把文档元数据拼入块首 `9f83790 packages/graphrag-chunking/graphrag_chunking/chunking_config.py:33-36`；作者明言更大 chunk 牺牲保真换速度 `9f83790 docs/index/default_dataflow.md:58`；FastGraphRAG 建议 50–100 tokens `9f83790 docs/index/methods.md:33`。
3. **实体 / 关系 / 图构建**：Standard 走 LLM 抽取 + gleaning + 摘要合并 + 孤儿关系过滤 `9f83790 packages/graphrag/graphrag/index/operations/extract_graph/graph_extractor.py:101-115`、`9f83790 packages/graphrag/graphrag/index/operations/extract_graph/utils.py:13-53`；Fast 走 NLP 共现 + prune `9f83790 packages/graphrag/graphrag/index/workflows/extract_graph_nlp.py:29-74`、`9f83790 packages/graphrag/graphrag/index/operations/prune_graph.py:14-106`；社区用层次 Leiden `9f83790 packages/graphrag/graphrag/graphs/hierarchical_leiden.py:11-25`。
4. **检索与查询模式**：Local 以实体向量 kNN 为入口、混合三路上下文 `9f83790 packages/graphrag/graphrag/query/structured_search/local_search/mixed_context.py:139-149`；Global 以社区报告 map-reduce `9f83790 packages/graphrag/graphrag/query/structured_search/global_search/search.py:142-154`；DRIFT 以 primer + 多层 follow-up `9f83790 packages/graphrag/graphrag/query/structured_search/drift_search/search.py:188-311`；Basic 是纯向量 RAG `9f83790 packages/graphrag/graphrag/query/structured_search/basic_search/search.py:32-53`；另有 dynamic community selection 降低 Global 成本 `9f83790 packages/graphrag/graphrag/query/context_builder/dynamic_community_selection.py:26-44`。
5. **存储与索引**：存储/表/向量/缓存四类工厂注册，默认 File+Parquet+ LanceDB+JsonCache `9f83790 packages/graphrag/graphrag/config/defaults.py:216`、`9f83790 packages/graphrag/graphrag/config/defaults.py:255`、`9f83790 packages/graphrag/graphrag/config/defaults.py:337-338`；三种嵌入（entity_description、community_full_content、text_unit_text）写入向量库而非 parquet `9f83790 packages/graphrag/graphrag/config/embeddings.py:6-8`、`9f83790 docs/index/default_dataflow.md:172`；TableProvider 支持流式 `open()` 与 `child()` 命名空间隔离 `9f83790 packages/graphrag-storage/graphrag_storage/tables/table_provider.py:80-107`。
6. **引用与溯源**：`human_readable_id` + `text_unit_ids` 双轨，提示词强制 `[Data: ...]` 引用、限 5 个 id 并禁止无证据陈述 `9f83790 docs/index/outputs.md:11`、`9f83790 packages/graphrag/graphrag/prompts/query/local_search_system_prompt.py:22-30`、`9f83790 packages/graphrag/graphrag/prompts/index/community_report.py:39-52`；但无程序级引用校验（见 D13）。
7. **增量更新**：`graphrag update` 以 title delta + previous/delta child 命名空间 + update_output 目录实现 `9f83790 packages/graphrag/graphrag/index/update/incremental_index.py:29-58`、`9f83790 packages/graphrag/graphrag/index/run/run_pipeline.py:58-73`；实体合并按 title、社区 id 偏移 `9f83790 packages/graphrag/graphrag/index/update/entities.py:14-74`、`9f83790 packages/graphrag/graphrag/index/update/communities.py:44-48`；`period` 列记录 ingest 日期 `9f83790 docs/index/outputs.md:26`。
8. **成本与可扩展性**：成本主项是 graph extraction（约 75%）`9f83790 docs/index/methods.md:44`；缓存层与固定 seed 降低重复成本并保证幂等 `9f83790 docs/index/architecture.md:33-35`；并发默认 25 `9f83790 packages/graphrag/graphrag/config/defaults.py:348`；流式 workflow（`open()` 逐行）减少内存占用 `9f83790 packages/graphrag-storage/graphrag_storage/tables/table_provider.py:80-102`、`9f83790 packages/graphrag/graphrag/index/workflows/create_base_text_units.py:65-68`；Dynamic Community Selection 与 Fast 法为降本选项。
9. **多模态**：核心管线只处理文本；唯一入口是 MarkItDown 把文件流转成 Markdown 文本 `9f83790 packages/graphrag-input/graphrag_input/markitdown.py:19-49`；未见图像/音频原生嵌入或跨模态检索（仓库 `graphrag-vectors` 仍只有文本 embedding 字段 `9f83790 packages/graphrag/graphrag/config/embeddings.py:6-8`）。
10. **部署与依赖**：Python 3.11–3.13 单进程 CLI/库；Azure SDK（identity/search-documents/storage-blob）为核心依赖 `9f83790 packages/graphrag/pyproject.toml:34-38`；graspologic-native 与 nltk 版本被刻意钉住以保回归 `9f83790 packages/graphrag/pyproject.toml:46-56`；提供容器化演示 `unified-search-app/Dockerfile`（未深入）；API 层标注 under development `9f83790 packages/graphrag/graphrag/api/query.py:16-17`。

## 5. 设计哲学

- **“先建结构化中间产物，再让 LLM 在结构上推理”**：图、社区、报告都是可持久化、可复现的表，查询只是读表 + 拼上下文（`9f83790 docs/index/architecture.md:8`、`9f83790 docs/index/default_dataflow.md:138`）。**分析者判断**：这是项目区别于“检索-拼接-回答”式 RAG 的根本选择，索引成本前置换取多跳、全局聚合问题的能力。
- **“LLM 只负责它擅长的语义判断，其余尽量确定性”**：Leiden 用固定 seed 与 LCC，实体 id/文本块 id 用哈希，关系过滤用确定性规则，缓存按版本隔离（`9f83790 packages/graphrag/graphrag/config/defaults.py:71-73`、`9f83790 packages/graphrag/graphrag/index/workflows/create_base_text_units.py:110`、`9f83790 packages/graphrag/graphrag/index/operations/extract_graph/utils.py:13-53`）。**分析者判断**：作者把可复现性当作方法论可信度的一部分。
- **“用提示词约束代替程序约束”**：引用格式、拒答、证据-only、摘要长度都用 prompt 硬性规定（`9f83790 packages/graphrag/graphrag/prompts/query/global_search_reduce_system_prompt.py:26`、`9f83790 packages/graphrag/graphrag/prompts/index/community_report.py:52`），代码不做严格后验校验。**分析者判断**：优点是实现简单、随模型能力提升而自然受益；缺点是质量上限取决于模型遵从度。
- **“把扩展性做成可注册的字符串”**：工厂注册允许任意用户实现覆盖内置（`9f83790 docs/index/architecture.md:53`）。**分析者判断**：这使项目更像“参考实现 + 框架”，而不是单一产品，也解释了为何 v3 敢大规模删特性（D11）。
- **“版本化保守、内部激进”**：breaking-changes 明确内部不受 semver 约束、配置 rebuild、数据模型迁移（`9f83790 breaking-changes.md:9`、`9f83790 breaking-changes.md:13`）。**分析者判断**：这是研究型团队在“快速试错”与“外部可依赖”间画的一条最低成本界线。

## 6. 项目灵魂

**分析者判断（推断，基于以下多个锚点）**：如果拿掉以下 1–2 个设计，GraphRAG 就不再是它：

1. **“语料 → LLM 摘要图 → 层次社区 → 预摘要社区报告”的两段式知识蒸馏**。它把“全局/主题型问题”变成对预生成社区报告的 map-reduce，而不是查询时在原文里找相似块（`9f83790 docs/index/default_dataflow.md:56`、`9f83790 docs/index/default_dataflow.md:138`、`9f83790 packages/graphrag/graphrag/query/structured_search/global_search/search.py:142-154`、`9f83790 docs/query/global_search.md:5`）。没有它，Global Search 和整个索引管线都失去依据。
2. **“图结构 + 同类检索的上下文预算机制”**：实体/关系表、text unit 溯源、三路比例预算与四类查询共享的上下文构建器协议（`9f83790 packages/graphrag/graphrag/query/context_builder/builders.py:17-24`、`9f83790 packages/graphrag/graphrag/query/structured_search/local_search/mixed_context.py:175-217`、`9f83790 packages/graphrag/graphrag/query/context_builder/local_context.py:239-246`）。它把“图”从可视化资产变成查询期可直接消费的结构化上下文。

## 7. 补充

### 项目定位与适用边界
- 适用：私有叙述/文档语料上的“全语料综述型”与“实体中心型”问答；可接受高索引成本、需要可溯源引用的研究/探索场景（`9f83790 docs/query/overview.md:14`、`9f83790 docs/query/overview.md:20`、`9f83790 README.md:39`）。
- 不适用/弱适用：低延迟在线检索、频繁单文档更新的产品化场景（增量是 title 级、输出到 update_output、degree 未重算，见 D12/D14）；非文本多模态；需要严格引用有效性的生产审计（D13）；不想要大量 LLM 调用的场景（可用 Fast 但图质量下降，`9f83790 docs/index/methods.md:44`）。
- 状态：研究参考实现、维护模式，非微软官方支持产品（`9f83790 README.md:4`、`9f83790 README.md:37`）。

### 版本 / 维护节奏
- 2024-07-01 首提交，v0.x 快速迭代（v0.3.5→v0.9.0→v1.0.0 2024-12-11），v2.0.0 2025-02-25（NLP 抽取、增量流程、Provider 重构），v3.0.0 2026-01-27（瘦身、LiteLLM、monorepo、schema 精简），2026-02 起转为流式 workflow/TableProvider 重构，v3.1–3.3 为缓存与 Cosmos 基础设施（`9f83790 CHANGELOG.md:6`、`9f83790 CHANGELOG.md:36`）。无直接日期锚点的提交序列见第 0 节 git 记录。

### 关键取舍矩阵
| 决策 | 保证 | 弱化/放弃 |
|---|---|---|
| 两段式图蒸馏（D2/D3/D4） | 全局综述与跨实体推理 | 索引成本（抽取 ~75%）、对模型/提示词敏感 |
| 社区层次 + 报告 | 多粒度导航与预摘要 | 报告可能丢失长尾事实、成本高 |
| 固定三路上下文比例（D5） | 可预测、防溢出 | 不按问题自适应 |
| 全局 map-reduce 拒答（D4） | 降低幻觉 | 零分时直接拒答、召回损失 |
| DRIFT 多层展开（D6） | 更广事实覆盖 | 多次 LLM 调用、成本高 |
| Fast NLP + prune（D9） | 低成本 | 图粗糙、无描述/claim |
| LiteLLM 中间件（D10） | 多供应商、缓存/重试/限流 | 依赖库变动、缓存版本管理 |
| 维护模式（D15） | 生态稳定 | 不再引入新算法 |

### 已知局限（来自文档/代码/提交，非外部 issue）
- 维护模式声明不再接受新功能 `9f83790 README.md:4`；仍是研究/演示代码 `9f83790 README.md:37`。
- API 层自述 under development、不保证向后兼容 `9f83790 packages/graphrag/graphrag/api/index.py:7-8`、`9f83790 packages/graphrag/graphrag/api/query.py:16-17`。
- 索引成本高，作者警告先小规模试用 `9f83790 README.md:39`；claim 抽取默认关闭且需 prompt tuning 才有效 `9f83790 docs/index/default_dataflow.md:122`。
- 默认配置/提示词需每 minor `init --force`，会覆盖用户配置与提示词 `9f83790 README.md:56`。
- 依赖回归敏感：graspologic-native 1.3 会改变社区层级输出、nltk 3.10 会改变名词短语计数，两者被钉死 `9f83790 packages/graphrag/pyproject.toml:46-56`。
- 增量更新不完整：degree 合并保留 first 并留 TODO `9f83790 packages/graphrag/graphrag/index/update/entities.py:60`；delta 仅按 title 比较 `9f83790 packages/graphrag/graphrag/index/update/incremental_index.py:48-56`。
- 引用正确性无程序校验（提示词约定，`9f83790 packages/graphrag/graphrag/prompts/query/local_search_system_prompt.py:22-30`）。
- 向量存储 schema 校验仅到尺寸/类型层（`9f83790 packages/graphrag-vectors/graphrag_vectors/index_schema.py:20-42`），且 v3 只保留 3 个嵌入 `9f83790 breaking-changes.md:42`。
- 过滤与动态选择会引入额外 LLM 调用且失败时保守默认（`9f83790 packages/graphrag/graphrag/query/context_builder/rate_relevancy.py:69-73`）。

### 值得借鉴 / 不可照搬
- 可借鉴：①“可注册工厂 + 统一配置模型”隔离易变外围依赖（D1/D10）；②把 LLM 产物缓存为可重放资产并做版本隔离（`9f83790 packages/graphrag/graphrag/cache/cache_key_creator.py:10-23`）；③TableProvider `child()`/流式 `open()` 支持大表与多套索引并存（`9f83790 packages/graphrag-storage/graphrag_storage/tables/table_provider.py:80-107`）；④提示词集中模板化 + prompt_tune 脚手架（`9f83790 packages/graphrag/graphrag/api/prompt_tune.py:52`）；⑤明确写出 semver 承诺边界与迁移路径（`9f83790 breaking-changes.md:7-13`）。
- 不可照搬：①提示词级而非程序级的引用/证据约束（生产需后验校验）；②默认全量 LLM 抽取的索引成本假设（换便宜模型时质量会崩）；③title 级 delta 增量与不重算 degree 的合并规则；④依赖版本因 golden test 而硬 pin 在补丁范围，不适合长期安全维护策略；⑤“内部模块不保证兼容”的前提下不宜把内部模块当公共 API 使用。

## 8. 证据索引

- 入口与管线：`9f83790 packages/graphrag/graphrag/cli/main.py:138-193`、`9f83790 packages/graphrag/graphrag/cli/main.py:364-481`、`9f83790 packages/graphrag/graphrag/api/index.py:29-95`、`9f83790 packages/graphrag/graphrag/index/workflows/factory.py:52-97`、`9f83790 packages/graphrag/graphrag/index/run/run_pipeline.py:30-156`。
- 数据模型：`9f83790 packages/graphrag/graphrag/data_model/schemas.py:70-159`、`9f83790 docs/index/default_dataflow.md:56-172`、`9f83790 docs/index/outputs.md:11-44`。
- 配置默认值：`9f83790 packages/graphrag/graphrag/config/defaults.py:27-386`、`9f83790 packages/graphrag/graphrag/config/models/graph_rag_config.py:142-275`。
- 抽取与社区：`9f83790 packages/graphrag/graphrag/index/operations/extract_graph/graph_extractor.py:31-163`、`9f83790 packages/graphrag/graphrag/index/operations/extract_graph/utils.py:13-53`、`9f83790 packages/graphrag/graphrag/graphs/hierarchical_leiden.py:11-25`、`9f83790 packages/graphrag/graphrag/index/operations/cluster_graph.py:20-99`、`9f83790 packages/graphrag/graphrag/index/workflows/create_communities.py:55-182`、`9f83790 packages/graphrag/graphrag/index/workflows/create_community_reports.py:92-140`、`9f83790 packages/graphrag/graphrag/index/operations/summarize_communities/build_mixed_context.py:15-74`。
- 查询：`9f83790 packages/graphrag/graphrag/query/factory.py:37-275`、`9f83790 packages/graphrag/graphrag/query/structured_search/local_search/mixed_context.py:91-222`、`9f83790 packages/graphrag/graphrag/query/structured_search/global_search/search.py:55-500`、`9f83790 packages/graphrag/graphrag/query/structured_search/drift_search/search.py:37-412`、`9f83790 packages/graphrag/graphrag/query/structured_search/drift_search/primer.py:33-238`、`9f83790 packages/graphrag/graphrag/query/structured_search/basic_search/search.py:32-126`、`9f83790 packages/graphrag/graphrag/query/context_builder/dynamic_community_selection.py:26-155`。
- 存储/模型/缓存：`9f83790 packages/graphrag-llm/graphrag_llm/config/model_config.py:19-110`、`9f83790 packages/graphrag-llm/graphrag_llm/middleware/with_middleware_pipeline.py:51-60`、`9f83790 packages/graphrag-storage/graphrag_storage/tables/table_provider.py:14-107`、`9f83790 packages/graphrag-vectors/graphrag_vectors/lancedb.py:28-70`、`9f83790 packages/graphrag-vectors/graphrag_vectors/index_schema.py:10-42`、`9f83790 packages/graphrag-cache/graphrag_cache/json_cache.py:14-55`、`9f83790 packages/graphrag/graphrag/cache/cache_key_creator.py:10-44`。
- 文档声明：`9f83790 README.md:4-56`、`9f83790 breaking-changes.md:7-42`、`9f83790 docs/index/architecture.md:8-53`、`9f83790 docs/index/methods.md:18-44`、`9f83790 docs/query/overview.md:12-32`、`9f83790 docs/query/global_search.md:5`、`9f83790 docs/query/drift_search.md:15`、`9f83790 docs/index/byog.md:30`。
- 历史提交：`d9a005c`（包重组 #1214）、`8a6d4e6`（DRIFT #1285）、`7235c6f`（增量索引 #1318）、`e534223`（动态社区选择 #1396）、`d31750f`（NLP 抽取 #1652）、`7bdeaee`（LLM Provider #1724）、`2b70e4a`（Tokenizer/LiteLLM #2051）、`4c8ef97`（V3/main #2190）、`150c697`（新缓存 #2570）、`ad2c4f3`（Copilot via LiteLLM #2634）。

## 9. 自检记录

- 校验命令：`python E:\File\self\github\ardea\docs\research\repos\verify_anchors.py --repos-dir E:\File\self\github\ardea\repos E:\File\self\github\ardea\docs\research\repos\graphrag.md`（见交付回报的 ok/fail 统计）。
- 语义自查：对每条锚点打印了 HEAD 下对应行内容，确认锚点行/行区间确实支撑所在句；来源包括 `Read` 全文件、`Select-String` 行号核对与 `git show` 提交信息，未使用未验证的 PR 编号。
- 事实/判断分离：架构、默认值、机制、历史提交为带锚点事实；“分析者判断”用于理由推断、哲学、灵魂与效果评价；作者声明理由均附其原文位置，无声明的（如 D8）已标注。
- 覆盖缺口（未验证/未覆盖）：①未运行任何代码/测试，行为结论均来自静态阅读；②未逐文件读 `tests/`，回归与行为覆盖只能由 pyproject 注释与提交信息旁证；③`graphrag-llm` 的 metrics/rate_limit/retry/threading 实现、`graphrag-storage` 的 Blob/Cosmos 适配器、`graphrag-vectors` 的 Azure AI Search/CosmosDB 适配器仅看接口与工厂注册，未审其一致性与配额细节；④`build_noun_graph` 的 NLP 抽取器与 `prompt_tune` 的生成器/模板只读了入口与默认值，未逐模板核对；⑤`docs/examples_notebooks`、`unified-search-app/app` 未读；⑥论文 arXiv:2404.16130 未作为证据引用（仅通过 README 链接确认其存在）；⑦对 fast 管线质量、DRIFT 实际成本、动态选择阈值的“收益”判断为推断，未做基准实验。
