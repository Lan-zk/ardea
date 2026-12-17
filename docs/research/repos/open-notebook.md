# open-notebook 深度分析

## 0. 分析基准与覆盖范围

| 字段 | 值 |
| :--- | :--- |
| 仓库 URL | https://github.com/lfnovo/open-notebook.git |
| 默认分支 | `main`（快照时） |
| HEAD commit | `109b137aed1385e4a0d2de691b9f725d7d75c16e`（短 hash `109b137`） |
| HEAD 提交时间 | 2026-12-16T20:55:09-03:00 |
| 提交总数 / 首个提交 | 1241；`bcd260a` 2024-10-21 "Initial commit with all features" |
| 克隆日期 | 2026-12-17 |
| 克隆方式 | `git clone --filter=blob:none`（部分克隆：完整提交历史，blob 按需拉取；非浅克隆） |
| 历史覆盖 | 完整提交历史至 HEAD；未 deepen/截断 |
| 分析日期 | 2026-12-17 |

**已读核心目录/文件**

- 文档与规范：`VISION.md`、`AGENTS.md`、`open_notebook/AGENTS.md`、`frontend/AGENTS.md`、`docs/7-DEVELOPMENT/architecture.md`、`design-principles.md`、`content-processing.md`、`podcasts.md`、`credentials.md`（摘要级）、`docs/2-CORE-CONCEPTS/ai-context-rag.md`、`docs/5-CONFIGURATION/mcp-integration.md`、`docs/7-DEVELOPMENT/decisions/` 下 ADR-001/002/003/004/006/007/008/009/013/014/015/016 与 PDR-001/002、`CHANGELOG.md` 头部、`README.md` 定位段落。
- 入口与 API 层：`api/main.py`、`api/auth.py`、`api/middleware.py`、`api/models.py`（关键模型）、`api/command_service.py`、`api/credentials_service.py`（函数级 grep）、`api/routers/{sources,chat,search,source_chat,notebooks,models}.py`（关键路径）、`api/routers/{config,settings,commands,podcasts,credentials,embedding}.py`（抽样/清单级）。
- 领域与数据层：`open_notebook/domain/{base,notebook,transformation,credential,content_settings}.py`、`open_notebook/database/repository.py`、`migrations/` 全部 1–29 号迁移头部 + 1/19/20/24 全文。
- 图/命令/AI/工具层：`open_notebook/graphs/{chat,ask,source,source_chat,transformation,prompt}.py`、`commands/{source,embedding,podcast}_commands.py`、`commands/__init__.py`、`open_notebook/ai/{provision,models,provider_registry,key_provider}.py`、`open_notebook/podcasts/models.py`、`open_notebook/utils/{chunking,context_builder,embedding,error_classifier,encryption,checkpointing}.py`、`open_notebook/config.py`。
- 提示词与部署：`prompts/` 全部 10 个模板、`docker-compose.yml`、`Dockerfile`、`Makefile`、`supervisord.conf`、`.github/workflows/test.yml`。
- 前端：目录树、`frontend/package.json`、`notebooks/[id]/page.tsx`、`use-notebook-chat.ts`（context_config 构造）、SSE 路由与 hooks 的 grep 抽样、测试文件清单。
- 历史：`git log` 月度分布与 tag 序列、近期 50 提交、关键路径 `git log`（`commands/__init__.py`、`open_notebook/database/repository.py`）、`git log --grep` 检索 stream/scope/embed/context/insight；`gh pr view` 核对失败（编号均非 PR，未引用）。

**抽样方式**：沿“摄取 API → source graph → content-core → chunk/embed → SurrealDB schema/fn → 检索/Ask/Chat → 生成（transformation/note/podcast）→ 前端消费”主链路逐层读源码；非主链路（provider 发现细节、TTS/STT 具体 provider、i18n、样式、测试用例全文）按配置或接口抽样。基于抽样的整体性结论均在文中标注为推断。

**未覆盖 / 未验证**：未运行任何服务、测试或迁移；未逐条读 `tests/` 99 个后端测试文件与前端 54 个测试；未逐一读 `api/credentials_service.py` 1247 行、`open_notebook/ai/model_discovery.py` 1104 行全文；未读 SurrealDB 运维文档与线上性能数据；未验证 SurrealDB v2 在真实数据规模下的检索质量/延迟；未检查 license 兼容性细节。PR/issue 编号仅引用 VISION/ADR 源文档中已出现的编号（`#372`、`#712`、`#878` 等），未通过 GitHub 二次核实。

## 1. 一页速览

**一句话本质**：一个自托管的 NotebookLM 替代品，用“笔记本—资料—洞察/笔记”三层知识对象、单库 SurrealDB 与可切换的多 provider 模型，把“读资料、问资料、生成播客”做成 REST API 驱动的 Web 应用；设计明确定位为“研究助手 + 平台”，不做文档编辑器、文件存储或通用聊天机器人（`109b137 VISION.md:9`，`109b137 VISION.md:23-28`）。

- **定位**：privacy-focused、self-hosted、provider-agnostic（`109b137 VISION.md:9`，`109b137 VISION.md:36-37`）；当前 posture 是“先把 basics 做稳，再扩新界面”（`109b137 VISION.md:51-53`）；单用户优先、多用户兼容（`109b137 VISION.md:59`，`109b137 docs/7-DEVELOPMENT/decisions/PDR-001-single-user-first.md:13`）。
- **技术栈**：Python 3.12 + FastAPI 5055 + LangGraph 图 + `surreal-commands` worker；SurrealDB v2 单库；Next.js（App Router、React 19、TanStack Query、Zustand）前端；模型访问全部经 Esperanto，内容抽取全部经 Content Core，播客经 podcast-creator（`109b137 AGENTS.md:9`，`109b137 docs/7-DEVELOPMENT/architecture.md:29-34`，`109b137 docs/7-DEVELOPMENT/decisions/ADR-002-external-libraries.md:17-21`）。
- **部署形态**：Docker Compose（SurrealDB 仅绑 `127.0.0.1:8000`，应用暴露 8502 UI / 5055 API，加密 key 默认占位值需改，见 `109b137 docker-compose.yml:3`、`109b137 docker-compose.yml:18`、`109b137 docker-compose.yml:29-30`、`109b137 docker-compose.yml:37-38`）；单镜像 supervisord 起 api+worker+frontend，`-single` 镜像额外内置 SurrealDB（`109b137 Makefile:95-101`，`109b137 docs/7-DEVELOPMENT/architecture.md:34`）。
- **维护节奏**：2024-10 首提交，2025-10 “Version 1”（`b7e656a` 2025-10-18，见 `109b137`）后加速；v1.16.0 于 2026-11-29（`CHANGELOG.md`），近半年月均 80–140 提交；Conventional Commits、每 PR 迁移文件、每项用户可见改动写 CHANGELOG（`109b137 AGENTS.md:34-35`，`109b137 docs/7-DEVELOPMENT/decisions/ADR-006-migration-granularity.md`）。

## 2. 架构设计

### 2.1 数据流总览（摄取 → 解析/切分 → 抽取/嵌入 → 存储/索引 → 检索 → 生成）

