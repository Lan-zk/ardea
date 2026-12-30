# 02 · 数据模型与持久层血缘（model / storage.sqlite / storage.bleve）

> 阅读方式：本页回答「一个数据对象长什么样、落在哪张表/哪个索引、字段由谁写、被谁读」。
> 相关契约：`docs/architecture/contracts.md` §1、§2、§3、§8.3、§10.2。

## 2.1 对象总览（internal/model）

| 对象 | 文件 | 关键字段 | 真相层级 |
| --- | --- | --- | --- |
| `Book` | `internal/model/document.go:24-45` | `BookID`, `SHA256`, `ActiveRevID`, `WorkID`, `IndexOnly`, `Profile`, `Tags`, `Contributors` | SQLite `books`（可重算自 `curation/books.yaml` + 解析） |
| `Revision` | `internal/model/document.go:48-56` | `RevisionID`, `ParserName`, `DocIRPath` | SQLite `revisions`；Doc-IR 在 `build/doc-ir/` |
| `Section` | `internal/model/document.go:59-73` | `SectionID`, `Seq`, `HeadingPath`, `Zone`, `Contributor`, `BlockIDs` | SQLite `sections`；Doc-IR 内 |
| `Block` | `internal/model/document.go:97-112` | `BlockID`, `Kind`(heading/paragraph/quote/table/entry/footnote), `RawText`, `NormText`, `NormToRaw`, `FootnoteRefs`, `RefByBlockID`, `Locations` | **不可变原典真相**，Doc-IR |
| `FootnoteRef` / `Span` / `BlockLocation` | `internal/model/document.go:76-94` | 正文→脚注 ID；规范化文本↔原文偏移；页码/bbox/文本区间 | Doc-IR |
| `ParseQuality` | `internal/model/document.go:115-127` | `Grade`,`Score`,`TextPages`,`LowTextPages`,`DuplicateRatio`,`GarbledRatio`,`FootnoteCoverage`,`Warnings` | Doc-IR `quality` |
| `CanonicalDocument` | `internal/model/document.go:130-145` | `SchemaVersion`,`Book`,`Revision`,`Sections`,`Blocks`,`Footnotes`,`Warnings`,`Coverage`,`NavAssets`,`Quality` | `build/doc-ir/<book>.json` |
| `BlockCoverageEntry` | `internal/model/coverage.go:6-13` | `BlockID`,`Stream`(body/footnote),`Disposition`(content/paratext/navigation/bibliography/index/parse_anomaly) | Doc-IR `coverage` |
| `BookNavAssets` / `IndexEntry` / `BibliographyEntry` | `internal/model/coverage.go:15-40` | 书后索引条目、参引条目（显式 `InLibrary`，不将参引当馆藏） | Doc-IR `nav_assets` |
| `VisualCompanion` | `internal/model/coverage.go:43-54` | 视觉派生说明，**不是正文、不铸锚点** | Doc-IR `visual_companions` |
| `Anchor` | `internal/model/anchor.go:20-42` | `AnchorID`,`BookID`,`RevisionID`,`SectionID`,`BlockID`,`Exact`,`Prefix`,`Suffix`,`NormOffsetHint`,`Status`(3态),`Candidate*`,`MigrationNote`,`Attribution`,`AttributionDrift*` | SQLite `anchors`（+ `build/anchors/` 文件） |
| `SectionCard` | `internal/model/card.go:112-126` | `CardID`,`SectionID`,`Summary`,`Mentions`,`Claims`(含 `ClaimID`,`AnchorID`,`VerificationStatus`) | `build/cards/*.jsonl` + SQLite 派生 `cards/claims/card_mentions` |
| `Claim` | `internal/model/card.go:100-110` | `ClaimID`,`Proposition`,`Proposer`,`AuthorStance`,`Modality`,`EvidenceQuote`,`AnchorID`,`VerificationStatus` | 同上 |
| `Mention` | `internal/model/card.go:82-88` | `Surface`,`Kind`,`CanonicalKey`,`Aliases` | 同上 |
| `Concept` | `internal/model/wiki.go:6-14` | `ConceptID`,`Canonical`,`Kind`,`Aliases`,`TopicID` | SQLite `concepts` ← `build/map.json` |
| `TopicCluster` / `MapTree` | `internal/model/map.go:1-26` | `Topics`,`Concepts`,`Edges`,`CardConcepts`,`ConceptTagCounts`,`DomainSplits` | `build/map.json` |
| `WikiFrontmatter` / `WikiPage` | `internal/model/wiki.go:17-45` | `Locked`,`SectionHashes`,`Anchors`,`SourceCardsHash`,`BuildFingerprint`,`Subpages` | `wiki/*.md`（人工主权层） |
| `Backlink` | `internal/model/wiki.go:56-63` | `AnchorID`,`BlockID`,`BookID`,`WikiSlug`,`Role`(citation/判断角色) | SQLite `backlinks`（PK `anchor_id, wiki_slug, role`） |
| `EvidenceUnit` / `EvidenceEdge` / `EvidenceBind` | `internal/model/unit.go:96-137` | `ID`(持久ID),`Kind`(13种),`Voice`,`Statement`,`Qualifiers`,`Evidence`,`SupportLogic`(all/any),`EpistemicStatus` | SQLite `evidence_units`/`evidence_edges`/`unit_evidence` |
| 五维状态 | `internal/model/unit.go:139-186` | `Anchor` + `Support` + `Coverage`(4态) + `Applicability` + `Publication` | 派生展示（`model.SynthesizeReaderDisplay` `unit.go:280-325`） |
| `BookXRay` / `BookMindmap` / `BookMatrix` | `internal/model/unit.go:200-260` | 深读产物投影 | `build/reading/` |
| `PagePartitionManifest` | `internal/model/unit.go:262-276` | `PartitionID -> SubpageNum` 持久单调分配 | `build/reading/` 或 wiki 子页清单 |
| `Job` / `JobItem` / `JobStatus` | `internal/model/wiki.go:66-105` | 可恢复任务与断点 | SQLite `jobs`/`job_items` |
| 配置/策展 | `internal/model/config.go`, `internal/model/taxonomy.go` | `LibraryConfig`,`CurationBooks`,`CurationMerges`,`CurationPins`,`CurationTaxonomy`,`Scope` | `ardea.toml`, `curation/*.yaml`, `schema/*.toml` |

