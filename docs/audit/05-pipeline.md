# 05 · 构建流水线（internal/pipeline）

> 回答：一本书从 CanonicalDocument 到 Wiki 页面 / 节卡片 / 概念 / 地图 / 深读证据图 / 问答 / lint / 影响分析 / 跨书对照矩阵，数据如何一步步流动、每一步落到哪个文件与哪张表、哪些地方会截断/丢弃/改变知识。
> 相关契约：`docs/architecture/contracts.md` §3–§8、§11。
> 文件规模（非测试）：build.go 646、s1_cards.go 599、s2_concepts.go 1373、s3_map.go 1118、s4_wiki.go 2905、reading_xray.go 415、reading_mindmap.go 1452、reading_pass2.go 2134、reading_reconcile.go 1189、syntopical.go 976、outputs.go 456、query.go 1811、lint.go 857、lint_counterfactual.go 112、impact.go 712。

## 5.0 血缘总图

```
source file ──parser──▶ CanonicalDocument ──▶ build/doc-ir/<book>@<rev>.json
                                                   │
   ┌──────────────────────── RunBuild ──────────────┴──────────────────────────────┐
   │ S1 extract（fast 模型, 逐节）                                                    │
   │   section text ─▶ s1_card*.md ─▶ SectionCard{summary, mentions, claims}        │
   │   claim.evidence_quote ─MintAnchorChecked─▶ Anchor(tier1 逐字) ─▶ SQLite anchors│
   │   cards ─▶ build/cards/<book>.jsonl ；anchors ─▶ build/anchors/<book>.jsonl     │
   │ S2 mergeConcepts（fast 模型 + 规则）                                             │
   │   mentions/claims ─▶ Concept{concept_id, canonical, aliases, kinds, tags}      │
   │ S3 createMap（Louvain + fast 模型命名 topic）                                    │
   │   concepts + cards ─▶ MapTree{topics, concepts, links} ─▶ build/map.json        │
   │ S4 compile（strong 模型，按 pageSpec 逐页）                                       │
   │   source/concept/topic/entity/work/synthesis 页 ─▶ wiki/**/*.md                 │
   │   evidence packs(attribution window + footnotes) ─▶ 引文核验 ─▶ 待核实标记        │
   │   wiki pages ─▶ SQLite pages + Bleve index + WikiLog                            │
   │ deep 模式：RunBookDeepReading（xray → pass2A/2B → pass3 → pass4 → reading views） │
   └───────────────────────────────────────────────────────────────────────────────┘
之后：query/agent 读 wiki+cards+windows 生成带引文回答；lint 校验页面与锚点；impact 计算改版影响。
```

构建入口与锁：`RunBuild`（`build.go:177`）先做模式归一（`preview`/`inspect`→inspect，另可选 `full`/`deep`），非 DryRun 时 `requireRealModels` 校验 `[llm]`（`llm.provider=none` 拒绝、必须 fast/strong model、OpenAI base_url 非空），随后 `library.AcquireLock(ctx, lib.Root)` 独占书库（`build.go:187-194`）。`inspect` 模式下 S1 仍以 `preview` 抽样（`selected()` 取 5 个代表节，`s1_cards.go:259`），S4 与指纹用 `inspect`；`deep` 模式在 S1 后 S4 前执行 `DeepReadingHook` 或 `runDeepReadingWithBuild`（`build.go:255-263`）。

### 5.0.1 预算与并发
- `newBuild`（`build.go:97`）：预算优先级 `opts.BudgetUSD > e.Budget.LimitUSD() > Lib.Config.Build.DefaultBudget`；若 Provider 实现 `WithBudget` 则克隆 Engine 并 rebind `b.ledger`（`providerTracksBudget=true`），否则 `chatWithRole` 用 `EstimateCost` 预留/结算（`build.go:290-350`）。
- `llmSem` 信号量限制并发 = `opts.Concurrency > LLM.MaxConcurrency`；每次模型调用 `ChatText`（target==nil）或 `ChatJSON`（带 schema）。
- `chatWithRole`：默认 fast 模型/MaxTokens 16384；`roleStrong` 或（roleAuto 且 target==nil）→ strong 模型；`ForceRebuild && target==nil` 才设置 `BypassCache`（JSON 调用始终可走 LLM 缓存）。
- `writeAtomic`（`build.go:356`）：同目录 `CreateTemp(".ardea-*")`→写→Close→Rename（无 fsync）。
- `evaluate`：DryRun 估算（`build.go:420-450`）——S1 每未完成节一次 fast；S2 每 16 个 surface 一次 fast；S3 每 10 个 term 一个 topic 命名；S4 每页一次 strong（`cardsPerPage = max(1,(len(cards)+新增节+页数-1)/pages*3)`）。

### 5.0.2 分类建议与覆盖
- `suggestClassifications`（`build.go:543`）：读 `curation/books.yaml`；跳过 `TagSource==human`（书行或 curation）；`SuggestBookClassification`（`s1_cards.go:139`，纯本地：卡片 mentions 必须在原典 fold 文本中逐字命中才计票，count≥2 取前 5，否则取前 3；profile 用 `library.SuggestBookProfile`）；`MergeAISuggestedClassification` 保留 human；保存 books.yaml 并 `Meta.UpdateBookClassification`（先写 YAML 再写 DB，失败不一致）。
- `effectiveBookClassification`（`build.go:585`）：Book 行 + `Lib.Classification`（curation）叠加：WorkID/IndexOnly/Profile/TagSource 以 curation 非空覆盖；Tags 若 curation 非空或 human 则覆盖。
- `overlayBookClassification`：把上述结果写回 doc.Book（供各阶段用）；**`doc.Book.Genre` 被保留，Profile/Tags 被覆盖**。
- `documents`（`build.go:360`）：`Meta.ListBooks` → 读 `DocIRPath(book,ActiveRevID)` JSON → 校验 `doc.Book.BookID/Revision.RevisionID` 与行一致（不一致报 `doc-ir mismatch`）→ overlay 分类。
- `partialBookBuild`（`build.go:276-278`）：指定 BookIDs 且无 Scope 且（`build/map.json` 或 `.stale` 已存在 或 总书数>本次书数）→ 只跑 S1(+deep) 再 `recordPendingAlignments(..., "partialBookBuild skipped S2/S3 cross-book alignment")` → 用现有 cards+map 做 S4 scoped 编译（`compile(ctx, allCards, tree, "")` → `b.partialBookBuild=true` 使 `compile` 的 `pageSpec` 过滤掉非 source 页，详见 §5.4.4），跳过 S2/S3 全量对齐。

## 5.1 S1 节卡片抽取（s1_cards.go）

流程：`plan` → `extract` → `extractOne`。每节一个 `sectionTask{doc, sec, text, cards(existing by section), done}`。
- `plan`（`:290`）：对每本非 IndexOnly 书读既有 `build/cards/<book>.jsonl`；只保留 `RevisionID==ActiveRevID` 的卡；预读 `Meta.ListAnchorsByBook` 构造 `active` 与 `knownRevAnchor` 集合；文本 = 该节所有 block.RawText + 脚注（前缀"注："）。
  - 复用条件 `t.done`：已有卡且有 summary/claims；`Model` 为空或等于当前 FastModel；`PromptHash` 为空或等于 `HashText(prompt+cardFormat)`；**每个 claim 必须有 AnchorID**；`VerificationStatus==needs_human_review` 时要求 anchor 仍在 knownRevAnchor；其它状态要求 anchor 为 active。满足且 `Meta!=nil` 时先 `UpsertCard` 刷新 DB 行）。
  - 跳过 `bibliography`/`index`/`IsNonContentSection` 节；`selected()`：preview/inspect 先剔除非内容节，再取 RuneCount≥200 的节，>5 个时等距抽样 5 个。
