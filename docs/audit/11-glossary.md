# 11 · 术语表（Glossary / Bloodline Vocabulary）

> 按「数据对象 → 处理阶段 → 证据与问答 → 存储与运维」分组。每项给出定义 + 产生者 + 消费者 + 落盘位置（如适用），便于从任一词反查血脉。

## 11.1 文档与文本对象

| 术语 | 定义 | 产生 | 消费 / 落盘 |
| --- | --- | --- | --- |
| **Library（书库）** | 一个含 `ardea.toml` 的目录，全部状态以文件 + `.ardea/` SQLite/Bleve 承载 | 用户创建 / `library.Init` | 全部模块 |
| **Book** | 书目录记录：BookID、Title、Author、ActiveRevID、WorkID、IndexOnly、Classification(profile/tags/lenses) | `AddBook`/`commitImport` | `books/<bookID>.json` + SQLite `books` |
| **Revision（修订）** | 一次解析结果版本，`rev_<UnixNano>_<parser>`；同一书可多修订，仅 ActiveRevID 生效 | `AddBook`/`Reparse`/OCR 升级 | `build/revisions.json`、SQLite、DocIR 文件名 |
| **CanonicalDocument（规范文档）** | parser 的统一产物：Book/Revision/Sections/Blocks/Footnotes，含每个 Block 的 `RawText`、`NormText`、Zone、Contributor | `parser` 各实现 + `AssembleCanonicalDocument` | `build/doc-ir/<book>@<rev>.json`；全部下游 |
| **Section（节）** | 章节树节点：SectionID、Title、HeadingPath、Seq、Zone、PageStart/End、Contributor/Role | 解析器 `Sectionize` | SQLite `sections`；卡片/证据/页面按节组织 |
| **Block（块）** | 节内最小文本单元（heading/paragraph/table/code/quote/verse/footnote…），BlockID 稳定 | 解析器 | SQLite `blocks`；锚点/引文/窗口的最小单元 |
| **Footnote（脚注）** | 独立作者与归属的注释块，可选 `RefByBlockID` | 解析器 | `footnotes` 表、DocIR |
| **Zone** | 内容分区：正文 / 前置辅文(front_matter) / 附录 / 注释 / 参考文献(bibliography) / 索引(index) 等 | `parser.ClassifySectionZone` | 读取/抽取/引文的过滤依据 |
| **Contributor / Role** | 节/块/脚注的作者与角色（author/editor/translator/commentator/character/quoted…） | 解析器（EPUB/PDF 元数据+启发式） | 证据归属与 voice 判定（Agent/Verifier 的 `attribution_drift`/`voice_mismatch`） |
| **NormText / Raw Span** | 归一化投影文本（去空白/上标/去引用标记，NFKC）及其到 Raw 的偏移映射 | `anchor.Normalize` | 锚点定位与回投 |

## 11.2 锚点与证据（核心血缘）