### 2.1.1 关键 ID 规则与判定函数
- `MintPersistentID(prefix, parts...)` (`internal/model/unit.go:38-44`)：`sha256` 上按**字节长度定界**哈希取前 16 hex，格式 `<prefix>_<32hex>`。用于 `Claim.ClaimID`、`EvidenceUnit.ID`、`EvidenceEdge.ID` 等；替代旧的 `card_id#i` 下标 ID。
- `ValidAnchorStatus` (`anchor.go:15-17`)：仅 `active|needs_review|orphaned`；SQLite 另有 `CHECK` + 双向触发器兜底 (`sqlite/store.go:58, 251-256`)。
- `ValidUnitKind` (`unit.go:46-52`)：13 种 kind；`ValidateEdge` (`unit.go:55-85`) 校验 12 种 relation 的合法( fromKind, toKind ) 组合（`defines/answers/supports/refutes/qualifies/supersedes/resolves/foreshadows/cites/cross_ref`）。`cites`/`cross_ref` 放行任意 kind。
- `ExpertimentsConfig.ApplyDefaults` (`config.go:134-136`) 空实现；`ExperimentsConfig` 仅 `SubgraphPPR`、`RerankEnabled`（Contracts §10.5）。
- `ExpandNarrowerTerms` (`taxonomy.go:156-192`)：只取 `Source=="" || "human"` 的 1-hop `narrower`，`maxExtra` 上限 8，`strings.Contains(query, subject)`（大小写不敏感）匹配主体。
- `SynthesizeReaderDisplay` (`unit.go:280-325`)：优先级 orphaned→needs_review(含 AttributionDrift/suspended/missing evidence)→not_applicable→未深读→active+supported→active 其他→…；输出 `ReaderDisplayBadge`。
- `IsNonContentSection` (`card.go:128-141`)：0 claims 且标题含 目录/版权/封面/扉页/contents/table of contents/copyright 视为非正文。

