# RAGFlow 深度分析

## 0. 分析基准与覆盖范围

| 字段 | 值 |
| :--- | :--- |
| 仓库 URL | https://github.com/infiniflow/ragflow.git |
| 默认分支 | `main`（快照时） |
| HEAD commit | `692a5a950a5791b2ea9e34fd4ee91314d546f63c`（短 `692a5a9`，"Fix: embedding failover in compiler (#23707)"，2026-12-16T19:54:21+08:00） |
| 提交总数 / 首提交 | 11864 / `93f90bad6` 2023-12-12 "Initial commit" |
| 克隆日期 | 2026-12-17（UTC 2026-12-17T01:41Z 开始） |
| 克隆方式 | `git clone --filter=blob:none https://github.com/infiniflow/ragflow.git`（部分克隆：完整提交历史，blob 按需拉取；`is-shallow-repository=false`） |
| 历史覆盖 | 完整提交历史至快照 commit；未做 deepen/截断 |
| 分析日期 | 2026-12-17 |

**读过的内容（主链路 + 历史）：**

- 入口与配置：`cmd/ragflow_server.go`、`cmd/ragflow-cli.go`、`conf/service_conf.yaml`、`conf/mapping.json`、`conf/agentic_rag.yaml`、`docker/.env`、`docker/docker-compose.yml`、`docker/entrypoint.sh`、`go.mod`、`build.sh`。
- 文档：`README.md`、`AGENTS.md`、`docs/release_notes.md`、`docs/basics/agent_context_engine.md`、`docs/develop/build_desktop_app.md`、`docs/develop/switch_doc_engine.md`、`docs/develop/build_docker_image.mdx`、`docs/develop/launch_ragflow_from_source.md`。
- 摄取链路：`internal/ingestion/{pipeline,component,service,ingestor,wire,knowledge_compile}`、`internal/parser/{parser,chunk,media,tableutil}`、`internal/deepdoc/{parser,native}`、`internal/tokenizer/*`。
- 检索与生成：`internal/service/nlp/{retrieval.go,reranker.go,query_builder.go,retrieval_failover.go}`、`internal/service/chat_pipeline.go`、`internal/service/chat_completion.go`、`internal/service/graph/pipeline.go`、`internal/agentic_rag/*`、`internal/rag/prompts/*`、`internal/agent/canvas/*`、`internal/agent/component/*`。
- 存储与数据模型：`internal/engine/{engine.go,global.go,backends_default.go,backends_desktop.go,elasticsearch/chunk.go,infinity/chunk.go,nats/*,kvrocks/*,oceanbase/*}`、`internal/storage/*`、`internal/entity/{document.go,dataset.go,models/llm.go}`、`internal/dao`、`internal/migration/*`、`internal/syncer/*`、`internal/router/router.go`、`internal/server/{bootstrap,deepdoc,api}/*`。
- Git 历史：`git log --grep`/`--stat` 定位关键提交（70e9743ef、e96bc37d0、a36615c6f、7aa012fc5、562e02184、670e68872、866575ce3、98b48a085、b75e195f2、2c15dfcda、c8c79fe6b、2761fcb37、9a36bf841、HEAD 692a5a950 等），并用 `gh pr view` 核对 PR #13240、#20284、#20503、#22697、#23307 的标题、时间与正文。
- 抽样方式：按数据流主链路从入口 → 摄取 → 解析/切分 → 嵌入 → 存储/检索 → 生成逐段读实现；历史部分以迁移/重构/发布节点提交为锚点，辅以 release notes 与 PR 正文；后端引擎只精读 Elasticsearch、Infinity 两个默认/桌面路径，其余引擎（OpenSearch、OceanBase/SeekDB、SereneDB、openGauss、Vastbase）只读接口注册与分支，未逐行读实现。

**未覆盖 / 抽样说明：**

- 前端 `web/`（React+TS）与桌面壳 `desktop/`（Tauri）只看了目录与文档，未读源码。
- `sdk/python/` 未逐文件读；仅确认其仍是发布产品。
- `internal/syncer/connector` 有 100+ 个连接器文件，只读了框架（syncer、sync_runner、checkpoint_store），连接器逐个未读。
- `internal/handler`、`internal/service` 的多数 CRUD（dataset/chat/user 等）与 `chat_completion.go` 只抽样；`internal/harness`（Pregel 框架）只读 AGENTS 说明，未读源码。
- 非 ES/Infinity 的文档引擎、ClickHouse 日志、OSS 之外的云存储适配、`internal/mcp`、`internal/admin` 只确认存在与配置，未读实现。
- 未运行任何服务/测试，未安装依赖；所有运行期断言来自代码、配置默认值、文档与提交信息。

## 1. 一页速览

- **一句话本质**：面向"深度文档理解"的 RAG + Agent 引擎，把文档解析（DeepDoc）、模板化摄取流水线（DSL）、多路召回融合检索、知识编译与工具型 Agent 绑在同一套 Go 服务里（`692a5a9 README.md:98-135`、`692a5a9 AGENTS.md:14-17`）。
- **定位**：自托管企业/个人知识库与问答平台，主打"质量入、质量出"、可追溯引用（`692a5a9 README.md:98`、`692a5a9 README.md:121`）。
- **技术栈**：Go 1.27.4（`692a5a9 go.mod:3`）+ Gin（`692a5a9 go.mod:41`）+ GORM + cloudwego/eino（`692a5a9 go.mod:33`）+ CGO 静态原生库（`692a5a9 build.sh:72`）；前端 React/TS；只读客户端 SDK 为 Python（`692a5a9 AGENTS.md:21`）。
- **部署形态**：Docker Compose（默认 ES 文档引擎，`692a5a9 docker/.env:23`）→ v1.1.0 起支持单进程 standalone（`692a5a9 docs/release_notes.md:20`）→ desktop 构建为嵌入式单文件桌面端（`692a5a9 docs/develop/build_desktop_app.md:19-23`）。
- **维护节奏**：11864 个提交；Go 化起点 `70e9743ef`（2026-03-04）之后约 6465 个提交，约 9.5 个月内节奏极快（分析者判断，依据提交计数）。版本从 v0.27.2（2026-09-10）跳到 v1.0.0-rc1（2026-09-29，Go 重写）、v1.0.0（2026-11-06）、v1.1.0（2026-12-07）。

## 2. 架构设计

### 2.1 数据流总览（摄取 → 解析/切分 → 抽取/嵌入 → 存储/索引 → 检索 → 生成）

