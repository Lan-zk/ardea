# 面向书籍本身的检索与引证强化方案（SAG2 调研收敛版）

> **来源与收敛背景**：本方案源自对 **SAG2（arXiv:2610.22588v2）**、`Zleap-AI/SAG-Benchmark` 与 `SAG-Wiki` 的深度调研，并经两轮 **Codex（`gpt-6.2-sol` / `gpt-6.3-astra`，`effort=high`）** 独立只读源码核查与对抗性收敛后定稿。
> **零向量重构已落地说明**：本方案的 Wave 0–3 归属隔离、逐字引证白名单、`MintAnchorChecked`、`InterleavedMultiTermSearch` 与四层诊断框架仍是 Ardea 现行底座；但所有涉及 Embedding / HNSW / 向量通道与 Phase 2 冷库原文向量的设计（如 `VerifyVectorSpace`、Embedding 与 `lexicalQuery` 分流、节向量落段）已随零向量重构正式移除。现行检索采用 `SQLite + Bleve` 双引擎、`CanonicalKey`/`Aliases` 概念桥接、`SearchHit.Evidence`（`--explain`）及可选有界权重 `--expand`（原查询 `1.0`，扩展词总权重 `0.45`）；`Book.IndexOnly` 语义更新为闭架纯词法参考（退出自动 Wiki 构建）。以下条目保留为历史演进记录。
> **核心前提**：Ardea 维护的不是碎片化的企业文档或百科条目，而是**书籍本身**——具有长程论证、章节目录、正文与脚注双流、副文本/译序责任边界、同源多译本（`work_id`）及长期复利编研需求。

---

## 一、第一性原则：从 SAG2“去其糟粕，取其精华”

1. **核心准绳**：先保证系统能准确回答 **“这句话是谁在什么地方、以什么身份、对什么主张说的”**，再优化它能找到多少相关段落。
2. **明确淘汰（去其糟粕）**：
   - 不以零模型建库取代 S1–S4 持续编研（注：真实 Embedding 已随零向量重构移除，正式构建与问答仅要求真实 Chat/Reasoning 模型）；
   - 不使用 SAG2 的自动 TF-IDF × 同句共现公式（Eq. 2–3）自动扩入证据池（书籍中极易被比喻、典故、译注闲笔带偏，混淆论证角色）；
   - 不默认固定两跳或对百余候选做逐段打分；
   - 不使用词面 TF-IDF DPP 替代作品（`work_id`）、责任主体与论证角色覆盖；
   - 不使用普通生成式 LLM 自报概率做证据判分器。
3. **书籍化吸收（取其精华）**：
   - **`Query` 保持一次性确定性取证**，将选证范围从单个技术节扩展为“同标题连续分节 + 关联脚注”，在有限论证范围内一次选齐互补论证段（立论/反驳/限定/脚注）；
   - **`Agent` 移植缺口追踪与早期证据重新解释**（读到新反证后允许将先前“已确认”结论降级或修正论证角色），配以 3 条程序级硬护栏（双预算、三态账本、显式对照最低覆盖）；
   - **逐词独立检索 + 轮询交错 + 命中路径留痕**：由 Agent 或已确认概念词表显式提供追查词项，Bleve 区分原样短语与宽松扩展，防止高频词淹没稀有专名；
   - **只读统计线索提示**：从已读正文/脚注中提取稀有专名、原语、引用著作线索及其来源短句，仅作只读提示，不自动扩池。

---

## 二、分阶段实施路线（Wave 0 → Wave 3）

### Wave 0：归属与引证信任止血（纯 Go 零模型成本）
- **0.1 消灭同段多锚点错引与 `anchor_id` 丢弃**：`internal/agent/tools.go`、`internal/storage/sqlite/store.go`
  - 只有其 `Exact` 原文被显式逐字展示给模型的 `anchor_id` 才进入白名单；始终为送入模型的原文块保留块级 `qref_*` 临时引用能力；指定 `anchor_id` 精读时优先展示该锚点而不被块首锚点覆盖。
- **0.2 跨节窗口归属隔离与副文本子标题继承**：`internal/parser/sectionizer.go`、`internal/storage/store.go`、`internal/storage/sqlite/store.go`、`internal/pipeline/query.go`、`internal/agent/tools.go`、`internal/agent/runner.go`
  - `ClassifySectionZone` 沿 `HeadingPath` 向上继承外层副文本/后记/书目/索引分区；
  - `AttributionWindow` 增加 `NeighborSections` 与 `SectionFor(blk)`，跨节邻段显式标注归属变化，脚注显式标明独立作者未确认；`SelectedEvidence` 模式同步补齐归属与脚注。