- `extract`（`:373`）：创建 Job（`build_s1_<mode>`，JobID 固定！同模式重跑覆盖同一 job 行）→ 并发 worker（min(Concurrency,len)），每 worker `extractOne`；失败 `cancel(fmt.Errorf("%s: %w", key, err))` 全批中止；`commit` 在互斥锁内顺序执行：
  1. `Meta.SaveAnchors(work, anchors)`；
  2. `Meta.UpsertCard(work, c, sec.Contributor)`；
  3. `Meta.ListAnchorsByBook` 全量重写 `build/anchors/<book>.jsonl`（每次提交都全量快照 + 原子写）；
  4. 用内存 `t.cards` 按 doc.Sections 顺序全量重写 `build/cards/<book>.jsonl`；
  5. `Meta.MarkJobItem`（断点续传依据：按 `revID:sectionID` 去重）。
  - `CardsCreated` 计数、`ProgressFn("S1",…)`；defer 更新 Job 状态（failed/canceled/completed）与 `SpentUSD`。
- `extractOne`（`:514`）：构造 SectionCard（CardID=`card_<sha256(rev:sectionID)[:8]>` 由 `shortID`，Model=FastModel，PromptHash）；最多 2 次尝试（第二次把被拒/歧义 claim 附在 input 后要求修正）：
  - 第一次响应先固定 `Summary` 和 `sanitizeExtractedMentions`（trim、去空、alias 去重限 2 个）；**第二次响应只处理 claims，不更新 summary/mentions**。
  - 每个 claim：`anchor.MintAnchorChecked(doc, sec.SectionID, evidence_quote)`（tier1 逐字）→ 失败/立场非法/命题空 → rejected；`matchCount>1 && attempt==0` → ambiguous 重试；第二次仍 `matchCount>1` → claim 保留但 `VerificationStatus=needs_human_review`，并把 anchor 标 `Status=needs_review` + `MigrationNote="ambiguous verbatim quote: N occurrences in section ..."` + Candidate* 字段（不进入 active）。
  - 唯一命中：`ClaimVerified`，Anchor 保持 active（MintAnchorChecked 产出 active）。`ClaimID=MintPersistentID("cl", bookID, sectionID, anchorID, proposer, proposition)`；同 ID 冲突时 `MintPersistentID("cl", base, n)` 递增后缀。`anchor` 收入返回切片。
  - 返回 anchors 只在成功加入 claims 时追加，且去重按 ClaimID；rejected/ambiguous 最终仍存在则**被丢弃**（不落库、不记录 rejected 列表到磁盘）。

## 5.2 S2 概念归并（s2_concepts.go）

目标：把 S1 卡片 mentions 的 surface 归并为 canonical Concept（含 aliases、kind、tags、多义拆分），供 S3 地图与 S4 页面分组使用。
- 分组结构 `groups`（并查集，`groups.allowed(a,b)` 按 kindGroup 兼容规则合并：`kindGroup` 映射 kind 到族，`sameKindCompatible` 限制同族/跨族合并）；`candidate{surface, kind, aliases, tags, books}` 聚合。
- `mergeConcepts`（`:712`）：
  1. 遍历 cards/mentions（`isNoisyConceptSurface` 过滤噪声）聚合候选与书籍 tags；
  2. `bilingualPairs`（`:134`）：原典中 `中文（English）` 等括号并列形态建立跨语言候选对（`bilingualName` 正则），直接 union；
  3. `detectDomainSplits`（`:240`）：对同学科 tags 完全不相交（`tagsDomainDisjoint`）的同 surface 概念，按 tag 域分组，批量 fast 模型裁定是否属于不同义项；产出 `surface → domain→senseQualifier` 映射（`b.surfaceSplits` 全程传递，`cardConceptsWithRulesAndSplits` 依域给 mention 选 sense）；
  4. `morphologyPairs`（`:529`）：词形相似（`lexicalMorphologySim`→n-gram Jaccard）候选对；
  5. `discoverBucketedLLMPairs`（`:588`）：按 bucket 批量 fast 模型发现跨 surface 合并对；
  6. 规则/人工 curation（`Lib.Aliases`/`Lib.Merges`、`loadDisambiguateRules`/`matchDisambigSense`）最后裁决；产出 `[]model.Concept`（ConceptID 稳定持久；Canonical 选择最长/最频繁 surface）。
  - LLM 裁定结果无逐字证据要求（S2 是概念归并而非引文），模型输出直接决定合并/拆分 → 影响所有下游页面分组的正确性。
- `conceptLookup`（canonical/alias → conceptID）；`cardConcepts(card, lookup)`、`cardConceptsWithRules`、`cardConceptsWithRulesAndSplits`（对每个 mention 依次：精确 lookup → 消歧规则 → domain split → 别名）。
- 候选问题 F-S2-1：`mergeConcepts` 中 LLM 合并/拆分无缓存指纹持久化（每次 build 调用即变）；同一 surface 的 domain split 依赖模型输出，结果不可复现且无审计记录（只有最终 concepts 落在 map.json）。
- 候选问题 F-S2-2：`detectDomainSplits` 仅在 tags 域完全不相交时触发，tags 缺失或相同域的多义概念不会被拆分。

## 5.3 S3 知识地图（s3_map.go）

- `ClusterLouvain(ids, edges)`（`:79`）：确定性 Louvain（`localMove` 按边权增益、固定遍历序），返回从细到粗的多个分区；自环计入度。
- `loadHumanTaxonomyRelations`（`:128`）：读 `Lib.Taxonomy` 的 `broader/narrower/related`（SKOS）转 `graph` 边。
- `buildStructuralAffinityEdges`（`:148`）：由卡片/概念共现、SKOS 关系构造带权图。
- `createMap`（`:267`）：概念分区（Louvain 各粒度）→ `isInvalidTopicTitle` 过滤 → `mergeOrphanClusters`/`fallbackClusterForOrphan` 处理孤立概念 → 每 topic 调 fast 模型命名（`s3_name.md`）→ `assignTopicIDs(topGroups, prior)`（按最大重叠复用 prior topicID）→ 生成 `MapTree{Topics, Concepts, Links, Version…}` → 写 `build/map.json`（`mapPath`）。
- `refreshIndexFromDisk`（`:759`）：把 wiki 页面（index.md）与 map 对齐；`sortCompiledFirst` 已编译页在前；`isUntouchedDefaultIndex` 判定默认 index 才自动重写，否则保留人工修改（不覆盖）。
- `LoadMap`/`BuildMapTree`（`:859-874`）：map.json 不存在则 `{}`。
- 候选问题 F-S3-1：`createMap` 的 topic 重命名/合并由 LLM 决定且结果只存在于 `map.json`，`prior` 复用仅按集合重叠，无稳定命名审计。
- 候选问题 F-S3-2：`assignTopicIDs` 若两个新 topic 与同一 prior 重叠最大，先到先得可能漂移（需与 s2 断点验证，见 09）。
- 候选问题 F-S3-3：Louvain 分区选择依赖内部经验参数；小图/孤立点直接退化为单点 topic，仍会调用命名 LLM（成本）。

## 5.4 S4 Wiki 编译（s4_wiki.go）

### 5.4.1 页面规划
- `pageSpec{Slug/Rel/PageType/Title/Cards/Subpages?...}`（`:~300` 起）；`pages(ctx, cards, tree, targetSlug)`：按 pageType 生成候选页：
  - source 页：`slug=bookID`，`groups[bookID]` 的卡；`formatBookSourceLabel` 标题。
  - concept 页：`slug=concept.ConceptID`；`scopeCardsForConcept` 取有 direct evidence（`conceptDirectEvidenceCountWithMap` 用 `cardConcepts` 计数，`cardHasExactMention`/`claimMatchesTerms` 辅助）的卡片；`selectBalancedConcepts` 限数量并尽量按域分桶平衡，`pinned`（`Lib.Pins`）优先；页内 `hasDirect && len(concepts)>5 && targetSlug==""` 时剔除 direct==0 且未 pin 的概念组。
  - topic 页：`slug=topicID`；实体/作品页（entity/work）由 `tree` 与卡片分组产生；synthesis 页来自 `curation/pins.yaml` 或已有页面。
  - `targetSlug` 非空时只生成该页（`RebuildWikiPage` 用）。
- `cardHashes`、`buildPageFingerprint`、`pageFingerprintExtras`（含 links、partitionIDs、attribution snapshot 哈希）构成页面指纹；`fingerprintMode` 区分 inspect/full/deep；`isProtectedFullOrDeepPage` 保护已由 full/deep 生成过的页面不被 inspect 降级。
- `splitSourceCards`/`fallbackDeterministicCardSplit`/`splitCardsBySubdimension`：超长页按 `WikiRules.MaxCardsPerPage` 拆分子页（大概念拆 Hub+子页），优先调 strong 模型按语义子维度拆分，模型漏掉/超限时确定性兜底，**不丢卡**（dedupe + omitted bucket）。