| 术语 | 定义 | 产生 | 消费 / 约束 |
| --- | --- | --- | --- |
| **Anchor（锚点）** | 一条可在原典逐字回投的引文记录：`AnchorID=a_<hex>`、BookID/RevisionID/SectionID/BlockID、At（块内偏移）、Exact、Prefix/Suffix(40 rune)、Normalized、Status、Attribution、Candidate* | `MintAnchorChecked`/`MintAnchorAt`/`Backfill` | 所有引文出口；`build/anchors/<book>.jsonl` 为真源，SQLite `anchors` 为检索镜像 |
| **active / needs_review / orphaned** | 锚点三态：可引用 / 候选待人工确认（含候选位置） / 已失去原文对应（迁移失败、文本变更、被拒） | S1 迁移、reindex、人工 resolve | 出口过滤：只有 active（且 !AttributionDrift）可被引/进 backlinks |
| **AttributionDrift（归属漂移）** | 锚点的 Contributor/Role/Zone 与当前所属块记录不一致（如解析器升级改变了归属） | `reloadAnchors`/迁移校验 | 禁止进入 formal backlinks；Agent 证据标 drift；Verifier 判 `attribution_drift` |
| **Mint（铸锚）** | 用原文引用生成锚点：`MintAnchorChecked` 精确/唯一匹配才 active；多候选→needs_review；无命中→失败 | `internal/anchor` | S1/Pass2/Query/Agent |
| **Backfill（回填）** | 把 `[^a_x]` / `{{quote:a_x}}` 标签替换为脚注定义或行内引文；校验锚 active 且在允许集合内 | `anchor.BackfillMarkdown`、`wiki.CitationBody` | S4 编译页、Export、Agent 答案 |
| **Quarantine（隔离）** | 把当前答案/页面中不允许的引文标签替换为「待核实」标记或删除 | `anchor.QuarantineInvalidAnchors`、`QuarantineInvalidQRefs` | Agent finalize、Query 输出、S4 |
| **Tier1/2/3 迁移** | 原文变化后旧锚重定位：Tier1 精确归一化匹配（可判 ambiguous）；Tier2 模糊相似度≥0.85；Tier3 trigram Jaccard≥0.70 → 后两者一律 needs_review | `anchor.MigrateAnchors` | 重解析、OCR 升级、commit |
| **QRef（Query Reference）** | 回答里对「某块某段原文」的临时引文引用 `qref_<...>`（不一定是锚），记录 Book/Rev/Block/Range/Exact/上下文 | `pipeline.MakeQRefID`、`query.go`、Agent `registerBlockEvidence` | 验证后提升为锚（`PromoteQueryRefsAndSaveNote`）或仅在答案内有效 |
| **EvidenceUnit（证据单元）** | 深读抽取的最小命题级事实：Kind(claim/definition/event/motif/rule/…)、Statement、Quote、Anchor/Block、EpistemicStatus(fact_grounded/hypothesis/contested)、Voice、Scope/Aliases/Qualifiers、UnitID | deep reading Pass 2A/2B | SQLite `units`；Mindmap/Matrix/Syntopical；Agent `list_claims` |
| **EvidenceEdge（证据边）** | 两个 Unit 之间的关系：supports/qualifies/refutes/supersedes/resolves/foreshadows/defines/answers/cites/cross_ref + 证据锚 | Pass 2B + Pass 3 reconcile | SQLite `edges`；PPR、Mindmap 连线 |
| **EpistemicStatus** | `fact_grounded`（有唯一逐字锚）/ `hypothesis`（降级/推断）/ `contested`（争议） | `normalizeDrafts` | 展示与检索权重；不可把 hypothesis 冒充 fact |
| **Voice** | 观点归属声音：author/editor/translator/commentator/character/quoted，fiction 中区分角色所知 | `normalizeVoice` | Verifier `voice_mismatch`；Matrix 角色列 |
| **VisibleEvidence** | 本轮 Agent 实际「看见」的原文证据快照（Quote/Context/AnchorID/归属/Stance/Drift/Proposer/Proposition） | `turnLedger.recordVisibleEvidenceLocked` | 后置核验、答案引文校验、`FinalizeQRefsVerified` |

## 11.3 卡片、概念、主题（S1–S3）

| 术语 | 定义 | 产生 | 消费 |
| --- | --- | --- | --- |
| **SectionCard（节卡片）** | 每节的抽取结果：Claims（命题+AnchorID+Stance）、Mentions（概念/实体）、Summary、Fingerprint/模型哈希 | `S1`（fast 模型） | `build/cards/<book>.jsonl`；S2/S3/S4/Query/Agent |
| **Claim（命题）** | 卡片内的断言：Text、Stance（supports/refutes/qualifies/ironic/report…）、AnchorID、Direct、Proposer | S1 | `claims` 表；Concept 页账本、Lint、Syntopical |
| **Mention** | 卡片里提到的概念/实体（name/type/aliases） | S1 | S2 归并 |
| **Concept（概念）** | 跨书概念节点：ConceptID、Canonical、Aliases、Definition、Claims 集合 | S2（strong 模型）+ 人工 curation/alias | SQLite `concepts`；S3/S4/检索扩展 |
| **Taxonomy / Curation** | 人工维护的分类：`schema/curation/{books,taxonomy,pins}.yaml`（profile/tags/lenses/aliases/merges/do-not-merge） | 用户/API/CLI | 概念归并规则、透镜、Agent/Query 的 scope 与扩展 |
| **Topic / map.json** | S3 将概念组织为 topic/subtopic 树，供主题页与导航 | `S3`（strong 模型，复用 prior） | `build/map.json`；S4 主题页、检索 |
| **Lens（透镜）** | 书的阅读视角：expository/practical/fiction/history/anthology/reference，决定矩阵列、深读分片与 Pass2B 规则 | Book Classification + XRay 建议 + 节级 override | deep reading、Matrix/Mindmap |