1. **摄取**：`POST /api/sources` 支持 link/upload/text；上传写 `UPLOADS_FOLDER`，link 先过 `validate_url()`，upload 的 `file_path` 必须位于 uploads 目录内（LFI 防护），并预检文件类型以免排入注定失败的后台任务（`109b137 api/routers/sources.py:665-714`，`109b137 api/routers/sources.py:877-925`）。源按 `async_processing` 走两路：异步先落库（占位标题、先挂到 notebook）再提交 `process_source` 命令，返回 status=`new`（`109b137 api/routers/sources.py:717-801`）；同步用 `execute_command_sync` 在线程池执行，5 分钟超时（`109b137 api/routers/sources.py:804-875`）。创建前可调 `/sources/check-duplicates` 按 URL/内容哈希/文件名查重（`109b137 api/routers/sources.py:468-492`）。
2. **解析**：`source_graph` 的 `content_process` 读取 `ContentSettings`（文档引擎 auto/docling/simple、URL 引擎 auto/firecrawl/jina/crawl4ai/simple、OCR/公式/vision 开关），按需配置 STT，然后调用 Content Core `extract_content(url, file_path, content, config)`；空内容转为永久性 `ValueError`（`109b137 open_notebook/graphs/source.py:196-346`，`109b137 open_notebook/domain/content_settings.py:8-72`）。`save_source` 写入 asset/full_text，仅当标题仍是占位值时才覆盖，并在 `embed=True` 时调用 `source.vectorize()`（`109b137 open_notebook/graphs/source.py:349-386`，`109b137 open_notebook/domain/notebook.py:420-447`）。
3. **抽取**：`trigger_transformations` 对勾选的 transformation 并行 fan-out，`transform_content` 调 `run_transformation`，结果以 `source.add_insight(transformation.title, output)` 落入 `source_insight` 并自动提交 `embed_insight`（`109b137 open_notebook/graphs/source.py:389-432`，`109b137 open_notebook/graphs/transformation.py:27-104`，`109b137 commands/embedding_commands.py:445-538`）。
4. **切分 / 嵌入**：`embed_source_command` 先删旧嵌入（幂等），按扩展名+启发式判断内容类型，用类型感知 splitter 切成 token 计数的块（默认 400 token、15% overlap、最小 5 token），分批 50 调 `generate_embeddings`，逐条写 `source_embedding`；部分失败会清理已写行（`109b137 commands/embedding_commands.py:324-442`，`109b137 open_notebook/utils/chunking.py:33-57`，`109b137 open_notebook/utils/chunking.py:418-494`，`109b137 open_notebook/utils/embedding.py:27-48`）。笔记保存后自动提交 `embed_note`（`109b137 open_notebook/domain/notebook.py:768-801`）。
5. **存储 / 索引**：SurrealDB 表 `source`/`source_embedding`/`source_insight`/`note`/`notebook`/`chat_session`/`transformation`/`model`/`credential`/播客 profile 与 episode；关系边 `reference`（source→notebook）、`artifact`（note→notebook）、`refers_to`（chat_session→notebook/source）；检索是库内两个 SurrealQL 函数 `fn::text_search`（BM25）与 `fn::vector_search`（余弦相似度）（`109b137 open_notebook/database/migrations/1.surrealql:1-178`，`109b137 docs/7-DEVELOPMENT/architecture.md:53-77`）。聊天历史不在 SurrealDB，而在 SQLite 检查点文件（`109b137 open_notebook/config.py:10`，`109b137 docs/7-DEVELOPMENT/architecture.md:32`）。
6. **检索**：Search 页面可直接走 `POST /api/search`（text 或 vector，均支持 notebook 范围）（`109b137 api/routers/search.py:25-74`）；Ask 走 plan-and-execute 图：策略模型产出 ≤若干 search term，按 term `Send` 并行，每个 term 只做 `vector_search(term, 10, True, True, notebook_ids=...)`，再写局部答案，最后综合成带引用的最终答案（`109b137 open_notebook/graphs/ask.py:114-196`，`109b137 open_notebook/graphs/ask.py:136-142`）；notebook chat **不做检索**，由前端把源/笔记的上下文级别（not in / insights / full content）交给 `POST /api/chat/context`，后端用 `build_notebook_context` 拼装（`109b137 frontend/src/lib/hooks/use-notebook-chat.ts:172-212`，`109b137 api/routers/chat.py:721-746`，`109b137 open_notebook/utils/context_builder.py:262-359`）。
7. **生成**：notebook chat 单节点图，`provision_langchain_model(..., "chat", max_tokens=8192, streaming=True)`，经 `HybridSqliteSaver` 存检查点；SSE 端点 `/api/chat/execute/stream` 从图内 `astream(stream_mode="messages")` 转发 token（`109b137 open_notebook/graphs/chat.py:42-87`，`109b137 api/routers/chat.py:442-446`，`109b137 docs/7-DEVELOPMENT/decisions/ADR-015-graph-streamed-chat-turns.md:11-19`）。Source chat 类似但用 50,000 token 预算裁剪单 source 全文+insights，仍是同步节点绕行（`109b137 open_notebook/graphs/source_chat.py:78-105`，`109b137 open_notebook/graphs/source_chat.py:84-87`）。播客由 worker 上的 `generate_podcast_command` 调用 podcast-creator 生成 outline→transcript→音频（`109b137 commands/podcast_commands.py:147-502`）。
8. **引用**：prompt 约定模型用 record ID 标注 `[source:...]`/`[note:...]`/`[insight:...]`，前端 remark 插件把标记转成链接；Ask 每个 query prompt 限定“只能引用本次提供的 ID”（`109b137 prompts/chat/system.jinja:33-49`，`109b137 prompts/ask/query_process.jinja:48-51`，`109b137 docs/7-DEVELOPMENT/decisions/ADR-016-citation-rendering-remark-plugin.md`）。

### 2.2 核心模块、边界与接口

| 层 | 位置 | 职责与关键入口 |
| :--- | :--- | :--- |
| 启动/装配 | `api/main.py` | lifespan 等库+自动迁移，CORS/密码/体积中间件，异常→HTTP 映射，注册 22 个 `/api` router（`109b137 api/main.py:119-125`，`109b137 api/main.py:224-276`，`109b137 api/main.py:369-458`，`109b137 api/main.py:462-485`） |
| HTTP 路由 | `api/routers/*.py` | 薄路由，直接调 domain 与 `repo_*`；跨路由逻辑才放 `api/*_service.py`（`109b137 open_notebook/AGENTS.md`） |
| 领域模型 | `open_notebook/domain/{base,notebook}.py` | `ObjectModel` 通用 CRUD/关系/校验，`Notebook`/`Source`/`Note`/`ChatSession` 领域行为（`109b137 open_notebook/domain/base.py:34`，`109b137 open_notebook/domain/notebook.py:450-471`） |
| 数据库 | `open_notebook/database/repository.py` | 每次调用新建/关闭 `AsyncSurreal`（无连接池）；`repo_query/create/relate/update/insert`；`apply_database_defaults` 让 job queue 同库（`109b137 open_notebook/database/repository.py:70-84`，`109b137 open_notebook/database/repository.py:116-129`） |
| 图编排 | `open_notebook/graphs/*.py` | chat / source_chat / ask / source / transformation / prompt 六个 LangGraph 图（`109b137 docs/7-DEVELOPMENT/architecture.md:79-90`） |
| 后台命令 | `commands/*_commands.py` | `@command` 函数 + blocklist 式重试配置；worker 必需（`109b137 AGENTS.md:15`，`109b137 commands/source_commands.py:83-99`） |
| 模型供给 | `open_notebook/ai/` | `provision_langchain_model`、`ModelManager`、`DefaultModels`、`provider_registry`、`key_provider`（`109b137 open_notebook/ai/provision.py:10-69`，`109b137 open_notebook/ai/models.py:205-284`） |
| 通用工具 | `open_notebook/utils/` | chunking、embedding、context_builder、error_classifier、encryption、checkpointing（`109b137 docs/7-DEVELOPMENT/content-processing.md:1-57`） |
| 前端 | `frontend/src/` | 纯 API 客户端：`lib/api` axios、`lib/hooks` TanStack Query、`lib/stores` Zustand、App Router 页面（`109b137 docs/7-DEVELOPMENT/decisions/ADR-003-streamlit-to-nextjs.md:11`，`109b137 frontend/src/app/(dashboard)/notebooks/[id]/page.tsx:37-45`） |
| 提示词 | `prompts/` | 扁平 `.jinja` 模板，按路径加载，无继承（`109b137 open_notebook/AGENTS.md`；模板见 `109b137 prompts/chat/system.jinja:1-49`） |

### 2.3 核心数据模型与 Schema

- **`source`**：`asset`（`url` 或 `file_path`）、`title`、`topics`、`full_text`、`last_viewed_at`、`command`（后台任务 RecordID）；有 `source_delete` 事件级联删 embeddings/insights（`109b137 open_notebook/database/migrations/1.surrealql:2-32`，`109b137 open_notebook/domain/notebook.py:450-471`）。删除时 Python 层还会在事务冲突重试（≤3 次）下删除嵌入与 insights 并清理文件（`109b137 open_notebook/domain/notebook.py:694-752`）。
- **`source_embedding`**：`source`、`order`、`content`、`embedding array<float>`（迁移 10 建索引，迁移 13 把 embedding 改可空）（`109b137 open_notebook/database/migrations/1.surrealql:16-20`，`109b137 open_notebook/database/migrations/10.surrealql`，`109b137 open_notebook/database/migrations/13.surrealql`）。
- **`source_insight`**：`source`、`insight_type`（通常为 transformation 标题）、`content`、`embedding`；`get_for_sources` 单查询批量取，`save_as_note` 可沉淀为 note（`109b137 open_notebook/database/migrations/1.surrealql:22-26`，`109b137 open_notebook/domain/notebook.py:359-417`）。
- **`note`**：`title`、`content`、`note_type`（human|ai）、`embedding`；与 notebook 通过 `artifact` 边关联（`109b137 open_notebook/domain/notebook.py:755-819`，`109b137 open_notebook/database/migrations/2.surrealql`）。
- **`notebook`**：`name/description/archived`，`archived` 是过滤而非软删除；删除支持预览与级联选择（`109b137 open_notebook/domain/notebook.py:36-41`，`109b137 open_notebook/domain/notebook.py:181-332`）。
- **关系边**：`reference`、`artifact`、`refers_to` 是唯一“图”结构，承载归属与范围过滤而非语义关系（`109b137 open_notebook/database/migrations/1.surrealql:54-60`，`109b137 docs/7-DEVELOPMENT/architecture.md:71-75`）。
- **`chat_session`**：仅元数据（创建时间、标题、`model_override`），消息全在 SQLite 检查点（`109b137 open_notebook/domain/notebook.py:822-836`，`109b137 docs/7-DEVELOPMENT/architecture.md:32`）。
- **单例记录**：`open_notebook:default_models`（chat/transformation/large_context/TTS/STT/embedding/tools）、`open_notebook:default_prompts`、`open_notebook:content_settings`（引擎与嵌入默认值、`default_embedding_option="ask"`、`auto_delete_files="yes"`）（`109b137 open_notebook/database/migrations/1.surrealql:175-178`，`109b137 open_notebook/ai/models.py:165-198`，`109b137 open_notebook/domain/content_settings.py:16-21`）。
- **模型与凭证**：`model(provider,name,type,credential)` 引用 `credential(provider, modalities, api_key 加密, config FLEXIBLE bag)`；`config` 保留未知键以兼容 provider 扩展（`109b137 open_notebook/ai/models.py:81-162`，`109b137 open_notebook/domain/credential.py:105-160`，`109b137 open_notebook/database/migrations/12.surrealql`）。
- **播客**：`speaker_profile`/`episode_profile`/`episode`；profile 指向 `record<model>`，episode 保存 profile 快照 dict、音频相对路径、transcript/outline、command（`109b137 open_notebook/podcasts/models.py:39-129`，`109b137 open_notebook/podcasts/models.py:132-222`，`109b137 open_notebook/podcasts/models.py:225-346`，`109b137 open_notebook/database/migrations/21.surrealql`，`109b137 open_notebook/database/migrations/22.surrealql`）。
- **Schema 演进**：迁移 1–29 硬编码在 `AsyncMigrationManager` 于 API 启动自动执行，每迁移带 `_down`（`109b137 docs/7-DEVELOPMENT/decisions/ADR-006-migration-granularity.md`，`109b137 open_notebook/database/async_migrate.py`）。检索函数被反复重写：迁移 4/9/24/25/26/29（`109b137 open_notebook/database/migrations/24.surrealql`，`109b137 open_notebook/database/migrations/26.surrealql`，`109b137 open_notebook/database/migrations/29.surrealql`）。