1. **入口与进程生命周期**：`cmd/ragflow_server.go` 用 kingpin 解析 `--admin/--api/--ingestor/--syncer/--chatter/--migrate` 等模式（`692a5a9 cmd/ragflow_server.go:87`），默认 standalone 同时跑 admin+API+ingestor+syncer+chatter（`692a5a9 cmd/ragflow_server.go:161-163`、`692a5a9 cmd/ragflow_server.go:505-511`）。`runServer` 依次初始化 DB（`692a5a9 cmd/ragflow_server.go:366`）、检查/执行迁移（`692a5a9 cmd/ragflow_server.go:370`、`692a5a9 cmd/ragflow_server.go:381`）、模型 Provider 管理器（`692a5a9 cmd/ragflow_server.go:388`）、文档引擎（`692a5a9 cmd/ragflow_server.go:391`）、Kvrocks（`692a5a9 cmd/ragflow_server.go:399`）、对象存储（`692a5a9 cmd/ragflow_server.go:403`）、消息队列（`692a5a9 cmd/ragflow_server.go:407`）、变量（`692a5a9 cmd/ragflow_server.go:417`），执行四个 intent 清扫器（`692a5a9 cmd/ragflow_server.go:435-448`），启动 HTTP 服务（`692a5a9 cmd/ragflow_server.go:451`），注册进程内 DeepDoc（`692a5a9 cmd/ragflow_server.go:465`），最后 standalone 派生各服务 goroutine 并设 5 分钟启动超时（`692a5a9 cmd/ragflow_server.go:580`）。路由统一由 `internal/router/router.go` 装配（`692a5a9 internal/router/router.go:136`），无鉴权组在 `/api/v1`（`692a5a9 internal/router/router.go:162`），`/health` 独立（`692a5a9 internal/router/router.go:154`）。
2. **摄取入队**：文档解析由 `DocumentService.StartParseDocuments` 校验权限/存储/重嵌入状态并加 per-document 锁（`692a5a9 internal/service/document/document_parse.go:131`、`692a5a9 internal/service/document/document_parse.go:131` 附近 `lockDocumentParse`，锁实现于 `692a5a9 internal/service/document/document_parse.go:60`），再经 `internal/service/task_publisher.go:49` 调用 `PublishTask` 入队（`692a5a9 internal/service/task_publisher.go:49`）。Ingestor 的 `Start` 启动 worker 伸缩与两类对账器（`692a5a9 internal/ingestion/service/ingestion_service.go:284`、`692a5a9 internal/ingestion/service/ingestion_service.go:322-323`），`runTask` 消费任务（`692a5a9 internal/ingestion/service/ingestion_service.go:1069`），默认文档任务由 `defaultRunDocumentTask` 驱动（`692a5a9 internal/ingestion/service/ingestion_service.go:1441`）。
3. **管道执行**：管道以 Canvas DSL 描述（`692a5a9 internal/ingestion/pipeline/pipeline.go:116`、`692a5a9 internal/ingestion/pipeline/pipeline.go:128`），`Run` 按 DAG 执行（`692a5a9 internal/ingestion/pipeline/pipeline.go:241`）；内置模板名带 `ingestion_pipeline_` 前缀（`692a5a9 internal/ingestion/pipeline/builtin_registry.go:17`），旧 `parser_id` 经别名表解析（如 `naive` → `general`，`692a5a9 internal/ingestion/pipeline/builtin_registry.go:144-150`）；`wire` 包以空白导入统一注册组件（`692a5a9 internal/ingestion/wire/wire.go:45`）。
4. **解析**：Parser 组件在 `Invoke` 中按文件类型与 `parse_method` 分派（`692a5a9 internal/ingestion/component/parser.go:486`、`692a5a9 internal/ingestion/component/parser_dispatch.go:80`、`692a5a9 internal/ingestion/component/parser_dispatch.go:122`）。解析后端注册在 `parser_type.go` 的方法表（`692a5a9 internal/parser/parser/parser_type.go:43`、`692a5a9 internal/parser/parser/parser_type.go:96`）；PDF 走 DeepDoc 的页级处理（`692a5a9 internal/deepdoc/parser/pdf/parser.go:62`、`692a5a9 internal/deepdoc/parser/pdf/parser.go:87`、`692a5a9 internal/deepdoc/parser/pdf/parser.go:169`），页面选择器支持页范围（`692a5a9 internal/deepdoc/parser/pdf/parser.go:105`）；版面分析、OCR 识别与检测由原生 CGO 函数实现（`692a5a9 internal/deepdoc/native/dla.go:84`、`692a5a9 internal/deepdoc/native/ocr_rec.go:64`）。DeepDoc 以静态 onnxruntime 库形式注册到进程（`692a5a9 internal/server/deepdoc/register_cgo.go:49`），并注册推理预算（`692a5a9 internal/server/deepdoc/inference_budget.go:57`）。
5. **切分**：GeneralChunker 默认 512 token、分隔符 `["\n"]`（`692a5a9 internal/ingestion/component/chunker/general.go:62-66`），按 token 预算合并与拆分（`692a5a9 internal/ingestion/component/chunker/general.go:266`），支持重叠百分比与子分隔符配置（`692a5a9 internal/ingestion/component/chunker/general.go:83`、`692a5a9 internal/ingestion/component/chunker/general.go:86`）；底层切分算子处理句子边界与长度切分（`692a5a9 internal/parser/chunk/split.go:39`、`692a5a9 internal/parser/chunk/split.go:131`、`692a5a9 internal/parser/chunk/split.go:231`）。块结构以 `ChunkDoc` 为线格式契约（`692a5a9 internal/ingestion/component/schema/chunk_types.go:89`），退役字段被显式丢弃（`692a5a9 internal/ingestion/component/schema/chunk_types.go:239`、`692a5a9 internal/ingestion/component/schema/chunk_types.go:255`）。
6. **抽取、嵌入与知识编译**：Extractor 组件（`692a5a9 internal/ingestion/component/extractor.go`）调用 LLM 抽取；嵌入组件按 tokenizer 与模型上限截断/生成嵌入文本（`692a5a9 internal/ingestion/component/embed_chunk.go:31`、`692a5a9 internal/ingestion/component/embed_chunk.go:61`）；KnowledgeCompiler 组件按 `variant` 分派 structure/wiki/tree/mindmap（`692a5a9 internal/ingestion/component/knowledge_compiler/component.go:1-4`、`692a5a9 internal/ingestion/component/knowledge_compiler/component.go:69`），结构变体做超图抽取（`692a5a9 internal/ingestion/component/knowledge_compiler/structure/compile.go:15`、`692a5a9 internal/ingestion/component/knowledge_compiler/structure/compile.go:55`）。
7. **存储/索引**：所有文档引擎实现统一的 `DocEngine` 接口（`692a5a9 internal/engine/engine.go:44`），含块存储创建（`692a5a9 internal/engine/engine.go:49`）、检索（`692a5a9 internal/engine/engine.go:56`）、SQL 透传（`692a5a9 internal/engine/engine.go:82`）、KNN 打分（`692a5a9 internal/engine/engine.go:85`）。Elasticsearch 侧组装 knn 查询（`692a5a9 internal/engine/elasticsearch/chunk.go:1215`）、rank_feature 查询（`692a5a9 internal/engine/elasticsearch/chunk.go:1233`）与带 `boost = 1 - vectorSimilarityWeight` 的布尔分支（`692a5a9 internal/engine/elasticsearch/chunk.go:1169`）；Infinity 侧按向量维度命名索引列（`692a5a9 internal/engine/infinity/chunk.go:216`）。
8. **检索**：`RetrievalService.Retrieval` 校验权限并填充默认参数（`692a5a9 internal/service/nlp/retrieval.go:175`、`692a5a9 internal/service/nlp/retrieval.go:195-228`），在 rerank 模型存在时拒绝分页（`692a5a9 internal/service/nlp/retrieval.go:254`），随后走 `Search`（`692a5a9 internal/service/nlp/retrieval.go:857`）与 `scoreSearchResult`（`692a5a9 internal/service/nlp/retrieval.go:588`）：多引擎融合表达式（`692a5a9 internal/service/nlp/retrieval.go:761`、`692a5a9 internal/service/nlp/retrieval.go:777`，ES 权重常量 `"0.001,1"` 见 `692a5a9 internal/service/nlp/retrieval.go:799`）、`minMatch` 阈值（`692a5a9 internal/service/nlp/retrieval.go:801-805`）、模型重排与混合分（`692a5a9 internal/service/nlp/reranker.go:42`、`692a5a9 internal/service/nlp/reranker.go:139`、`692a5a9 internal/service/nlp/reranker.go:273`）、子块回查父块（`692a5a9 internal/service/nlp/retrieval.go:1218`）、回收已删除块（`692a5a9 internal/service/nlp/retrieval.go:1436`）、按租户构造索引名（`692a5a9 internal/service/nlp/retrieval.go:1546`）。模型重排前对分数做尺度归一（`692a5a9 internal/service/nlp/reranker.go:168`）。
9. **生成与引用**：`AsyncChat` 分阶段执行（`692a5a9 internal/service/chat_pipeline.go:333`）；第 1 阶段前按推理等级选择 agent 引擎（`692a5a9 internal/service/chat_pipeline.go:416-425`），无知识库且无联网时走 solo（`692a5a9 internal/service/chat_pipeline.go:463`）；检索阶段按开关执行（`692a5a9 internal/service/chat_pipeline.go:747`、`692a5a9 internal/service/chat_pipeline.go:927`），使用检索 failover（`692a5a9 internal/service/chat_pipeline.go:1021`）、子块回查（`692a5a9 internal/service/chat_pipeline.go:1078`）、图检索（`692a5a9 internal/service/chat_pipeline.go:1106`）和 agentic 编译块服务（`692a5a9 internal/service/chat_pipeline.go:1147`）；引用提示词在开启引用时加载（`692a5a9 internal/service/chat_pipeline.go:1239`），按 0.95 预算裁剪上下文（`692a5a9 internal/service/chat_pipeline.go:1288`）；知识块以 `[ID:i]` 格式编入 prompt（`692a5a9 internal/service/chat_pipeline.go:3039`），生成后再由 `decorateAnswer` 处理引用与聚合（`692a5a9 internal/service/chat_pipeline.go:3490`）。

### 2.2 核心模块、边界与接口

| 模块 | 职责与关键入口 | 锚点 |
| :--- | :--- | :--- |
| 服务入口 | 单进程/分角色启动、迁移前置、组件初始化、standalone 编排 | `692a5a9 cmd/ragflow_server.go:236`、`692a5a9 cmd/ragflow_server.go:479-497`、`692a5a9 cmd/ragflow_server.go:532` |
| 路由 | Gin 装配，公共组 `/health`、`/api/v1`、鉴权组 | `692a5a9 internal/router/router.go:136`、`692a5a9 internal/router/router.go:154`、`692a5a9 internal/router/router.go:162` |
| 摄取调度 | `Ingestor` 消费任务、对账、运行管道 | `692a5a9 internal/ingestion/service/ingestion_service.go:284`、`692a5a9 internal/ingestion/service/ingestion_service.go:1069` |
| 管道引擎 | Canvas DSL 编译、校验、执行；组件注册表 | `692a5a9 internal/ingestion/pipeline/pipeline.go:116`、`692a5a9 internal/ingestion/pipeline/pipeline.go:147`、`692a5a9 internal/ingestion/wire/wire.go:45` |
| 解析器 | 按类型/`parse_method` 分派；DeepDoc PDF 页级解析与原生推理 | `692a5a9 internal/ingestion/component/parser_dispatch.go:80`、`692a5a9 internal/parser/parser/parser_type.go:96`、`692a5a9 internal/deepdoc/parser/pdf/parser.go:87` |
| 切分 | `GeneralChunker` 与底层 `SplitOperator` | `692a5a9 internal/ingestion/component/chunker/general.go:62-66`、`692a5a9 internal/parser/chunk/split.go:131` |
| 分词 | BPE/SPM/WordPiece/datrie 与按 embedding 模型 token 上限 | `692a5a9 internal/tokenizer/bpe.go`、`692a5a9 internal/tokenizer/embedlimit.go`、`692a5a9 internal/tokenizer/embedding_token_limits.md` |
| 检索服务 | 参数默认值、融合、重排、子块、失败切换 | `692a5a9 internal/service/nlp/retrieval.go:175`、`692a5a9 internal/service/nlp/retrieval.go:588`、`692a5a9 internal/service/nlp/retrieval_failover.go:72` |
| 聊天管线 | 11 阶段编排、prompt 组装、引用修饰 | `692a5a9 internal/service/chat_pipeline.go:333`、`692a5a9 internal/service/chat_pipeline.go:3490` |
| 文档引擎 | `DocEngine` 接口与 8 个引擎常量 | `692a5a9 internal/engine/engine.go:33-40`、`692a5a9 internal/engine/engine.go:44` |
| 消息队列 | `MessageQueue` 接口、NATS 实现、编译租约 | `692a5a9 internal/engine/engine.go:130`、`692a5a9 internal/engine/engine.go:151`、`692a5a9 internal/engine/global.go:89-97` |
| Agent | Canvas 运行时组件（LLM 等）；agentic_rag 工具循环 | `692a5a9 internal/agent/canvas/runner.go`、`692a5a9 internal/agent/component/llm.go`、`692a5a9 internal/agentic_rag/agent.go:154` |
| 同步器 | 连接器注册、检查点、同步 runner | `692a5a9 internal/syncer/checkpoint_store.go:26`、`692a5a9 internal/syncer/sync_runner.go:79`、`692a5a9 internal/syncer/syncer.go:67` |
| 迁移 | 版本化步骤、legacy 基线、EE stub | `692a5a9 internal/migration/runner.go:53`、`692a5a9 internal/migration/runner.go:71`、`692a5a9 internal/ingestion/ingestor/stub.go:17` |

### 2.3 核心数据模型与 Schema

- **文档与知识库**：`Document` 以字符串主键存储，含 `parser_id`、`pipeline_id`、`pipeline_version_id`、`content_hash`（`692a5a9 internal/entity/document.go:26`、`692a5a9 internal/entity/document.go:31-33`、`692a5a9 internal/entity/document.go:63`）；`Knowledgebase` 以 JSON 列保存 `parser_config`（`692a5a9 internal/entity/dataset.go:104`、`692a5a9 internal/entity/dataset.go:128`）。
- **块契约**：摄取组件之间以 `ChunkDoc` 传递块（文本、类型、token 数、母块 `Mom`、标题/关键词/问题、位置、媒体引用、额外字段等，`692a5a9 internal/ingestion/component/schema/chunk_types.go:89`）；封装读取经 `GetChunks`（`692a5a9 internal/ingestion/component/schema/envelope.go:45`）。
- **索引命名与向量列**：向量列由维度生成（`q_<dim>_vec`），Infinity 建独立向量索引 `q_%d_vec_idx`（`692a5a9 internal/engine/infinity/chunk.go:216`），并以正则识别向量列（`692a5a9 internal/engine/infinity/chunk.go:497`）；数据集分块存储按租户索引名组织（`ragflow_<tenant>`，`692a5a9 internal/service/nlp/retrieval.go:1546`）。
- **ES 映射**：模板对 `*_vec` 字段使用 `scripted_sim`（自定义 IDF 脚本相似度，`692a5a9 conf/mapping.json:9`、`692a5a9 conf/mapping.json:76`），分片数 2、副本 0、刷新间隔 1000ms（`692a5a9 conf/mapping.json:4-6`）。
- **图/编译产物**：结构编译把实体/关系合并回上游块流，`knowledge_graph_kwd="graph"` 不再作为存储行（`692a5a9 internal/ingestion/component/knowledge_compiler/structure/structure.go:298-301`）；图检索由在线 `graph.Pipeline` 提供（`692a5a9 internal/service/graph/pipeline.go:79`、`692a5a9 internal/service/graph/pipeline.go:121`）。
- **数据库**：GORM 模型与迁移器拥有 MySQL/PostgreSQL schema（`692a5a9 AGENTS.md:92`）；桌面版以 SQLite `metadata.db` 替代 MySQL（`692a5a9 docs/develop/build_desktop_app.md:23`）。