- **0.3 严格收口“可见即白名单”与最终引证强校验**：`internal/pipeline/query.go`、`internal/agent/tools.go`、`internal/agent/runner.go`
  - `toolReadWiki` 先截断再从可见正文登记锚点；`queryPromptContextScopedWithQRefs` 修复 `wb.Len() > 0` 缺陷并先确认落入预算再登记 `qref`；
  - `finalizeAnswer` 在回填前实时核验锚点仍为 `active` 且在范围内，回填失败绝不裸放行标签；`FinalizeQRefsVerified` 调用 `storage.VerifyQueryRefSpan` 实时复验 `qref`；阻止 Agent 零工具调用直接输出无依据陈述。
- **0.4 S1 重复引文位置消歧与测试假象修复**：`internal/anchor/anchor.go`、`internal/pipeline/s1_cards.go`、`internal/agent/agent_test.go`
  - 新增 `MintAnchorChecked` 统计同节（正文+脚注）匹配次数；`matchCount > 1` 时降级为 `ClaimNeedsHumanReview` + `AnchorNeedsReview` 并记录歧义注记；
  - 修复 `agent_test.go` 中 `sec_id` → `section_id` 参数拼写错误。

### Wave 1：统一原典召回底座与 `index_only` 边界清理（注：Embedding / HNSW 相关项已随零向量重构退役）
- **1.1 共享检索与门禁核心**：`internal/retrieval/retrieval.go`、`internal/service/service.go`、`internal/pipeline/query.go`、`internal/agent/tools.go`、`internal/storage/store.go`
  - 修复 `RRFMergeWeighted` 节/块混合合并时的字段撕裂与 `agent/tools.go` 参数传反问题；
  - *（已退役）原 `VerifyVectorSpace` 与 Embedding/词法分流已随零向量重构移除，统一收敛为 Bleve 词法 + 概念桥接与可选有界词项扩展。*
- **1.2 节命中不再盲落首段 + 支持非拉丁/非汉字原语**：`internal/retrieval/retrieval.go`、`internal/pipeline/query.go`、`internal/agent/tools.go`
  - 节级命中走通用 Unicode（含希腊/希伯来/西里尔/CJK 二字组）与节内稀有度加权落段 `ResolveSectionBlocks`，零重合时明确标注章节级命中（原 HNSW 节向量入口已退役）。
- **1.3 `index_only` 边界与覆盖报告透明化**：`internal/service/service.go`、`internal/retrieval/retrieval.go`
  - 现行语义下 `index_only` 书籍作为闭架纯词法参考书目，退出自动 Wiki 构建（保留词法检索、历史锚点与人工笔记）；Coverage 收敛为 `Parsed / LexicalIndexed / Interpreted / Citable` 四维状态并明示仅词法渠道。

### Wave 2：书籍化吸收 SAG2 精华
- **2.1 `Query` 连续同标题论证选证**：在相邻同标题自动分节 + 直接关联脚注内做互补论证多段选证，合并重叠窗口并按作品/副文本均衡预算，未闭合远距离指代显式提示缺口。
- **2.2 `Agent` 缺口追踪 + 3 条程序级硬护栏**：双预算（`MaxToolCalls` + `MaxEvidenceRunes` 含脚注）、三态账本（搜过/读过/可引）、显式多书对照最低覆盖检查；`list_claims` 按概念查询时按 `(work, author_stance)` 均衡采样。
- **2.3 Bleve 原样短语 + 逐词交错 + 只读线索提示**：`SearchQuery.ExactPhrase` 支持严格短语；`InterleavedMultiTermSearch` 逐词独立检索与轮询交错并保留 `MatchedTerm`；`toolReadSection` / `toolGetWindow` 附带只读统计线索提示。

### Wave 3：四层诊断与 30 题书籍试金石评测（Phase 2 门禁）
- **四层诊断框架**：`L0 原典解析与归属` → `L1 召回候选池` → `L2 模型可见上下文` → `L3 最终引证与回答`。
- **30 题（6 组 × 5 题）试金石评测集**（`internal/eval/book_litmus_test.go`）：覆盖精准定位与脚注回指、同节/跨自动分节反驳（含远距离指代）、跨书对读与同源多译本必过组合题（含 3 个强化变体）、冷库跨语与同名异义、`preview` 漏抽与范围外拒答。
- **Phase 2 实证门禁**：冷库独立原文向量实验已随零向量重构终止；仅保留非向量的重排 / `SubgraphPPR` 开关（默认关闭），须经四层归因实测验证净救回、零归属退化、延迟与成本预算达标后再开启。