### 2.4 存储 / 索引后端

- **单库策略**：文档、图边、向量、全文索引、任务队列全部放 SurrealDB，以压缩自托管服务数；退出判据写在 issue #372（`109b137 docs/7-DEVELOPMENT/decisions/ADR-001-surrealdb.md:11`，`109b137 docs/7-DEVELOPMENT/decisions/ADR-004-background-workers.md:15`）。
- **全文检索**：分析器 `my_analyzer`（blank/class/camel/punct 分词 + english snowball + lowercase），BM25 索引覆盖 title/full_text/chunk/insight/note/note_title（`109b137 open_notebook/database/migrations/1.surrealql:65-72`）。
- **向量检索**：`fn::vector_search` 用 `vector::similarity::cosine`；域层传 `minimum_score=0.2`，并在 Python 端按 similarity 降序二次排序作为兜底（`109b137 open_notebook/domain/notebook.py:952-993`）。
- **范围过滤在库内做**：迁移 24 先把 `notebook_ids` 映射成 `reference`/`artifact` 边子查询得到的 `$scoped_sources`/`$scoped_notes`，再在各分支加 `IN $scoped_*` 过滤，避免 Python 后过滤导致 top-k 失真（`109b137 open_notebook/database/migrations/24.surrealql:15`，`109b137 docs/7-DEVELOPMENT/decisions/ADR-008-notebook-scoped-search.md:13`，`109b137 docs/7-DEVELOPMENT/decisions/ADR-008-notebook-scoped-search.md:20`）。迁移 26 改为先聚合再排序/limit；迁移 29 修复迁移 24 的复合条件使索引失效、退化全表扫描的问题（`109b137 open_notebook/database/migrations/26.surrealql`，`109b137 open_notebook/database/migrations/29.surrealql`）。
- **检索失败兜底**：`text_search` 捕获 SurrealDB highlight 的 “position overflow” 错误并降级为 `vector_search`（`109b137 open_notebook/domain/notebook.py:898-949`）。
- **其它存储**：聊天检查点 `./data/sqlite-db/checkpoints.sqlite`（常量而非环境变量）、上传 `./data/uploads`、播客 `./data/podcasts`；tiktoken `o200k_base` 预缓存到镜像 `/app/tiktoken-cache` 以支持离线（`109b137 open_notebook/config.py:5-19`，`109b137 Dockerfile:57-63`）。

### 2.5 扩展点、插件机制与部署形态

- **Transformation 即扩展单元**：用户定义名称、提示词、默认应用、绑定模型；`transform/execute` 固定模板把用户提示词作为变量注入以阻隔 Jinja SSTI，输出落为 `source_insight`（`109b137 open_notebook/domain/transformation.py:9-23`，`109b137 open_notebook/graphs/transformation.py:42-57`，`109b137 open_notebook/graphs/prompt.py:22-28`）。
- **命令即扩展单元**：后台任务 `@command("...", app="open_notebook", retry={...})`，经 `commands/__init__.py` 导入注册；`CommandService.submit_command_job` 统一提交（`109b137 api/command_service.py:25-63`，`109b137 open_notebook/AGENTS.md`）。
- **Provider 扩展**：元数据集中在 `PROVIDERS` 注册表并派生 env/modalities/test models/发现 URL；但增加 provider 仍需同步 4 处手维护副本（`api/models.py` Literal、`key_provider.PROVIDER_CONFIG`、`routers/models.py` env_var_map、`model_discovery`），前端运行时消费 `GET /api/providers` 无需改（`109b137 open_notebook/ai/provider_registry.py:1-27`，`109b137 open_notebook/AGENTS.md`，`109b137 api/routers/models.py:397-431`）。
- **内容引擎 opt-in**：Docling / 本地 Crawl4AI 默认不装入镜像，由环境变量启用时在容器入口安装并缓存，失败降级；`/api/capabilities` 暴露探测结果（`109b137 docs/7-DEVELOPMENT/decisions/ADR-007-optin-runtimes.md`，`109b137 Dockerfile:57-74`）。
- **部署**：Compose 双服务（SurrealDB 仅本机端口）；生产镜像 api+worker+frontend 三进程；`-single` 内嵌 SurrealDB；发布 tag 含 `-single` 变体；CI 跑 pytest+cov、ruff check/format、mypy、前端 vitest/lint/build（`109b137 docker-compose.yml:3-38`，`109b137 Makefile:95-101`，`109b137 .github/workflows/test.yml:16-36`，`109b137 .github/workflows/test.yml:44-87`）。
- **认证/安全边界**：可选单密码 Bearer 中间件（常量时间比较）、默认 100MB 体积上限、无密码且未设 `CORS_ORIGINS` 时仅同主机 CORS；错误统一经类型化异常映射（`109b137 api/auth.py:36-78`，`109b137 api/middleware.py:12-31`，`109b137 docs/7-DEVELOPMENT/decisions/ADR-014-same-host-cors-without-password.md:17`，`109b137 api/main.py:369-458`）。

## 3. 决策记录

### D1. 用 SurrealDB 单库承载文档、图关系、向量、全文与任务队列
- **决策**：放弃 Postgres+pgvector / Mongo+Redis+Celery 等多服务组合，SurrealDB 一个服务承担持久化、边、向量、BM25 与 surreal-commands 队列。
- **证据**：`109b137 docs/7-DEVELOPMENT/decisions/ADR-001-surrealdb.md:9-25`，`109b137 docs/7-DEVELOPMENT/architecture.md:29-34`，`109b137 open_notebook/database/migrations/1.surrealql:1-178`，`109b137 docker-compose.yml:3-18`。
- **作者声明理由**：自托管用户只需运维一个容器，避免“Postgres+Redis+Celery+向量库四个服务”；并预设退出条件（事务冲突、调优无解的性能、安全、成熟替代）（`109b137 docs/7-DEVELOPMENT/decisions/ADR-001-surrealdb.md:9-20`）。
- **推断理由**：检索函数、顶点遍历与任务表同库，能用纯 SurrealQL 实现 notebook 范围过滤与任务状态，省掉跨存储一致性代码（`109b137 open_notebook/database/migrations/24.surrealql:15`）。
- **保证效果**：部署最简单、存储模型统一、检索范围可下推数据库。
- **弱化/放弃**：成熟生态与成熟查询计划器；后果已暴露——检索函数生命周期内重写 6 次，迁移 29 修复索引退化，且无连接池（`109b137 open_notebook/database/migrations/29.surrealql`，`109b137 open_notebook/database/repository.py:116-129`）。
- **证据强度**：直接证据（ADR 明示）。
- **反证检查**：ADR 记录事务冲突“只是日志噪声而非失败”（`109b137 docs/7-DEVELOPMENT/decisions/ADR-001-surrealdb.md:26`）；但 VISION 的 Platform v-next 已经把 SurrealDB v3 迁移、镜像拆分、Surreal Commands→Celery 列为可能的一揽子破坏性变更（`109b137 VISION.md:68`），说明单库优势的维护成本正在重新计价。

### D2. 不使用独立向量数据库，检索以库内 SurrealQL 函数实现
- **决策**：`fn::text_search` 与 `fn::vector_search` 作为唯一检索入口，API/Ask 均调用同一对函数。
- **证据**：`109b137 open_notebook/database/migrations/1.surrealql:74-173`，`109b137 open_notebook/domain/notebook.py:898-993`，`109b137 open_notebook/graphs/ask.py:136-142`。
- **作者声明理由**：无直接声明；ADR-001 把向量能力视为单库决策的一部分（`109b137 docs/7-DEVELOPMENT/decisions/ADR-001-surrealdb.md:11`）。
- **推断理由**：统一检索契约便于把 notebook 范围、source/note 开关、最低相似度做成函数参数并在库内过滤；Ask 只需调一个域函数（`109b137 docs/7-DEVELOPMENT/decisions/ADR-008-notebook-scoped-search.md:13-20`）。
- **保证效果**：范围过滤在索引层生效、检索行为集中可测、无需同步第二套存储。
- **弱化/放弃**：检索算法可调性（无 HNSW 参数、无混合重排、无 rerank）；向量分数质量依赖 SurrealDB `cosine` 与固定 0.2 阈值；DB 函数内部 bug 会同时影响 Search/Ask（`109b137 open_notebook/domain/notebook.py:952-993`）。
- **证据强度**：强推断（结构+文档）。
- **反证检查**：迁移 26 与 29 都是围绕这两个函数的事故修复（先分组后排序、索引失效），支持“函数式检索较脆弱”的判断（`109b137 open_notebook/database/migrations/26.surrealql`，`109b137 open_notebook/database/migrations/29.surrealql`）；迁移 24 注释也承认 `WHERE`/顺序差异带来意外（`109b137 open_notebook/database/migrations/24.surrealql`）。

### D3. 用 LangGraph 图承载 LLM 工作流，用独立 worker 承载长任务
- **决策**：chat / source_chat / ask / source / transformation / prompt 各自是 LangGraph 图；耗时操作是 surreal-commands 后台 job。
- **证据**：`109b137 docs/7-DEVELOPMENT/architecture.md:79-90`，`109b137 open_notebook/graphs/ask.py:199-208`，`109b137 docs/7-DEVELOPMENT/decisions/ADR-004-background-workers.md:9-15`，`109b137 commands/__init__.py:17-35`。
- **作者声明理由**：API/UI 必须始终可响应，同一任务在不同机器耗时可从秒到分钟；队列实现是“决策背后的实现细节”，今天选 surreal-commands 因复用已有库，Celery 在评估中（`109b137 docs/7-DEVELOPMENT/decisions/ADR-004-background-workers.md:9-15`）。
- **推断理由**：图让 Ask 的并行 fan-out、source 的 transformation 并行分支和 checkpoint 恢复表达自然；命令让 fire-and-forget 与错误分类可复用到播客/嵌入/重建（`109b137 open_notebook/graphs/ask.py:114-127`，`109b137 commands/embedding_commands.py:645-756`）。
- **保证效果**：交互路径不被重活阻塞、任务状态可查、失败可区分永久/可重试。
- **弱化/放弃**：worker 未启动时任务永久静默排队；source_chat 为保留同步节点使用 `new_event_loop` 绕行，被文档自述为 fragile；取消/枚举 job 的 API 仍是近似占位（`109b137 AGENTS.md:15`，`109b137 open_notebook/graphs/source_chat.py:78-105`，`109b137 api/command_service.py:94-115`）。
- **证据强度**：直接证据（ADR-004）。
- **反证检查**：ADR-004 自身写明实现可替换，且 VISION 把 Celery 列在 horizon（`109b137 docs/7-DEVELOPMENT/decisions/ADR-004-background-workers.md:15`，`109b137 VISION.md:68`）；未发现“移除 worker 改同步”的反向证据。