### 2.4 存储 / 索引后端

| 角色 | 默认/支持 | 锚点/默认值 |
| :--- | :--- | :--- |
| 文档/向量引擎 | Elasticsearch（默认）、OpenSearch、Infinity、OceanBase、SeekDB、SereneDB、openGauss、Vastbase | 常量 `692a5a9 internal/engine/engine.go:33-40`；默认值 `692a5a9 docker/.env:23`、`692a5a9 conf/service_conf.yaml:51`；桌面仅 Infinity `692a5a9 internal/engine/backends_desktop.go:29-35` |
| 关系库 | MySQL（默认，`rag_flow`@localhost:3306）/ PostgreSQL / SQLite（桌面） | `692a5a9 conf/service_conf.yaml:30-35`；`692a5a9 docs/develop/build_desktop_app.md:23` |
| 缓存/检查点 | Kvrocks（默认，localhost:6379） | `692a5a9 conf/service_conf.yaml:92-96`、`692a5a9 docs/release_notes.md:73` |
| 消息队列 | NATS（JetStream，4222） | `692a5a9 conf/service_conf.yaml:97-99`、`692a5a9 docs/release_notes.md:72` |
| 对象存储 | MinIO/S3/OSS/GCS/内存 | `692a5a9 internal/storage/types.go:59`、`692a5a9 conf/service_conf.yaml:44-47` |
| 分析库 | ClickHouse（日志/统计可选） | `692a5a9 conf/service_conf.yaml:100-102` |
| 元数据存储 | 通过 `DocEngine` 的 metadata 方法 + ES/Infinity 映射文件 | `692a5a9 internal/engine/engine.go:44-85`、`692a5a9 conf/doc_meta_es_mapping.json` |
| 引擎切换规则 | 切换需备份并重建索引；OpenSearch 需 ≥2.19 与 Faiss 模板 | `692a5a9 docs/develop/switch_doc_engine.md:18`、`692a5a9 docs/develop/switch_doc_engine.md:42-44` |

### 2.5 扩展点、插件机制与部署形态

- **构建期裁剪**：企业功能通过 `//go:build ee` 文件与 `!ee` `stub.go` 配对（`692a5a9 AGENTS.md:67-69`、`692a5a9 internal/ingestion/ingestor/stub.go:17`、`692a5a9 internal/ingestion/ingestor/stub.go:31`）；桌面版通过 `desktop` tag 与 `*_desktop.go/*_default.go` 配对（`692a5a9 AGENTS.md:79-85`），文档引擎实现因此只有 Infinity（`692a5a9 internal/engine/backends_desktop.go:35`）。
- **解析器扩展**：`RegisterParseMethodFactory` 允许为文件类型+方法注册工厂（`692a5a9 internal/parser/parser/parser_type.go:70`）。
- **摄取组件/模板**：组件通过 `wire` 统一注册（`692a5a9 internal/ingestion/wire/wire.go:45`），内置模板由内嵌模板文件与注册表提供（`692a5a9 internal/ingestion/pipeline/builtin_registry.go:91`）；`Pipeline` 支持组件参数覆盖（`692a5a9 internal/ingestion/pipeline/pipeline.go:175`）。
- **Agent/工具**：Canvas 运行时定义组件与状态机（`692a5a9 internal/agent/canvas/canvas.go:63`、`692a5a9 internal/agent/canvas/runner.go`）；agentic_rag 按模板构造工具集（`692a5a9 internal/agentic_rag/config.go:42`、`692a5a9 internal/agentic_rag/config.go:227`），并通过 `KgService` 接口接图查询（`692a5a9 internal/agentic_rag/kg_service.go:130`、`692a5a9 internal/agentic_rag/kg_service.go:171`）。
- **部署形态**：Docker Compose（基础服务清单见 `692a5a9 docker/docker-compose-base.yml`，入口渲染配置并 exec 服务，`692a5a9 docker/entrypoint.sh:37-45`）；README 称默认 MySQL 镜像入口在启动 Admin/Syncer/Ingestor/API 前执行迁移（`692a5a9 README.md:204`）；单进程模式（`692a5a9 cmd/ragflow_server.go:479-511`）；桌面端以 pebbis/嵌入式 NATS/嵌入式 Infinity/versitygw/SQLite 替代外部服务（`692a5a9 docs/develop/build_desktop_app.md:19-23`）。

## 3. 决策记录（D1..D14）

### D1 服务端从 Python 全量重写为 Go，并删除 Python 服务端源码

- **决策**：API、检索、DeepDoc、Agent 运行时统一用 Go 实现，2026-09-28 删除 Python 服务端目录，保留 Python 客户端 SDK。
- **证据**：`692a5a9 AGENTS.md:19-21`、`692a5a9 AGENTS.md:6`、`692a5a9`（提交 70e9743ef，"RAGFlow go API server (#13240)"，2026-03-04，首次引入 go.mod 与 Go API server）、`692a5a9`（提交 562e02184，"Remove python source code (#20284)"，2026-09-28；同日 670e68872 继续删除组件，9-30 866575ce3 "Refactor: Delete rag (#20425)"）、`692a5a9 docs/release_notes.md:69`、`692a5a9 go.mod:3`。
- **作者声明的理由**：PR #13240 正文称该 PR "tracks progress of porting RAGFlow to Go" 并计划做 Python/Go 性能对比；v1.0.0-rc1 release notes 称 "This release marks a comprehensive rewrite of RAGFlow in Go"；AGENTS.md 写 "Treat legacy code as liability, not as a compatibility target."
- **从代码与历史推断的理由**：抹平 Python API 服务与 Go 引擎的跨进程边界；只有 Go 栈才能以 CGO 静态链接原生解析/推理库并产出单文件桌面端（`692a5a9 docs/develop/build_desktop_app.md:19-23`、`692a5a9 build.sh:72`）；测试统一为 Go 分层测试（`692a5a9 AGENTS.md:100-108`）。
- **主要保证的效果**：单一实现路径、单一语言栈、服务端与桌面端共用同一摄取/检索内核（`692a5a9 AGENTS.md:14`）。
- **相对弱化或放弃的效果**：旧 HTTP API 别名被移除（`692a5a9 docs/release_notes.md:85`）；1.0-rc1 明列已知限制：DeepDoc 仅 CPU、本地沙箱不再支持、Team/Me 权限未支持（`692a5a9 docs/release_notes.md:89-91`）；从 v0.27.2 的自动数据升级被描述为不可逆（`692a5a9 docs/release_notes.md:77`）。
- **证据强度**：直接证据。
- **反证检查**：并非完全"去 Python"——`sdk/python/` 仍是随版本发布的产品且 SDK 兼容性声明不受影响（`692a5a9 AGENTS.md:21`、`692a5a9 docs/release_notes.md:86`）。PR #13240 所称性能对比未在仓库内找到基准数据，性能收益属未验证声明。

### D2 默认单进程 standalone，同时保留按角色拆分与 `--migrate`

- **决策**：默认一个进程同时运行 admin/API/ingestor/syncer/chatter；拆分模式要求先执行 `--migrate`，且各角色有独立端口/服务名。
- **证据**：`692a5a9 cmd/ragflow_server.go:87`、`692a5a9 cmd/ragflow_server.go:161-163`、`692a5a9 cmd/ragflow_server.go:240-241`、`692a5a9 cmd/ragflow_server.go:375-378`、`692a5a9 cmd/ragflow_server.go:505-511`、`692a5a9 cmd/ragflow_server.go:580`、`692a5a9 docs/release_notes.md:20`。
- **作者声明的理由**：v1.1.0 说明 "Added a standalone single process mode that simplifies deployment and uses fewer resources."；提交 c8c79fe6b "refactor standalone server entry (#23074)"。
- **从代码与历史推断的理由**：桌面端与开源单机部署需要全进程内自洽；企业/多机部署仍可拆角色，沿用按端口与名字解析服务身份的逻辑（`692a5a9 internal/server/bootstrap/bootstrap.go:55`、`692a5a9 internal/server/bootstrap/bootstrap.go:77`）。
- **主要保证的效果**：最少容器数、一次迁移、简单启停；standalone 前台失败传播且 5 分钟启动超时可见（`692a5a9 cmd/ragflow_server.go:580`）。
- **相对弱化或放弃的效果**：角色隔离与独立扩缩容变成显式操作；拆分模式启动前多一步迁移（`692a5a9 cmd/ragflow_server.go:377`）。
- **证据强度**：直接证据。
- **反证检查**：未发现反证；拆分模式仍保留完整启动路径（`692a5a9 cmd/ragflow_server.go:479-497`）。

### D3 消息队列从 Redis 迁移到 NATS JetStream，租约与调度并存

- **决策**：任务队列改为 NATS；按优先级 lane 建持久消费者；知识编译使用可续租租约，MySQL 继续作为调度/状态记录。
- **证据**：`692a5a9 internal/engine/engine.go:130`、`692a5a9 internal/engine/engine.go:133-137`、`692a5a9 internal/engine/engine.go:151`、`692a5a9 internal/engine/global.go:89-97`、`692a5a9 internal/engine/nats/knowledgecompile.go:169`、`692a5a9 docs/release_notes.md:72`、`692a5a9`（提交 e96bc37d0，"Go: use NATS as the message queue (#15327)"，2026-06-12）。
- **作者声明的理由**：release notes 仅称 "Message queue: Migrated from Redis to NATS."；提交标题无展开说明——无更详细的理由声明。
- **从代码与历史推断的理由**：接口注释称 `InitConsumer` 忽略 subject、按版本为每个优先级 lane 建 durable consumer（社区单 lane，企业版自定义 lane，`692a5a9 internal/engine/engine.go:133-135`），说明其目标是多租户/多优先级调度而非简单广播；租约接口放在 MQ 引擎（`692a5a9 internal/engine/engine.go:151`）表明用消息系统承担编译去重。
- **主要保证的效果**：持久化投递、消费者可自愈、分等级吞吐与租约互斥。
- **相对弱化或放弃的效果**：运维需要 NATS 与 MySQL 双组件；队列状态与 DB 状态之间的一致性需应用层处理（分析者判断）。
- **证据强度**：行为为直接证据，理由为弱推断。
- **反证检查**：未发现 Redis 队列仍可选的配置分支；配置默认 `mq_type: 'nats'`（`692a5a9 conf/service_conf.yaml:116`）。

### D4 缓存/检查点切换为 Kvrocks 并默认 fail-fast