## 2.2 SQLite 元数据库（`internal/storage/sqlite`，`internal/storage/store.go`）

打开入口：`sqlite.Open(dbPath)` (`internal/storage/sqlite/store.go:121-160`)。驱动由 build tag 决定：默认 `modernc.org/sqlite`（`driver_purego.go`），`-tags cgo_sqlite` 用 `mattn/go-sqlite3`（`driver_cgo.go`）。`SetMaxOpenConns(1)` + `PRAGMA busy_timeout=5000; journal_mode=WAL; foreign_keys=ON; synchronous=NORMAL`。

### 2.2.1 表结构与写入方 / 读取方

| 表 | 定义位置 | 主键/约束 | 写入方 | 读取方 |
| --- | --- | --- | --- | --- |
| `books` | `store.go:31-36` | PK `book_id`; `sha256` UNIQUE | `UpsertDocument` (`store.go:351-419`), `UpdateBookClassification` (`583-616`) | `GetBook`/`FindBookBySHA256`/`ListBooks`/`ResolveBookIDsByScope` |
| `book_tags` | `store.go:37-39` | PK(`book_id`,`tag`) FK CASCADE | `UpsertDocument`, `UpdateBookClassification` | `loadBookTags` (`432-451`) |
| `revisions` | `store.go:40-43` | PK `revision_id`；ON CONFLICT 校验 `book_id` 一致 | `UpsertDocument` | `DeleteBook`、Doc-IR 读取路径 |
| `sections` | `store.go:44-48` | PK `section_id`; `zone/contributor/contributor_role` | `UpsertDocument`（先按 book 全删再插） | `ListSections`/`GetSection`/`GetAttributionWindow` |
| `blocks` | `store.go:49-54` | PK `block_id`; 正文+脚注都在此表，`kind='footnote'` 区分 | `UpsertDocument`（先按 book 全删） | `GetBlock`/`ListSectionBlocks`/`ListSectionFootnotes`/`GetAttributionWindow`/`VerifyQueryRefSpan` |
| `anchors` | `store.go:55-62` | PK `anchor_id`; `CHECK(status)` + 触发器（`251-259`） | `SaveAnchors` (`840-872`), `UpdateAnchorStatus` (`891-904`), `migrate` 等 | `GetAnchor`/`ListAnchorsByBook`/`GetAttributionWindow`（仅 active） |
| `concepts` | `store.go:63-65` | PK `concept_id` | `ReplaceConcepts` (`906-920`) 全表替换 | `ListConcepts`、`ListClaimsByConcept` |
| `links` | `store.go:66-68` | PK(`source_slug`,`target_slug`,`kind`) | `ReplaceWikiLinks` (`930-955`) | `ListLinks` |
| `backlinks` | `store.go:23-28` | PK(`anchor_id`,`wiki_slug`,`role`)，`role` 默认 `citation` | `ReplaceWikiLinks`, 触发器 `trg_anchors_revoke_backlinks`（锚点失活/漂移时自动删） | `ListBacklinksForAnchor/Block`、`GetAttributionWindow` |
| `evidence_units` | `store.go:69-73` | PK `unit_id` | `ReplaceBookReadingGraph` (`units.go:90-118`) | `ListUnitsByBook/Section` (`units.go:120-156`) |
| `evidence_edges` | `store.go:74-78` | PK `edge_id`; FK `from_id`/`to_id` → `evidence_units` | 同上 | `ListEdgesByBook/Unit` (`units.go:164-170`) |
| `unit_evidence` | `store.go:79-83` | PK(`unit_id`,`anchor_id`,`qref_id`,`block_id`,`role`), FK CASCADE | 同上 | `listUnits` LEFT JOIN |
| `cards` | `store.go:89-92` | PK `card_id` | `upsertCardTx` (`cards.go:185-229`), `ReplaceBookCards` (`237-258`) | 未在此文件直接读（claims 联表） |
| `card_mentions` | `store.go:93-95` | PK(`card_id`,`surface`,`kind`) | `upsertCardTx` | `ListUnmatchedWorkMentions` (`cards.go:386-476`) |
| `claims` | `store.go:96-99` | PK `claim_id` | `upsertCardTx`（重复时 `MintPersistentID("cl", base, n)` 二次哈希） | `ListClaimsByConcept` (`293-357`), `ListClaimsBySection` (`359-384`) |
| `card_concepts` | `store.go:100-102` | PK(`card_id`,`concept_id`), `direct_match` | `ReplaceCardConcepts` (`264-291`) 全表替换 | `ListClaimsByConcept` |
| `jobs` / `job_items` | `store.go:108-114` | PK `job_id` / (`job_id`,`item_key`) | `UpsertJob`/`MarkJobItem` (`1006-1042`) | `GetJob`/`ListJobs`/`ListDoneJobItems` |