### D4. Chat 不做检索（显式上下文），Ask 才做检索（RAG）
- **决策**：notebook Chat 把用户选择“包含/仅洞察/全文”的 sources 与 notes 全量拼入 prompt；Ask 才做策略→检索→分答→综合。
- **证据**：`109b137 docs/2-CORE-CONCEPTS/ai-context-rag.md:3-6`，`109b137 docs/2-CORE-CONCEPTS/ai-context-rag.md:16-20`，`109b137 docs/2-CORE-CONCEPTS/ai-context-rag.md:61-74`，`109b137 open_notebook/utils/context_builder.py:262-359`，`109b137 open_notebook/graphs/ask.py:114-196`。
- **作者声明理由**：Chat 适合精读与对比少量资料，Ask 适合跨大量材料提问；上下文级别让用户控制成本、速度、聚焦与“哪些内容发给云 provider”（`109b137 docs/2-CORE-CONCEPTS/ai-context-rag.md:31-35`）。
- **推断理由**：上下文在 `/chat/context` 预构建并回传 token/字符计数给前端展示，避免每轮重复解释“AI 看到了什么”，也让引用可指向整篇记录（`109b137 frontend/src/lib/hooks/use-notebook-chat.ts:172-212`，`109b137 docs/2-CORE-CONCEPTS/ai-context-rag.md:115`）。
- **保证效果**：回答可预期、用户可控成本与隐私、引用简单可靠；大型对话可预测地切到 `large_context` 模型。
- **弱化/放弃**：超大 notebook 全量上下文昂贵且受 105k 阈值影响；Chat 不能“搜遍整个知识库”；Ask 只做单轮、只做向量检索、无 rerank（`109b137 open_notebook/ai/provision.py:31-36`，`109b137 docs/2-CORE-CONCEPTS/ai-context-rag.md:76-82`）。
- **证据强度**：直接证据（用户文档+代码一致）。
- **反证检查**：source_chat 是第三种形态（单 source + 50k 预算裁剪）说明二分并非绝对；文档也提示“被排除出 Chat 的 source 仍可能经 Ask 到达模型”，存在隐私预期差（`109b137 docs/2-CORE-CONCEPTS/ai-context-rag.md:37`）。

### D5. 抽取产物是 insight/note，而不是知识图谱三元组；图边只做归属与范围
- **决策**：transformation 的输出写入 `source_insight`；用户可把 insight 存为 `note`；SurrealDB 的图关系只用于 source→notebook、note→notebook、session→notebook/source。
- **证据**：`109b137 open_notebook/graphs/transformation.py:94-95`，`109b137 open_notebook/domain/notebook.py:359-417`，`109b137 open_notebook/database/migrations/1.surrealql:54-60`，`109b137 docs/7-DEVELOPMENT/architecture.md:71-75`。
- **作者声明理由**：无直接声明（VISION 把项目定义为 research assistant 而非知识图谱引擎，`109b137 VISION.md:16-21`）。
- **推断理由**：单用户阅读场景更看重“可读的洞察段落 + 可回跳的 source 引用”，而非实体合并/多跳推理；insight 独立向量化后还能作为二级检索单元（`109b137 docs/2-CORE-CONCEPTS/ai-context-rag.md:79-82`）。
- **保证效果**：实现简单、无实体消歧/抽取错误、每条洞察可回溯到单 source、transformations 可自由定制。
- **弱化/放弃**：无实体/关系/社区摘要、无多跳检索、跨 source 综合能力弱；缺失的知识关系无法表达。
- **证据强度**：强推断。
- **反证检查**：未发现试图引入 KG 的 ADR 或迁移；不过 `source_insight.insight_type` 与 `topics` 字段是语义分类的弱扩展点（`109b137 open_notebook/domain/notebook.py:359-417`）。

### D6. Transformation 输出只写 insight，不自动生成 note；用户提示词不得作为模板源
- **决策**：transformation 以固定 `transformation/execute` 模板执行用户 prompt，默认指令前置，输出经清理后成为 source insight；note 由人或显式“save as note”产生。
- **证据**：`109b137 open_notebook/graphs/transformation.py:42-57`，`109b137 open_notebook/graphs/transformation.py:94-95`，`109b137 open_notebook/graphs/prompt.py:22-28`，`109b137 prompts/transformation/execute.jinja:1-7`。
- **作者声明理由**：代码注释直接标注防 prompt 注入（GHSA-f35w-wx37-26q7）；固定模板 + 变量注入防止多步 prompt 被当作 Jinja 模板执行（`109b137 open_notebook/graphs/transformation.py:42-57`）。
- **推断理由**：insight 与 note 分离保证“AI 产出”与“人工沉淀”可区分（`note_type` 只有 human|ai），避免自动产物污染用户笔记（`109b137 open_notebook/domain/notebook.py:755-819`）。
- **保证效果**：prompt 注入面收窄、AI 产物可区分、用户可审计。
- **弱化/放弃**：人工多一步操作；transformation 不能直接产出结构化笔记或跨源综述。
- **证据强度**：直接证据（代码注释+固定模板）。
- **反证检查**：`save_as_note` 提供一键桥接，说明“分离”是默认而非硬隔离（`109b137 open_notebook/domain/notebook.py:407-417`）；另一处 pattern 生成（`graphs/prompt.py:22-28`）也使用同样防护，未见绕过路径。

### D7. 切分与嵌入：内容类型感知、400 token 默认、短文本直嵌/长文 mean-pool
- **决策**：扩展名优先检测类型，启发式可覆盖 `.txt`；HTML/MD 按标题结构切，超长块二次递归切；默认 400 token、15% overlap、最小块 5 token；批量 50 嵌入，长文本向量用“归一化→均值→归一化”。
- **证据**：`109b137 open_notebook/utils/chunking.py:33-57`，`109b137 open_notebook/utils/chunking.py:322-395`，`109b137 open_notebook/utils/embedding.py:27-48`，`109b137 open_notebook/utils/embedding.py:53-106`，`109b137 docs/7-DEVELOPMENT/content-processing.md:7-16`。
- **作者声明理由**：400 token 比 BERT 系嵌入模型 512 上限低约 20%，为 tokenizer 差异、splitter 超额与 special token 留缓冲；大窗口模型可调大（`109b137 docs/7-DEVELOPMENT/content-processing.md:9`）。批量 50 是为规避 provider payload 限制（`109b137 docs/7-DEVELOPMENT/content-processing.md:21`）。
- **推断理由**：token 而非字符计数让切分与预算共用同一度量（`o200k_base`）；类型感知切分保留标题层级，减少语义断裂（`109b137 open_notebook/utils/chunking.py:365-395`）。
- **保证效果**：兼容小窗口本地嵌入模型、块语义较完整、批量嵌入不易超限。
- **弱化/放弃**：`o200k_base` 只是估算（文档承认 ±5–10% 偏差）；英文 snowball 分析器对非英语全文检索不友好；chunk 级引用不落页码/段落（`109b137 docs/7-DEVELOPMENT/content-processing.md:43`，`109b137 docs/2-CORE-CONCEPTS/ai-context-rag.md:95`）。
- **证据强度**：直接证据（文档明确给出数字理由）。
- **反证检查**：迁移 1 的 analyzer 固定为 english stemming，与多语言诉求矛盾，CHANGELOG 仅修 i18n 界面而非检索语言（`109b137 open_notebook/database/migrations/1.surrealql:65`，`109b137 CHANGELOG.md`）。

### D8. 嵌入触发策略：source 显式、note/insight 自动、全部经 worker 异步
- **决策**：`Source.save()` 不自动嵌入，需显式 `source.vectorize()`；`Note.save()` 自动提交 `embed_note`；`create_insight_command` 自动提交 `embed_insight`；所有嵌入都是 fire-and-forget job。
- **证据**：`109b137 open_notebook/domain/notebook.py:582-626`，`109b137 open_notebook/domain/notebook.py:768-801`，`109b137 commands/embedding_commands.py:445-538`，`109b137 docs/7-DEVELOPMENT/content-processing.md:25-34`。
- **作者声明理由**：无直接声明；文档用一张表把这套不对称触发写成设计规则（`109b137 docs/7-DEVELOPMENT/content-processing.md:25-34`）。
- **推断理由**：source 处理可带 `embed` 选项（Settings 默认 `ask`），避免用户未选嵌入模型时直接失败；note/insight 是用户或 transformation 的“已确认产物”，自动嵌入成本低（`109b137 open_notebook/domain/content_settings.py:16-18`，`109b137 api/routers/sources.py:752-758`）。
- **保证效果**：保存操作快、嵌入可开关、重跑幂等（先删后写，失败清理）。
- **弱化/放弃**：状态最终一致；无 worker 时新内容不可检索；source 与 note/insight 行为不一致需文档解释（`109b137 open_notebook/AGENTS.md`）。
- **证据强度**：直接证据（代码+文档规则）。
- **反证检查**：`embed_source_command` 捕获 `ValueError` 返回 `success=False`，导致 retry 配置里的 `stop_on: ValueError` 永远不会触发，代码注释承认这是待专门 PR 修复的不一致（`109b137 commands/embedding_commands.py:28-31`）。

