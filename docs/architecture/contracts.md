# Ardea 工程契约规范（Engineering Contracts）

本文档定义 Ardea 在数据模型、锚点溯源、向量空间、人类编辑主权、知识编译、书目生命周期与评测验证上的核心不变量。所有代码修改与后续扩展必须遵守这些契约。

---

## 1. 锚点生命周期契约（Anchor Lifecycle）

1. **三态模型与数据库约束**：`AnchorStatus` 严格限定为 `active`、`needs_review`、`orphaned`；SQLite `anchors.status` 施加 `CHECK` 约束与触发器（`trg_anchors_status_insert` / `trg_anchors_status_update`，覆盖历史旧库），写入与状态更新入口校验枚举合法性。
   - **回链（Backlinks）统一口径**：`SyncWikiPage` 与 `Reindex`（`reloadWikiLinks`）均**仅对 `AnchorActive` 建立正式 `backlinks`**；`needs_review`、`orphaned` 与缺失锚点跳过不建正式回链。
2. **禁止静默篡改原典引文**：
   - `anchor.MigrateAnchors` 在跨修订版本重绑时，**仅 Tier 1 且逐字相等（`cand.exact == old.Exact`）** 可直接更新位置并维持 `active`。
   - Tier 1 归一化漂移（如空白/Unicode 差异导致原始文本变化）以及 **Tier 2/3（OCR 漂移、断行/重排等文本差异）** 禁止覆盖原始 `Exact`/`Prefix`/`Suffix` 并标为 `active`；必须保持原始引文不变，将状态置为 `needs_review`，并将新版本候选填入 `CandidateBlockID` / `CandidateExact` / `CandidatePrefix` / `CandidateSuffix` 与 `MigrationNote`。
   - 低于迁移阈值时置为 `orphaned` 并保留原引文。
3. **正文与脚注全链路一致**：
   - `MintAnchor`、`MigrateAnchors` 与 `VerifyQuoteInBlock` 统一覆盖正文块（`doc.Blocks`）与脚注块（`doc.Footnotes`）；`GetAttributionWindow` 对脚注通过 `RefByBlockID` 找回正文引用上下文。
4. **重索引校验（Reindex）**：
   - `Service.Reindex` 先将空状态归一化为 `AnchorActive`（并拒绝非法枚举），随后对 `active` 锚点校验修订版本、块存在性及 `anchor.VerifyQuoteInBlock(doc, a)`；任一失败均**保留记录并明确降级为 `orphaned`**，不得静默丢弃。

---

## 2. 向量空间与缓存契约（Vector Space & Cache Provenance）

1. **VectorSpaceMeta 血缘与快照提交**：
   - `storage.VectorIndex` 记录 `VectorSpaceMeta{Provider, BaseURL, Model, InputVersion, Dim}`（当前 `EmbedInputVersion = "v2"`）。
   - `hnsw.Store` 在 Unix 与 Windows 实现中均持久化 `.space.json` 与提交清单 `.manifest.json`（校验 `Count`、`Dim`、`IDsSHA256`、`DataSHA256`、`MetaSHA256`、`SpaceSHA256` 及非空 `Provenance` 跨文件一致性），且在持锁状态下完成原子提交；Windows 端在加载、写入与检索阶段均严格校验向量维度。
   - 共享函数 `storage.VerifyVectorSpace` 在 `Search`、`Query`、`S1` 与 `RebuildPage` 统一执行：非空索引缺少**完整**血缘（`Provider`、`BaseURL`、`Model`、`InputVersion`、`Dim`）或模型/维度/端点不匹配时快速失败并提示执行 `ardea reindex`，禁止在生成向量前提前写入血缘或为未知旧索引直接补贴当前模型身份。
2. **真实模型强制门禁与凭据隔离**：
   - 正式构建、语义检索、`query` 语义召回、单页重编 `RebuildPage` 与 `Reindex` 向量重建（当存在待向量化卡片时）禁止静默回退到本地确定性哈希向量（仅当显式设置 `ARDEA_ALLOW_LOCAL_EMBED=1` 或离线单元测试时允许）。
   - API 切换 `provider` 或 `base_url` 且未显式提供 `api_key` 时**同时清除旧密钥及其环境变量绑定（`APIKeyEnv`）**，禁止跨服务继承或经 `ReloadConfig` 重新加载；`allowCredentialForBase` 严格要求同源（相同 `scheme`、`hostname` 与有效端口），跨端口或跨主机备用地址不得携带主端点密钥。