### 5.4.2 分区持久化（Hub + 子页）
- `manifestPathFor`/`partitionManifestPath`（`build/partitions/<hub>.json` 或 reading 分区清单，按 pageType 决定）；`planPartitions`（`:~1900`）：为 hub 的每组卡生成 `partitionCandidate`，与既有 manifest 的 active 分区按 section/anchor 重叠匹配：`mutual unique best` 复用原 `PartitionID/SubpageNum/Slug(_dN)`，否则分配新号；不再使用的旧分区标 `Retired`（**编号永不复用**）；匹配不唯一时在标题追加"（分区匹配不唯一，待人工复核）"；`finalizePartitionPlan` 落盘。持久 ID 用 `MintPersistentID("part", hubSlug, sectionIDs, anchorIDs)`（与 reading 视图的 `MintPersistentID("part", bookID, title)` 公式不同 → 见 F-READ-1）。
- 写页面时同步 `refreshReadingViewWikiSlugs`（见 §5.5.3）把 reading matrix/mindmap 节点指向新的 `_dN` slug。

### 5.4.3 证据上下文与编译提示
- `activeAnchor(ctx,id)`/`activeAnchorFromMeta`：仅返回 Status==active 的锚（经缓存）；`sanitizeAnchors` 删除所有非 active 锚标签。
- `filterCardsToActiveAnchors(cards, dbActive, RequireAnchorInClaim)`：剔除锚点非 active 的 claim（`RequireAnchorInClaim` 时还要求 AnchorID 非空）；页面输入卡片先经过此过滤；`packEligibleAnchors` 则允许 active 但 `AttributionDrift` 的锚进入证据包并显式标注省略。
- `buildEvidencePacks`（`:~900`）：对输入卡片每条 claim 建立 evidence pack：分类 `classifyEvidenceClaim`（third-party/stance-sensitive/first-party…，最多 24 个、每批 8 个）；每条含 `evidenceContextForAnchor`→`GetAttributionWindow`→`evidenceContextMap`（窗口块前文/命中/后文/脚注，脚注最多 16 条）；`attributionSnapshotHash` 参与页面指纹；`evidence_contexts` 上限 32，优先 stance 敏感第三方。`safeMeta` 包裹：Meta 不可用或无窗口 → 包内 `window_unavailable` 标记（不伪造上下文）。
- `evidenceContextForAnchor` 用 `storage.GetAttributionWindow`（见 02）；`evidenceBlockRecord` 把脚注块按 `RefByBlockID` 关联。

### 5.4.4 编译单页 `compilePage`（核心，`:~2100`）
1. 构造 prompt 上下文（页面目标、schema 指令、卡片列表、evidence packs、可用链接 `availableLink`、人写章节等）；`links` 白名单交给 `sanitizeWikiLinks`。
2. 调 strong 模型 `s4_compile.md`（`chatWithSchema` 无 schema？→ 文本/JSON 由 prompt 约束），生成 Markdown。
3. 校验/清理：
   - `unescapeWikiLinks` 修复被模型转义成 `\[\[` 的链接；
   - `findInvalidAnchors`：扫描正文 `{{quote:a_x}}` 与 `[^a_x]`，只要任一锚不在 `allowedAnchors`（由本次 `inputs` 的 active 锚 + 旧页 active 锚 + qref 提升）则判非法 → 带错误重试一次；仍非法 → `quarantineInvalidAnchors` 删标签并在行末加 `【待核实：原引用无效】`（表格分隔/标题/已有标记行除外）；
   - `sanitizeWikiLinks` 剔除不在白名单的 wikilink；
   - `ensureHubSubpageLinks` 自动补 Hub→子页链接。
4. `renderCompiledPage`（合并 human 章节，标记 human section hash）、`savePageScoped`：
   - 加锁 `s4Mu`；若旧页 `Locked` 则跳过（人工锁定页不与模型竞争）；
   - 查旧页；若无变化（指纹相同）直接 `syncPage`+`refreshReadingViewWikiSlugs`；
   - **增量 patch**：若移除锚点（`removedAnchors`）非空 → 强制整页编译；否则若仅部分卡变化 → 以变卡为 inputs、保留旧正文（`ExpandNumberedCitations(old.Body, old.Fm.Anchors)` 先展开编号脚注为 `{{quote:a_x}}`），调用 LLM 产出 patch，`reused` 语义由 `wiki` 合并；
   - `savePageScoped` 内再检查 `Locked`、`sanitizeAnchors`（移除全部非 active 锚标签）、合并人工章节、`wiki.AppendLog`（每页一条日志，按 s4Mu 串行）；
   - 写 `wiki/<rel>`（`writeAtomic`）；`syncPage`→`SyncWikiPage`（写 SQLite pages + Bleve + backlinks）；`refreshReadingViewWikiSlugs`。
5. `compile`（`:~1600`）：
   - 读全部 cards（`readCards` active rev）；`LoadMap`；`pages()` 产出 specs；过滤：`targetSlug` 只编译匹配页；**full 编译**（`BookIDs` 为空）先计算应存在的 rel 集合，已删除页/不再生成且未 human 编辑的页 `archivePage` 移到 `wiki/.archive/`（`compile` 里 `scoped` 判断：`BookIDs>0` 为 scoped，partialBookBuild 时只保留 source 页）；
   - 建立 wikilink 白名单（仅已存在/本次将生成的 slug）；逐页 `compilePage`（顺序执行；LLM 调用内部经 `llmSem` 并发，但页面写回 `s4Mu` 串行）；
   - `Result.PagesWritten`/`HumanPreserved` 统计；错误处理：`isFatalBuildErr` 区分致命错误与单页失败。
- 页面指纹组成：`cards` 哈希 + 输入锚点状态摘要 + `buildPartitions`/`links`/`attribution snapshots` + 模式；`pageFingerprintExtras` 与 `BuildPageFingerprint` 保证旧页在影响它的锚点/链接变化时重编译。
- `RebuildWikiPage`：锁定读页→构造目标 `slug`→`compile`（targetSlug）→返回新页；`RebuildPage` 无返回值包装。
- `activeManifestPartitionIDs`/`hasPartitionArtifacts`：判断旧页是否有可复用子页。

### 5.4.5 S4 候选问题
- F-S4-1：`quarantineInvalidAnchors` 与 `sanitizeAnchors` 均只在行尾加"待核实"或不留标记直接删除失效锚标签；`sanitizeAnchors` 删除时**不加待核实标记**（旧页引用的锚在重编译时若变 needs_review/orphaned，正文断言可能失去标记），与"禁止静默降级"存在张力。
- F-S4-2：`savePageScoped` 增量 patch 把 `ExpandNumberedCitations(old.Body, old.Fm.Anchors)` 展开后再交给模型，模型可改写旧内容；patch 失败回退路径/模型输出受 allowed 限制需在 service 测试覆盖。
- F-S4-3：`compile` 的删除/归档逻辑仅按"未被人工编辑"保护；human 摘要/章节 hash 判定粒度（章节级 vs 全文）若模型改写了非 human 部分保留 human hash 会造成内容漂移（wiki.MergePreservingHumanSections 见 08-wiki）。
- F-S4-4：`splitCardsBySubdimension` 的 LLM 拆分无逐字证据要求；子页 Hub 链接靠 `ensureHubSubpageLinks` 修补，若模型漏写子页标题可能断链。
- F-S4-5：`refreshReadingViewWikiSlugs` 只在 `compilePage` 写页后调用；若某页被 Locked 跳过或 reading 视图晚于 wiki 生成（deep hook 顺序：reading 在 S4 前），WikiSlug 可能滞后（`buildPartitions` 后无回填，直到下次页面重编译）。
- F-S4-6：`evaluate` 中页面数估算未计子页/分区页；预算可能低估。
- F-S4-7：`pages()` 概念配额（`hasDirect && len(concepts)>5` 丢 direct==0）依赖 `conceptDirectEvidenceCountWithMap` 的术语匹配（`cardHasExactMention`/`claimMatchesTerms` 纯子串），短概念名易误计数 → 页面选择偏差。
- F-S4-8：`compile` 中 `buildPageFingerprint` 使用 `ExpandNumberedCitations` 前的旧正文/锚点映射；若旧页人工改了脚注编号，指纹可能不变但内容已变（需结合 08-wiki 验证）。