- **决策**：缓存与检查点后端由 Valkey/Redis 改为 Kvrocks，Go 侧默认后端绑定 Kvrocks 且不可用即快速失败。
- **证据**：`692a5a9 docs/release_notes.md:73`、`692a5a9 conf/service_conf.yaml:92-96`、`692a5a9 internal/engine/kvrocks/redis.go`、`692a5a9`（提交 a36615c6f，"Migrate cache backend from Valkey 8 to apache/kvrocks:2.16.0 (#19374)"，2026-09-11）、`692a5a9`（提交 7aa012fc5，"refactor(go): default Go cache/queue backend to Kvrocks and fail fast when down (#19804)"，2026-09-18）。
- **作者声明的理由**：无直接声明；仅有提交标题与 release notes "Kvrocks now serves as the backing store for both cache and checkpoints."
- **从代码与历史推断的理由**：Kvrocks 兼容 Redis 协议但磁盘持久化，更适合承载检查点；fail-fast 避免后端缺失时静默退化为内存态（分析者判断）。
- **主要保证的效果**：检查点/租约等状态可持久化并跨进程恢复。
- **相对弱化或放弃的效果**：外部 Kvrocks 实例成为必需依赖（桌面版以 pebbis 内嵌替代，`692a5a9 docs/develop/build_desktop_app.md:19`）。
- **证据强度**：行为为直接证据，理由为弱推断。
- **反证检查**：未发现保留 Valkey/Redis 默认后端的配置；桌面端通过 build tag 替换实现而非改回 Redis。

### D5 统一 `DocEngine` 接口支持 8 类文档引擎，默认 ES，桌面仅 Infinity

- **决策**：以 `DocEngine` 抽象块存储、检索、SQL 透传、KNN 打分、元数据存储等；开放 8 种引擎，默认 Elasticsearch，桌面版只链接嵌入式 Infinity。
- **证据**：`692a5a9 internal/engine/engine.go:33-40`、`692a5a9 internal/engine/engine.go:44`、`692a5a9 internal/engine/engine.go:49`、`692a5a9 internal/engine/engine.go:56`、`692a5a9 internal/engine/engine.go:82`、`692a5a9 internal/engine/engine.go:85`、`692a5a9 internal/engine/backends_default.go:47`、`692a5a9 internal/engine/backends_desktop.go:29-35`、`692a5a9 internal/engine/global.go:40`、`692a5a9 docs/develop/switch_doc_engine.md:16`、`692a5a9 docs/develop/switch_doc_engine.md:30`、`692a5a9 docker/.env:23`。
- **作者声明的理由**：文档声明默认 ES、切换引擎需重建索引、OpenSearch 需 ≥2.19 与 Faiss 模板（`692a5a9 docs/develop/switch_doc_engine.md:16-18`、`692a5a9 docs/develop/switch_doc_engine.md:42`）；PR #22697 说明桌面版用嵌入式 Infinity 替代其它检索引擎。
- **从代码与历史推断的理由**：大接口把不同存储家族塞进同一检索服务，但抽象边界并不完全封闭：服务层仍按引擎类型分支（`692a5a9 internal/service/nlp/retrieval.go:639`）并为 ES/Infinity 构造各自的融合表达式（`692a5a9 internal/service/nlp/retrieval.go:777-799`），说明真实目标更接近"兼容多种可选的向量/全文后端"而非完全一致的语义抽象（分析者判断）。
- **主要保证的效果**：部署可选后端、既有 ES 用户零迁移，桌面端可删掉外部引擎。
- **相对弱化或放弃的效果**：跨引擎检索语义一致性与性能可比性减弱（融合权重/阈值仍由服务层和引擎共同决定）；Infinity 存在部分通配投影限制（`692a5a9 internal/engine/infinity/chunk.go:1111`）。
- **证据强度**：直接证据（设计），强推断（代价）。
- **反证检查**：ES 侧 `vector_similarity_weight` 需从 FusionExpr 反向提取（`692a5a9 internal/engine/elasticsearch/chunk.go:1105`），印证接口泄漏；各引擎分数口径在 `scoreSearchResult` 中分别处理（`692a5a9 internal/service/nlp/retrieval.go:639-703`）。

### D6 混合召回打分：向量 + 词项 + rank_feature，可选模型重排；rerank 时禁止分页

- **决策**：默认 `VectorSimilarityWeight=0.3`、`SimilarityThreshold=0.2`、`KNNTopK=1024`、`KNNNumCandidates=2048`、`RerankCandidatesCount=64`、`RankFeature={"pagerank_fea":10.0}`；rerank 存在时拒绝 `page>1`；ES 融合权重硬编码为 `"0.001,1"`。
- **证据**：`692a5a9 internal/service/nlp/retrieval.go:195-228`、`692a5a9 internal/service/nlp/retrieval.go:254`、`692a5a9 internal/service/nlp/retrieval.go:588`、`692a5a9 internal/service/nlp/retrieval.go:761-805`、`692a5a9 internal/service/nlp/reranker.go:42`、`692a5a9 internal/service/nlp/reranker.go:139`、`692a5a9 internal/service/nlp/reranker.go:168`、`692a5a9 internal/service/nlp/reranker.go:273`、`692a5a9 internal/service/nlp/reranker.go:870`、`692a5a9 conf/mapping.json:9`、`692a5a9 conf/mapping.json:76`。
- **作者声明的理由**：代码注释直接写明多处"镜像 Python 参考实现"：`minMatch` 镜像 `rag/nlp/search.py`（`692a5a9 internal/service/nlp/retrieval.go:801`）、重排混合公式镜像 `rag/nlp/search.py`（`692a5a9 internal/service/nlp/reranker.go:99`、`692a5a9 internal/service/nlp/reranker.go:152`）、分数归一化镜像 `rag/llm/rerank_model.py`（`692a5a9 internal/service/nlp/reranker.go:152`）。
- **从代码与历史推断的理由**：保留 Python 时代的检索数值行为以兼容历史数据集/评测；rerank 只对 top-64 候选做二次打分以控制 LLM/rerank 成本，因而与分页互斥（分析者判断）。
- **主要保证的效果**：关键词与向量双路召回并可在服务层统一调权；可接入第三方 rerank 模型并归一化跨驱动分数量纲（`692a5a9 internal/service/nlp/reranker.go:125-126`）。
- **相对弱化或放弃的效果**：rerank 场景无法分页；候选上限（1024/2048/10000，`692a5a9 internal/service/nlp/retrieval.go:161-163`）约束召回深度；ES 关键词分依赖 Lucene scripted_sim 脚本（`692a5a9 conf/mapping.json:9`）。
- **证据强度**：直接证据。
- **反证检查**：reranker 注释指出 NVIDIA 返回负值原始分数需 min-max 归一（`692a5a9 internal/service/nlp/reranker.go:125-126`、`692a5a9 internal/service/nlp/reranker.go:168`），说明跨模型尺度并未统一；`RerankStandard` 与 ES/Infinity 分支打分路径不同（`692a5a9 internal/service/nlp/retrieval.go:639-703`、`692a5a9 internal/service/nlp/reranker.go:214`）。

### D7 DeepDoc 以内嵌 CGO 原生 Go 实现，默认 CPU，可切换推理后端

- **决策**：版面分析/OCR/检测/表格识别改为 Go 进程内 CGO 调用静态原生库（`deepdoc/native`），以 `RegisterNativeDeepDoc` 注册，默认本地 CPU 推理，并支持按解析器 setup 选择默认 URL/进程内/租户注册实例。
- **证据**：`692a5a9 internal/deepdoc/native/dla.go:84`、`692a5a9 internal/deepdoc/native/ocr_rec.go:64`、`692a5a9 internal/deepdoc/native/inference_config.go:47`、`692a5a9 internal/deepdoc/native/inference_config.go:83`、`692a5a9 internal/deepdoc/native/session_pool.go:169`、`692a5a9 internal/server/deepdoc/register_cgo.go:49`、`692a5a9 internal/server/deepdoc/inference_budget.go:57`、`692a5a9 cmd/ragflow_server.go:465`、`692a5a9 README.md:206`、`692a5a9 docs/release_notes.md:89`、`692a5a9`（提交 2761fcb37，"feat: route DeepDoc PDF parsing to selectable inference backends (#23307)"，2026-12-08）。
- **作者声明的理由**：PR #23307 正文称按文件解析器 setup 的 `deepdoc_instance_id` 选择启动 URL/内置进程内/租户注册实例，默认仍为进程内；README 注明 1.0 开源版 DeepDoc 用 CPU 推理；rc1 把 CPU-only 列为已知问题。
- **从代码与历史推断的理由**：把原 Python DeepDoc 服务内嵌以去掉独立部署与网络 RPC，同时保留外部推理实例的扩展口；静态 onnxruntime 与预算控制支撑多并发下的线程隔离（`692a5a9 internal/server/deepdoc/register_cgo.go:49`、`692a5a9 internal/server/deepdoc/inference_budget.go:57`、`692a5a9 internal/deepdoc/native/inference_config.go:83`）。
- **主要保证的效果**：单进程即可完成深度文档解析，无 GPU 也能运行；推理并发/线程可配置（`692a5a9 conf/service_conf.yaml:133`）。
- **相对弱化或放弃的效果**：CPU 吞吐受限、CGO/静态库提升构建门槛（`692a5a9 build.sh:72`）；Docker 镜像不支持 macOS（`692a5a9 docs/develop/build_docker_image.mdx:37`）。
- **证据强度**：直接证据。
- **反证检查**：README 与 release notes 均明确 CPU 限制，与"可切换后端"并不矛盾但说明 1.0 的默认路径仍无 GPU；未找到仓库内 CPU/GPU 性能对比数据。

### D8 摄取流水线统一为组件化 Canvas DSL，旧 parser_id 仅保留别名

- **决策**：所有摄取走组件 DAG（File → Parser → Chunker → Extractor → Tokenizer 等），内置模板注册；历史 `parser_id`（如 `naive`）只做别名映射到内置模板。
- **证据**：`692a5a9 internal/ingestion/pipeline/pipeline.go:116`、`692a5a9 internal/ingestion/pipeline/pipeline.go:147`、`692a5a9 internal/ingestion/pipeline/pipeline.go:241`、`692a5a9 internal/ingestion/pipeline/builtin_registry.go:17`、`692a5a9 internal/ingestion/pipeline/builtin_registry.go:91`、`692a5a9 internal/ingestion/pipeline/builtin_registry.go:144-150`、`692a5a9 internal/ingestion/wire/wire.go:45`、`692a5a9 internal/ingestion/component/parser.go:170`、`692a5a9 docs/release_notes.md:62`、`692a5a9`（提交 b75e195f2，"feat(parser): unify BuiltIn and Pipeline parser selection into one dropdown (#20603)"，2026-10-09）。
- **作者声明的理由**：PR #20603 标题声明统一 BuiltIn 与 Pipeline 解析器选择为同一入口；别名注释说明 `naive` 是历史默认解析器，其行为"now lives in the generic builtin template"（`692a5a9 internal/ingestion/pipeline/builtin_registry.go:145-147`）；AGENTS 写 "Prefer deletion over shims"（`692a5a9 AGENTS.md:7`）。
- **从代码与历史推断的理由**：旧系统同时存在 dataset 级 parser 配置与 Pipeline DSL 两条路径，统一为组件运行时后，历史行为以模板数据保留而非代码分叉（分析者判断）。
- **主要保证的效果**：一套执行引擎、模板可编辑/可版本化、解析与切分行为一致（rc2 同时统一了 12 个内置解析器，`692a5a9 docs/release_notes.md:62`）。
- **相对弱化或放弃的效果**：简单切分也经过 canvas 运行时；通过旧 parser_id 直连的分支行为本质上是模板默认值，差异只能靠模板维护。
- **证据强度**：直接证据（统一入口/别名），强推断（取舍）。
- **反证检查**：`parser_id` 与 `pipeline_id` 仍并存于 `Document` 结构（`692a5a9 internal/entity/document.go:31-33`），说明迁移期保留双字段而不是彻底删旧列。

