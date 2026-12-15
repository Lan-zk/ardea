# Ardea 文档索引

本目录收录 Ardea 项目初始化阶段的技术调研文档，包括前期的架构汇总与两份独立深度调研报告。

## 文档清单

| 分类 | 文档 | 标题 | 核心内容摘要 |
| :--- | :--- | :--- | :--- |
| 技术调研 | [00-architecture-overview.md](research/00-architecture-overview.md) | Ardea：个人智能图书馆架构设计汇总 | 明确项目定位、视觉方向、6 大工程痛点、Canonical IR / 双层寻址 / 混合索引微内核骨架，以及上层扩展构想与调研 Prompt。 |
| 技术调研 | [01-local-first-architecture-survey.md](research/01-local-first-architecture-survey.md) | 个人单机、本地优先“Agent + 按需 LLM-Wiki”图书馆架构调研 | 提出双库隔离（`core.sqlite` + `derived.sqlite`），默认栈围绕 Docling、SQLite FTS5、USearch、BGE-M3 与版本化 Schema 展开。 |
| 技术调研 | [02-microkernel-oss-and-tradeoffs.md](research/02-microkernel-oss-and-tradeoffs.md) | 个人单机“Agent+按需LLM-Wiki”图书馆架构深度调研：微内核设计、开源选型与工程权衡 | 提出三库只读挂载（`canonical.db` + `human.db` + `agent.db`），默认栈围绕 MinerU/PyMuPDF 路由、双列 FTS5、sqlite-vec、Qwen3-Embedding、Salsa 惰性物化与 8 原语 MCP 展开。 |