## 5.5 深读（deep）流水线

### 5.5.1 xray（reading_xray.go）
- `runBookInspectXRayWithBuild`：`buildXRayInput`（目录 + 前置辅文≤2节×3000 runes + 末章 2500 + Nav index≤60/bib≤25）→ fast 模型 `reading_xray.md`（JSON schema）→ `BookXRay{SuggestedPrimaryLens, SuggestedSecondaryLenses≤3, Outline≤64, Questions≤24, Hypotheses≤24}` → `build/reading/<book>/<rev>/xray.json`。`EffectiveLens` 优先级：SectionLensOverrides（SectionID 或 HeadingPrefix 前缀匹配）> 分类 PrimaryLens > xray.SuggestedPrimaryLens；`secondaryLenses` 合并。
- 目录：`readingDir(lib, bookID, revID) = build/reading/<book>/<rev>`；`readingPromptHash`/`readingModelHash` 参与所有阶段指纹缓存。

### 5.5.2 pass2A/2B（reading_pass2.go）
- 常量 `defaultStateBudgetTokens=2000`；`eligibleReadingSections` 剔除 `isNonContentSection`；`essayKeyForSection`/`chapterKeyForSection`（anthology 按 essay、其余按首级标题）。
- **2A（每节 fast，`reading_pass2a.md`）**：`pass2AFingerprint`（块 ID/kind/pageLabel/rawText hash/ref/zone/contributor + lens + outline snippet + prompt/model hash）→ 命中 `pass2a/<sec>.json` 复用；否则 `runPass2ABlocks`（输出截断且块数>1 时左右二分递归）→ `normalizeDrafts`：
  - `quote`→`MintAnchorChecked`；失败→`Downgraded`（quote not found verbatim），unit 保留但降级为 `hypothesis`；`fact_grounded` 只在唯一逐字命中且 anchor 非 nil 时成立，否则降级 `hypothesis` 并记录原因（ambiguous/no verifiable anchor）；
  - `Evidence` = anchor(primary, Required) 或 block(context, Required=false)；`Voice`（fiction 默认 not_applicable 等）；definition 强制 scope=term；`UnitID=MintPersistentID("u", bookID, rev, sec, kind, scope, statement, evidenceKey)`；
  - `addNote` 为 `UnresolvedRefs` 生成 `note` 单元（hypothesis，可选锚）；`definitionsToDrafts` 把 definitions 也归一为 unit。
- **2A 全量**：最多 4 worker；合并 units/anchors 写 `pass2a/<sec>.json`；错误 cancel 全部。
- **2B（每节 strong，`reading_pass2b.md`）**：
  - `readingOrder2BSections`：reference 类按定义/条目依赖拓扑序，其余按节序；
  - `selectStateEntries`：从 ledger 按 query keys（100）/unresolved scope（60）/对比 marker（20 或 10）/kind 权重排序，装入 2000 token 预算，超出记 `truncated` + `GapNote("ledger state truncated: N entries omitted due to ... (primary source is never truncated)")`（合规显式标注）；`collectQueryKeys` 含 2A scope/lookupKeys/aliases + unresolved + 源文本包含的 ledger 键（≥2 runes 子串）；`resolveLookups` 按透镜过滤 eligible（anthology 同 essay、fiction narrativeOrder≤bound、reference 排除当前节等），产出 `LookupOutcomes` 参与指纹；
  - `buildPass2BInput`：原文永不截断；匹配的 ledger 条目"仅可使用这些 unit_id"；
  - `normalizeEdges`：`resolveLocalReference`（`local_n`/`unit_` 等前缀引用）→ `ValidateEdge`（关系 supports/qualifies/refutes/supersedes/resolves/foreshadows/defines/answers/cites/cross_ref 的 kind 约束）→ anthology 跨文仅 cites/cross_ref → `quote` 必填并 `mintAnchorFlexible`（当前节→按 block 所属节→遍历所有节）→ 必须唯一命中否则丢弃 `edge quote ambiguous`；`EdgeID=MintPersistentID("e", bookID, rev, fromID, relation, toID, anchorID)`；`Status=active`。
  - 2B shard 指纹 = 2A fp/output + lens/snippet/prompt/model/预算/查询键/outcomes/readVersions/truncated；命中 `pass2b/<sec>.json` 复用；`OutputHash`=unit 版本+edge 指纹。
- **主流程** `runBookDeepReadingWithBuild`：读/生成 xray；5 个 prompt hash（xray/2a/2b/reconcile/audit）+ modelHash 构成 `globalHash`；读 prior `manifest.json` 决定复用；2A→ledger（reference 书预填全部 2A）；2B 按序，每节取 eligible window，复用或调用；非 reference 才把 2A+2B units 入 ledger（reference 用全部 2A 预填）；`writeChapterSnapshots`（按章快照；reference 每章含全量 ledger；O(chapters×entries)）；`finalUnits`（2A then 2B 去重）；`runPass3Reconcile`；`allEdges` 去重；`collectReadingAnchors` 重建锚点并 `Meta.SaveAnchors`；`sanitizeQualifiers`；`Meta.ReplaceBookReadingGraph(bookID, graphUnits, allEdges)`；`runPass4Audit`；`projectReadingViews`；写 `manifest.json`（GlobalHash/XRayHash/ModelHash/PromptHashes/Sections/UnitCount/EdgeCount/Pass3EdgeCount/AuditHash/MindmapHash/MatrixHash/PartitionsHash/DefaultStateToken）与 `run-report.json`（Recomputed/Reused 计数、GlobalInputChanged、WholeBookInvalidated）。

### 5.5.3 reading 视图（reading_mindmap.go）
- 数据源：doc + `units`（来自 pass2/3 graph，调用方传入）+ `edges` + xray + effective classification；`readingLayoutOverlay` 读取 `curation/reading_layout.json` 与 `workspace/reading_layout.json`（workspace 覆盖非空字段；**仅展示**：RowOrder/ColumnOrder/HiddenRows/HiddenColumns/NodeOrder/HiddenNodes，不回写事实）。
- 透镜：`allReadingLenses` 6 种；`axesForLens`：expository[claim,condition,counterargument]、practical[prerequisite,steps,pitfall]、fiction 无固定列（动态节标题）、history[source,time,interpretation]、anthology[motif,voice]、reference[parameter,version,exception]、default[statement,qualification,context]。
- 过滤：`isHeadingOnlySection`（<40 非标题 runes）、`isBoilerplateReadingUnit`（"仅含标题"/"尚无正文论述"）；`unitStatusForDisplay`：`Citable=len(anchorIDs)>0`；**只要 evidence 有 AnchorID 字符串就标 AnchorActive/verified_evidence，不查 DB 锚点状态**（依赖上游 units 只引用 active 锚；但 2A 降级 unit 的 Evidence 可能只有 block → Missing/Partial，needs_review 锚若被 2B/3 边引用则可能误标）。`structuralGroupStatus` 任一子节点 verified_evidence → active/supported 否则 needs_review/partial（不伪造证据）。
- 矩阵：`assignMatrixCellKey` 按透镜把 unit 分到行列（expository 行=最相似 xray 问题 bigramOverlapScore→Scope→节标题；列按 kind/marker 关键词，marker 含"仅/只/但"等单字）；`conciseCellText`（220 runes 取 signal rank 最优 2 条依据，>2 加"（共 N 条依据）"）；`matrixCellText`（fiction 区分角色所知/实际事件）。
- `projectReadingViews`：写 `matrix.json`、`mindmap.json`、`partitions.json`（每行一个 partitionDraft；新旧分区匹配 overlap=节重叠×2+锚点重叠×1，mutual unique best 复用 ID/slug，否则 `SubpageNum=maxSub+1, slug=_dN, PartitionID=MintPersistentID("part",bookID,d.Title)`；匹配不唯一时标题加"（分区匹配不唯一，待人工复核）"；prior 搜索用 `build/reading/<book>/` 下**字典序最后**目录近似"最近"；未匹配 prior 标 `Retired` 保留）。
  - Mindmap：`root=MintPersistentID("mm", bookID, revID, "root", lens)`；每行 rowGroup structural_group + evidence_cell 叶（`MintPersistentID("mm", bookID, revID, "cell", Row, Col)`）；辅助透镜生成 lens_filter 叶不复制证据绑定；边按优先级（supersedes 0, refutes 1, resolves 2, qualifies 3, supports 4, other 5）排序，最多 40 条。
  - `LoadBookMindmap`/`LoadBookMatrix`/`LoadPagePartitions`；`RefreshReadingViewWikiSlugs(lib, bookID, revID, hubSlug, partitionSlugs)`：由 reading partitions manifest + `partitionSlugs` 覆盖建立 section→slug；mindmap structural_group WikiSlug=""，叶按 SectionID→slug 否则 hub 存在时 hubSlug；evidence_cell 按 UnitIDs；matrix.Cells 按 UnitIDs 多数投票（并列字典序小）；**hub 不存在时仍按 manifest 写 `_dN` slug**。