### 2.2.2 写入路径细节与语义

1. `UpsertDocument(ctx, doc)` (`store.go:351-419`)：
   - 单事务内 upsert `books`（`active_rev_id=doc.Revision.RevisionID`），重写 `book_tags`。
   - upsert `revisions`；若 `revision_id` 已存在但属于别的 book，返回 `revision %q belongs to another book` (`386-388`)。
   - **按 `book_id` 删除全部 `blocks` 和 `sections` 再插入**（`391-402`），即 SQLite 只保存 active revision 的文本；旧 revision 行保留在 `revisions` 但其 blocks/sections 已不存在。
   - `blocks` 表写入 `doc.Blocks` 与 `doc.Footnotes` 两个切片（脚注 `Kind=footnote`）。
2. `DeleteBook` (`464-488`)：先 `deleteReadingGraph`，再依次删 `card_concepts`→`claims`→`card_mentions`→`cards`→`backlinks`→`anchors`→`blocks`→`sections`→`revisions`→`book_tags`→`books`。**不删 `links`**（links 是 wiki 级）。
3. `UpdateBookClassification` (`583-616`)：`title/author` 空字符串时保留旧值（CASE WHEN）；**`profile` 无条件写入 `NormalizeProfile(c.Profile)`**（空会清空旧 profile）；`work_id`/`index_only`/`parser_hint`/`tag_source` 无条件覆盖；tags 全删重插。
4. `ResolveBookIDsByScope` (`524-581`)：Scope 归一化后：`BookIDs` IN 过滤；Tags 支持层级前缀（`tag` 或 `tag/%`，SQL `LOWER` + `ESCAPE '\'`，同时匹配 legacy `books.genre`）；`Profiles` 匹配 `LOWER(profile)` 或 `profile=''` 时回退 `LOWER(genre)`。注意：**SQL 标签匹配大小写不敏感**（LOWER），而 Bleve 标签是大小写敏感的 keyword 字段（见 §2.3.3）。
5. `SaveAnchors` (`840-872`)：默认空 status→active；校验枚举；检查同 `anchor_id` 已存在时 `book_id` 必须一致否则报 `anchor ID collision`；UPSERT 不更新 `created_at`。
6. `UpdateAnchorStatus` (`891-904`)：校验枚举，0 行返回 `sql.ErrNoRows`。对比 `SaveAnchors` 的 upsert，若仅更新 status 而 anchor 的 `AttributionDrift` 为 true，会触发 `trg_anchors_revoke_backlinks`。
7. `GetAttributionWindow(ctx, blockID, window)` (`722-832`)：单事务读快照。
   - 脚注目标且 `RefByBlockID != ""`：取引用正文块（refBlk），`Before` = refBlk 前面 window 个块（按全书 seq，不含脚注）再 append refBlk；`After` = refBlk 后 window 个。
   - 脚注目标无 `RefByBlockID`：`Before` = 同 section 最早的 `window` 个正文块（不是前后关系，仅兜底）。
   - 正文目标：按全书（book+revision，不含脚注）seq 前后各 window 块。
   - `Footnotes` 收集 Before/Target/After 的 `FootnoteRefs`，按 `(book_id, revision_id, kind=footnote)` 校验。
   - `Anchor`：按 `(book_id, revision_id, block_id=target, status=active)` 取最新一条（`created_at,anchor_id` 升序 LIMIT 1）。
   - `NeighborSections`：跨 section 邻居的 Section 元数据表。
   - `Backlinks`：按 `block_id` 查 `backlinks`（含所有 role）。