### D9 Go 侧统一 Tokenizer 与 embedding 模型 token 上限表

- **决策**：在 Go 内提供 BPE（cl100k/Llama/Qwen/metaspace）、SPM、WordPiece、datrie 等分词器，并为各 embedding 模型维护 token 上限，chunk 大小以 token 计。
- **证据**：`692a5a9 internal/tokenizer/bpe.go`、`692a5a9 internal/tokenizer/bpe_loader.go`、`692a5a9 internal/tokenizer/spm.go`、`692a5a9 internal/tokenizer/datrie.go`、`692a5a9 internal/tokenizer/embedlimit.go`、`692a5a9 internal/tokenizer/embedding_token_limits.md`、`692a5a9 internal/ingestion/component/chunker/general.go:64`、`692a5a9 internal/ingestion/component/chunker/general.go:266`、`692a5a9 internal/ingestion/component/embed_chunk.go:31`、`692a5a9 internal/ingestion/component/embed_chunk.go:61`。
- **作者声明的理由**：无直接声明（未找到解释"为何自实现分词器"的注释或提交说明）。
- **从代码与历史推断的理由**：删除 Python 服务后必须保留 Python 时代 tiktoken/transformers 的计数语义；chunk 预算与嵌入截断需同一套 Go 计数（`692a5a9 internal/ingestion/component/chunker/general.go:266`、`692a5a9 internal/ingestion/component/embed_chunk.go:31`），否则会产生超限请求或切分偏移（分析者判断）。
- **主要保证的效果**：无 Python 运行时依赖即可按模型上限切块/编码；离线单元测试可验证（存在 golden 测试文件 `692a5a9 internal/tokenizer/bpe_metaspace_golden_test.go`）。
- **相对弱化或放弃的效果**：需自行维护多种分词算法与模型上限清单，正确性依赖与外部实现的兼容测试。
- **证据强度**：强推断。
- **反证检查**：无文档说明 tokenizer 与 HuggingFace/tiktoken 的等价边界；只能从测试文件名看出有对比性测试，未见对外声明。

### D10 引用采用 prompt 编号 `[ID:i]` 注入 + 服务端修饰

- **决策**：将召回块以 `[ID:i]`（i 为 prompt 内的块序号）注入上下文，通过 `citation_prompt.md` 约束引用格式与触发条件，生成后由服务端解析/重写引用并据此过滤文档聚合。
- **证据**：`692a5a9 internal/service/chat_pipeline.go:1239`、`692a5a9 internal/service/chat_pipeline.go:3039`、`692a5a9 internal/service/chat_pipeline.go:3490`、`692a5a9 internal/rag/prompts/citation_prompt.md:6`、`692a5a9 internal/rag/prompts/citation_prompt.md:9`、`692a5a9 internal/rag/prompts/citation_prompt.md:16`、`692a5a9 internal/rag/prompts/citation_prompt.md:39`、`692a5a9 internal/agentic_rag/citations.go:51`、`692a5a9 internal/agentic_rag/citations.go:82`、`692a5a9 internal/agentic_rag/citations.go:502`、`692a5a9 README.md:121`。
- **作者声明的理由**：引用提示词要求逐条引用、"Maximum 4 citations per sentence"、禁止引用 `<context>` 外内容，并强制对定量/时间/因果/比较/定义/归因/预测/争议/列举类陈述引用（`692a5a9 internal/rag/prompts/citation_prompt.md:6-27`）。
- **从代码与历史推断的理由**：块编号绑定 prompt 内位置而非全局 chunk id，服务端在 `decorateAnswer` 中按注册表把编号还原为块/文档并过滤 `doc_aggs`（`692a5a9 internal/service/chat_pipeline.go:3490`、`692a5a9 internal/agentic_rag/citations.go:502`）；agentic 路径还包含 `RewriteProvenance` 重写来源编号（`692a5a9 internal/agentic_rag/citations.go:82`）。
- **主要保证的效果**：回答中的引用可回到具体块与文档；引用缺失场景可被服务端识别与清理（分析者判断，依据 `decorateAnswer` 与 agentic citations 的存在）。
- **相对弱化或放弃的效果**：引用质量主要依赖模型遵循 prompt；块编号是位置性的，重排/裁剪上下文时必须同步维护编号映射（分析者判断）。
- **证据强度**：直接证据（机制）。
- **反证检查**：未找到解码期强制引用或逐句文本对齐核验；`ChatPipelineService.decorateAnswer` 之外未发现对每条引用做原典逐字回投的机制（结论为分析者判断）。

### D11 Agentic RAG 分成两套引擎：1–4 级走 harness 图，5 级走 eino-ADK Agent；新增 per-dialog 模型 failover

- **决策**：推理等级 1–4 使用内部 harness 图检索，等级 5 切换到 `internal/agentic_rag` 工具循环 Agent；对话可配置 `llm_setting.failover_llm_ids` 做模型级联降级。
- **证据**：`692a5a9 internal/service/chat_pipeline.go:416-425`、`692a5a9 internal/service/chat_pipeline.go:1147`、`692a5a9`（提交 98b48a085，"Port agentic RAG to Go, expose it as a chat mode, and add per-dialog failover (#20503)"，2026-10-02）、`692a5a9 internal/agentic_rag/agent.go:154`、`692a5a9 internal/agentic_rag/agent.go:185`、`692a5a9 internal/agentic_rag/config.go:42`、`692a5a9 internal/agentic_rag/config.go:227`、`692a5a9 internal/agentic_rag/compiled_serve.go:357`、`692a5a9 internal/agentic_rag/decision_judge.go:269`、`692a5a9 internal/agentic_rag/kg_service.go:130`、`692a5a9 docs/release_notes.md:45`、`692a5a9 docs/release_notes.md:57`、`692a5a9 internal/entity/models/llm.go:96`、`692a5a9 internal/entity/models/llm.go:146`、`692a5a9 go.mod:33`。
- **作者声明的理由**：PR #20503 正文称 "levels 1-4 and level 5 are not the same agent. Levels 1-4 go through internal/rag/agentic-rag (the harness graph) ... level 5 switches engines outright to internal/agentic_rag"；failover 使用粘性游标与 30 秒整链冷却（`692a5a9 internal/entity/models/llm.go:96`）；rc2 宣布 Agentic 模式替代 Low/Medium/High/Ultra 级别（`692a5a9 docs/release_notes.md:57`）；rc3 引入证据充分性决策模型（`692a5a9 docs/release_notes.md:45`）。
- **从代码与历史推断的理由**：工具循环（块检索、编译知识、图查询）比固定 harness 更适合复杂问题，但成本与可控性较差，因此按等级分流；failover 用于缓解外部 LLM 稳定性与限流（分析者判断）。
- **主要保证的效果**：多步工具调用、编译知识直供（`692a5a9 internal/agentic_rag/compiled_serve.go:357`）、模型链容错。
- **相对弱化或放弃的效果**：两套 Agent 引擎并存导致行为/能力不一致；循环上限 120 次（`692a5a9 internal/agentic_rag/agent.go:154`）与外部模型工具调用协议形成隐式约束；第三个框架 `internal/harness` 仍未接入 OSS 入口（`692a5a9 AGENTS.md:53`）。
- **证据强度**：直接证据（作者明确区分两套引擎）。
- **反证检查**：PR 正文本身承认两套引擎不是同一个 agent；`AGENTS.md` 又存在未接入的 `internal/harness`，说明 Agent 框架仍在收敛中。

### D12 用编译期 build tag 切分 OSS/企业版与桌面版，而非运行时开关

- **决策**：企业能力以 `*_ee.go` + `!ee` `stub.go` 在编译期裁剪；桌面产品以 `desktop` tag 单独链接嵌入式依赖，不经过企业 stub 体系。
- **证据**：`692a5a9 AGENTS.md:67-76`、`692a5a9 AGENTS.md:79-85`、`692a5a9 internal/ingestion/ingestor/stub.go:17`、`692a5a9 internal/ingestion/ingestor/stub.go:31`、`692a5a9 internal/migration/v000005_version_schema_backfill_ee_stub.go:1`、`692a5a9 internal/engine/backends_desktop.go:35`、`692a5a9 docs/develop/build_desktop_app.md:19-23`、`692a5a9`（提交 2c15dfcda，"Feat: RAGFlow desktop (#22697)"，2026-11-26）。
- **作者声明的理由**：AGENTS 写明 "Enterprise-only code lives in the downstream enterprise repository, never here"；"The `desktop` build tag selects the single-process desktop product, not an edition"；PR #22697 概述用 SQLite 替 MySQL、pebbis 替 Kvrocks、嵌入式 NATS、嵌入式 Infinity、versitygw 替 MinIO。
- **从代码与历史推断的理由**：编译期切分保持开源核心可读、避免企业分支散布；桌面端用嵌入式依赖换取零外部服务的单文件交付（分析者判断）。
- **主要保证的效果**：清晰的许可/代码边界；桌面端无需 Docker。
- **相对弱化或放弃的效果**：OSS 构建中相关能力退化为 stub（rc1 明确 Team/Me 权限未支持，`692a5a9 docs/release_notes.md:91`）；桌面端只有 Infinity 后端（`692a5a9 internal/engine/backends_desktop.go:29-35`）。
- **证据强度**：直接证据。
- **反证检查**：未发现运行时 license 判断或 ee 代码内联；`AGENTS.md` 要求同时验证 `-tags desktop` 构建（`692a5a9 AGENTS.md:85`）。

### D13 Knowledge Compilation 组件把图/树/维基编译为产物而非在线存储行

- **决策**：KnowledgeCompiler 作为摄取组件按 `variant` 产出 structure/wiki/tree/mindmap 四类知识结构；结构抽取的实体/关系合并进块流，不再写 `knowledge_graph_kwd="graph"` 存储行；agent 侧通过编译产物服务供块。
- **证据**：`692a5a9 internal/ingestion/component/knowledge_compiler/component.go:1-4`、`692a5a9 internal/ingestion/component/knowledge_compiler/component.go:44`、`692a5a9 internal/ingestion/component/knowledge_compiler/component.go:69`、`692a5a9 internal/ingestion/component/knowledge_compiler/structure/compile.go:15`、`692a5a9 internal/ingestion/component/knowledge_compiler/structure/compile.go:55`、`692a5a9 internal/ingestion/component/knowledge_compiler/structure/structure.go:298-301`、`692a5a9 internal/agentic_rag/compiled_serve.go:357`、`692a5a9 docs/release_notes.md:171-176`、`692a5a9 docs/basics/agent_context_engine.md:34`。
- **作者声明的理由**：组件包注释说明单一组件分派四个知识编译变体（`692a5a9 internal/ingestion/component/knowledge_compiler/component.go:1-4`）；`structure.go` 注释说明移除 graph blob 行"also saves one embedding call per compile"（`692a5a9 internal/ingestion/component/knowledge_compiler/structure/structure.go:298-301`）；v0.27.0 release notes 称引入 Knowledge Compilation 生成 Wikis、Graphs、Trees、PageIndex、Mind Maps、Timelines、Skills，并弃用 GraphRAG/RAPTOR（`692a5a9 docs/release_notes.md:171-176`）。
- **从代码与历史推断的理由**：把重型图/树结构前置到摄取时编译，查询时直接服务产物，避免每次检索都做图展开；同时减少存储行与嵌入次数（分析者判断）。
- **主要保证的效果**：预编译知识结构可被 agent 复用；减少在线图计算与向量写入。
- **相对弱化或放弃的效果**：编译期成本与产物时效依赖重编译；图实体不再作为普通可检索块存在（除产品流输出外）；在线图检索路径仍并存（`692a5a9 internal/service/graph/pipeline.go:79`、`692a5a9 internal/service/graph/pipeline.go:121`）。
- **证据强度**：直接证据。
- **反证检查**：结构抽取依赖 LLM（`692a5a9 internal/ingestion/component/knowledge_compiler/structure/compile.go:55`），质量与成本受模型影响；v0.27.0 弃用 GraphRAG/RAPTOR 与组件注释中的历史遗留（tree/raptor 文件仍在）并存，说明旧路径有残留。