### 5.5.4 pass3 全局对账（reading_reconcile.go）
- `runPass3Reconcile`：**只追加边，不改不删 2A/2B 单元**。
  - 确定性：`resolves`（note scope 匹配 definition/entry_spec 的 keys，取最近一个）；`supersedes`（后节同 kind 的 definition/entry_spec/rule 替代前节，限最近一条）；`refutes`（`readingUnitRefutes`：kind=counterargument 或 stance=refute 或 statement 含 refuteMarkers；scope/aliases 键上连最近一个前节单元）；`qualifies`（`readingUnitQualifies`：kind=qualification 或 Qualifiers 非空）；`foreshadows`（叙事单元的相邻前向链接）；scope 键出现在 >12 个单元判为 generic（跳过 refutes/qualifies 广撒）；anthology 跨 essay 只允许 cites/cross_ref；每条边都 `mintAnchorFlexible` 并要求唯一命中。
  - LLM：输入全部 units（id/section/lens/kind/scope/epistemic/stance/statement/quote/narrative_order）+ 允许关系说明；`pass3-llm.json` 按 versions+prompt+model+lens 指纹缓存；输出边校验 from/to 存在、关系白名单、quote 逐字唯一；notes 收集。
  - 候选问题 F-READ-11：同一 key 上多个前节单元时仅连最近一个（设计如此注释），但 `linkedXxx[later.ID]` 以单元 ID 去重而非 key，同单元多个 key 可能产生不同前节的近似重复边（edgeSeen 以 edgeID+endpoint+relation 去重，可挡住完全相同）。
  - F-READ-12：`genericScopeKeyThreshold=12` 硬编码，主题型 scope 可能因条目多而整体跳过 refutes/qualifies 确定性边；LLM 边不受此限。
- **pass4 审计**（同文件 `runPass4Audit`）：
  - `structuralAudit`：重复 block id、unmapped block（无节/未知节/不在节 BlockIDs）、缺 block、FootnoteRefs 悬空/未被引用、NormToRaw span 非法（越界/倒序/重叠）、编号列举缺项（`enumParenRe`/`enumLineRe` 与 `totalCountRe` 声明总数>发现数）、锚点 `VerifyAnchor`、unit 校验（空 ID/重复/非法 kind/section/epistemic/supportLogic/空证据/未知 anchor/未知 block/qualifier 目标缺失）、edge 校验（空 ID/重复/端点缺失/ValidateEdge/无证据/未知 anchor）。
  - 风险分层：`semanticAuditRisk`（text 含否定/限定/对比/转折/条件 marker，或 lens=reference 含版本词，或单元 kind=qualification/counterargument/有 Qualifiers，或 stance=report/refute/ironic/uncertain，或 statement/quote 含否定/反驳词）；跨节边端点所在节强制 targeted；其余 lowRisk 按 id 稳定 hash 抽样 `sampleN=max(1,len/5)` 封顶 3；`EstimatedMissRate = sampled 中 discrepancy 数 / sampled 章节数`（无样本 → -1 且 MissRateMethod="not estimable: no low-risk sections sampled"）。
  - 每节指纹（raw blocks hash + zone/contributor + lens + unit versions + prompt/model hash）缓存 `audit-sections/<sec>.json`；每节调 `reading_audit.md`（strong）→ `auditLLMResponse`；discrepancy 必须 quote 能在本节 `MintAnchorChecked` 命中否则丢弃并记 note "dropped unverified audit discrepancy: ..."；unit_id 不在本节置空；kind 归一（omission/negation/qualifier/stance/exception/distant_revision/nuance，默认 nuance）；去重后写缓存；`auditAnchors` 追加保存；`Discrepancies` 按 section 顺序→kind→quote 排序；`SemanticDiscrepancies = clone`；`LoadBookAudit` 兼容旧字段。
  - 候选问题 F-READ-13：`structuralAudit` 的编号缺项检查在 `rawText` 上正则匹配，正文中普通括号数字（如"(1)"）可能误报；`totalCountRe` 的"共 N 项"与枚举编号可能属不同列表 → 误报。
  - F-READ-14：pass4 `stateBudget`/`states`/`stateBudget` 参数未使用（`_ = stateBudget; _ = states`），dead code。
  - F-READ-15：`EstimatedMissRate` 低风险抽样只覆盖最多 3 节 → 统计代表性弱，但方法名已声明 unverified-to-verified ratio。

## 5.6 跨书对照矩阵（syntopical.go）

- `SyntopicalMatrix(ctx, opts)`：无持久化，**即时计算**；返回 `SyntopicalReport{Question, Issues, Matrix, NeutralTerms, ScopeBooks}`；不写 curation/taxonomy。
- 输入问题/议题：`Issues` 或 `Terms` 或 `syntopicalIssuesFromQuestion`（含疑问/疑问词 → 整句为一个 issue；否则按 `versus/vs` 及中英文分隔符拆分，2–8 个且长度≤16 才拆分，否则整句）；`syntopicalTermsForIssue` 逐级拆分并补子词，停用词表过滤，按长度降序（长词优先匹配）。
- 数据加载 `syntopicalLoadBooks`（`:~400`）：`Meta.ListBooks`（fallback 读 cards 目录补出 bookID）；work = classification.WorkID 或 bookID；cards 只取 ActiveRevID（或 RevisionID 空）；units = `Meta.ListUnitsByBook`。
- 位置抽取 `syntopicalPositionsForIssue`：遍历 cards claims（text=Proposition+EvidenceQuote 或 Mentions surface 命中 issue terms）→ 提取 `original`（`syntopicalMentionTerm` 在 mentions 中找包含于 issue/summary/claims 的最长 surface，否则取 issue term）；`syntopicalExtractConditions`（条件子句）、`syntopicalExtractDefinition`（"是指/定义为…"）；stance/polarity（`syntopicalStance` + 否定词 `syntopicalPolarityTextMatch`）；`senseKey`=definition 或 original（小写）；无 claims 的卡用 Summary/Mentions；units 按 Statement+Qualifiers 文本匹配 issue terms，取 Evidence AnchorIDs（definition 角色优先）与 contributor；去重键=book|rev|anchor|claim|低层命题。
- 单元格状态 `syntopicalCellStatus(issue, workID, positions, ctx)`（`:~700`）：
  - 该 work 无 positions → `not_found_in_audited_scope`（label "本次已核范围未找到直接依据"）；
  - 全局 positions 的 senseKeys>1 → `incommensurable`（reason `different_sense`，同词异义不合并）；
  - **注意：传入的 positions 是"issue 全局所有 work 的位置"（`statusPositions=positions`），不是仅当前 work**——因此只要任一 work 支持、另一 work 反对，所有 work 的 cell 都会标 `conflict`/`conditional`/`incommensurable`（跨书对比语义，不是单书立场）；有支持/反对且条件集单一（同条件或均无条件）→ conflict（label 区分同条件/同义项）；有非空条件 → conditional（"条件不同，结论差异按条件成立"）；无条件但有范围差 → incommensurable（different_scope）；否则 support（"证据支持"）。
  - 候选问题 F-SYN-1：cell status 使用全局 positions，单个 work 内部互相矛盾/单方有 stance 时也会标 conflict/conditional；`label`/`reason` 与 `Translations` 单书内容可能不一致（需在 service 层解释为"跨书对照"）。
  - 候选问题 F-SYN-2：`syntopicalStance` 对 stance=endorse 返回 +1、refute/ironic 返回 -1、report/uncertain/空 返回 0 且再按文本否定词判 -1；文本含"不"的肯定陈述（如"不可避免"）会被误判为反对（`syntopicalPolarityTextMatch` 子串"不"？列表含"不是/并非/不会/不能/不成立/反对/反驳/相反/not /no /never/refute/oppose"，无单字"不"，但 "not " 可能误伤）。
  - 候选问题 F-SYN-3：类目 "support" 在所有同向位置（无冲突无条件无范围差）时给出，即使只有 1 个 work 有证据、其它 work 为 not_found（各自 cell 独立判定，但 not_found cell 不参与）；`MaxWorks` 截断后 `works` 只取前 N，其余 work 的 positions 仍存在于 `positions` 影响 status（截断后未显示的 work 若存在反对立场，会将可见 cell 标 conflict）→ 严重不一致风险。
  - 候选问题 F-SYN-4：term 匹配是纯小写子串（`syntopicalTextMatches`），短词/停用词边界问题；同位置同时命中多 term 只取第一个（按长度降序）。
  - 候选问题 F-SYN-5：`syntopicalLoadBooks` 用 `os.ReadDir(cardsDir)` 读所有 jsonl 建 fallback，不校验 book ActiveRev（若 Meta 缺失时按 c.RevisionID==""||==ActiveRevID，而 ActiveRevID="" 时接受全历史卡），可能混入旧版本卡。

