# Changelog

本文档记录 Ardea 的重要版本变更。自 `v0.1.0` 起，Ardea 正式确立三层旧数据向后兼容契约（详见 [docs/architecture/contracts.md](docs/architecture/contracts.md)）。

## [0.1.0] - 2026-12-27

首个正式可用基线版本（First usable baseline release）。

### 核心变化 / Highlights

- **零向量双引擎架构（Zero-Vector `SQLite + Bleve`）**：彻底移除 `coder/hnsw`、二进制向量分片、`Embedding` 配置与 `--reembed` 流程，`.ardea/` 收敛为纯本地 `SQLite + Bleve`。导入解析、词法与概念桥接检索、原文精读以及离线 `ardea reindex` 均严格零模型调用、零联网。
- **单一 Chat/Reasoning 模型即可运行**：正式构建、深度审计、研究问答与可选的词项扩展只需配置一个真实 Chat/Reasoning 模型，大幅降低上手门槛。
- **S1–S4 无向量知识编研管线**：
  - `S1` 随现有抽卡调用产出可选 `Mention.CanonicalKey` 与 `Aliases` 桥接字段；
  - `S2` 采用 LLM 跨领域同名异义裁定 + 四通道候选对召回（双语括号对、规范键/别名桥接、字面形态相似、分桶 LLM 发现）+ 统一 `s2_merge.md` 终审；
  - `S3` 基于按作品饱和共现边与有界结构亲和边（二级标签 / 人工 SKOS）聚类，并用单次 Fast LLM 处理孤立簇归属；
  - `S4` 使用单次结构化 LLM 一步完成大概念子维度分组与命名，并带 Go 侧无损覆盖与 `maxCards` 兜底。
- **可解释检索与受限扩词**：默认纯本地毫秒级检索返回命中证据等级 `SearchHit.Evidence`（`exact_phrase` / `heading_match` / `concept_bridge` / `lexical_bm25`）与可选 `--explain`；按需启用 `--expand`（API/MCP `expand`、桌面端“AI 扩词”）执行 Fast LLM 扩词 + 多词交错检索 + 受限权重 RRF（原查询 `1.0`，扩展路 `0.45`）。
- **深度阅读与多视图工作台**：支持三档模式（`inspect` / `full` / `deep`）、体裁阅读棱镜、单书 XMind 风格思维导图与二维矩阵、跨书主题矩阵、只读变更影响报告、在线核验、抗漂移逐字锚点与人类编辑主权保护。
- **双源签名应用内更新（CNB 优先 + GitHub 回退）**：保留 Viva Ed25519 签名验证，新增更新源切换（自动 CNB 优先 / 仅 CNB 镜像 / 仅 GitHub）、启动自动检查开关、跳过此版本、取消下载与查看更新日志。
- **完整 CI、三端发布与 CNB 镜像**：新增三端 CI（macOS / Windows / Linux）、三端桌面与多架构 CLI 发布、双份 Ed25519 签名更新 Feed（GitHub / CNB）以及 CNB 自动同步工作流（`waitforit-lan/ardea`）。

### 数据兼容基线 / Data Compatibility Baseline

- 自 `v0.1.0` 起冻结三层向后兼容承诺：
  1. **用户资产与真相层**（`sources/sha256/`、`ardea.toml`、`.ardea.credentials.toml`、`curation/`、`wiki/`、`workspace/`、`schema/`）：永久向后兼容，遇到高于当前程序版本的格式文件明确报错提示升级，严禁静默覆盖写坏。
  2. **可重算构建产物层**（`build/doc-ir/`、`build/cards/`、`build/anchors/`、`build/map.json`、`build/reading/`）：JSON/JSONL 字段只增不改义（新增字段须带 `omitempty` 与安全零值）。
  3. **派生索引缓存层**（`.ardea/`）：允许结构演进后通过离线零成本 `ardea reindex` 重建。
- 新增 `ardea.toml`（`version`）、`schema/wiki.toml`（`version`）与 `build/revisions.json`（`version`）的高版本拒绝升级护栏。

### 从 `v0.1.0-alpha.1` 升级指南 / Upgrading from `v0.1.0-alpha.1`

- 移除 `ardea.toml` 中的 `[embedding]` 段与 `[search]` 下的 `default_mode` / `semantic_weight`（及 `.ardea.credentials.toml` 中的 `[embedding]`）；
- 升级后执行一次离线 `ardea reindex` 重建双引擎缓存；
- 历史 `build/embeddings/` 与 `.ardea/vectors.hnsw*` 不再使用，可安全手动删除以释放磁盘空间。

---

*English summary: Ardea `v0.1.0` is the first stable baseline release, adopting a zero-vector `SQLite + Bleve` architecture requiring only a single Chat/Reasoning model, replacing vector stages across S1–S4 and retrieval with bridge terms, bounded-weight query expansion, and explainable lexical matching, adding a dual-source CNB/GitHub Ed25519-signed in-app updater, establishing the 3-tier backward-compatibility contract, and shipping full macOS/Windows/Linux CI, releases, and CNB mirror sync.*