## 11.4 页面编译与深读（S4 / Deep Reading）

| 术语 | 定义 | 产生 | 落盘 |
| --- | --- | --- | --- |
| **Wiki 页面** | 编译或人工的 Markdown 页：frontmatter(PageType/Slug/SourceCardHashes/Anchors/Locked/Subpages/…) + 正文（含 `[^a_x]`/`{{quote:}}`/`[^qref]`）+ 脚注定义 | S4/S2/S3/Query save/人工编辑 | `wiki/<slug>.md`、`wiki/log.md` |
| **PageType** | source（书）/ concept / topic / entity / work / hub / synthesis / question / manual / index / log | 编译/人工 | 导出过滤、Agent 读取权限、Lint |
| **Fingerprint（指纹）** | 页面输入快照哈希（SourceCardHashes/锚集合/模型/提示词/分区），决定是否跳过重编译 | `buildPageFingerprint` | frontmatter；S4 增量判据 |
| **Hub + 深度子页（`_dN`）** | 大概念/长书按语义子维度拆分：Hub 页聚合，子页 `slug_d1..` 承载细节，永不丢内容（效果优先） | `splitCardsBySubdimension`、`planPartitions` | `wiki/<slug>_dN.md`、`build/partitions/<hub>.json`、`partitions.json` |
| **Evidence Pack** | 发给 S4 LLM 的证据包（≤24 条，分批 8，按立场优先，drifted 显式省略） | `packEligibleAnchors` | S4 prompt 输入 |
| **Human section / Locked** | 人工撰写或编辑过的章节/页面；按内容 hash 识别并在重编译时保留（`wiki.MergePreservingHumanSections`、`Locked` 页不覆盖） | 用户编辑/API | wiki frontmatter + `MergePreservingHumanSections` |
| **XRay（书级透视）** | 深读前置：SuggestedLens、Outline(≤64)、Questions(≤24)、Hypotheses(≤24) | Pass XRay（fast） | `build/reading/<book>/<rev>/xray.json` |
| **Pass 2A / 2B / 3 / 4** | 2A 逐节抽 unit（fast，分片指纹缓存）；2B 带运行台账（ledger）抽跨节边（strong）；3 跨节对账补边；4 审计（抽样+结构检查） | `reading_*.go` | `pass2a/`、`pass2b/`、`pass3.json`、`audit-sections/`、`manifest.json` |
| **Reading Ledger（运行台账）** | 已抽 unit 的键值索引（scope+aliases→entry），2B 时按查询键命中并纳入 2000-token 状态预算（超限留 GapNote） | `readingLedger` | 内存，`snapshots/` 章节快照 |
| **Mindmap / Matrix / Partitions** | 深读视图投影：节点树（root→row→cell，含辅助透镜分支）、透镜矩阵（行=问题/主题，列=透镜维度）、行/节→`_dN` 分区映射 | `projectReadingViews` | `mindmap.json`、`matrix.json`、`partitions.json` |
| **Syntopical Matrix（跨书对照矩阵）** | 跨书同题立场矩阵：issues×works，cell polarity/status（conflict/consensus…） | `SyntopicalMatrix`（strong/审） | 查询时生成，可用于 synthesis 页 |

## 11.5 检索、问答、校验