## 5.7 结构化产物（outputs.go）

- `GenerateStructuredOutput`：把用户回答/证据整理为 `md|ppt|outline`（schema：slides{title,bullets[],notes,cites} 或 rows{section,claim,support,cites}）。
  - 允许锚点初始来自 `CitedAnchorIDs`（**未过滤 active**）；`SelectedEvidence` 每条 `QueryRef` 必须经 `VerifyQueryRefInMeta` 严格 span+active 校验，失败不计；有效证据为 0 → 直接 error "no selected evidence passed verbatim verification"（不调用模型）。
  - `VerifyOutputCitations` 将 Cites 分 Valid / 非 active(needs_review)/source_removed 等；`restricted` 时删除越界书；`Provider!=nil` 时 `allowed` 重建为 evidence 锚点并附 JSON payload `{question, answer, kind, allowed, evidence}` 调 `ChatJSON(output_<kind>)` → `outputDraft.apply` 校验各字段并用 `reAnyAnchorTag`/`reQRefTag` 删除不在 allowed 的标签；失败则 `Summary="模型未返回可用结构，已按原回答离线整理。"` 走 `offlineOutput`（md 原样；ppt/outline 按空行/标题/每 5 行切块；cites 从 refText 提取）。
  - 候选问题 F-OUT-1（已记 b8）：允许 `CitedAnchorIDs` 中的非 active 锚点保留在最终 Cites/输出（状态非 active 但未被删除），依赖调用方只传 active。
  - F-OUT-2：offline 路径不做逐字锚点验证（cites 可为任意 allowed 中 ID）；`Summary` 等从模型文本 `clean`（去标签）未做引文回投。

## 5.8 研究问答（query.go）

- `Query(ctx, opts)`：空白/缺模型报错；scope/BookIDs 归一求交集（交集空且 restricted → 不检索）；`SelectedEvidence` 分支走 `querySelectedEvidence`（逐条验证 + 固定"无法基于这些片段作答"答复 + 不调模型，若 0 条有效）。
- 词法路径：`ExtractUnicodeTerms` + `fold`；概念别名扩展（question 折叠串包含 canonical/alias → 加 terms/extraTerms；**extraTerms>8 时整批不拼入 lexicalQuery**）→ SKOS `ExpandNarrowerTerms`；`queryWikiPagesScoped` 全量扫 wiki 正文（跳过 index/log；restricted 只留 source 页及其子页；标题×3/slug×2 打分，切 section 后排序）；`selectQueryCards` 取 top5（cardQueryScore 子串）；`queryBlockCandidatesScoped`：`Lexical.Search(lexicalQuery, BookIDs, 10)` primary + `InterleavedMultiTermSearch` expanded（额外一次 fast 模型 `extractQueryExpansionTerms`）→ `resolveBlockHits`（section 命中→`ResolveSectionBlockMatch` 或 SectionNav 保留 sectionID；block 命中→清空 SectionID）→ `RRFMergeWeighted([primary, expanded],[1.0,0.45], k=RRFK||60, limit 10)`；空则 `blockIDsFromCards`（≤4）。
- 窗口：对每个候选 `GetAttributionWindow(DefaultWindow||1)`；restricted 过滤 book；navOnly 的 SectionNav 注入 `withNavOnlyBlocks`；`expandContiguousArgumentBlocks` 对 matched block 查前后节（`SelectArgumentBlocks`，最多 8 个候选）参与上下文。
- `probeOutOfScope`：restricted 且 wiki+card 命中<2 时，用 `cardQueryScore` 扫范围外卡片，按书 tags top3 生成范围外提示（"当前筛选范围内未充分覆盖；全库其他分类…另有 N 本书提及相关内容。"）。
- 上下文 `queryPromptContextScopedWithQRefs`：Coverage 摘要（`BuildBookChannelCoverage` + `FormatCoverageSummary`）；Wiki 节 4500 runes（**有省略说明**）；节卡片 4500 runes（**无省略说明**）；归因窗口 6000 runes（**无省略说明**）；每窗：书名/章节（`FormatSectionAttribution` zone/contributor/role）+页码+可用锚（非 navOnly）；navOnly 显示 section_navigation_only 提示；ephemeral `mintEphemeralQRef` 整段 qref（`qref_<sha256(book|block|rawStart|rawEnd)[:12]>`，含前文/命中段/后文/脚注）。
- 回答后处理：`NormalizeCitationTags` → `quarantineInvalidAnchors(normalized, allowedAnchors)`（allowed 来自上下文出现的锚且 `activeAnchor` 校验，restricted 还要书在范围）→ `quarantineInvalidQRefs(content, ephemeralQRefs)` → `anchor.BackfillMarkdown`（allowed 过滤+active）→ `finalizeQRefsVerified`（逐条 `VerifyQueryRefSpan(active)` 过滤、`quarantineInvalidQRefs`、`finalizeQRefs` 追加脚注定义 `[^qref]: 书名 · 章节 · 页码\n    > "Exact"`）。
- 保存 `saveQueryPage`：锁库；pageType synthesis/question（目录 schema 缺失 fallback `syntheses`/`questions`）；slug=SaveSlug 或 `shortID("q", question+"|"+scopeKey)`；`filepath.IsLocal` 校验；读旧页（Locked 拒绝）；`MergePreservingHumanSections`；旧 Anchors 展开编号→`{{quote:a_x}}`；`allowedSaveAnchors`=调用方 map（Query 传入 allowedAnchors）或 `result.CitedAnchorIDs`+旧正文锚；**QRef 提升**：merged 中出现 QRefID 的 ref → 必须 active → 读 doc-ir（带缓存）→ `MintAnchorAt(doc, BlockID, RawStart, RawEnd)` 要求 Exact 一致（不一致报 `promote %s: quote mismatch`）→ 追加到 `build/anchors/<book>.jsonl`（`loadBookAnchorsStrict`，支持 JSON 数组/JSONL）去重→收集 sqliteBatch → 正文 QRefID 替换为 AnchorID → 逐书写 JSONL → **最后** `Meta.SaveAnchors(sqliteBatch)`（非原子：JSONL 已写、DB 失败无回滚 → F-QUERY-3）；`BackfillNumberedMarkdown`；构造 WikiFrontmatter（Title/PageType/Anchors/ScopeSummary/ScopeBooks/UpdatedAt）→`renderCompiledPage`→writeAtomic→`syncPage`→`appendIndexLink`（在 index.md "## 问答沉淀" 节末尾插入 `- [[slug]] title`，Locked 跳过）→`wiki.AppendLog("query",…)`。
- 候选问题：F-QUERY-1/2/3/4/5/6/7（见 b8 摘要，写入 09）。