3. **长文本切分与缓存隔离**：
   - `BuildSectionEmbedInput` 保留最高 `32000` 字符（runes）上下文，由 `llm.OpenAIProvider.Embed` 按 `maxInputRunes`（默认 `4000`，`qwen3-embedding` 为 `1400`）分块编码并校验响应索引与维度一致性后做 L2 归一化均值池化。
   - `internal/llm/cache.go` 使用 `cacheFormatVersion = "v2"`，并按实际服务端点 `BaseURL`、`Model`、`MaxInputRunes` 隔离缓存键。

---

## 3. 人类编辑主权契约（Human Ownership）

1. **统一判定**：`IsPreambleHumanOwned` 与 `IsSectionHumanOwned` 为全仓库唯一判定标准，同时驱动 `wiki.HasHumanEdits(page)` 与 `wiki.MergePreservingHumanSections`——页面 `locked: true`、任意 `section_hashes` 值为 `"human"`、无基线哈希的非空导言/章节、或导言/章节当前哈希偏离存储基线时，均视为人工接管并原样保留。
2. **人工脚注与归档隔离**：
   - `ExpandNumberedCitations` 与 `BackfillNumberedMarkdown` 仅剥离 frontmatter 映射确认属于机器的编号脚注，保留用户手写编号脚注且自动避让编号。
   - 自动清理或 `RemoveBook` 仅归档无人工编辑的机器页面至 `wiki/.archive/`；`Reindex` 与 `Lint` 自动跳过 `.archive/`。

---

## 4. 认识论与引文防幻觉契约（Epistemic & Grounding Verification）

1. **高风险声明上下文窗口与活跃证据过滤**：`S4` 在进入模型前即过滤非 `AnchorActive` 断言，并在编译含 `refute`、`ironic`、`report` 或非作者 `Proposer` 的高风险断言时，通过 `GetAttributionWindow` 注入 `evidence_contexts`（对超限或不可用窗口通过 `evidence_contexts_omitted_anchors` 显式点名）。
2. **基于数据库真实状态的增量回退**：`S4` 通过数据库核验 `dbActiveAnchors`（仅 `AnchorActive`）计算 `removed_anchors` 与页面指纹；在 `s4_patch.md` 前先通过 `anchor.ExpandNumberedCitations` 展开旧编号脚注，若检测到 `removed_anchors` 自动退回 `s4_compile.md` 全量重编。
3. **非法锚点隔离（Quarantine）**：
   - `quarantineInvalidAnchors` 在 `S4` 与 `Query` 中均以最终注入模型的有效锚点为白名单（白名单为空时不跳过隔离），剥离未经授权或已失效的锚点标签；若剥离后已无任何有效锚点则追加 `【待核实：原引用无效】` 隔离标记（含表格数据行；由 `ardea lint` 以 `quarantined_claim` 告警提示）。
4. **Query 检索隔离与覆盖透明度**：
   - `Query` 支持 `--book` 书目过滤（限定 `book_ids` 时排除跨书概念/主题页并校验证据归属），仅从**检索到的证据上下文**（不含用户问题文本）提取白名单，按 `NormalizeCitationTags` -> `quarantineInvalidAnchors` -> `BackfillMarkdown` 严格校验 `allowedAnchors`、`AnchorActive` 与 `BookIDs`；Wiki 上下文按完整 `Section` 证据单元切分，不截断正文段落。

---

## 5. 概念消歧与按需编译契约（Disambiguation & On-Demand Compilation）

1. **同名异义拆分与全链路一致**：`curation/merges.yaml` 支持 `disambiguate` 规则（按上下文关键词将多义词拆分为独立概念节点，并对 2 个及 3+ 个义项生成两两互斥约束避免 S2 合并）；`MapTree.CardConcepts` 在 S2/S3/S4/`RebuildPage` 与 `Lint` 之间共享同一消歧结果。
2. **自动页数上限与按需绕过**：
   - `ardea.toml` 的 `[build].max_auto_concept_pages` 控制自动生成的概念页上限（默认 `24`）。
   - `schema/wiki.toml` 的 `pinned_pages` 与显式单页重编 `ardea wiki rebuild <slug>`（`RebuildPage`）绕过该上限。
   - `wiki/index.md` 对未生成独立页的概念透明标注，不产生虚假死链。