### D14 数据库迁移由 Go 服务独占：编号步骤 + 历史基线 + 版本表

- **决策**：迁移器以版本号为序执行编号步骤，首次以 "Historical database baseline" 记录基线版本，`NeedsMigration` 检测版本差；standalone 在启动前自动执行，拆分模式要求先 `--migrate`。
- **证据**：`692a5a9 internal/migration/runner.go:19`、`692a5a9 internal/migration/runner.go:30`、`692a5a9 internal/migration/runner.go:53`、`692a5a9 internal/migration/runner.go:71`、`692a5a9 internal/migration/runner.go:103`、`692a5a9 internal/migration/legacy.go:11`、`692a5a9 cmd/ragflow_server.go:370-381`、`692a5a9 internal/migration/v000005_version_schema_backfill_ee_stub.go:1`、`692a5a9 docs/release_notes.md:77`。
- **作者声明的理由**：迁移器注释把基线标为 "Historical database baseline"；帮助文本写 "Run --migrate before starting individual services."（`692a5a9 cmd/ragflow_server.go:172`）；rc1 说明从 v0.27.2 自动升级且不可逆。
- **从代码与历史推断的理由**：Python 服务被删后需在 Go 内重新拥有 schema 迁移；多数据库方言 + 企业扩展（EE stub）要求步骤级编号与可插拔钩子（分析者判断）。
- **主要保证的效果**：版本可检测、步骤有序、standalone 开箱即用；企业版可在同一步骤下用 ee 文件替换回填逻辑。
- **相对弱化或放弃的效果**：跨大版本升级路径受限（要求先到 v0.27.2，`692a5a9 docs/release_notes.md:80`）；拆分模式额外一步前置操作。
- **证据强度**：直接证据。
- **反证检查**：`NeedsMigration` 对"新于应用的数据库版本"处理与 `--not-check-database` 开关的存在（`692a5a9 cmd/ragflow_server.go:86`）表明版本检测可被绕过，存在回退操作风险。

## 4. 统一维度分析

1. **文档摄取与理解**：摄取按文件类型 + `parse_method` 选择解析器（`692a5a9 internal/parser/parser/parser_type.go:43`、`692a5a9 internal/parser/parser/parser_type.go:96`、`692a5a9 internal/ingestion/component/parser_dispatch.go:50-80`）；PDF 走 DeepDoc 页级管线（`692a5a9 internal/deepdoc/parser/pdf/parser.go:87`、`692a5a9 internal/deepdoc/parser/pdf/parser.go:169`），版面与 OCR 由原生 CGO 模型完成（`692a5a9 internal/deepdoc/native/dla.go:84`、`692a5a9 internal/deepdoc/native/ocr_rec.go:64`）；Office 文档走 DOCX/PPTX/XLSX/CSV 等专用解析器（`692a5a9 internal/parser/parser/doc_parser.go:65`、`692a5a9 internal/parser/parser/csv_parser.go:60`），并支持只提取文本的 `TextOnly` 路径（`692a5a9 internal/parser/parser/parser_type.go:37`）。
2. **切分策略**：通用切分以 token 预算为目标（默认 512 token），默认分隔符只有换行，子分隔符/重叠可配（`692a5a9 internal/ingestion/component/chunker/general.go:62-66`、`692a5a9 internal/ingestion/component/chunker/general.go:83-86`）；底层算子按句边界（中英文标点与换行）与长度切分（`692a5a9 internal/parser/chunk/split.go:131`、`692a5a9 internal/parser/chunk/split.go:134`、`692a5a9 internal/parser/chunk/split.go:231`）；块带有母块、上下文、标题/关键词、问题等可选字段（`692a5a9 internal/ingestion/component/schema/chunk_types.go:89`），结构化切分器以模板方式提供（`692a5a9 internal/ingestion/pipeline/builtin_registry.go:21`）。
3. **实体 / 关系 / 图构建**：结构编译以超图抽取产出实体与关系并合并回块流（`692a5a9 internal/ingestion/component/knowledge_compiler/structure/compile.go:55`），不再写图存储行（`692a5a9 internal/ingestion/component/knowledge_compiler/structure/structure.go:298-301`）；在线图检索仍有独立 Pipeline（`692a5a9 internal/service/graph/pipeline.go:79`、`692a5a9 internal/service/graph/pipeline.go:121`），agentic 通过 `KgService` 接口访问图（`692a5a9 internal/agentic_rag/kg_service.go:130`、`692a5a9 internal/agentic_rag/kg_service.go:171`）。v0.27.0 引入的 Knowledge Compilation 把图/树/维基纳入同一编译框架（`692a5a9 docs/release_notes.md:171-176`）。
4. **检索与查询模式**：默认混合检索加权融合：向量权重 0.3、相似度阈值 0.2、KNN 候选 2048、rerank 候选 64、PageRank 特征权重 10（`692a5a9 internal/service/nlp/retrieval.go:195-228`）；ES/Infinity 用各自的 FusionExpr 实现（`692a5a9 internal/service/nlp/retrieval.go:761-805`）；重排由模型分与词/向量分加权（`692a5a9 internal/service/nlp/reranker.go:42`、`692a5a9 internal/service/nlp/reranker.go:139`），`HybridSimilarity`/`TokenSimilarity` 留在 Go 侧供多引擎复用（`692a5a9 internal/service/nlp/reranker.go:273`、`692a5a9 internal/service/nlp/reranker.go:314`、`692a5a9 internal/service/nlp/query_builder.go:674`）。此外支持子块回查父块（`692a5a9 internal/service/nlp/retrieval.go:1218`）、图检索（`692a5a9 internal/service/chat_pipeline.go:1106`）、联网检索分支、agentic 工具循环检索（`692a5a9 internal/agentic_rag/config.go:227`）。
5. **存储与索引**：`DocEngine` 统一 8 类文档引擎（`692a5a9 internal/engine/engine.go:33-40`、`692a5a9 internal/engine/engine.go:44`），默认 ES（`692a5a9 docker/.env:23`），桌面仅嵌入式 Infinity（`692a5a9 internal/engine/backends_desktop.go:29-35`）；向量列按维度命名（`692a5a9 internal/engine/infinity/chunk.go:216`），ES 用 `scripted_sim` 保留 IDF 型词项打分（`692a5a9 conf/mapping.json:9`、`692a5a9 conf/mapping.json:76`）；关系数据在 MySQL/PG（`692a5a9 conf/service_conf.yaml:30-35`），缓存/检查点在 Kvrocks（`692a5a9 conf/service_conf.yaml:92-96`），对象在 MinIO/S3/OSS/GCS（`692a5a9 internal/storage/types.go:59`），MQ 在 NATS（`692a5a9 conf/service_conf.yaml:97-99`）。
6. **引用与溯源**：引用块在 prompt 中带 `[ID:i]` 编号（`692a5a9 internal/service/chat_pipeline.go:3039`），引用规则由专有提示词约束（`692a5a9 internal/rag/prompts/citation_prompt.md:6-27`），生成后由 `decorateAnswer` 与 agentic `ResolveCitations` 解析编号并映射文档（`692a5a9 internal/service/chat_pipeline.go:3490`、`692a5a9 internal/agentic_rag/citations.go:502`）；来源重写支持跨阶段保持编号一致（`692a5a9 internal/agentic_rag/citations.go:82`）。引用编号为 prompt 内位置序号，不是持久 chunk id。
7. **增量更新**：解析入口按文档加锁并可重跑/清理旧结果（`692a5a9 internal/service/document/document_parse.go:60`、`692a5a9 internal/service/document/document_parse.go:131`）；文档表保留 `content_hash`（`692a5a9 internal/entity/document.go:63`）；外部数据源通过 Syncer 连接器框架增量同步，并保存同步检查点（`692a5a9 internal/syncer/checkpoint_store.go:26`、`692a5a9 internal/syncer/sync_runner.go:79`、`692a5a9 internal/syncer/syncer.go:67`）；Ingestor 用对账器与任务重试处理失败任务（`692a5a9 internal/ingestion/service/ingestion_service.go:265-272`、`692a5a9 internal/ingestion/service/ingestion_service.go:322-323`）。
8. **成本与可扩展性**：并发默认非常保守：ingestor 并发 worker 1、页并发 2、推理并发 1、编译器池 0（`692a5a9 conf/service_conf.yaml:120`、`692a5a9 conf/service_conf.yaml:124`、`692a5a9 conf/service_conf.yaml:133`、`692a5a9 conf/service_conf.yaml:125`）；推理线程由核数与并发预算推导（`692a5a9 internal/server/deepdoc/inference_budget.go:57`、`692a5a9 internal/deepdoc/native/inference_config.go:83`）。检索侧以 1024/2048/10000 上限与 rerank top-64 控成本（`692a5a9 internal/service/nlp/retrieval.go:161-163`、`692a5a9 internal/service/nlp/retrieval.go:228`）；`compiled_serve` 限制服务块数（`692a5a9 internal/agentic_rag/compiled_serve.go:103`）。横向扩展通过拆分角色与 NATS 多 lane 实现（`692a5a9 cmd/ragflow_server.go:87`、`692a5a9 internal/engine/engine.go:133-135`）。
9. **多模态**：图片解析带 OCR 开关判断（`692a5a9 internal/ingestion/component/parser.go:351`），媒体物化/分派与图片上传为独立组件逻辑（`692a5a9 internal/ingestion/component/media_dispatch.go`、`692a5a9 internal/ingestion/component/media_materialize.go`、`692a5a9 internal/ingestion/component/image_ocr.go`）；音频解析器存在（`692a5a9 internal/parser/parser/audio_parser.go:45`），Vision 提示词模板存在（`692a5a9 internal/rag/prompts/vision_llm_describe_prompt.md`、`692a5a9 internal/rag/prompts/vision_llm_figure_describe_prompt.md`）；PDF 中的图像/表格由解析器识别后进入块流（`692a5a9 internal/deepdoc/parser/pdf/parser.go:169`）。
10. **部署与依赖**：Docker Compose 支持 ES/OpenSearch/Infinity/OceanBase/SeekDB/SereneDB/openGauss/Vastbase 与 MySQL/Kvrocks/NATS/MinIO/ClickHouse 等组合（`692a5a9 docker/docker-compose-base.yml`、`692a5a9 docker/.env:42`），服务端口 9380/9381/9382（`692a5a9 docker/.env:281-287`）；默认 MySQL 镜像入口自动迁移（`692a5a9 README.md:204`）；单进程模式与桌面端减少外部依赖（`692a5a9 docs/release_notes.md:20`、`692a5a9 docs/develop/build_desktop_app.md:19-23`）；构建需要 CGO 静态工具链（`692a5a9 build.sh:72`、`692a5a9 go.mod:3`），Docker 镜像不支持 macOS（`692a5a9 docs/develop/build_docker_image.mdx:37`）。

