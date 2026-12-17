# Ardea 工程契约规范（Engineering Contracts）

本文档定义 Ardea 在数据模型、锚点溯源、向量空间、人类编辑主权、知识编译、书目生命周期与评测验证上的核心不变量。所有代码修改与后续扩展必须遵守这些契约。

---

## 1. 锚点生命周期契约（Anchor Lifecycle）

1. **三态模型**：`AnchorStatus` 严格限定为 `active`、`needs_review`、`orphaned`。
2. **禁止静默篡改原典引文**：
   - `anchor.MigrateAnchors` 在跨修订版本重绑时，**仅 Tier 1（原文逐字精确回投）** 可直接更新 `BlockID/SectionID/NormOffsetHint` 并维持 `active`。
   - **Tier 2/3（OCR 漂移、断行/重排等文本差异）** 禁止覆盖原始 `Exact`/`Prefix`/`Suffix` 并标为 `active`；必须保持原始引文不变，将状态置为 `needs_review`，并将新版本候选填入 `CandidateBlockID` / `CandidateExact` / `CandidatePrefix` / `CandidateSuffix` 与 `MigrationNote`。
   - 低于迁移阈值时置为 `orphaned` 并保留原引文。
3. **重索引校验（Reindex）**：
   - `Service.Reindex` 对 `active` 锚点使用 `anchor.VerifyQuoteInBlock(doc, a)` 验证 `Exact` 仍可在对应块中逐字回投；失败时降级为 `orphaned`，不得保留失效 `active` 锚点。

---

## 2. 向量空间与缓存契约（Vector Space & Cache Provenance）

1. **VectorSpaceMeta 血缘校验**：
   - `storage.VectorIndex` 记录 `VectorSpaceMeta{Provider, BaseURL, Model, InputVersion, Dim}`（当前 `EmbedInputVersion = "v2"`）。
   - `hnsw.Store` 在 Unix 与 Windows 实现中均持久化 `.space.json`，在 `Upsert` 与 `SetProvenance` 时对维度与向量空间一致性进行校验。
   - `Service.VerifyVectorSpace()` 在检索前校验当前配置的 Embedding 模型与索引血缘；不一致时快速失败并提示执行 `ardea reindex`。
2. **真实模型强制门禁**：
   - 正式构建、语义检索、`query` 语义召回与 `Reindex` 向量重建（当存在待向量化卡片时）禁止静默回退到本地确定性哈希向量（仅当显式设置 `ARDEA_ALLOW_LOCAL_EMBED=1` 或离线单元测试时允许）。
3. **长文本切分与缓存隔离**：
   - `BuildSectionEmbedInput` 保留最高 `32000` 字符（runes）上下文，由 `llm.OpenAIProvider.Embed` 按 `maxInputRunes`（默认 `4000`，`qwen3-embedding` 为 `1400`）分块编码后做 L2 归一化均值池化。
   - `internal/llm/cache.go` 使用 `cacheFormatVersion = "v2"`，并按 `BaseURL`、`Model`、`MaxInputRunes` 隔离缓存键。

---

## 3. 人类编辑主权契约（Human Ownership）

1. **统一判定**：`wiki.HasHumanEdits(page)` 为全仓库唯一判定标准——页面 `locked: true`、任意 `section_hashes` 值为 `"human"`、存在无基准哈希的新增章节、或导言/章节当前哈希偏离存储基线时，均视为人工接管。
2. **段落级保护与归档隔离**：
   - `wiki.MergePreservingHumanSections` 在重编时保留所有人工接管段落与导言。
   - 自动清理或 `RemoveBook` 仅归档无人工编辑的机器页面至 `wiki/.archive/`；`Reindex` 与 `Lint` 自动跳过 `.archive/`。

---

## 4. 认识论与引文防幻觉契约（Epistemic & Grounding Verification）

1. **高风险声明上下文窗口**：`S4` 在编译含 `refute`、`ironic`、`report` 或非作者 `Proposer` 的高风险断言时，通过 `GetAttributionWindow` 注入 `evidence_contexts` 供模型核对立场归属。
2. **增量修补引用校验**：`S4` 在执行 `s4_patch.md` 前先通过 `anchor.ExpandNumberedCitations` 展开旧编号脚注，以便校验 `allowedAnchors`；若检测到 `removed_anchors`（已有引用失效或被删除），自动退回 `s4_compile.md` 全量重编，防止失去支撑的旧论断滞留。
3. **非法锚点隔离（Quarantine）**：
   - `quarantineInvalidAnchors` 在发现未经授权或不存在的锚点标签时将其剥离；若同一断言行仍保留至少 1 个合法锚点则安静剥离，若剥离后已无任何有效锚点则追加 `【待核实：原引用无效】` 隔离标记（由 `ardea lint` 以 `quarantined_claim` 告警提示）。
4. **Query 检索与覆盖透明度**：
   - `Query` 支持 `--book` 书目过滤、概念别名扩展（从 `Meta.ListConcepts` 匹配 `Canonical` 与 `Aliases`），并在提示词中注入覆盖率摘要（已抽取节数 / 总节数）及三通道 rune 预算（Wiki `4500`、卡片 `4500`、原典归因窗口 `6000`）。

---

## 5. 概念消歧与按需编译契约（Disambiguation & On-Demand Compilation）

1. **同名异义拆分**：`curation/merges.yaml` 支持 `disambiguate` 规则（按上下文关键词将多义词拆分为独立概念节点，并自动加入互斥约束避免 S2 重新合并）。
2. **自动页数上限与按需绕过**：
   - `ardea.toml` 的 `[build].max_auto_concept_pages` 控制自动生成的概念页上限（默认 `24`）。
   - `schema/wiki.toml` 的 `pinned_pages` 与显式单页重编 `ardea wiki rebuild <slug>`（`RebuildPage`）绕过该上限。
   - `wiki/index.md` 对未生成独立页的概念透明标注，不产生虚假死链。

---

## 6. 书目生命周期与解析安全契约（Book Lifecycle & Parser Guards）

1. **全链路删除**：`Service.RemoveBook`（CLI `ardea books rm <book_id>` / API `DELETE /api/v1/books/{id}`）同步清理 SQLite、Bleve、HNSW、`build/cards`、`build/anchors`、`build/doc-ir`、活跃修订映射、`sources/sha256`（当无其他书共享该哈希时）以及非人工编辑的 `wiki/sources/<book_id>.md`。
2. **解析器资源上限**：
   - EPUB 解析强制限制 Zip 条目数（`<= 4096`）、单条目解压上限（`64 MiB`）、总解压上限（`256 MiB`）与高压缩比炸弹防护。
   - 外部 stdio 插件限制标准输出与 `doc_ir_path` 文件体积（`<= 256 MiB`）。
   - PDF 跨页续接段落合并 `PageLabel` 区间（如 `p. 1-2`）。

---

## 7. 评测契约（Evaluation Contract）

- `internal/eval/eval_test.go` 为确定性离线 mock 管线连线与回归测试，**不代表真实模型知识质量**。
- 真实模型端到端质量对比评测（Ardea Wiki+Query 对比原生混合检索基线）位于 `internal/eval/live_eval_test.go`，通过 `ARDEA_REAL_EVAL=1` 显式触发。