## 5.9 Lint 审计（lint.go + lint_counterfactual.go）

- `Lint(ctx, opts)`：逐页（跳过 index/log）检查；`opts.Deep` / `opts.Counterfactual` 触发模型审计。
- 确定性检查：
  - `stale_page`：非子页用 `pageCardsWithMap` 重建 `groups[slug]` → `cardHashes` 与 `fm.SourceCardsHash` 比对（不一致 warning "来源卡片已变化，请重新编译页面"）；子页 `_dN` 用 `groups[baseSlug]` 的 hash 集合校验 `fm.SourceCardHashes`。
  - 逐行锚点/脚注：`reLintAnchor` 匹配 `[^a_...]`；`FootnoteDef` 解析定义行+缩进续行并 `extractFootnoteQuote` 抽引文与 anchor.Exact 归一比较（不一致 error `quote_mismatch`）；number 脚注必须绑定 `fm.Anchors[number]`（否则 error `unbound_footnote`）；`missing_anchor`/`orphaned_anchor`/`anchor_needs_review`（带 MigrationNote）/`attribution_drift`（每页一次）；`dead_wikilink`（目标不在 `knownSlugs`）；`quarantined_claim`（出现 "【待核实：原引用无效】"）；原文明示类 section（标题含"原文明示/primary evidence/direct evidence/verbatim evidence/textual evidence"）中 `lintIsClaimLine` 为真且无引用的行 → `uncited_claim`。
  - 概念孤儿：`orphan_concept`（除 index/自身页外无人引用其 ConceptID/Canonical/任一 Alias/正文子串）。
  - 卡片目录：`VerificationStatus ∈ {unverified_anchor, stance_mismatch, needs_human_review}` → `unverified_claim`；`RequireAnchorInClaim` 且 AnchorID 空 → warning；AuthorStance 不在 `WikiRules.StanceValues`；`PinnedPages` 未生成 → `missing_pinned_page`。
  - 锚点全量（active）：`anchor_revision_mismatch`（RevisionID!=ActiveRevID）、`anchor_missing_block`。
  - 证据单元（safeMeta）：`SupportLogic=="all"` 时 required binds（Unit.Required 或全部）逐条校验：无 binds→`unit_evidence_incomplete`；AnchorID 缺失/orphaned/needs_review、BlockID 不存在、三者全空 → 分别 warning；QRef 只检查存在。
  - `pending_alignment` manifest 存在 → warning；curation YAML 解析失败 → error `curation_yaml_invalid`。
- Deep（`opts.Deep && len(citations)>0`）：Provider 必需；prompt `lint_deep.md`；按 anchor 聚合（仅 active）；`GetAttributionWindow(DefaultWindow||1)`；仅当窗口文本含对比 marker（虽然/然而/但是/谬/反驳/however/although/refute）才调用；`auditModel=AuditModel||Strong||Fast`；ChatJSON(JSON {stance_inversion,message,coverage_gaps})；issues 直接采用（severity 限 error/warning/info；file/line/anchorID 缺省取首引用）；任一 LLM 错误直接返回失败（无 fail-soft，F-LINT-3）。
- Counterfactual（`lint_counterfactual.go`）：对每页每行每 active 锚调用 `auditStance`（先对 disputed/contrast 词预筛，避免不必要调用；LLM prompt 要求 `stance_inversion/message`），返回非空 message → issue `stance_inversion` severity error；任一 LLM 错误中止。
- 候选问题 F-LINT-1/2/3/4/5/6（见 b8 摘要，写入 09）；另见 F-LINT-7：`reLintAnchor` 只接受 8–32 位十六进制 `a_[0-9a-f]`，若未来锚 ID 采用其他字符会漏检。

## 5.10 改版影响分析（impact.go）

- `ComputeBookImpact(ctx, bookID)`：只读，不改 Wiki；返回 `ImpactReport{BookID, AffectedPages, GapCandidates, CounterevidenceCandidates, AttributionDrifts}`。
- 受影响页面：`pageByAnchor`（每页 AnchorIDs + fm.Anchors + 正文 `a_` 正则）与 `Meta.ListBacklinksForAnchor` 并集；reason 按字典序取小（`addAffected` / `addBacklinkAffected` 去重）。
- 锚点状态：`AttributionDrift` → `ImpactAttributionDrift`（含 WikiSlugs）并 addBacklinkAffected("attribution_drift")；orphaned→"anchor_orphaned"；needs_review→"anchor_needs_review"；active 但 RevisionID!=ActiveRevID→"revision_mismatch"；BlockID `GetBlock` 失败→"missing_block"。
- source 页（slug==bookID）`SourceCardsHash` 与当前卡哈希不同→"source_cards_changed"。
- 订阅匹配（gap/counter）：订阅项来自所有 concepts（terms=Canonical+ConceptID+Aliases，gap=false）与页面（question/concept/entity/topic/work；question 一律 gap；其余 body 含 gapMarkers（库中空白/暂无/空白/未覆盖/待补充/未找到/缺少/尚无/gap/not found/no direct evidence/本次已核范围未找到）→ gap；terms=Title+去前缀 slug+Frontmatter.Concepts+对应概念别名；≥2 runes 去重）。haystack：每卡每 claim proposition+stance（counter=stance refute/ironic 或文本含 反例/反驳/并非/并不/不是/不成立/相反/质疑/counterexample/refute/contrary/opposes/not true；无 claim 的卡用 summary+mentions）；每 unit Statement（counter=kind=counterargument 或含 反例/反驳；anchorID 取首个 evidence）。任一 term 小写子串命中 hay proposition → GapCandidate(reason=gap_fill) 或 CounterevidenceCandidate(reason=new_counterexample)。
- 排序稳定输出；`safeMeta` 泛型 recover 防 MetaStore nil/closed panic（返回 "metadata store unavailable: %v"）。
- 候选问题 F-IMPACT-1/2/3/4/5（见 b8 摘要，写入 09）；另：`ComputeBookImpact` 对每 anchor 调 ListBacklinksForAnchor（N+1）且遍历所有页面/概念/卡片（O(P×C) 子串），大库慢。
- `pending-alignment.json`：`recordPendingAlignments`/`clearPendingAlignments`/`List`（无独立文件锁，依赖 RunBuild 锁）。

## 5.11 候选问题汇总（pipeline，编号对应 docs/audit/09-findings.md）