### D9. Source 摄取双路径：同步内联与异步排队并存，先落库占位再处理、支持重试
- **决策**：`POST /api/sources` 默认同步执行命令（5 分钟超时），`async_processing=true` 走队列；源先用占位标题落库并立即关联 notebook，处理成功再替换标题，失败/重试可恢复。
- **证据**：`109b137 api/routers/sources.py:717-875`，`109b137 api/routers/sources.py:919-925`，`109b137 commands/source_commands.py:49-77`，`109b137 open_notebook/domain/notebook.py:420-447`。
- **作者声明理由**：无直接声明（代码注释称 `async_processing` 是 UI 发送的路径，sync 为兼容/简单调用保留，`109b137 docs/7-DEVELOPMENT/architecture.md:106`）。
- **推断理由**：API 客户端（脚本/MCP）希望一次请求拿到处理完的结果；Web UI 用异步避免长连接与超时；占位标题让 UI 立即显示条目（`109b137 api/routers/sources.py:742-745`，`109b137 api/routers/sources.py:817-821`）。
- **保证效果**：两种调用体验、断线/崩溃后可由 retry 端点恢复、标题不覆盖用户自定义值。
- **弱化/放弃**：同步路径会占用请求 5 分钟并依赖线程池绕行 `asyncio.run`；两路径行为差异（sync 无 command_id/status）需响应兼容；占位标题在失败后可能残留（`109b137 api/routers/sources.py:837-846`，`109b137 commands/source_commands.py:218-227`）。
- **证据强度**：强推断。
- **反证检查**：`process_source_command` 的 `max_attempts=15` 与永久失败 blocklist 说明作者更信任异步重试；sync 路径只有 300s 超时、无重试，与 async-first 原则存在张力（`109b137 commands/source_commands.py:83-99`，`109b137 VISION.md:41`）。

### D10. 模型访问统一经 Esperanto 与 `provision_langchain_model`，凭证加密入库并替代 env 主配置
- **决策**：所有 LLM 调用走 `provision_langchain_model(content, model_id, default_type, streaming=...)`；>105,000 token 自动升级 `large_context` 默认模型；provider 凭证主存 `credential` 表（Fernet + PBKDF2 600k 迭代），env 变量作为迁移/回退路径；provider 元数据集中注册表。
- **证据**：`109b137 open_notebook/ai/provision.py:10-69`，`109b137 open_notebook/ai/models.py:205-284`，`109b137 open_notebook/domain/credential.py:178-222`，`109b137 open_notebook/utils/encryption.py:111-140`，`109b137 docs/7-DEVELOPMENT/decisions/ADR-009-pbkdf2-credential-encryption.md:13`，`109b137 open_notebook/ai/provider_registry.py:1-27`。
- **作者声明理由**：Esperanto 统一 17 个 provider 的 LLM/embedding/TTS/STT；重集成代码不属本仓（`109b137 docs/7-DEVELOPMENT/decisions/ADR-002-external-libraries.md:9-21`）。PBKDF2 固定盐因威胁模型假设高熵 key，盐用于域分隔与暴力减速而非每安装唯一；一次性迁移端点而非惰性重加密（`109b137 docs/7-DEVELOPMENT/decisions/ADR-009-pbkdf2-credential-encryption.md:13`）。
- **推断理由**：模型/凭证入库让 UI 可管理多 provider、支持本地模型和按会话 `model_override`；`large_context` 阈值自动切换让 Chat 不必提前失败（`109b137 open_notebook/ai/models.py:165-198`，`109b137 api/routers/chat.py:359-364`）。
- **保证效果**：provider 选择自由、credential 不出 API、密钥可加密存储、长上下文有自动兜底。
- **弱化/放弃**：provider 扩展仍跨 5 处副本；`provision_provider_keys()` 直接改 `os.environ`（进程级副作用）；密钥轮换未实现，改 key 会孤立旧值；`large_context` 只在 Chat/transformation 生效，Ask/source-chat 不自动升级（`109b137 open_notebook/ai/key_provider.py:135-172`，`109b137 docs/7-DEVELOPMENT/content-processing.md:53`，`109b137 open_notebook/graphs/source_chat.py:84-87`）。
- **证据强度**：直接证据（ADR + 代码）。
- **反证检查**：`ModelManager.get_model` 对 `anthropic_compatible` 等仍有硬编码分支；`DefaultModels.get_instance` 故意绕过缓存每次查库，说明“缓存/性能”被让位于一致性（`109b137 open_notebook/ai/models.py:176-198`，`109b137 open_notebook/ai/models.py:249-252`）。

### D11. 从 Streamlit 迁到 Next.js 纯客户端，坚持 API-first；容器三进程拓扑
- **决策**：前端重建为 Next.js/React SPA 消费同一 FastAPI API；生产镜像用 supervisord 同时跑 api、worker、frontend，`-single` 镜像再内嵌 SurrealDB。
- **证据**：`109b137 docs/7-DEVELOPMENT/decisions/ADR-003-streamlit-to-nextjs.md:9-11`，`109b137 docs/7-DEVELOPMENT/architecture.md:14-34`，`109b137 Makefile:95-101`。
- **作者声明理由**：Streamlit 把 UI 与后端逻辑耦合在一个进程，使 API-first 在结构上不可能；Next.js 赢得生态与组件库（Radix/Shadcn）（`109b137 docs/7-DEVELOPMENT/decisions/ADR-003-streamlit-to-nextjs.md:9-17`）。
- **推断理由**：API-first 让 MCP、脚本与第三方集成成为可能（VISION 把“Agents via MCP”列为方向），并把前端降级为可替换客户端（`109b137 VISION.md:39`，`109b137 VISION.md:71`，`109b137 docs/5-CONFIGURATION/mcp-integration.md:162-176`）。
- **保证效果**：同一能力 UI/API/外部客户端一致；单镜像部署对新手友好；本地开发可三端分离。
- **弱化/放弃**：部署较重（Node+Python+ffmpeg+可选浏览器），单容器内三个进程故障域共享；镜像内前端反向代理超时需单独维护；迁移成本高（`109b137 Dockerfile:57-74`，`109b137 CHANGELOG.md`，`109b137 frontend/AGENTS.md`）。
- **证据强度**：直接证据（ADR-003）。
- **反证检查**：VISION horizon 明确提到“可能的 frontend/backend Docker 镜像拆分”，说明单镜像拓扑正在被重新审视（`109b137 VISION.md:68`）；MCP 服务器实际不在本仓，由外部项目维护，API-first 的“标准扩展”目前是社区实现（`109b137 docs/5-CONFIGURATION/mcp-integration.md:162-176`）。

### D12. 播客管线复用 podcast-creator，模板本地覆盖、profile 引用模型记录、失败不自动重试
- **决策**：`EpisodeProfile`/`SpeakerProfile` 指向 `record<model>`，生成时解析凭证后把 profile 转 dict 注入 podcast-creator；`prompts/podcast/{outline,transcript}.jinja` 覆盖库内置模板；命令 `max_attempts: 1`，重试仅用户显式触发；episode 保存 profile 快照。
- **证据**：`109b137 commands/podcast_commands.py:147-502`，`109b137 commands/podcast_commands.py:392-405`，`109b137 open_notebook/podcasts/models.py:225-346`，`109b137 docs/7-DEVELOPMENT/podcasts.md:11-23`，`109b137 docs/7-DEVELOPMENT/podcasts.md:31-38`。
- **作者声明理由**：记录在生成中被创建，自动重试会产生重复 episode；失败由 `POST /podcasts/episodes/{id}/retry` 显式恢复；profile 快照使改 profile 不追溯修改历史（`109b137 docs/7-DEVELOPMENT/podcasts.md:17-19`，`109b137 docs/7-DEVELOPMENT/podcasts.md:36`）。
- **推断理由**：音频生成成本高、耗时长，宁可失败让用户决策；本地模板覆盖是为控制多语言与输出 JSON 严格度（曾因模板变量缺失导致 `language` 失效）（`109b137 docs/7-DEVELOPMENT/podcasts.md:23-29`）。
- **保证效果**：无重复 episode、历史可复现、公式/多语言与 JSON 格式受控。
- **弱化/放弃**：无法吸收 podcast-creator 上游模板改进；模板与库耦合靠测试守护；TTS 失败降级为静音而非让 episode 失败（`109b137 docs/7-DEVELOPMENT/podcasts.md:27`，`109b137 docs/7-DEVELOPMENT/podcasts.md:38`）。
- **证据强度**：直接证据（专门文档说明）。
- **反证检查**：未发现自动重试播客的路径；`build_episode_output_dir` 用 UUID 目录避免重名，说明作者主动防重（`109b137 commands/podcast_commands.py:28-44`）。

### D13. 自托管优先的安全姿态：单密码、默认同主机 CORS、SSRF 校验但放行私网
- **决策**：认证是可选的单密码 Bearer 中间件；默认 CORS 在无密码时限制同主机；`validate_url()` 防 SSRF 但有意允许私网/localhost（自托管 Ollama/LM Studio）；上传 100MB 上限在路由前拒绝；API key 从不返回；错误消息统一分类与截断。
- **证据**：`109b137 api/auth.py:36-78`，`109b137 docs/7-DEVELOPMENT/decisions/ADR-014-same-host-cors-without-password.md:9-17`，`109b137 open_notebook/AGENTS.md`，`109b137 api/middleware.py:12-31`，`109b137 open_notebook/utils/error_classifier.py:119-143`。
- **作者声明理由**：单用户优先意味着认证可选，但无密码 + `CORS:*` 会让任意网页通过浏览器调用本机 API 读取内容，故新增同主机默认（`109b137 docs/7-DEVELOPMENT/decisions/ADR-014-same-host-cors-without-password.md:9-17`）。
- **推断理由**：自托管用户预期“开箱即用、可连本地模型”，安全默认更像“防误伤”而非多租户隔离；本地优先也解释了私网放行（`109b137 open_notebook/AGENTS.md`）。
- **保证效果**：浏览器侧基本防护、SSRF 阻断云元数据地址且不误伤本地模型、上传资源可控。
- **弱化/放弃**：无 RBAC/多租户隔离、无内置限流、管理员密码即全部权限；安全边界在文档中被明确称为 dev defaults（`109b137 AGENTS.md:32`）。
- **证据强度**：直接证据（ADR-014 + 规则）。
- **反证检查**：ADR-014 否决了“仅 localhost 默认”，因其破坏“从另一台机器打开默认 UI”的用法，说明便利性仍被优先考虑（`109b137 docs/7-DEVELOPMENT/decisions/ADR-014-same-host-cors-without-password.md:24`）。