8. `listUnits` (`units.go:130-156`)：`LEFT JOIN unit_evidence`，依赖 `ORDER BY u.rowid, b.rowid` 合并绑定。`validateReadingGraph` (`units.go:38-86`) 在写入前校验：所有 unit 同 book 同 revision、kind 合法、support_logic ∈ {all,any,""}、epistemic_status ∈ {fact_grounded,hypothesis,contested,""}、bindings 至少一个引用且 role ∈ {primary,supporting,qualifier,context}；edge 的 from/to 必须存在且经过 `ValidateEdge`。**未校验 edge.Status 枚举、未显式拒绝重复 unit_id/edge_id**（重复会在 PK 插入时报错回滚）。
9. `ReplaceCardConcepts` (`cards.go:264-291`)：**全表 DELETE 后按传入 map 写入**，是全局状态，不是按书局部更新（调用方必须传全量）。
10. `ListClaimsByConcept` (`cards.go:293-357`)：联 `concepts` 取 canonical+aliases 作为 terms，联 `claims`+`card_concepts`；若 terms 非空，`DirectMatch` 重新根据 `proposition+evidence_quote` 是否包含任一 term 计算（大小写不敏感），覆盖 `cc.direct_match`；terms 为空才回退存储位。结果先按 DirectMatch 再 book/claim_id 排序。
11. `ListUnmatchedWorkMentions` (`cards.go:386-476`)：从 `card_mentions WHERE LOWER(kind)='work'` 聚合，用 `LOWER(TRIM(books.title))` 排除已拥有书；输出前 limit 按 book_count/mention_count/surface 排序。
12. `storage.VerifyQueryRefSpan` (`internal/storage/queryref.go:488-527`)（注意此文件是 `package storage`）：校验顺序 book 存在(`source_removed`)→`ActiveRevID==revID`→block 存在(`orphaned`)→block 归属 book 且 revision 匹配→若 `rawStart>0||rawEnd>0` 校验 `blk.RawText[rawStart:rawEnd]==exact`（字节区间，含越界检查）否则要求 `strings.Count(RawText, exact)==1` 唯一出现。返回状态集合：`active` / `needs_review` / `orphaned` / `source_removed`。

### 2.2.3 迁移逻辑
- `ensureColumns` / `ensureColumnDef` (`store.go:162-215`)：通过 `PRAGMA table_info` 检查缺列后 `ALTER TABLE ADD COLUMN`（books: profile/parser_hint/tag_source/work_id/index_only；sections: zone/contributor/contributor_role；blocks: locations_json；anchors: candidate_* / migration_note / attribution_*）。
- `ensureBacklinkRoles` (`217-238`)：若 `backlinks.role` 不是主键成员则事务重建表（RENAME→建新表→拷贝→删旧）。旧行通过默认值获得 `role='citation'`。
- `ensureAnchorColumns` (`240-266`)：补列 + 创建 `trg_anchors_status_insert/update` 与 `trg_anchors_revoke_backlinks`（锚点 status 非 active 或 attribution_drift<>0 时删除其全部 backlinks）。

### 2.2.4 派生读取接口（`internal/storage/store.go`）
- `MetaStore` 接口 (`store.go:113-174`)：全部 SQLite 元数据 + 派生卡片索引 + 任务断点；`LexicalIndex` 接口 (`177-183`)。
- `RRFMergeWeighted(lists, weights, k=60, limit=20, maxPerBook)` (`storage/store.go:192-303`)：
  - 去重键优先级 `SectionID → BlockID → DocID`；同列表内同一 key 重复出现只计第一次（但会补 `BlockID`/`Kind`/`Snippet`/`PageLabel`）。
  - 每个列表内按 rank 累加 `w/(k+rank+1)`；`Source` 统一改为 `lexical`（除非 `lexical_expanded`）。
  - 排序：score 降序，平局按 `DocID` 升序；`maxPerBook>0` 时按 `BookID` 限流（空 BookID 不限）。
  - 注意：跨列表去重键同一 section 的 block 与 section 命中共用一个 key，融合后 `Kind` 优先取 `block` 且保留 block 的 `BlockID/DocID/PageLabel/Snippet`。