## 5. 设计哲学（分析者判断）

> 以下均为分析者判断，基于跨模块锚点推理，并标注证据强度。

1. **"一条路径优先，旧行为数据化而非代码分叉"**：删除 Python 服务（`692a5a9 AGENTS.md:19-21`）、把 `naive` 等旧解析器降格为别名（`692a5a9 internal/ingestion/pipeline/builtin_registry.go:144-150`）、统一 12 个内置解析器与 Pipeline 解析器（`692a5a9 docs/release_notes.md:62`）、移除旧 API 别名（`692a5a9 docs/release_notes.md:85`）。强推断：维护者把重复路径视为负债（`692a5a9 AGENTS.md:6-10`），宁可破坏兼容也要收束实现面。
2. **"把 Python 参考实现当行为规格，逐行迁移数值语义"**：检索阈值/融合注释反复写 "mirrors Python"（`692a5a9 internal/service/nlp/retrieval.go:801`、`692a5a9 internal/service/nlp/reranker.go:99`、`692a5a9 internal/service/nlp/reranker.go:152`），并按引擎分别复刻打分路径（`692a5a9 internal/service/nlp/retrieval.go:639-703`）。直接证据：迁移期目标是行为等价，再逐步扩展（agentic、知识编译）。
3. **"能进进程就进进程，外部组件尽量少"**：DeepDoc 原生化并注册到进程（`692a5a9 cmd/ragflow_server.go:465`、`692a5a9 internal/server/deepdoc/register_cgo.go:49`）、默认单进程（`692a5a9 cmd/ragflow_server.go:507`）、桌面版把所有中间件替换为嵌入式实现（`692a5a9 docs/develop/build_desktop_app.md:19-23`）。强推断：目标用户是自托管/桌面用户，运维复杂度优先级高于水平扩展的极致弹性。
4. **"检索是可配置的多路打分，而非黑盒单路"**：向量权重、阈值、KNN 候选、rerank 候选、RankFeature 都作为请求参数与默认值暴露（`692a5a9 internal/service/nlp/retrieval.go:193-228`），并保留子块→父块回查与排名特征（`692a5a9 internal/service/nlp/retrieval.go:1218`、`692a5a9 internal/engine/elasticsearch/chunk.go:1233`）。强推断：检索质量被视为"可调参数问题"，而不是端到端学习问题。
5. **"知识先编译、再服务给 Agent"**：KnowledgeCompiler 组件（`692a5a9 internal/ingestion/component/knowledge_compiler/component.go:76`）、`CompiledServeChunks`（`692a5a9 internal/agentic_rag/compiled_serve.go:357`）、"Agent Context Engine" 叙事（`692a5a9 docs/basics/agent_context_engine.md:34-36`）。强推断：团队把 RAG 视作 Agent 的"知识核心"基础设施，而不是最终产品。
6. **"用编译期切分管理复杂度"**：ee/desktop 两套 build tag 拆分（`692a5a9 AGENTS.md:67-85`）。直接证据：他们拒绝在运行时用 feature flag 或共享包内条件分支。

## 6. 项目灵魂

**灵魂设计一：文档结构感知的解析 + 模板化摄取流水线（DeepDoc → 组件 DAG）**

- 证据链：DeepDoc 页级解析与原生版面/OCR（`692a5a9 internal/deepdoc/parser/pdf/parser.go:87`、`692a5a9 internal/deepdoc/native/dla.go:84`、`692a5a9 internal/deepdoc/native/ocr_rec.go:64`）→ Parser 组件按类型/方法分派（`692a5a9 internal/ingestion/component/parser_dispatch.go:80`）→ GeneralChunker 以 token 预算与分隔符切分（`692a5a9 internal/ingestion/component/chunker/general.go:62-66`）→ Canvas DSL 编排与内置模板（`692a5a9 internal/ingestion/pipeline/pipeline.go:116`、`692a5a9 internal/ingestion/pipeline/builtin_registry.go:17`）。
- **分析者判断**：如果拿掉这套结构感知解析与模板化切分，RAGFlow 就退化为普通"PDF 抽文本 + 固定字数切块"的 RAG 框架，其 "Quality in, quality out" 的定位（`692a5a9 README.md:98`）与几乎所有解析/切分决策都失去依据。理由：解析器注册、切分模板、块契约字段（母块/标题/关键词/问题/位置）都围绕"保留文档结构"设计（`692a5a9 internal/ingestion/component/schema/chunk_types.go:89`、`692a5a9 internal/ingestion/pipeline/builtin_registry.go:21`）。

**灵魂设计二：可调权重的混合召回融合 + 块编号引用溯源**

- 证据链：默认参数（`692a5a9 internal/service/nlp/retrieval.go:195-228`）→ 多引擎融合表达式（`692a5a9 internal/service/nlp/retrieval.go:761-799`）→ 重排归一与混合分（`692a5a9 internal/service/nlp/reranker.go:42`、`692a5a9 internal/service/nlp/reranker.go:139`、`692a5a9 internal/service/nlp/reranker.go:168`）→ `[ID:i]` 注入与引用提示（`692a5a9 internal/service/chat_pipeline.go:3039`、`692a5a9 internal/rag/prompts/citation_prompt.md:6`）→ 服务端引用修饰（`692a5a9 internal/service/chat_pipeline.go:3490`）。
- **分析者判断**：拿掉混合打分与引用编号，RAGFlow 与"向量库 + ChatGPT"的差别只剩解析器；"多路召回 + 融合重排 + 可追溯引用"是其问答体验与可审计性的核心。理由：README 将 "Grounded citations" 与 "fused re-ranking" 列为核心特性（`692a5a9 README.md:121`、`692a5a9 README.md:134`），且检索层代码体量（retrieval.go 1795 行、reranker.go 1038 行）在服务层中占比最高。

## 7. 补充

### 项目定位与适用边界

- 定位：自托管深度文档 RAG + Agent 平台；核心优势是深度文档解析（DeepDoc）、模板化切分、混合检索与引用、知识编译与 agentic 检索（`692a5a9 README.md:98-135`、`692a5a9 README.md:109`、`692a5a9 README.md:115`）。
- 适用边界：默认 CPU 推理 DeepDoc，无 GPU 时解析成本高（`692a5a9 README.md:206`、`692a5a9 docs/release_notes.md:89`）；单进程模式面向轻量/桌面，生产多角色需显式拆分（`692a5a9 cmd/ragflow_server.go:87`）；跨大版本升级仅支持从 v0.27.2 起自动迁移且不可逆（`692a5a9 docs/release_notes.md:77-80`）；网络工具/Agent 工具执行依赖外部 LLM 与工具服务（`692a5a9 internal/agentic_rag/config.go:227`）。

### 版本 / 维护节奏

| 时间 | 事件 | 锚点 |
| :--- | :--- | :--- |
| 2023-12-12 | 首提交 | `692a5a9`（93f90bad6，"Initial commit"） |
| 2026-03-04 | Go API server 启动（#13240） | `692a5a9`（70e9743ef） |
| 2026-06-12 | Go 化 Agent、NATS 替代 Redis MQ（#15327） | `692a5a9`（e96bc37d0） |
| 2026-09-11 / 09-18 | Valkey→Kvrocks（#19374）；默认缓存/队列绑定 Kvrocks fail-fast（#19804） | `692a5a9`（a36615c6f、7aa012fc5）、`692a5a9 docs/release_notes.md:73` |
| 2026-09-28 ~ 09-30 | 删除 Python 服务端源码（#20284、#20289、#20425） | `692a5a9`（562e02184、670e68872、866575ce3） |
| 2026-09-29 | v1.0.0-rc1：Go 重写预览版 | `692a5a9 docs/release_notes.md:65-69` |
| 2026-10-02 | Agentic RAG 迁 Go + per-dialog failover（#20503） | `692a5a9`（98b48a085） |
| 2026-10-09 | 统一 BuiltIn 与 Pipeline 解析器（#20603） | `692a5a9`（b75e195f2） |
| 2026-10-16 / 10-30 | rc2（Agentic 替代四档、统一 12 解析器）；rc3（决策模型、Categorize） | `692a5a9 docs/release_notes.md:57-62`、`692a5a9 docs/release_notes.md:45` |
| 2026-11-06 | v1.0.0 GA | `692a5a9 docs/release_notes.md:23` |
| 2026-11-26 | 桌面端（#22697） | `692a5a9`（2c15dfcda） |
| 2026-12-02 / 12-08 | standalone 入口重构（#23074）；DeepDoc 推理后端可选（#23307） | `692a5a9`（c8c79fe6b、2761fcb37） |
| 2026-12-07 | v1.1.0（单进程、12 模型 Provider、PaddleOCR-VL） | `692a5a9 docs/release_notes.md:12-20` |
| 2026-12-16 | HEAD（#23707 embedding failover in compiler） | `692a5a9`（692a5a950） |

### 关键取舍矩阵

| 保证 | 相对弱化 | 锚点 |
| :--- | :--- | :--- |
| 单一 Go 实现与单二进制交付 | Python 生态扩展、旧 API 别名、沙箱、Team/Me 权限 | `692a5a9 AGENTS.md:19-21`、`692a5a9 docs/release_notes.md:85-91` |
| 单进程易部署 | 角色隔离与独立扩缩容需手动拆分 | `692a5a9 cmd/ragflow_server.go:87`、`692a5a9 docs/release_notes.md:20` |
| 多文档引擎可选 | 检索语义不完全统一、切换需重建索引 | `692a5a9 internal/engine/engine.go:33-40`、`692a5a9 docs/develop/switch_doc_engine.md:18` |
| 混合召回可调权 | rerank 与分页互斥、召回深度有上限 | `692a5a9 internal/service/nlp/retrieval.go:254`、`692a5a9 internal/service/nlp/retrieval.go:161-163` |
| 进程内 DeepDoc | CPU-only、CGO 与静态库构建门槛 | `692a5a9 README.md:206`、`692a5a9 build.sh:72` |
| 组件化管道与模板 | 复杂运行时用于简单切分；模板需同步历史行为 | `692a5a9 internal/ingestion/pipeline/pipeline.go:241`、`692a5a9 internal/ingestion/pipeline/builtin_registry.go:144-150` |
| 引用可回溯 | 依赖模型遵循 prompt；位置编号易受上下文裁剪影响 | `692a5a9 internal/rag/prompts/citation_prompt.md:9`、`692a5a9 internal/service/chat_pipeline.go:1288` |
| Agentic 多步检索 | 两套 Agent 引擎并存、循环上限与成本 | `692a5a9 internal/service/chat_pipeline.go:416-425`、`692a5a9 internal/agentic_rag/agent.go:154` |

### 已知局限（来自代码/文档/release notes）