| 术语 | 定义 | 方向 |
| --- | --- | --- |
| **LexicalIndex（Bleve）** | 全文索引：section/block 文档，label 分词而非归一化投影；支持 BookIDs/标签过滤/精确短语 | `storage/bleve` |
| **RRF（Reciprocal Rank Fusion）** | 多路检索融合 `1/(k+rank)`，k 默认 60（配置 Search.RRFK），带每书封顶 | `retrieval.RRFMerge`/`service.Search` |
| **Concept Bridge（概念桥接）** | 用概念/别名把查询扩到其相关命题（≤2-hop，契约要求），而非向量相似度 | `service.Search`、`query.go` |
| **Narrower Terms** | taxonomy 层级里更窄的术语，用于查询扩展（当前直接拼接，见 F-SVC-3） | `taxonomy.ExpandNarrowerTerms` |
| **Channel / Coverage** | 一本书当前可用渠道（仅词法 / 未建卡 / 部分卡片+全词法 / 词法+卡片）与节级覆盖统计 | `retrieval.BuildBookChannelCoverage` |
| **PPR（个性化 PageRank）** | 可选图导航重排（默认关闭；显式证据关系白名单；MaxNodes 256；只输出 graph_navigation_only） | `retrieval.RunBoundedPPR` |
| **Agent Turn / Ledger** | 一轮问答的有限步工具循环（默认 ≤6 步、≤12 次调用、≤24000 输出 rune），ledger 累积可见证据与允许引文 | `agent.Runner` |
| **Research Tools** | list_books / search_passages / read_section / get_attribution_window / read_wiki / list_claims / read_book_structure | `agent/tools.go` |
| **PostAnswerVerifier** | 回答后核验：触发条件（多书比较/反驳对比/条件限定/多步综合）→ 模型核验 + 确定性规则 + 单次 bounded re-read → 降级标注/替换答案 | `agent/verifier.go` |
| **VerificationBudget** | 核验可用的剩余 tool 次数/证据 rune/窗口 | `agent` |
| **OutOfScopeHint** | 受限范围外存在命中的提示（避免把"范围内没找到"说成全库空白） | `runner.go`、`query.go` |

## 11.6 存储、索引与一致性

| 术语 | 定义 | 落盘 |
| --- | --- | --- |
| **MetaStore / SQLite** | 结构化元数据：books/sections/blocks/footnotes/anchors/cards/concepts/claims/units/edges/jobs/jobs_items/query_refs 等 | `.ardea/meta.sqlite` |
| **Generation（索引代次）** | 每次 reindex 构建到 staging `.ardea.<gen>` 再原子交换，`generation.json` 记录 digest/条目数；与当前存储不符则自动重索引 | `.ardea/`、`.ardea.generation/` |
| **CAS（内容寻址存储）** | 原始文件按 sha256 存放，0444 硬链接复用｜`sources/sha256/xx/<sha><ext>` |
| **Commit Intent / 事务日志** | `build/revisions.json` 的 staged→committed 记录，崩溃后前滚/回滚；创建删除用 `tombstones` | `build/revisions.json`、`build/tombstones/` |
| **MigrateAnchors** | 修订切换时旧锚→新文本迁移（Tier1/2/3），并在 reindex 中重建映射 | `anchor` + `commitImport` + `service` |
| **Persistent ID** | `model.MintPersistentID(kind, parts...)` 由稳定键哈希，卡片/单元/边/分区/页面节点不依赖序号 | 各对象 |
| **Library Lock** | `.ardea.lock`：进程内 gate + OS 文件锁（flock/LockFileEx），5s 超时，不删除；保护全部写路径 | `library/lock*.go` |

## 11.7 插件、评估与外部接口

| 术语 | 定义 |
| --- | --- |
| **Plugin Manifest / Package** | 插件声明（manifest_version 1/2、protocol、role=parser、command、timeout、settings schema）+ 归档包（zip/目录），digest 标识 |
| **Plugin Instance / Lease** | 每次安装生成 `inst_<uuid>`；执行时持共享租约（`leases/<inst>.lock` + run 记录），卸载/GC 需独占租约 |
| **Settings Schema / EffectiveProcessing** | 插件设置模型：普通值 + `secret`（独立受控存储）；`selector` 决定处理路径；`ConfigTrustDigest`/`CredentialScopeDigest` 绑定信任与凭据 |
| **Auto-Grant** | 书库对某插件/解析器的自动授权（purpose/scope/digest 绑定），配置变化即撤销 |
| **Blind Eval / Paired Admission** | 盲评框架：60 例固定集、bootstrap（seed 20261118, 2000 次）、L0–L3 故障分级；配对准入用 NetChangePP/CI/veto 门槛判定新版本是否可采纳 |
| **MCP Server** | stdio JSON-RPC 工具面（search_library/get_knowledge_map/read_wiki_page/read_anchor_window/query_library），供外部 agent 调用 |
| **Scope / Shelf** | 检索/问答范围：按书、标签、分类域(genres)、自定义书架(shelves) 过滤；restricted 模式会抑制范围外引用并提示范围外命中 |
| **BudgetTracker** | LLM 花费/调用预算：Reserve/RecordReservation/RecordShared/MarkIncomplete，超限标 incomplete 并拒绝新请求 |