| ID | 位置 | 严重度 | 摘要 |
| --- | --- | --- | --- |
| F-S1-1 | s1_cards.go:514 | 中 | 第二次修正尝试不更新 Summary/Mentions；rejected claims 仅内存丢弃无审计落盘 |
| F-S1-2 | s1_cards.go:373 | 中 | JobID 固定 `build_s1_<mode>`，并发/重跑覆盖同一 job 行；anchors/cards 全量重写与 DB 事务非原子（先 DB 后文件，崩溃可能不一致） |
| F-S1-3 | s1_cards.go:290 | 中 | `plan` 复用条件对 `Model/PromptHash` 为空旧卡直接视为匹配（不强制重算）；anchor 仅在 status active 判复用，`AttributionDrift` 不触发重抽 |
| F-S2-1 | s2_concepts.go:712 | 中 | S2 归并/拆分完全由 LLM 裁定且无持久化审计/指纹缓存，不可复现 |
| F-S2-2 | s2_concepts.go:240 | 低 | domain split 仅 tags 域完全不相交时触发，多义概念易漏拆 |
| F-S3-1 | s3_map.go:267 | 中 | topic 命名/合并仅存于 map.json，prior 复用按集合重叠，无命名审计；LLM 失败策略需核对 |
| F-S3-3 | s3_map.go:267 | 低 | 单点/孤立 topic 仍调用命名 LLM（成本） |
| F-S4-1 | s4_wiki.go:sanitizeAnchors | 高 | 重编译时 `sanitizeAnchors` 静默删除变为非 active 的锚标签且不加"待核实"标记 → 失去证据的断言无标记 |
| F-S4-2 | s4_wiki.go:compilePage | 中 | 增量 patch 先展开编号脚注再交模型可改写旧正文；需保证 patch 仅追加/替换目标节 |
| F-S4-3 | s4_wiki.go:savePageScoped | 中 | human 章节保留依赖 hash 匹配，模型改写非 human 部分/章节边界漂移可能丢失人工内容或保留过期内容（需结合 08-wiki） |
| F-S4-4 | s4_wiki.go:ensureHubSubpageLinks | 低 | Hub→子页链接靠后补，标题变更可能断链 |
| F-S4-5 | s4_wiki.go:refreshReadingViewWikiSlugs | 低 | reading 视图（deep）先于 S4 生成，WikiSlug 回填滞后于 wiki 编译；Locked 页不刷新 |
| F-S4-6 | build.go:estimate | 低 | 预算估算未计子页/增量 patch，可能低估 |
| F-S4-7 | s4_wiki.go:pages | 中 | 概念页配额与 direct evidence 计数基于子串匹配，短概念名易误计数/误丢概念组 |
| F-READ-1 | reading_mindmap.go:buildPartitions | **高**（见 F-X-1） | reading 分区 ID 公式（MintPersistentID("part",bookID,title)）与 S4 planPartitions 公式不同，同一 `_dN` 体系两套 ID 来源；prior 搜索按目录名字典序近似最近 rev；retired 旧 ID 可能与新标题重号 |
| F-READ-2 | reading_mindmap.go:unitStatusForDisplay | 高 | 仅凭 evidence 中 AnchorID 字符串即标 AnchorActive/verified_evidence，不查锚点 DB 状态；needs_review/orphaned 锚会被显示为已验证 |
| F-READ-3 | reading_mindmap.go:assignMatrixCellKey | 低 | 列分类关键词含"仅/只/但"等单字，误判列 |
| F-READ-4 | reading_mindmap.go:RefreshReadingViewWikiSlugs | 低 | hub 不存在时仍写入 `_dN` slug 可能指向不存在页；structural_group WikiSlug 被清空 |
| F-READ-5 | reading_pass2.go:runBookDeepReadingWithBuild | 中 | 2B 复用 shard 分支不重算 unit 锚点（依赖最终 collectReadingAnchors 重建），若重建结果与 shard 中 Evidence.AnchorID 不同会悬空 |
| F-READ-6 | reading_pass2.go:normalizeDrafts | 高 | quote 不在原典逐字命中时仍保留 unit（hypothesis + block context），模型复述命题无逐字绑定进证据图 |
| F-READ-7 | reading_pass2.go | 低 | 每节 2A+2B 各一次模型调用且发送全文，成本线性；2B 状态 2000 token 截断有 GapNote（合规） |
| F-READ-8 | reading_pass2.go:eligibilityForSection | 中 | fiction eligibility 把 `NarrativeOrder` 与节序号 `sec.Seq` 混比，单位不一致 |
| F-READ-9 | reading_pass2.go:collectReadingAnchors | 中 | 重建锚点若 ID/失败与 unit.Evidence.AnchorID 不一致会悬空引用；SaveAnchors 未校验引用完整性 |
| F-READ-10 | reading_pass2.go:writeChapterSnapshots | 低 | reference 每章快照复制全量 ledger，O(chapters×entries) |
| F-READ-11 | reading_reconcile.go:runPass3Reconcile | 低 | LLM 边可绕过 generic scope 阈值产生大量近似边（受限 edgeSeen 去重） |
| F-READ-12 | reading_reconcile.go:runPass3Reconcile | 中 | genericScopeKeyThreshold=12 硬编码使主题型 scope 跳过确定性 refutes/qualifies |
| F-READ-13 | reading_reconcile.go:structuralAudit | 低 | 编号列表缺项正则匹配 rawText 中普通括号数字/声明总数可误报 |
| F-READ-14 | reading_reconcile.go:runPass4Audit | 低 | stateBudget/states 参数未使用（dead code） |
| F-READ-15 | reading_reconcile.go:runPass4Audit | 低 | 低风险抽样最多 3 节，EstimatedMissRate 代表性有限（已注明方法） |
| F-SYN-1 | syntopical.go:syntopicalCellStatus | 中 | cell 状态基于 issue 全局 positions 而非单 work；单书内矛盾也标 conflict（语义为跨书对照需明确） |
| F-SYN-2 | syntopical.go:syntopicalPolarityTextMatch | 低 | 否定词子串匹配（"not "等）可能误判 polarity |
| F-SYN-3 | syntopical.go:SyntopicalMatrix | 高 | `MaxWorks` 截断 works 列表但未截断 positions/status 计算 → 被隐藏 work 的立场仍影响可见 cell 状态 |
| F-SYN-4 | syntopical.go:syntopicalTextMatches | 低 | 纯子串匹配短词无边界；同位置只取首个命中 term |
| F-SYN-5 | syntopical.go:syntopicalLoadBooks | 中 | Meta 缺失 fallback 时 ActiveRevID 为空会接受全部历史版本 cards |
| F-OUT-1 | outputs.go:GenerateStructuredOutput | 中 | CitedAnchorIDs 未按 active 过滤，非 active 锚可留在最终 Cites |
| F-OUT-2 | outputs.go:offlineOutput | 低 | 离线整理不做逐字引文核验 |
| F-QUERY-1 | query.go:queryPromptContextScopedWithQRefs | 高 | 节卡片 4500/窗口 6000 runes 截断时静默 break 无省略说明，违反"截断必须显式标注"契约（仅 Wiki 节有说明） |
| F-QUERY-2 | query.go:Query | 低 | 概念扩展 extraTerms>8 整批放弃加入 lexicalQuery |
| F-QUERY-3 | query.go:saveQueryPage | 中 | QRef 提升先写 anchors JSONL 后写 SQLite，SaveAnchors 失败无回滚 → 磁盘/DB 不一致 |
| F-QUERY-4 | query.go:queryWikiPagesScoped | 中 | 每次查询全量扫描所有 wiki 正文，无页数/字节预算（大库性能与内存） |
| F-QUERY-5 | query.go:querySelectedEvidence | 低 | 校验重复读窗口/锚；未发现越权（VerifyQueryRefInMeta 严格） |
| F-QUERY-6 | query.go:queryBlockCandidatesScoped | 中 | 每次 Query 都额外调用 fast 模型做 query 扩展（即使问题简单），延迟与成本 |
| F-QUERY-7 | query.go:probeOutOfScope | 低 | cardQueryScore 含 CardID/BookID 字段参与子串匹配，可能被 ID 字面误命中 |
| F-LINT-1 | lint.go | 低 | 子页 stale 检查在 groups 为空时跳过/可能误报；概念页 groups 为空与 hash("") 比较 |
| F-LINT-2 | lint.go:extractFootnoteQuote | 中 | 取首个 " 到最后一个 "，脚注标题/章节含引号时解析错位 |
| F-LINT-3 | lint.go:Deep | 中 | 每 anchor 一次模型调用无 batch；任一失败中止整个 lint |
| F-LINT-4 | lint.go:lintIsClaimLine/inLiteralSection | 中 | uncited_claim 只覆盖原文明示类 section 且行启发式易漏/误 |
| F-LINT-5 | lint.go:anchor checks | 低 | revision mismatch/block 检查只遍历 active 锚，stale 非 active 锚不报 |
| F-LINT-6 | lint.go:conceptReferenced | 低 | body 子串匹配 Canonical/Alias 过宽（短词误判已引用） |
| F-LINT-7 | lint.go:reLintAnchor | 低 | 仅接受小写十六进制 8–32 位锚 ID |
| F-IMPACT-1 | impact.go | 中 | 订阅/反例为大小写折叠裸子串匹配，短 term 误报/漏报 |
| F-IMPACT-2 | impact.go:bookCards fallback | 低 | 回退从 claims 构造卡丢 Mentions/Summary；reason 取字典序最小非显式优先级 |
| F-IMPACT-3 | impact.go | 中 | 逐 anchor ListBacklinksForAnchor（N+1）与全页/全卡子串扫描，大库慢 |
| F-IMPACT-4 | impact.go | 低 | WikiSlugs 仅在 AttributionDrift 时填充 |
| F-IMPACT-5 | impact.go:pending manifest | 低 | 无独立文件锁（依赖 build 锁） |
