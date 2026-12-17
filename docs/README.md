# Ardea 文档索引

本目录收录 Ardea 的正式架构设计规范、研发任务规划及前期技术调研归档文档。

## 文档清单

| 分类 | 文档 | 标题 | 核心内容摘要 |
| :--- | :--- | :--- | :--- |
| **架构规范** | [architecture/design.md](architecture/design.md) | **Ardea 架构设计规范（v1.1）** | **当前定稿架构**：“文件为真相、数据库为缓存”，Go 核心 + 按需解析子进程插件 + `vivaui/viva` 原生 GPU 桌面端；`.ardea/` 采用 `SQLite + Bleve(gse+Bigram) + HNSW` 混合检索；融合 LLM-Wiki（Schema 驱动页面、节卡片中间层、增量修补+重建混合演进、确定性引文回填）。 |
| **工程契约** | [architecture/contracts.md](architecture/contracts.md) | **Ardea 工程契约规范** | 单一事实源工程不变量：锚点三态（`active`/`needs_review`/`orphaned`）、向量空间血缘校验、人类编辑主权（`HasHumanEdits`）、失锚隔离标注、概念消歧及 `RemoveBook` 清理语义。 |
| **任务规划** | [plan/implementation-plan.md](plan/implementation-plan.md) | **Ardea 任务规划与实施路线图** | 按纵向可验收切片拆解 Phase 1 MVP（M0–M6 共 20 个子任务与验收标准），并规划 Phase 2（Viva 桌面端与复杂 PDF 插件）与 Phase 3（MCP / 导出生态）里程碑。 |
| 技术调研 | [research/00-architecture-overview.md](research/00-architecture-overview.md) | Ardea：个人智能图书馆架构设计汇总 | 早期项目构想汇总、6 大工程痛点分析与深度调研 Prompt（背景参考）。 |
| 技术调研 | [research/01-local-first-architecture-survey.md](research/01-local-first-architecture-survey.md) | 个人单机、本地优先“Agent + 按需 LLM-Wiki”图书馆架构调研 | 前期调研参考一：双库隔离（`core/derived`）、Docling、FTS5、USearch 与版本化 Schema 分析。 |
| 技术调研 | [research/02-microkernel-oss-and-tradeoffs.md](research/02-microkernel-oss-and-tradeoffs.md) | 个人单机“Agent+按需LLM-Wiki”图书馆架构深度调研：微内核设计、开源选型与工程权衡 | 前期调研参考二：三库挂载、MinerU 路由、双列 FTS5、抗漂移锚点与归因防幻觉文献综述。 |
| 技术调研 | [research/repos/README.md](research/repos/README.md) | 开源 RAG / 知识库项目深度分析（RAGFlow、LightRAG、RAG-Anything、GraphRAG、Open Notebook） | 固定仓库快照逐项分析架构、决策记录、设计哲学与项目灵魂（每条结论锚定 commit/路径/行号），附横向对比小结与锚点校验脚本。 |
