# Ardea 文档索引

本目录收录 Ardea 的正式架构设计规范、研发任务规划及前期技术调研归档文档。

## 文档清单

| 分类 | 文档 | 标题 | 核心内容摘要 |
| :--- | :--- | :--- | :--- |
| **功能总览** | [feature-matrix.md](feature-matrix.md) | **Ardea 功能矩阵与功能关系详解** | 当前已实现功能的完整盘点：12 个功能域（书库/解析/分面分类/检索/编译/溯源/深度阅读/问答/产出/审计/插件/桌面端）的入口、产物与依赖矩阵，端到端数据流、数据资产职责、横切机制、典型场景、变更影响矩阵与离线/在线边界。 |
| **架构规范** | [architecture/design.md](architecture/design.md) | **Ardea 架构设计规范（v1.1）** | **当前定稿架构**：“文件为真相、数据库为缓存”，Go 核心 + 按需解析子进程插件 + `vivaui/viva` 原生 GPU 桌面端；`.ardea/` 采用 `SQLite + Bleve(gse+Bigram+概念桥接)` 零向量双引擎；融合 LLM-Wiki（Schema 驱动页面、节卡片中间层、增量修补+重建混合演进、确定性引文回填）。 |
| **工程契约** | [architecture/contracts.md](architecture/contracts.md) | **Ardea 工程契约规范** | 单一事实源工程不变量：锚点三态（`active`/`needs_review`/`orphaned`）、离线双引擎重建契约（`SQLite + Bleve`）、人类编辑主权（`HasHumanEdits`）、失锚隔离标注、概念消歧及 `RemoveBook` 清理语义。 |
| **设计哲学** | [architecture/knowledge-reading-philosophy.md](architecture/knowledge-reading-philosophy.md) | **Ardea 深度阅读与知识编研设计哲学** | 冻结长期承诺、边界与十条反模式：以“不可见的选择”诊断与“可核验、有条件、可纠偏的判断”为北极星，确立三类诚实保真承诺、正文确定性解析+视觉按需派生、四层职责分层（并列原典检索与结构解释）、体裁阅读棱镜与单书多视图投影。 |
| **架构提案** | [architecture/plugin-and-taxonomy-architecture.md](architecture/plugin-and-taxonomy-architecture.md) | **Ardea 单主书库分面分类、解析插件与导入事务架构规范（演进提案）** | 收敛后的下一阶段演进规范：单主书库 × 分面多标签（`tags[]` + `profile` + 统一 `Scope`）、仅 `parser` 角色与本机 `plugins.toml` 授权、单一 `file-batch` 协议与内核独占 IR、`revisions.json` v2 世代号提交点、`workspace/` 独立存储与批注抗漂移。 |
| **架构提案（草案）** | [architecture/plugin-architecture-proposal.md](architecture/plugin-architecture-proposal.md) | **Ardea 插件架构设计提案（草案 v0.1）** | 内核（真相目录、锚点溯源、存储与知识编译）保持不变，把解析、产物、阅读三类能力外置为按需启动的外部插件进程：统一角色协议与能力标签路由、产物清单与溯源、桌面端通用画面区。 |
| **开发指南** | [guides/plugin-development.md](guides/plugin-development.md) | **Ardea 插件开发与打包指南（面向开发者）** | 面向插件作者的规范：职责边界、`file-batch` v1 + `ARDEA_PLUGIN_DATA_DIR`、`ExtractedDocument` 校验红线、跨语言 `.ardea-plugin` 打包清单 `plugin.toml`、按能力分项 Doctor 与 CLI 退出码。 |
| **使用指南** | [guides/plugin-user-guide.md](guides/plugin-user-guide.md) | **Ardea 插件使用指南（面向普通读者）** | 零技术术语的桌面端操作指南：安装 `.ardea-plugin` 插件包、首次测试与平台安全提示、启停/卸载、分书库扫描文档策略与导入后继续识别。 |
| **任务规划** | [plan/implementation-plan.md](plan/implementation-plan.md) | **Ardea 任务规划与实施路线图** | 按纵向可验收切片拆解 Phase 1 MVP（M0–M6 共 20 个子任务与验收标准），并规划 Phase 2（Viva 桌面端与复杂 PDF 插件）与 Phase 3（MCP / 导出生态）里程碑。 |
| **任务规划** | [plan/book-retrieval-and-grounding-plan.md](plan/book-retrieval-and-grounding-plan.md) | **面向书籍本身的检索与引证强化方案** | 基于 SAG2 调研与 Codex（`gpt-6.3-astra`）独立复核收敛的 Wave 0–3 实施方案：归属与引证信任止血、统一原典召回底座、书籍化吸收逐词交错与缺口闭环、四层诊断与 30 题试金石评测（注：向量检索/Embedding 与 Phase 2 向量实验已随零向量重构移除）。 |
| **任务规划** | [plan/deep-reading-architecture-plan.md](plan/deep-reading-architecture-plan.md) | **Ardea 深度阅读、覆盖透明与多视图编研可执行方案** | 基于 `HEAD 9eeff78` 源码对勘与 Codex High 2 轮收敛的演进路线（W0–W3 补全 → W4 → W5 → W6 → Phase 2）：离线零调用双引擎 `reindex`、四维覆盖状态、`Unit`/`Edge` 持久 ID、有界 2A/2B 精读、单书导图/矩阵与稳定子页、跨书主题矩阵、统一预算账本与配对盲评准入门禁（注：向量分片、HNSW 与 Phase 2 向量实验已随零向量重构移除）。 |
| **适配记录** | [viva-gaps.md](viva-gaps.md) | **Viva 能力缺口与 Ardea 适配记录** | 记录 Viva `v0.7.1` 在字体排版、Markdown、桌面集成、2D 画布、光学玻璃材质、3D 书封与动效上的原生能力缺口、影响、Ardea 绕过方案、上游建议，以及已有但本次未采用的 API。 |
| 技术调研 | [research/00-architecture-overview.md](research/00-architecture-overview.md) | Ardea：个人智能图书馆架构设计汇总 | 早期项目构想汇总、6 大工程痛点分析与深度调研 Prompt（背景参考）。 |
| 技术调研 | [research/01-local-first-architecture-survey.md](research/01-local-first-architecture-survey.md) | 个人单机、本地优先“Agent + 按需 LLM-Wiki”图书馆架构调研 | 前期调研参考一：双库隔离（`core/derived`）、Docling、FTS5、USearch 与版本化 Schema 分析。 |
| 技术调研 | [research/02-microkernel-oss-and-tradeoffs.md](research/02-microkernel-oss-and-tradeoffs.md) | 个人单机“Agent+按需LLM-Wiki”图书馆架构深度调研：微内核设计、开源选型与工程权衡 | 前期调研参考二：三库挂载、MinerU 路由、双列 FTS5、抗漂移锚点与归因防幻觉文献综述。 |
| 技术调研 | [research/03-modern-library-management-insights.md](research/03-modern-library-management-insights.md) | 现代图书馆学与档案学藏书管理思想调研：对 Ardea 的触类旁通 | 提炼 IFLA LRM (WEMI)、PMEST/FAST 分面、文献保证原则、规范控制、`Reference Interview`、引文缺口分析、闭架分级、虚拟邻架与 OAIS/IIIF 对个人知识库的启发与落地优先级。 |
| 技术调研 | [research/04-library-science-kernel-and-desktop-review.md](research/04-library-science-kernel-and-desktop-review.md) | 现代图书馆学视角的 Ardea 内核与桌面端双轨评审与收敛报告 | 基于 `03` 向外拓展并与 Codex（`gpt-6.3-astra`，`effort=high`）完成 2 轮源码对勘辩论后收敛的 7 项 P0 隐患、7 条冻结架构决定、内核 8 项/桌面 9 项最终裁决与 Phase 0–4+ 实施路线图。 |
| 技术调研 | [research/repos/README.md](research/repos/README.md) | 开源 RAG / 知识库项目深度分析（RAGFlow、LightRAG、RAG-Anything、GraphRAG、Open Notebook） | 固定仓库快照逐项分析架构、决策记录、设计哲学与项目灵魂（每条结论锚定 commit/路径/行号），附横向对比小结与锚点校验脚本。 |