- `AttributionWindow.SectionFor(blk)` (`store.go:100-110`)：优先 `NeighborSections[blk.SectionID]`，否则 `w.Section`。

## 2.3 词法索引（`internal/storage/bleve/index.go`，Bleve v2 + gse）

### 2.3.1 索引结构
- `docRecord` (`index.go:298-313`) 字段：`doc_id, kind(section|block), book_id, book_title, genre, tags[], profile, section_id, block_id, page_label, section_path[], text_seg, text_bi, concept_ids[]`。
- 映射 (`buildMapping` `351-403`)：`text_seg` 用 `ardea_seg`（gse CutSearch 分词 + ASCII 小写词），`Store=true, IncludeTermVectors=true`；`text_bi` 用 `ardea_cjk_bigram`（CJK 连续段 2-rune 重叠 bigram + 单 rune 段单独 token + ASCII word），`Store=false`；`concept_ids` keyword, `DocValues=true`；其余全部 keyword 字段 stored。`IndexDynamic/StoreDynamic/DocValuesDynamic=false`。
- 分析器注册 `ensureAnalyzers` (`96-109`) 全局 `sync.Once`；gse 词典 `sharedSegmenter` (`79-89`) 加载内嵌 `zh` 词典，进程内共享，`segMu` 读写锁保护；`AddTerms` (`455-475`) 将术语加入词典并 `CalcToken()`。
- `Open(path)` (`406-444`)：打开失败且不存在/缺 meta 时按新 mapping 创建；bolt 锁超时 `3s`；`ix.loadAliases()` 从 `<indexDir>/ardea_concept_aliases.json` 恢复 `aliasToIDs` 并把 CJK 词条重新 `AddTerms`。

### 2.3.2 写路径
- `IndexDocument(ctx, doc, conceptMap)` (`526-737`)：
  1. `parseConceptMap(conceptMap)` 解析概念映射（key 为 `c_*` ID 或文本；见 `1370-1447`），注册 gse 词条 + 更新 `aliasToIDs` + 落盘 alias 文件（`537-549`）。
  2. 聚合每个 section 的 `sectionTexts` = Title + HeadingPath + 该节正文块/脚注块的 `RawText`（空则 `NormText`，`blockText` `789-794`）。
  3. 写入 section 文档 + 每个 block/footnote 文档（DocID=SectionID/BlockID），`ConceptIDs = conceptIDsForText(sectionID, text)`。
  4. `conceptIDsForText` (`605-660`)：先用 `matchesConceptEntries` 做整词包含匹配；若 `SetSectionConcepts` 给定显式 section→concept，则**用显式集合替换**（只保留非歧义词的命中 + 显式）；否则若有 `SetDisambiguateRules`，剔除所有 homonym sense（`homonymSenseIDs` 同时登记 slug、`c_<slug>`、`shortConceptID(slug)` 三种形态），再按规则的 Context 关键词命中数选最佳 sense 挂回。
  5. **注意：`IndexDocument` 只做 Batch.Index，不先删除该 book 旧文档**；重编同一本书若 block/section ID 变化，旧文档会残留在此索引里，除非调用方先 `DeleteBook`。
- `DeleteBook(ctx, bookID)` (`797-836`)：term 查 `book_id`，分页 500 按 `SortDocID` 拿全 ID，批量删。
- `ReplaceConceptAliases(conceptMap)` (`506-523`)：重置 alias map 并写回文件。
- **全局词典可变性**：`AddTerms` 修改进程共享 gse 词典影响所有后续分词；测试/重建顺序（先索引小书后索引大库）可能改变同一文本的切词结果 → 索引与查询端因共享词典一致（同进程），但跨进程/重启后词典仅靠 alias 文件重建，未见其它术语，持久化词典状态依赖 `ardea_concept_aliases.json`。