- DeepDoc 仅支持 CPU（`692a5a9 docs/release_notes.md:89`、`692a5a9 README.md:206`）。
- 本地沙箱不再支持（`692a5a9 docs/release_notes.md:90`）；Team/Me 权限模型未支持（`692a5a9 docs/release_notes.md:91`）。
- Docker 镜像不支持 macOS（`692a5a9 docs/develop/build_docker_image.mdx:37`）。
- 从 v0.27.2 升级自动且不可逆（`692a5a9 docs/release_notes.md:77`）。
- 启用 rerank 时不允许分页（`692a5a9 internal/service/nlp/retrieval.go:254`）。
- ES 融合权重是硬编码常量 `"0.001,1"`（`692a5a9 internal/service/nlp/retrieval.go:799`）。
- Infinity 无法对部分通配向量列投影（`692a5a9 internal/engine/infinity/chunk.go:1111`）。
- `internal/harness` 图形化 Agent 框架尚未接入 OSS 入口（`692a5a9 AGENTS.md:53`）。
- 结构编译移除了图存储行（`692a5a9 internal/ingestion/component/knowledge_compiler/structure/structure.go:298-301`），在线图检索依赖独立 pipeline 与编译产物两条路径。
- Skill 相关映射文件存在（如 `692a5a9 conf/skill_es_mapping.json`）而能力边界在 OSS/EE 之间由 build tag 决定（`692a5a9 AGENTS.md:67-76`）。

### 值得借鉴 / 不可照搬

- **值得借鉴**：把解析器/切分器/编译器做成可注册组件 + DSL 模板（`692a5a9 internal/ingestion/pipeline/pipeline.go:116`、`692a5a9 internal/ingestion/wire/wire.go:45`）；检索层把 `min_match`、权重、候选数显式化并保留子块→父块回查（`692a5a9 internal/service/nlp/retrieval.go:801-805`、`692a5a9 internal/service/nlp/retrieval.go:1218`）；引用按 prompt 编号 + 服务端修饰（`692a5a9 internal/service/chat_pipeline.go:3039`、`692a5a9 internal/service/chat_pipeline.go:3490`）；用编译产物降低在线图计算（`692a5a9 internal/agentic_rag/compiled_serve.go:357`）；构建期版本切分控制开源/商业边界（`692a5a9 AGENTS.md:67-85`）。
- **不可照搬**：服务层按引擎类型分支并硬编码 Fusion 权重（`692a5a9 internal/service/nlp/retrieval.go:639`、`692a5a9 internal/service/nlp/retrieval.go:799`），跨后端移植需重写；rerank 与分页互斥是可用性折损（`692a5a9 internal/service/nlp/retrieval.go:254`）；同时维护 harness、agentic_rag 与未接入的 harness 框架（`692a5a9 internal/service/chat_pipeline.go:416-425`、`692a5a9 AGENTS.md:53`）带来分叉风险；CGO 静态库 + build tags 让构建链复杂（`692a5a9 build.sh:72`、`692a5a9 AGENTS.md:75`）。

## 8. 证据索引

- **基线与入口**：`692a5a9 AGENTS.md:14`、`692a5a9 AGENTS.md:19-21`、`692a5a9 AGENTS.md:53`、`692a5a9 AGENTS.md:67-85`、`692a5a9 cmd/ragflow_server.go:87`、`692a5a9 cmd/ragflow_server.go:236`、`692a5a9 cmd/ragflow_server.go:370-381`、`692a5a9 cmd/ragflow_server.go:465`、`692a5a9 cmd/ragflow_server.go:479-511`、`692a5a9 internal/router/router.go:136`、`692a5a9 internal/server/bootstrap/bootstrap.go:55`、`692a5a9 go.mod:3`、`692a5a9 go.mod:33`。
- **摄取/解析/切分**：`692a5a9 internal/ingestion/pipeline/pipeline.go:116`、`692a5a9 internal/ingestion/pipeline/pipeline.go:241`、`692a5a9 internal/ingestion/pipeline/builtin_registry.go:17`、`692a5a9 internal/ingestion/pipeline/builtin_registry.go:144-150`、`692a5a9 internal/ingestion/wire/wire.go:45`、`692a5a9 internal/ingestion/component/parser.go:170`、`692a5a9 internal/ingestion/component/parser.go:486`、`692a5a9 internal/ingestion/component/parser_dispatch.go:80`、`692a5a9 internal/parser/parser/parser_type.go:96`、`692a5a9 internal/deepdoc/parser/pdf/parser.go:87`、`692a5a9 internal/deepdoc/native/dla.go:84`、`692a5a9 internal/deepdoc/native/ocr_rec.go:64`、`692a5a9 internal/ingestion/component/chunker/general.go:62-66`、`692a5a9 internal/parser/chunk/split.go:131`、`692a5a9 internal/ingestion/component/schema/chunk_types.go:89`、`692a5a9 internal/tokenizer/embedlimit.go`。
- **存储/索引/消息**：`692a5a9 internal/engine/engine.go:33-40`、`692a5a9 internal/engine/engine.go:44`、`692a5a9 internal/engine/engine.go:130-151`、`692a5a9 internal/engine/backends_default.go:47`、`692a5a9 internal/engine/backends_desktop.go:29-35`、`692a5a9 internal/engine/elasticsearch/chunk.go:1105`、`692a5a9 internal/engine/elasticsearch/chunk.go:1169`、`692a5a9 internal/engine/elasticsearch/chunk.go:1233`、`692a5a9 internal/engine/infinity/chunk.go:216`、`692a5a9 internal/engine/infinity/chunk.go:1111`、`692a5a9 conf/mapping.json:9`、`692a5a9 conf/service_conf.yaml:51-59`、`692a5a9 conf/service_conf.yaml:92-99`、`692a5a9 internal/storage/types.go:59`、`692a5a9 internal/entity/document.go:26`、`692a5a9 internal/entity/dataset.go:128`、`692a5a9 internal/migration/runner.go:19-103`。
- **检索/重排**：`692a5a9 internal/service/nlp/retrieval.go:161-163`、`692a5a9 internal/service/nlp/retrieval.go:175`、`692a5a9 internal/service/nlp/retrieval.go:195-228`、`692a5a9 internal/service/nlp/retrieval.go:254`、`692a5a9 internal/service/nlp/retrieval.go:588`、`692a5a9 internal/service/nlp/retrieval.go:761-805`、`692a5a9 internal/service/nlp/retrieval.go:1218`、`692a5a9 internal/service/nlp/retrieval.go:1436`、`692a5a9 internal/service/nlp/retrieval.go:1546`、`692a5a9 internal/service/nlp/reranker.go:42`、`692a5a9 internal/service/nlp/reranker.go:139`、`692a5a9 internal/service/nlp/reranker.go:168`、`692a5a9 internal/service/nlp/reranker.go:273`、`692a5a9 internal/service/nlp/reranker.go:870`、`692a5a9 internal/service/nlp/query_builder.go:674`。
- **生成/引用/Agent**：`692a5a9 internal/service/chat_pipeline.go:333`、`692a5a9 internal/service/chat_pipeline.go:416-425`、`692a5a9 internal/service/chat_pipeline.go:927`、`692a5a9 internal/service/chat_pipeline.go:1021`、`692a5a9 internal/service/chat_pipeline.go:1078`、`692a5a9 internal/service/chat_pipeline.go:1106`、`692a5a9 internal/service/chat_pipeline.go:1147`、`692a5a9 internal/service/chat_pipeline.go:1239`、`692a5a9 internal/service/chat_pipeline.go:1288`、`692a5a9 internal/service/chat_pipeline.go:3039`、`692a5a9 internal/service/chat_pipeline.go:3490`、`692a5a9 internal/rag/prompts/citation_prompt.md:6-27`、`692a5a9 internal/agentic_rag/agent.go:154`、`692a5a9 internal/agentic_rag/citations.go:51-82`、`692a5a9 internal/agentic_rag/citations.go:502`、`692a5a9 internal/agentic_rag/compiled_serve.go:357`、`692a5a9 internal/agentic_rag/decision_judge.go:269`、`692a5a9 internal/agentic_rag/kg_service.go:130`、`692a5a9 internal/service/graph/pipeline.go:121`、`692a5a9 internal/entity/models/llm.go:96`。
- **知识编译/同步**：`692a5a9 internal/ingestion/component/knowledge_compiler/component.go:1-4`、`692a5a9 internal/ingestion/component/knowledge_compiler/structure/compile.go:55`、`692a5a9 internal/ingestion/component/knowledge_compiler/structure/structure.go:298-301`、`692a5a9 internal/syncer/checkpoint_store.go:26`、`692a5a9 internal/syncer/sync_runner.go:79`。
- **历史/文档**：`692a5a9`（70e9743ef）、`692a5a9`（e96bc37d0）、`692a5a9`（a36615c6f）、`692a5a9`（7aa012fc5）、`692a5a9`（562e02184）、`692a5a9`（670e68872）、`692a5a9`（866575ce3）、`692a5a9`（98b48a085）、`692a5a9`（b75e195f2）、`692a5a9`（2c15dfcda）、`692a5a9`（c8c79fe6b）、`692a5a9`（2761fcb37）、`692a5a9`（692a5a950）、`692a5a9 docs/release_notes.md:20`、`692a5a9 docs/release_notes.md:45`、`692a5a9 docs/release_notes.md:57-62`、`692a5a9 docs/release_notes.md:69-77`、`692a5a9 docs/release_notes.md:84-91`、`692a5a9 README.md:98-135`、`692a5a9 docs/develop/build_desktop_app.md:19-23`、`692a5a9 docs/develop/switch_doc_engine.md:16-44`、`692a5a9 docs/basics/agent_context_engine.md:34-36`。

## 9. 自检记录

- **锚点校验**：运行 `python E:\File\self\github\ardea\docs\research\repos\verify_anchors.py --repos-dir E:\File\self\github\ardea\repos E:\File\self\github\ardea\docs\research\repos\ragflow.md`，结果见交付回复（目标 fail=0）；脚本仅校验提交/路径/行号存在性，语义自查另行进行：逐条核对了每个锚点行文本是否支撑对应句子（通过 `python` 读取 HEAD 文件并打印该行确认）。
- **提交主题核对**：关键提交通过 `git log -1 --format=%H%x09%ad%x09%an%x09%s` 确认 hash、日期、作者、标题；PR 编号仅在 `gh pr view <n> --repo infiniflow/ragflow` 返回了对应标题/正文时引用（#13240、#20284、#20503、#22697、#23307 等）。
- **覆盖边界**：见第 0 节；核心链路（入口 → 摄取 → 解析/切分 → 嵌入/编译 → 存储/索引 → 检索 → 生成）已读代码；多引擎实现、连接器逐个、前端、桌面壳、SDK、handler CRUD、harness 未逐行覆盖；对这些部分的判断属于抽样推断。
- **未验证事项**：无运行期基准（性能/吞吐/召回质量）数据；对作者"性能对比"声明（PR #13240）未在仓库内找到数据；Agentic 工具循环与引用质量的实际效果未运行验证；模型提供商支持列表与 `conf/models/` 内容只看了发布说明与目录。
- **文档篇幅**：正文 0–9 节按 METHODOLOGY 固定结构组织，锚点统一使用快照短 hash `692a5a9`（HEAD `692a5a950a5791b2ea9e34fd4ee91314d546f63c`）。