---

## 6. 书目生命周期与解析安全契约（Book Lifecycle & Parser Guards）

1. **幂等全链路删除与库级锁**：
   - `Service.RemoveBook`（CLI `ardea books rm <book_id>` / API `DELETE /api/v1/books/{id}`）先持久化删除意图 `build/tombstones/<book_id>.json` 以支持失败后幂等重试并防止 `Reindex` 复活已删书籍（`Reindex` 对墓碑书籍仅跳过不删除权威 Doc-IR；若用户重新导入同一书籍，`AddBook` 先清理残留墓碑与衍生产物再重新索引）；同步清理 SQLite、Bleve、HNSW、`build/cards`、`build/anchors`、`build/doc-ir`、活跃修订映射、`build/map.json`（含 SQLite `concepts`）、`sources/sha256`（仅在确认无其他书共享时）以及非人工编辑的 `wiki/sources/<book_id>.md` 与子页 `wiki/sources/<book_id>_d*.md`。
   - `AddBook`、`RemoveBook`、`Reindex`、`RunBuild`、`RebuildPage`、`Query --save` 与 Wiki 编辑 API 共享进程内互斥通道与跨进程 OS 文件锁 `.ardea.lock`（解锁时不删除锁文件，崩溃自动释放）；`Service.Open` 启动时自动恢复中断的 `.ardea.old` / `.ardea.staging-*` 交换，`Reindex` 失败回滚后自动重开可用存储句柄。
   - Obsidian 导出遇到索引缺失的锚点时标注 `[原典引用缺失]`（不臆断原因）而不中断导出。
2. **解析器资源上限**：
   - EPUB 解析强制限制 Zip 条目数（`<= 4096`）、单条目解压上限（`64 MiB`）、总解压上限（`256 MiB`）与高压缩比炸弹防护。
   - 外部 stdio 插件限制标准输出与 `doc_ir_path` 文件体积（`<= 256 MiB`）。
   - PDF 跨页续接段落合并 `PageLabel` 区间（如 `p. 1-2`）。

---

## 7. 评测契约（Evaluation Contract）

- `internal/eval/eval_test.go` 为确定性离线 mock 管线连线与回归测试，**不代表真实模型知识质量**。
- `internal/eval/quality_baseline_test.go` 为 Waves S1–S3 知识质量基线与大库规模基准测试，覆盖译者序归属、跨译本同作品聚合、同名异义、多书抽样、立场倒置、`preview` 覆盖透明与无关问题拒答。
- 真实模型端到端质量对比评测（Ardea Wiki+Query 对比原生混合检索基线）位于 `internal/eval/live_eval_test.go`，通过 `ARDEA_REAL_EVAL=1` 显式触发。

---

## 8. 图书管理与知识编研演进契约（Waves S2–S4）

1. **单源策展与 SKOS 关系隔离**：
   - `curation/books.yaml` 为书目覆盖字段（`title`、`author`、`work_id`、`index_only`、`tags`、`profile`、`parser_hint`、`tag_source`）唯一事实源；`curation/pins.yaml` 仅保留 `pinned_pages` 与 `hidden_nodes`。
   - `curation/taxonomy.yaml` 同时承载组合书架 `shelves` 与概念语义关系 `relations`（`subject` / `broader` / `narrower` / `related` / `source`）；`SaveShelves` 与 `SaveConceptRelations` 在库锁下相互保留对方数据。
   - `Search` 与 `Query` 仅对人工确认（`source == ""` 或 `source == "human"`）的 SKOS 关系执行 **1-hop narrower** 词表扩展（上限 8 个额外词），严禁将 `ai_suggested` 或 2-hop 传递闭包静默注入召回。