### D14. 单用户优先但兼容多用户；扩展走标准接口而非 fork
- **决策**：当前是单用户产品，新功能不得无谓阻断多用户（数据模型预留 owner scope、auth 触点、避免 per-user 全局单例）；扩展点限定在 transformations、commands、prompt 模板与 API。
- **证据**：`109b137 docs/7-DEVELOPMENT/decisions/PDR-001-single-user-first.md:13`，`109b137 VISION.md:59`，`109b137 VISION.md:40`，`109b137 open_notebook/domain/base.py:253-384`。
- **作者声明理由**：单用户是当前形态但多用户“under active consideration”；把扩展定义为接口而非 fork 才能保护核心价值（`109b137 docs/7-DEVELOPMENT/decisions/PDR-001-single-user-first.md:13`，`109b137 VISION.md:40`）。
- **推断理由**：`RecordModel` 的进程内单例、单密码中间件、无 owner 字段与“兼容多用户”存在距离，因此目前更像方向约束而非已验证能力（`109b137 open_notebook/domain/base.py:266`，`109b137 api/auth.py:49-68`）。
- **保证效果**：避免过早引入多租户复杂度，同时为未来留接口；扩展不需改核心。
- **弱化/放弃**：多用户/团队协作当前不可用；部分模块已以单例/进程内锁实现（如聊天会话锁、provider 配置单例），成为未来迁移债（`109b137 docs/7-DEVELOPMENT/decisions/ADR-015-graph-streamed-chat-turns.md:18`，`109b137 open_notebook/domain/base.py:266`）。
- **证据强度**：直接证据（PDR）。
- **反证检查**：VISION horizon 把 multi-user 列为独立大簇（`109b137 VISION.md:69`），说明“兼容”目前只是约束，没有实现时间表。

### D15. 知识产物治理：引用只用 record ID、Ask 严格限定可引用 ID、计划用统一检索契约
- **决策**：Chat/Ask/source-chat 的引用都以 record ID 标记经前端 remark 渲染为可点击；Ask 的 query prompt 只允许引用本次提供的 ID；notebook 范围检索被定位为未来“Evidence-Centered Research”检索契约的第一块。
- **证据**：`109b137 docs/7-DEVELOPMENT/decisions/ADR-016-citation-rendering-remark-plugin.md`，`109b137 prompts/ask/query_process.jinja:48-51`，`109b137 prompts/ask/final_answer.jinja:36-44`，`109b137 docs/7-DEVELOPMENT/decisions/ADR-008-notebook-scoped-search.md:9-13`。
- **作者声明理由**：ADR-008 说明 #1315 讨论的更大设计（共享检索契约、evidence bundle、validated citations）直到 2026-10 才定稿，因此先把 notebook 过滤作为最小块交付（`109b137 docs/7-DEVELOPMENT/decisions/ADR-008-notebook-scoped-search.md:9-13`）。
- **推断理由**：记录级引用与“只许引用给定 ID”约束能低成本降低幻觉引用，但无法定位到页码/段落（`109b137 docs/2-CORE-CONCEPTS/ai-context-rag.md:115`）。
- **保证效果**：引用可点击可回查、不会出现不存在的 ID、范围过滤向后兼容。
- **弱化/放弃**：无段落级锚点/证据包校验；从文档看“validated citations”仍是待落地方向；编号引用与 References 列表仍走字符串预处理（`109b137 docs/7-DEVELOPMENT/decisions/ADR-016-citation-rendering-remark-plugin.md`，`109b137 docs/2-CORE-CONCEPTS/ai-context-rag.md:115`）。
- **证据强度**：直接证据（ADR-008/016）。
- **反证检查**：迁移 25 修复 text_search 命中 insight 时解析父 source，说明引用解析仍有边界修补（`109b137 open_notebook/database/migrations/25.surrealql`）。

## 4. 统一维度分析

1. **文档摄取与理解**：支持 link、upload、text 三类；上传/文件路径有 LFI 校验与类型预检；链接先 `validate_url()` 再交给 Content Core；引擎可按文档/URL 选择 auto/docling/simple 与 auto/firecrawl/jina/crawl4ai/simple，并有 OCR、公式、vision 选项；STT 走默认 speech-to-text 模型；空内容与不支持类型按永久失败处理（`109b137 api/routers/sources.py:665-714`，`109b137 open_notebook/graphs/source.py:79-97`，`109b137 open_notebook/graphs/source.py:196-346`，`109b137 open_notebook/domain/content_settings.py:10-68`）。结论基于主路径代码，未验证各引擎的实际抽取质量。
2. **切分策略**：内容类型由扩展名优先判定、高置信启发式可覆盖 `.txt`；HTML 按 h1–h3、Markdown 按 #/##/### 切分，超长块再用递归字符切分器二次切分；长度用 `o200k_base` 计 token，默认 400/15%，丢弃空块与过小碎块（但若只剩一块则保留）；无页码/段落元数据（`109b137 open_notebook/utils/chunking.py:119-133`，`109b137 open_notebook/utils/chunking.py:322-395`，`109b137 open_notebook/utils/chunking.py:483-491`）。
3. **实体 / 关系 / 图构建**：没有实体抽取、消歧、关系抽取、社区/摘要图；SurrealDB 的“图”只有 `reference`/`artifact`/`refers_to` 三条归属边，用于 notebook 过滤与删除/预览；语义单元是 `source_insight` 与 `note`（`109b137 open_notebook/database/migrations/1.surrealql:54-60`，`109b137 open_notebook/domain/notebook.py:181-332`，`109b137 docs/7-DEVELOPMENT/architecture.md:71-75`）。
4. **检索与查询模式**：Search 提供 BM25 全文（标题、全文、chunk、insight、note）与向量余弦两种模式，可开关 source/note、可限 notebook；Ask 三阶段（策略→逐 term 向量 top-10 并行→综合），单轮、不含全文检索或 rerank；Chat 不做检索；Notebook 范围过滤在 SurrealQL 函数内完成（`109b137 api/routers/search.py:25-74`，`109b137 open_notebook/graphs/ask.py:114-196`，`109b137 docs/2-CORE-CONCEPTS/ai-context-rag.md:61-115`）。
5. **存储与索引**：单 SurrealDB 实例 + SurrealQL 函数；BM25 多索引 + 向量列存于同一表；无连接池、每次 `repo_*` 新建连接；迁移自动执行且每 PR 一迁移；聊天检查点在 SQLite 文件中，文件存储用本地目录（`109b137 open_notebook/database/repository.py:116-129`，`109b137 open_notebook/database/migrations/1.surrealql:65-72`，`109b137 docs/7-DEVELOPMENT/decisions/ADR-006-migration-granularity.md`，`109b137 open_notebook/config.py:5-19`）。
6. **引用与溯源**：Prompt 要求模型输出 `[source:id]`/`[note:id]`/`[insight:id]`，前端 remark 插件渲染为链接；引用粒度是整条记录，不含页码/段落，也没有自动把引文回投原文校验的机制；`source_insight` 始终挂在单 source 上，天然可溯源（`109b137 prompts/chat/system.jinja:33-49`，`109b137 prompts/source_chat/system.jinja:42-61`，`109b137 docs/2-CORE-CONCEPTS/ai-context-rag.md:113-115`）。
7. **增量更新**：source 支持 retry 端点与同步/异步重跑；`embed_source_command` 先删旧嵌入再重写，重建嵌入有 `existing|all` 模式并 fan-out 单项任务；`Source` 更新本身不自动重嵌入，需显式 rebuild；note 保存自动重嵌 `embed_note`；无文件变更监听或增量解析（`109b137 api/routers/sources.py:1207-1214`，`109b137 commands/embedding_commands.py:324-442`，`109b137 commands/embedding_commands.py:645-756`，`109b137 open_notebook/domain/notebook.py:768-801`）。
8. **成本与可扩展性**：成本控制主要靠“Chat 显式上下文级别 + Insights-only 选项 + 105k 自动切 large_context + 嵌入默认询问”；批处理走 worker、并行 fan-out 在 transformations 与 Ask；但无缓存层、无 sentence/rerank、无配额/限流；worker 水平扩展能力受 surreal-commands 与进程内会话锁、每连接无池影响（`109b137 docs/2-CORE-CONCEPTS/ai-context-rag.md:31-35`，`109b137 open_notebook/ai/provision.py:31-36`，`109b137 docs/7-DEVELOPMENT/content-processing.md:42`，`109b137 docs/7-DEVELOPMENT/decisions/ADR-015-graph-streamed-chat-turns.md:18`，`109b137 api/routers/_chat_shared.py:72`）。
9. **多模态**：文本为主干；支持多格式文档/音频视频经 Content Core 抽取，Docling vision 可描述图片/图表（settings 只存 URL/model/prompt，API key 留在 `CCORE_DOCLING_VISION_API_KEY`）；播客可生成多说话人音频（TTS）并保存 transcript/outline；STT 支持语音输入源；没有图片/视频检索或原生多模态向量（`109b137 open_notebook/domain/content_settings.py:36-68`，`109b137 open_notebook/graphs/source.py:263-290`，`109b137 commands/podcast_commands.py:147-502`，`109b137 docs/7-DEVELOPMENT/decisions/ADR-007-optin-runtimes.md`）。
10. **部署与依赖**：Compose 两服务、镜像三进程 + `-single` 变体；Node 22、Python 3.12、ffmpeg、预缓存 tiktoken；Docling/Crawl4AI 通过环境变量 opt-in；单密码中间件与同主机 CORS 默认；崩溃/失败语义依赖 worker 是否运行，没有它长任务静默排队（`109b137 docker-compose.yml:3-38`，`109b137 Dockerfile:57-74`，`109b137 AGENTS.md:9-15`，`109b137 docs/7-DEVELOPMENT/decisions/ADR-007-optin-runtimes.md`）。