### 2.3.3 查询路径（`Search` `839-983`）
- 输入 `storage.SearchQuery{Query, BookIDs, Genres, Scope, ConceptIDs, Limit, MaxPerBook, RRFK, ExactPhrase, Expand, Explain}`。
- `ExactPhrase=true`：`clean = collapse whitespace`；MatchPhrase(text_seg, boost 3.0) + `exactBigramConjunction`（text_bi 上所有去重 bigram/词的 conjunction，boost 1.5）；**不解析 conceptIDs**；不 sanitize（保留符号）。结果后置过滤 `containsExactPhrase`（大小写不敏感 + whitespace 归一）。`fetch = limit*6` 上限 1000。
- 普通模式：`clean = sanitizeQuery(q.Query)`（去“为什么/如何/什么/请问”、去尾部标点与“吗/呢”、非字母数字转空格）；构造 disjunction：Match(text_seg,1.5) + MatchPhrase(text_seg,3.0) + Match(text_bi,1.0) + 每个解析出的 conceptID Term(concept_ids,2.0)。
- `resolveQueryConceptIDs(clean, provided)` (`1213-1242`)：provided 原样 + 归一化后经 alias map 映射；`clean` 归一化后在 `aliasToIDs` 上做 `containsTermNorm` 子串匹配（整个 map 线性扫描）。
- 过滤器（conjuncts）：bookID IN（`intersectBookIDs` 取 q.BookIDs 与 scope.BookIDs 交集，冲突返回空）、genre IN、scope.TagsAll 每个 tag 一个 term conjunct、scope.TagsAny disjunction、profile IN、scope.ExcludeTags 加入 mustNot。
  - **标签大小写/层级**：写入时 `expandTagPrefixes` (`741-762`) 把 `a/b` 展开为 `a` 和 `a/b` 存入 `tags` keyword 字段；查询直接传 scope 里的原值（`NormalizeScope` 只 trim 不去小写；`Profiles` 才 lower）。SQLite 侧是 `LOWER()` 大小写不敏感匹配 → 两侧不一致（见 findings）。
- 返回：`toSearchHit` + `classifyEvidence`（exact_phrase > heading_match > concept_bridge > lexical_bm25；`Explain` 时附加 note），按 `MaxPerBook` 限流并截断到 `limit`。
- `concept_ids` 字段为 keyword，写入值来自 `sortedSet`（小写归一化值）。`parseConceptMap` 中 key/val 形态判定依赖 `looksLikeConceptID`（前缀 `c_`）。

### 2.3.4 文本规范化与匹配工具
- `normalizeForMatch` (`1354-1368`)：小写 + 非字母数字转空格 + 折叠。
- `containsTermNorm(normalizedText, normalizedTerm)` (`1467-1495`)：CJK 项要求 rune 数≥2 后做纯子串；ASCII 项按**词边界**（前后非 ASCII alnum）匹配。
- `cleanHighlight`/`fallbackSnippet` (`1137-1185`)：snippet 取 highlight 或按 query 词定位 160 rune 窗口。
- `shortConceptID` (`111-114`)：`c_` + sha256(key)[:8] hex。

## 2.4 已知问题候选（详细条目见 09-findings.md）
- F-SQL-1 `ListBookStats.CardCount` 从未被任何 SQL 填充（总是 0）。
- F-SQL-2 `UpdateBookClassification` 无条件覆盖 `profile`，部分更新会清空。
- F-BLEVE-1 `IndexDocument` 不清理旧文档；重复构建存在孤儿 section/block 文档残留风险（需结合 `service`/`pipeline` 调用方确认是否总先 DeleteBook）。
- F-BLEVE-2 标签过滤 SQLite 大小写不敏感 vs Bleve keyword 大小写敏感。
- F-SQL-3 `GetAttributionWindow` 脚注回退分支（无 RefByBlockID）语义可疑（"Before" 取 section 最前 N 块）。
- F-BLEVE-3 `aliasToIDs` 持久化在 bleve 索引目录，与索引代次交换（staging）的一致性需核对 `reindex`/generation 逻辑。