2. **副文本归属、`work` 页型与 LibGuide 边界**：
   - 解析器提取 `Book.Contributors` 与节级 `Section.Zone` / `Contributor` / `ContributorRole`；`S1` 跳过 `bibliography` / `index` / TOC 噪音节并注入贡献者上下文；`S3` 按作品（`work_id` 回退 `book_id`）饱和聚合共现权重、对互近邻语义边去重，并在 `Jaccard >= 0.6` 唯一最优时复用 `TopicID`。
   - `S4` 支持 `work` 页型与 `topic.toml` 的 `推荐阅读路径（入门→进阶）`，所有阅读路径推荐必须严格落地于输入 `book_sources` / `book_coverage` 的馆藏已有书目，严禁编造外部书目。
3. **可重建 SQLite 派生卡片索引**：
   - `cards`、`card_mentions`、`claims`、`card_concepts` 属于可从 `build/cards/*.jsonl` 与 `build/map.json` 100% 无损重建的派生表（`Service.Reindex` 恢复，重解析与删书清理），`ListClaimsByConcept` 按命题/引文是否直接出现概念名或别名区分 `DirectMatch` 与同节非直接命题。
4. **工作区私有 `QueryRef`、证据板与按需晋升**：
   - 普通 `Query` 对无现成 `S1` 锚点的召回块在内存中签发临时 `qref_*`（`workspace.QueryRef`），`SelectedEvidence` 模式与普通 `Query` 均**不得写入**共享 `build/anchors/` 或 SQLite `anchors`；仅在显式保存至 Wiki（`saveQueryPage` / `PromoteQueryRefsAndSaveNote`）时在库锁下逐字核验并晋升为永久 `a_*`。
   - 证据板持久化于 `workspace/pinboard.json`，`StructuredOutputOptions.SelectedEvidence` 与 `VerifyOutputCitations` 支持基于证据板的 `md` / `outline` 定向产出及 `QueryRef` 逐字核验。

---

## 9. 书籍导向检索、归属隔离与可见白名单契约

1. **可见即白名单与同段多锚点配对**：
   - `Query` 与 `Agent` 仅允许将**实际落入模型可见预算且逐字展示给模型的 `anchor_id`** 纳入本轮白名单；截断或超预算丢弃的窗口/Wiki 段落不得提前登记锚点或 `qref_*`。
   - 对送入模型的原典块始终保留块级 `qref_*` 临时引用能力；同一段落存在多个局部活跃锚点时，按展示文本一一配对，显式指定 `anchor_id` 精读时优先保留该锚点而不被块首锚点覆盖。
   - `Agent` 回填失败时禁止放行原始 `[^a_*]` 标签；普通 `Query` 与 `Agent` 在落盘/输出前统一通过 `VerifyQueryRefSpan` 实时复验 `qref_*` 当前修订与逐字区间。
2. **副文本子标题继承与跨节归属隔离**：
   - `ClassifySectionZone` 沿 `HeadingPath` 向上继承外层 `front_paratext` / `back_matter` / `bibliography` / `index` 分区，避免译者序/编者导言下的子标题丢失贡献者归属。
   - `AttributionWindow` 通过 `NeighborSections` 与 `SectionFor(blk)` 保留跨节邻段元数据；`Query`、`Agent` 及 `SelectedEvidence` 模式按段显式标明跨节归属变化与脚注独立作者未确认状态。
3. **S1 重复引文歧义降级**：
   - `anchor.MintAnchorChecked` 统计同一节正文与脚注内的非重叠匹配次数；`matchCount > 1` 且无法唯一确定位置时，S1 必须将声明标为 `needs_human_review` 并将锚点置为 `needs_review`，禁止静默标为 `verified` + `active`。
4. **词法/语义分流、节落段与 `index_only` 退出语义召回**：
   - 别名与 1-hop SKOS 扩展仅用于词法检索，原始问题单独送入 `Embed()` 与节内落段；HNSW 节向量携带的 `firstBodyBlockID` 仅作导航线索，`Query` 与 `Agent` 必须走通用 Unicode 节内落段解析（无字面重合时显式标明章节级语义命中）。
   - `index_only: true` 书籍退出 `Search` / `Query` / `Agent` 自动语义召回与 `Reindex` 向量重建，保留历史锚点与人工笔记并在 Coverage 中如实标明仅词法渠道。