## 5. 设计哲学（分析者判断）

1. **“读得懂、查得到、改得动”优先于“智能得吓人”**：项目拒绝做黑盒多步 agent，用显式上下文级别、plan-then-answer 的 Ask、可读的 insight 与 transformation 模板把 AI 行为摊在明面上。证据：`109b137 docs/2-CORE-CONCEPTS/ai-context-rag.md:3-6`，`109b137 open_notebook/graphs/ask.py:114-196`，`109b137 open_notebook/utils/context_builder.py:262-359`。分析者判断：这是 NotebookLM 替代品面对隐私与可解释诉求的自然取向。
2. **基础设施极简主义（“少一个服务就多一个自托管用户”）**：从 SurrealDB 单库、surreal-commands 复用同库、SQLite 存检查点到单镜像三进程，始终在“运维服务数”与“组件成熟度”之间选前者。证据：`109b137 docs/7-DEVELOPMENT/decisions/ADR-001-surrealdb.md:9-25`，`109b137 docs/7-DEVELOPMENT/decisions/ADR-004-background-workers.md:15`，`109b137 docs/7-DEVELOPMENT/architecture.md:29-34`。
3. **可替换的边界层（knowledge layer 留本仓，集成外置）**：模型访问交给 Esperanto、解析交给 Content Core、播客交给 podcast-creator；本仓只做知识对象、上下文、提示词与 UI/API。证据：`109b137 docs/7-DEVELOPMENT/decisions/ADR-002-external-libraries.md:9-21`，`109b137 open_notebook/ai/provision.py:10-69`。分析者判断：这让“多 provider”成为声明而非能力，代价是同作者生态的强关联。
4. **务实的安全默认值而非合规框架**：同主机 CORS、密钥启动警告、错误分类与截断、SSRF 私网放行、prompt 注入防护，体现“保护常见误用、按自托管单用户前提设计”。证据：`109b137 docs/7-DEVELOPMENT/decisions/ADR-014-same-host-cors-without-password.md:9-17`，`109b137 api/main.py:234-258`，`109b137 open_notebook/utils/error_classifier.py:119-143`。
5. **文档与约束先于代码治理**：VISION（Identity vs Posture）、ADR/PDR、AGENTS.md（含“加 provider 需改 5 处”的明示）、CHANGELOG 强制、每 PR 一迁移，形成面向贡献者与 coding agent 的契约层。证据：`109b137 VISION.md:3-14`，`109b137 AGENTS.md:30-35`，`109b137 open_notebook/ai/provider_registry.py:1-27`。分析者判断：近一年大量“小 fix + 文档同步”的提交节奏与这套契约相互强化。

## 6. 项目灵魂（分析者判断）

拿掉以下两点，open-notebook 就不再是它：

1. **“一个可自托管的 SurrealDB 同时做文档+边+向量+全文+任务队列”，并围绕它长出 record-ID 引用与 notebook 范围检索**。理由：数据模型（source/insight/note 三类知识对象 + 三条归属边）、检索函数签名、迁移重写史、任务队列和部署拓扑全部围绕这一选择组织；若换成 pgvector+独立队列，知识对象的范围过滤、引用语义与“单容器自托管”核心卖点都会改变。锚点：`109b137 docs/7-DEVELOPMENT/decisions/ADR-001-surrealdb.md:11`，`109b137 open_notebook/database/migrations/1.surrealql:54-72`，`109b137 open_notebook/database/migrations/24.surrealql:15`，`109b137 open_notebook/domain/notebook.py:898-993`。
2. **“显式上下文 + 无检索 Chat”的交互契约（Chat vs Ask 二分）与可定制的 insight 中间层**。理由：它把用户对“模型看到什么/看不到什么”的控制权与成本透明性作为产品核心（前端实时展示 token 数、Insights-only 选项、105k 切换 large_context），并用 transformation→insight→note 的编码方式让 AI 产出可读、可审计、可沉淀；Ask 与 Search 只是其上的检索补充，而不是默认路径。锚点：`109b137 docs/2-CORE-CONCEPTS/ai-context-rag.md:12-55`，`109b137 open_notebook/utils/context_builder.py:262-359`，`109b137 frontend/src/lib/hooks/use-notebook-chat.ts:172-212`，`109b137 open_notebook/graphs/transformation.py:94-95`。

## 7. 补充

### 7.1 项目定位与适用边界
- **适用**：个人/小团队在自有机器上读论文、报告、长文，需要多 provider（含本地 Ollama）与可控上下文、可生成播客与笔记的场景（`109b137 VISION.md:9-14`，`109b137 README.md:57`）。
- **不适用**：需要多人协作与细粒度权限、需要段落级/页码级证据核验、需要知识图谱推理或复杂 query 语言、需要企业级限流/审计的场景（`109b137 VISION.md:23-28`，`109b137 AGENTS.md:32`，`109b137 docs/2-CORE-CONCEPTS/ai-context-rag.md:115`）。
- **边界**：不做文档编辑器/文件存储/通用聊天（`109b137 VISION.md:23-28`）；MCP 集成由外部社区项目提供，本仓只提供 REST API（`109b137 docs/5-CONFIGURATION/mcp-integration.md:162-176`）。

### 7.2 版本 / 维护节奏
- 2024-10 首提交即含完整功能，2024-11 后进入低频维护；2025-10 发布 “Version 1”（`b7e656a`）并退役 Streamlit；2026-06 起提交密度明显上升（单月 100+ 多次），2026-07 至今维持在 80–140/月，v1.16.0 于 2026-11-29；HEAD 处于 v1.16.0 之后 12 月修复期（`109b137 CHANGELOG.md`）。
- 节奏特征：小粒度 fix + 每周若干 feat，几乎每条带 changelog/迁移/测试；版本发布由 tag + Docker 镜像流水线（build-dev 在 push main 时构建 v1-dev，build-and-release 在 release 时构建版本 tag 与 `-single`）（`109b137 .github/workflows/test.yml:1-36`，`109b137 Makefile:84-101`）。
- 结论仅基于 `git log`/tag/CHANGELOG 的统计，未分析 issue 关闭率与维护者响应时间。

### 7.3 关键取舍矩阵

| 保证 | 弱化/放弃 | 依据 |
| :--- | :--- | :--- |
| 单服务自托管、部署简单 | 数据库生态成熟度、查询优化能力 | `109b137 docs/7-DEVELOPMENT/decisions/ADR-001-surrealdb.md:9-25` |
| Chat 语义可预期、用户可控成本 | 超大库的自动检索与召回；需手动切 Ask | `109b137 docs/2-CORE-CONCEPTS/ai-context-rag.md:3-6`，`109b137 docs/2-CORE-CONCEPTS/ai-context-rag.md:41-55` |
| AI 产出可读可审计（insight/note 分离） | 无实体/关系图与多跳推理 | `109b137 open_notebook/graphs/transformation.py:94-95`，`109b137 open_notebook/database/migrations/1.surrealql:54-60` |
| Provider 自由、可本地模型 | provider 扩展需同步 5 处、特例硬编码 | `109b137 open_notebook/ai/provider_registry.py:1-27`，`109b137 open_notebook/ai/models.py:249-252` |
| API-first、前端可替换 | 单镜像多进程部署重、迁移成本高 | `109b137 docs/7-DEVELOPMENT/decisions/ADR-003-streamlit-to-nextjs.md:9-11` |
| 失败不产生重复播客 | 用户需手动重试、失败恢复体验一般 | `109b137 docs/7-DEVELOPMENT/podcasts.md:36` |
| 开箱即用的单用户安全默认 | 无多用户隔离、无限流 | `109b137 docs/7-DEVELOPMENT/decisions/ADR-014-same-host-cors-without-password.md:9-17`，`109b137 AGENTS.md:32` |

### 7.4 已知局限（来自代码/文档）
- **只能靠 worker**：没有 worker 时 source 处理、嵌入、播客静默排队；异步 source 返回 `new` 状态需客户端轮询（`109b137 AGENTS.md:15`，`109b137 api/routers/sources.py:774-783`）。
- **检索能力有限**：只支持 BM25 与余弦，无 rerank/混合融合；英文词干分析器；引用粒度到整条记录；text_search 有 highlight overflow 需降级向量（`109b137 open_notebook/database/migrations/1.surrealql:65`，`109b137 open_notebook/domain/notebook.py:922-942`，`109b137 docs/2-CORE-CONCEPTS/ai-context-rag.md:95`，`109b137 docs/2-CORE-CONCEPTS/ai-context-rag.md:115`）。
- **检索函数脆弱**：同一对函数在 24→25→26→29 迁移中反复修正（范围条件破坏索引计划、先聚合再排序、insight 命中的父 source 解析）（`109b137 open_notebook/database/migrations/26.surrealql`，`109b137 open_notebook/database/migrations/29.surrealql`，`109b137 open_notebook/database/migrations/25.surrealql`）。
- **一致性/可靠性细节**：无连接池；`RecordModel` 进程内单例；会话锁仅进程内有效（`_session_locks` 内存字典）；source_chat 同步节点绕行被文档标为 fragile；embedding 命令 `ValueError` 返回 `success=False` 使 retry blocklist 失效；`CommandService` 的 list/cancel 是占位（`109b137 open_notebook/database/repository.py:116-129`，`109b137 docs/7-DEVELOPMENT/decisions/ADR-015-graph-streamed-chat-turns.md:18`，`109b137 api/routers/_chat_shared.py:72`，`109b137 open_notebook/graphs/source_chat.py:78-105`，`109b137 commands/embedding_commands.py:28-31`，`109b137 api/command_service.py:94-115`）。
- **凭证生命周期**：encryption key 轮换未实现，换 key 会孤立旧密文；`provision_provider_keys()` 改写 `os.environ` 的进程级副作用（`109b137 docs/7-DEVELOPMENT/content-processing.md:53`，`109b137 open_notebook/ai/key_provider.py:135-172`）。
- **能力缺口**：无多用户/权限；MCP 服务器在外部仓库；Ask 单轮、无多轮追问；no segment-level citation；Platform v-next 的 SurrealDB v3/镜像拆分/Celery 迁移仍未落地（`109b137 VISION.md:68-71`，`109b137 docs/5-CONFIGURATION/mcp-integration.md:162-176`，`109b137 docs/2-CORE-CONCEPTS/ai-context-rag.md:82`）。

### 7.5 值得借鉴 / 不可照搬
- **值得借鉴**：把“上下文级别”做成前后端共享的显式协议并在 UI 实时展示 token 数（`109b137 frontend/src/lib/hooks/use-notebook-chat.ts:172-212`）；prompt 注入防护用固定模板+变量注入并把用户内容与指令隔离（`109b137 open_notebook/graphs/transformation.py:42-57`，`109b137 open_notebook/graphs/prompt.py:22-28`）；DB 迁移按 PR 粒度 + 自动执行 + fail-fast（`109b137 api/main.py:262-268`）；播客“不自动重试 + 显式 retry”避免重复副作用（`109b137 docs/7-DEVELOPMENT/podcasts.md:36`）；错误分类表 + 类型化异常到 HTTP 的全局映射（`109b137 open_notebook/utils/error_classifier.py:22-116`，`109b137 api/main.py:369-458`）；provider 能力探测 API（`109b137 docs/7-DEVELOPMENT/decisions/ADR-007-optin-runtimes.md`）。
- **不可照搬**：SurrealDB 单库 + 库内搜索函数的组合在你的团队没有 SurrealQL/查询计划经验时会把检索质量与性能绑在 DB 上；单密码 + 默认 CORS 仅适用于可信单用户；启动时自动迁移在需要零停机或多副本的部署里风险高；进程内单例与进程内锁不能直接用于多 worker/多实例；依赖 SurrealDB 特定 `vector::similarity::cosine` 阈值 0.2 的检索质量不可移植（`109b137 docs/7-DEVELOPMENT/decisions/ADR-001-surrealdb.md:11`，`109b137 api/auth.py:36-78`，`109b137 open_notebook/domain/notebook.py:952-993`）。

## 8. 证据索引（按主题）

- **项目定位/原则**：`109b137 VISION.md:9`、`109b137 VISION.md:23-28`、`109b137 VISION.md:34-41`、`109b137 VISION.md:51-53`、`109b137 VISION.md:59`、`109b137 VISION.md:68-71`、`109b137 README.md:21`、`109b137 README.md:57`、`109b137 README.md:78`。
- **架构与部署**：`109b137 docs/7-DEVELOPMENT/architecture.md:14-34`、`109b137 docs/7-DEVELOPMENT/architecture.md:53-77`、`109b137 docs/7-DEVELOPMENT/architecture.md:92-106`、`109b137 docker-compose.yml:3-38`、`109b137 Dockerfile:57-74`、`109b137 Makefile:95-101`、`109b137 AGENTS.md:9-15`。
- **决策记录**：`109b137 docs/7-DEVELOPMENT/decisions/ADR-001-surrealdb.md`、`109b137 docs/7-DEVELOPMENT/decisions/ADR-002-external-libraries.md`、`109b137 docs/7-DEVELOPMENT/decisions/ADR-003-streamlit-to-nextjs.md`、`109b137 docs/7-DEVELOPMENT/decisions/ADR-004-background-workers.md`、`109b137 docs/7-DEVELOPMENT/decisions/ADR-006-migration-granularity.md`、`109b137 docs/7-DEVELOPMENT/decisions/ADR-007-optin-runtimes.md`、`109b137 docs/7-DEVELOPMENT/decisions/ADR-008-notebook-scoped-search.md`、`109b137 docs/7-DEVELOPMENT/decisions/ADR-009-pbkdf2-credential-encryption.md`、`109b137 docs/7-DEVELOPMENT/decisions/ADR-014-same-host-cors-without-password.md`、`109b137 docs/7-DEVELOPMENT/decisions/ADR-015-graph-streamed-chat-turns.md`、`109b137 docs/7-DEVELOPMENT/decisions/ADR-016-citation-rendering-remark-plugin.md`、`109b137 docs/7-DEVELOPMENT/decisions/PDR-001-single-user-first.md`、`109b137 docs/7-DEVELOPMENT/decisions/PDR-002-provider-agnostic-core.md`。
- **数据模型/迁移**：`109b137 open_notebook/database/migrations/1.surrealql:16-72`、`109b137 open_notebook/database/migrations/12.surrealql`、`109b137 open_notebook/database/migrations/21.surrealql`、`109b137 open_notebook/database/migrations/22.surrealql`、`109b137 open_notebook/database/migrations/24.surrealql:12-26`、`109b137 open_notebook/database/migrations/26.surrealql`、`109b137 open_notebook/database/migrations/29.surrealql`、`109b137 open_notebook/domain/notebook.py:36-154`、`109b137 open_notebook/domain/notebook.py:450-819`。
- **摄取/解析/命令**：`109b137 api/routers/sources.py:468-492`、`109b137 api/routers/sources.py:665-925`、`109b137 api/routers/sources.py:1207-1214`、`109b137 open_notebook/graphs/source.py:175-451`、`109b137 commands/source_commands.py:83-235`、`109b137 commands/embedding_commands.py:324-442`、`109b137 commands/podcast_commands.py:147-502`。
- **上下文/检索/生成**：`109b137 open_notebook/utils/chunking.py:33-112`、`109b137 open_notebook/utils/chunking.py:322-494`、`109b137 open_notebook/utils/embedding.py:27-285`、`109b137 open_notebook/utils/context_builder.py:34-74`、`109b137 open_notebook/utils/context_builder.py:218-359`、`109b137 open_notebook/utils/context_builder.py:362-512`、`109b137 open_notebook/graphs/chat.py:22-93`、`109b137 open_notebook/graphs/ask.py:28-208`、`109b137 open_notebook/graphs/source_chat.py:27-235`、`109b137 open_notebook/graphs/transformation.py:27-104`、`109b137 api/routers/chat.py:343-746`、`109b137 api/routers/search.py:25-267`。
- **模型/凭证/安全**：`109b137 open_notebook/ai/provision.py:10-69`、`109b137 open_notebook/ai/models.py:81-284`、`109b137 open_notebook/ai/provider_registry.py:1-113`、`109b137 open_notebook/ai/key_provider.py:29-356`、`109b137 open_notebook/domain/credential.py:105-361`、`109b137 open_notebook/utils/encryption.py:111-298`、`109b137 open_notebook/utils/error_classifier.py:22-143`、`109b137 api/main.py:83-485`、`109b137 api/auth.py:12-82`、`109b137 api/middleware.py:12-122`。
- **提示词/前端职责**：`109b137 prompts/chat/system.jinja:1-49`、`109b137 prompts/source_chat/system.jinja:16-61`、`109b137 prompts/ask/entry.jinja:12-45`、`109b137 prompts/ask/query_process.jinja:5-51`、`109b137 prompts/ask/final_answer.jinja:10-44`、`109b137 prompts/podcast/outline.jinja:44-72`、`109b137 prompts/podcast/transcript.jinja:61-92`、`109b137 prompts/transformation/execute.jinja:1-7`、`109b137 frontend/src/app/(dashboard)/notebooks/[id]/page.tsx:37-45`、`109b137 frontend/src/lib/hooks/use-notebook-chat.ts:172-212`。

## 9. 自检记录

- **锚点校验**：运行 `python E:\File\self\github\ardea\docs\research\repos\verify_anchors.py --repos-dir E:\File\self\github\ardea\repos E:\File\self\github\ardea\docs\research\repos\open-notebook.md`，结果：唯一锚点 292 个，ok=292，fail=0。另逐条人工抽查锚点行内容与结论的对应关系，重点检查：`VISION.md`、`docs/7-DEVELOPMENT/architecture.md`、迁移 1/24、`open_notebook/domain/notebook.py`、`open_notebook/utils/context_builder.py`、`commands/*`、`api/routers/sources.py`、`prompts/*`。
- **事实/判断分离**：第 1、2、3、4、7 节事实句均给锚点；第 5、6 节标题与首句标注“分析者判断”，并附推理链与锚点；决策记录逐条写证据强度与反证检查。
- **覆盖边界**：见第 0 节。未覆盖——未运行测试/服务/迁移，未全文读 `api/credentials_service.py`、`open_notebook/ai/model_discovery.py`、`api/routers/*` 中非主链路文件、`tests/` 全部用例、前端组件实现与样式；未核实 GitHub 上 PR/issue 原文（`gh pr view` 对文档中引用的 #372 等编号均返回不存在 PR，判断为 issue 编号，故正文仅以 VISION/ADR 作为出处，不引用 PR 标题）；未做任何性能/检索质量实测。
- **后续可补**：读 `tests/` 中 characterization 测试（chat/context/ask）核对行为契约；读 `api/credentials_service.py` 迁移与 provider 发现全流程；以真实 SurrealDB v2 跑迁移 1→29 验证检索计划与向量结果；核对 `README.md` 与 VISION 声明的一致性（README 宣称“20+ providers、100% local”属营销层表述，未验证所有 provider 与本地链路的实际可用性）。
