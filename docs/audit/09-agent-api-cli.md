# 09 · Agent / API / CLI 层（internal/agent、internal/api、cmd/ardea）

> 覆盖：internal/agent/events.go 63、runner.go 914、tools.go 1568、verifier.go 1603；internal/api/server.go 1265、plugin_paths.go 77；cmd/ardea/main.go 1406、plugin_config.go 162。全部非测试代码逐行读完。

## 9.1 Agent 数据流总图（research loop）

```
RunRequest{Question, History, BookIDs, Scope, SelectedEvidence, Model, MaxSteps, MaxToolCalls, MaxEvidenceRunes, MaxWindow, OnEvent}
   │
   ├─ resolveScope: BookIDs∩ResolveScope(Scope)；restricted=len(bookIDs)>0；explicitTargets/excludedTargets
   ├─ 0 本受限 → 固定答复（不调模型）
   ├─ SelectedEvidence 非空 → runSelectedEvidence（逐字 VerifyQueryRefSpan=active → 构造上下文 → 单次 LLM → 只允许 qref 引文）
   ├─ !Streaming && Fallback != nil → runFallbackQuery（pipeline.Query）
   └─ 主循环（默认 MaxSteps=6, MaxToolCalls=12, MaxEvidenceRunes=24000）
        systemPrompt = agent.md 模板 + 书单≤20 + 覆盖渠道 + work_id 说明 + 显式/排除目标 + Wiki 入口≤5 + Out-of-Scope 预探
        step: ChatRequest{Model, Temp, MaxTokens 4096, BypassCache=step>0||history>0}
          ├─ 无 tool_calls：首轮无 trace → 注入 "Draft withheld before tool verification" 再问（强制核验）
          │               否则 rawAnswer → break
          └─ 有 tool_calls：ledger.executeTool（researchTools：list_books / search_passages / read_section /
                             get_attribution_window / read_wiki / list_claims / read_book_structure）
                            → trace、evidenceRunes、toolCalls 预算
   ├─ finalizeAnswer：liveAllowed=Meta 校验 active+scope → NormalizeCitationTags → QuarantineInvalidAnchors →
   │                   QuarantineInvalidQRefs → BackfillMarkdown（逐条 active/scope 校验）→ FinalizeQRefsVerified
   ├─ PostAnswerVerifier.VerifyWithBudget：NeedsVerification（regex 触发）→ callModelVerifier（可见证据≤40）
   │     → deterministicClaimCheck + mergeModelVerdict → 至多 1 次 bounded re-read（toolGetWindow）
   │     → 非 supported 句标注【核验降级/证据不足】+ notice；vRes.Answer 替换答案
   └─ RunResult{Answer, CitedAnchorIDs, QueryRefs, OutOfScopeHints, Trace, SpentUSD, Model, PartialReason}
```

### events.go
- `EventKind`: turn_start / tool_start / tool_end / text_delta / text_reset / turn_end。
- `Event{Kind, Tool, Summary, Delta, Text, Error, Result}`；`HistoryTurn{Role, Content}`；`RunRequest`、`RunResult`（字段见上）。

### runner.go
- `Runner{Lib, Meta, Lexical, Provider, Fallback *pipeline.Engine, Verifier *PostAnswerVerifier}`。
- `resolveScope`：去重 `BookIDs` → restricted；非空 `Scope` 经 `Meta.ResolveBookIDsByScope`（Meta 空报 `agent: metadata store unavailable for scope`）与 reqBooks 求交；`len(reqBooks)>=2` 时记录仍在范围内的 `explicitTargets` 与被排除 `excludedTargets`。
- `Run` 参数守卫：空问题 `agent: empty question`；Provider 空 `agent requires a model provider`；MaxWindow 默认 `lib.Config.Search.DefaultWindow` 至少 1；模型 `req.Model→StrongModel→FastModel`，temperature 取配置。
- 工具循环细节：`MaxSteps` 默认 6；`MaxSteps==1` 且有 Fallback 走 fallback，否则直接返回“本轮步数上限不足以调用书库工具…”且 `PartialReason="未调用检索工具核验原典（零原典依据）"`；末轮 `ToolChoice="none"`（仍带 Tools 定义）；step>0 首次 ChatRequest BypassCache。
- `isToolsUnsupportedError`：错误文本同时含 tool/function 与 unsupported/not support/invalid/unknown → 回退 `runFallbackQuery`。
- 无工具草稿扣留：`step+1 < maxSteps-1` 且未提醒过且未预算爆发 → 注入 assistant `"[Draft withheld before tool verification]"` + user “No library tools have been called yet…” 继续循环。
- 预算耗尽：超 `maxToolCalls` / `maxEvidenceRunes`（按工具输出 utf8 rune 数累计）注入 `Skipped: tool-call budget reached for this turn...` / `Skipped: evidence context budget reached...` tool 消息，`budgetExhausted=true`。
- `finalizeAnswer`：
  - `liveAllowed`：Meta!=nil 时逐锚 `GetAnchor` 校验 `Status==Active` 且（受限时）书在范围内；**Meta==nil 时为空 map**（所有 `[^a_]` 被隔离）。
  - `NormalizeCitationTags` → `QuarantineInvalidAnchors(normalized, liveAllowed)`（未命中/非 active/超范围 → 替换为可配置文本？由 anchor 包实现）→ `QuarantineInvalidQRefs`。
  - `anchor.BackfillMarkdown(content, fn)`：fn 再次校验 `liveAllowed[id]`（否则 `unauthorized citation %s`）、Meta 查 active（`inactive citation %s`）、范围（`out-of-scope book citation %s`）、取书；任何错误 → `QuarantineInvalidAnchors(content, empty)` 全隔离。
  - `FinalizeQRefsVerified(ctx, Meta, filled, qrefs, titles)` 得 `citedQRefs`。
  - 受限且 `evidenceCount==0` 且 Meta/Lexical 可用：全库 `Lexical.Search{Limit:8}` 命中范围外书 → `OutOfScopeHints` `"全库范围外命中：《Title》(ID)"`。
- 后置核验：`Verifier` 缺省 `NewPostAnswerVerifier(Lib, Meta, Provider)`，继承本次 modelName/temperature；调用 `VerifyWithBudget(..., VerificationBudget{RemainingToolCalls: maxToolCalls-toolCallsUsed, RemainingEvidenceRunes: maxEvidenceRunes-evidenceRunesUsed, MaxWindow: maxWindow})`；ctx 取消/超时向上返回；`vRes.CostUSD` 累计；RereadCount 计入 toolCallsUsed/evidenceRunesUsed 并 trace 加 `post-answer bounded re-read`；`vRes.Answer` 非空不同则替换 `filled`；`Downgraded` 决定 `verifierDowngraded`。
- `PartialReason`（`；` 连接）：trace 空且 evidenceCount==0 → `未调用检索工具核验原典（零原典依据）`；budgetExhausted → `工具调用/证据上下文预算已达上限`；explicitTargets 有未读 → `"显式对照书目中仍有 %d 本未取得已读原典证据（...）"` 且答案末尾追加 `> **对照覆盖提示**：...`；excludedTargets 非空 → `"已按范围筛选排除 %d 本显式目标书目（...）"`；verifierDowngraded → `"回答后核验发现 %d 处论断证据不足，已降级标注"`。
- 若 `filled != streamedRaw.String()` → `emit EventTextReset{Text: filled}`。
- `trimHistoryMessages`：最近 6 条 history；仅 user/assistant；去掉 `[^x]: ...` 定义块（`reFootnoteDefBlock` 4 空格续行）；每条 >1500 rune 截断加 `...`；总 >6000 rune 且已有则 break。
- `systemPrompt`：
  - base=`Lib.Prompts["agent.md"]` 否则内嵌 `DefaultTemplate("schema/prompts/agent.md")`；
  - 书单：`Meta.ListBooks` 最多 20 行 `- 《Title》 book_id=... [work_id=...] | cards x/y | 渠道`（explicitTargets 优先）；标题 `## 检索覆盖范围（Coverage）` + `Scope: full library|filtered scope (N books). ... Unfound items reflect only what was checked in this scope.`；同 `work_id` 提示版本/译本视为同一独立来源；超 20 行 `(%d more books omitted; call list_books for the full catalog.)`；`>=2` 显式/排除目标时加 `Explicit target books: ...` 与 `Excluded by active scope filters: ...`。
  - Wiki 入口：`pipeline.ListWikiPages` 跳过 index/log；受限时仅 `PageType=="source"` 且 `wanted[slug]`（**slug==bookID 假设**）；按 `ExtractUnicodeTerms(question)` 子串匹配 slug/title/body，最多 5 条。
  - Out-of-Scope 预探：受限 && Lexical && Meta && len(bookIDs)>0：先在范围内 `Search{Limit:2}`；无命中则全库 `Search{Limit:8}`，每书一条 `OutOfScopeHints`；写入 `## Out-of-Scope Clue\nInitial lexical probe found matches outside the current filter scope; distinguish scope absence from library-wide absence.`。
- `runSelectedEvidence`：需 Meta 且 `ref.BlockID` 非空；`GetAttributionWindow(blockID, window)` 取不到跳过；受限要求 `w.Book` 在范围；补全 BookID/RevisionID；Exact 空→`w.Target.RawText, 0, len`；Exact 非空且 RawStart/RawEnd 为 0 且在目标块内唯一出现→定位；`storage.VerifyQueryRefSpan` 必须 `"active"`；生成 `QRefID=pipeline.MakeQRefID`；构造 `## 用户指定证据片段（Selected Evidence Only）`（每条 `### 证据 [^qrefID] | 《Title》 — SectionPath（attribution）`、页码、引用原文 %q、前文/所在段/后文/脚注（标记跨节归属与脚注独立作者未确认）、`Verified=N/M`）；system=`pipeline.SelectedEvidenceSystemPrompt`；单次 `streamStep`；`QuarantineInvalidAnchors(empty)`（不允许任何 a_ 锚）→`QuarantineInvalidQRefs(verified)`→`FinalizeQRefsVerified`；文本变化发 EventTextReset；RunResult 无 Trace/PartialReason。
- `runFallbackQuery`：`r.Fallback.Query(ctx, QueryOptions{Question, BookIDs, Scope, MaxWindow, Model})`；emit 全文 `text_delta`；直接拷贝 QueryResult 字段（BookIDs 与 Scope 同时传入）。
- `streamStep`：Provider 实现 `StreamProvider` → `ChatStream` 处理 OnTextDelta/OnTextReset；否则 `ChatText` 一次性 emit delta。step==0 且 `isToolsUnsupportedError` 且有 Fallback → 重置已流式文本后走 `runFallbackQuery`。

### tools.go（ledger 与工具）
- `turnLedger`：`allowedAnchors map[string]bool`、`ephemeralQRefs map[qref]QueryRef`、`qrefTitles`、`searchedBlocks`、`readBlocks map[book@rev#block]bool`、`readBlockIDs`、`readBooks`、`docCache`、`evidenceCount`、`fatalGateErr`、`visibleEvidence []VisibleEvidence`、`visibleIndex map`，以及 lib/meta/lex/provider/bookIDs/wantedBooks/restricted/maxWindow。
- `activeAnchorsForBlock(ctx, bookID, blockID)`：`Meta.ListAnchorsByBook` 全量过滤 BlockID + Status==Active（每次全量查询，无索引查询）。
- `loadDocIR(bookID, revID)`：读 `lib.DocIRPath`，缓存（失败也缓存 nil）。
- `registerBlockEvidence(ctx, book, sec, blk, focusAnchorID) (cite, anchorLines)`：
  - `RawText` 空 → `""`；
  - `anchor.MintAnchorAt(doc, blk.BlockID, 0, len(RawText))` 生成 QueryRef（Exact/Prefix/Suffix/SectionPath/PageLabel），失败退化为 Raw 全文、无 prefix/suffix；`QRefID=pipeline.MakeQRefID(bookID, blockID, 0, len)`；
  - 取 active anchors（focus 在前）最多 `maxBlockAnchors=4` 条展示 `   - 已建锚点 [^<id>] 原文：%q`；**只把展示出的 4 条加入 `allowedAnchors`**；
  - 写 ledger：ephemeralQRefs/qrefTitles/readBooks/readBlockIDs/readBlocks；`recordVisibleEvidenceLocked(VisibleEvidence{Ref:"[^qrefID]", Kind:"block", ..., Quote=RawText, QRefID, AnchorIDs, AnchorExact})`；`evidenceCount++`。
- `recordVisibleEvidenceLocked`：按 Ref（或 kind:book:rev:block:anchor）合并，保留 prev 的 Quote/Context/AnchorIDs/AttributionDrift/Stance/Proposer/Proposition/Zone/Contributor 等非空字段。
- `attachVisibleWindow(w)`：前文/后文/脚注以 `前文/后文/脚注（独立作者未确认，关联节 ...）` 追加到同 block 的 Context。
- `registerAnchorID(ctx, anchorID)`：Meta.GetAnchor 必须 Active 且在范围；加入 allowedAnchors；构造 anchor 来源 VisibleEvidence（Quote=a.Exact、PageLabel、AttributionDrift/Note、Attribution zone/contributor）；evidenceCount++。
- `researchTools()`：`list_books`、`search_passages{query, terms(≤12), exact_phrase, exclude_read, book_id, limit(1-16 默认8)}`、`read_section{book_id 必填, section_id, offset, limit(1-20 默认12)}`、`get_attribution_window{block_id, anchor_id, window(1-4)}`、`read_wiki{slug, query}`、`list_claims{concept, section_id}`、`read_book_structure{book_id 必填}`。`executeTool` 别名 `search_library`→`search_passages`；未知工具 `unknown tool %q`。
- `toolListBooks`：`Meta.ListBooks` + `ListBookStats`；每书 `- \`book_id\` 《Title》 | 作者 | 标签 | 画像 | 已抽取 x/y 节 (渠道)` + work_id；0 本 → `当前检索范围内共有 0 本书（全库共 N 本书）。`。
- `toolSearchPassages`：
  - 前置：空 query/terms 提示；limit 越界重置 8；book_id 不在范围 → `书目 ... 不在当前检索范围内。`；受限且无目标 → `当前筛选范围内没有书目。`；`excludeRead` 快照 `readBlockIDs`。
  - terms 非空：`retrieval.InterleavedMultiTermSearch(SearchQuery{BookIDs, ExactPhrase}, terms, excludeSet, limit)`；错误 `多词交错检索失败`；命中 `BlockID` 优先；nav-only（BlockID 空或 Kind=="section" 且 SectionID 非空）→ `ResolveSectionBlocks(ctx, meta, sectionID, term, 1)` 取首块但标 navOnly；排除集跳过；`GetAttributionWindow(id,1)` 校验范围；`markSearched`；navOnly 输出 `[首段仅作导航，尚未定位相关原段；可用 read_section(...)]` + 预览；否则 `registerBlockEvidence+attachVisibleWindow` 并输出编号/书/节/节归属/cite/anchorLines/`formatCompactWindowContext(w)`（含前/后文与脚注块ID）与原文。
  - query 非空：非 exactPhrase 且 lib 非空 → taxonomy `ExpandNarrowerTerms(rels, query, 8)` 拼入 lexQuery（**无权重**）；`Lexical.Search{Limit: limit*2, ExactPhrase}`；`resolveHits` 仅范围书；nav 节用 `ResolveSectionBlocks(ctx, meta, sectionID, query, 1)`（matched→matchedBlocks，否则 unmatchedSections）；RRF：`lib.Config.Search.RRFK`（默认 60），`maxPerBook= len(targetBooks)==1 ? 0 : max(2,(limit+1)/2)`；遍历 fused：excludeSet 跳过 → `GetAttributionWindow` → unmatchedSections 提示重导航 → 否则 `registerBlockEvidence+attachVisibleWindow` 输出。无命中给出引导语。
  - 两条路径在 `lex == nil` 时都不硬失败（query 路径给“未检索到匹配段落”）。
- `toolReadSection`：bookID 必填且在范围；无 sectionID 输出目录 `- \`id\` 标题 | zone | contributor(role) | PageStart`；有则 GetSection 校验归属→`ListSectionBlocks`→offset/limit（≤20 默认12）；heading 输出 `### raw`；非 heading `[blockID] rawText cite anchorLines`（registerBlockEvidence），累计 rune>4000 提前停并给 nextOffset 提示；总长≤4000 时展开脚注（`- text cite anchorLines`），超预算给 `（另有 %d 条脚注因单次预算未展开）`；最后 `extractReadOnlyClues(...,4)` 输出 `【只读线索提示（可追查词语与来源）】`。
- `toolGetWindow`：window 默认 maxWindow 夹 1..4；仅 anchorID 时 `GetAnchor` 取 BlockID（找不到 `未找到锚点 %q。`）；`GetAttributionWindow`；范围校验；`registerBlockEvidence(focus)` + `attachVisibleWindow`；输出 标题/前文/目标/后文/脚注（脚注也 registerBlockEvidence）/只读线索(3)。
- `toolReadWiki`：ListWikiPages；slug 空时过滤 index/log，受限仅 `PageType=="source"` 且在范围（`inScopeBook(p.Slug)`），query 子串匹配 title/slug/body，≤20 条；slug 命中做范围隔离检查 → `anchor.ExpandNumberedCitations(body, frontmatter.Anchors)` → `truncateWikiSafely(expanded, 4500)`（截断回退到未闭合 `[^`/`{{quote:` 前加 `\n...(已截断)`）→ `extractWikiAnyAnchorIDs` 逐个 `registerAnchorID` → `QuarantineInvalidAnchors(expanded, pageAllowed)` + `QuarantineInvalidQRefs(expanded, nil)` → 返回 `# Title ([[slug]])\nCompiled wiki page...`。
- `toolListClaims`：section_id 优先（校验范围→ListClaimsBySection）；concept 路径：ListConcepts 按 ConceptID/Canonical/Aliases 精确匹配（大小写不敏感）→ListClaimsByConcept；>1 且按概念时 `balanceClaimsByWorkAndStance`（按 work_id/book+stance 轮转）；遍历 claim 范围过滤；AnchorID 非空须 `registerAnchorID` 成功否则跳过 → `anchor.Exact` 覆盖 quote → `annotateVisibleClaim`；最多 15 条，输出含 proposer/contributor/stance/direct/[^anchorID]/命题/原文。
- `toolReadBookStructure`：范围与 lib 校验；`Meta.GetBook` → revID；`readingRoot=build/reading/<bookID>`；tryDirs=[rev 目录, readingRoot]；`xray.json`/`mindmap.json`/`matrix.json` 优先 rev 目录，否则 readingRoot（还会取该目录字典序最后子目录同名文件）；`summarizeStructureJSON(name,data,16)`（深度≤7/访问≤500/数组≤40/跳含 anchor/qref/citation 键）；无 artifact 回退 `ListUnitsByBook`≤18 + `ListEdgesByBook`≤24；输出 >4200 rune 截断；全无则 `《Title》暂无可用结构线索。仅可将其视为未阅读导航占位，不得据此引用原典。`。
- 工具函数：`sanitizeStructureClue`、`extractReadOnlyClues`（`reClueBookTitle=《([^《》\n]{2,32})》`、首字母大写多词/括注拉丁希腊希伯来术语）、`truncateWikiSafely`、`extractWikiAnyAnchorIDs`。

### verifier.go（回答后核验）
- 类型：`ClaimVerdict` supported/contradicted/insufficient；`EvidenceScope{Refs, BookIDs, SectionIDs, BlockIDs, AnchorIDs}`；`ClaimCheck{Index, Claim, Verdict, EvidenceScope, Note, rule}`；`VisibleEvidence`（见 9.1 表，含 Attribution/Stance/Proposer/Qualifiers）；`VerificationResult{Triggered, TriggerReasons, Claims, Verdicts, RereadCount, RereadTool, RereadSummary, RereadOutputSize, ModelCalled, ModelError, CostUSD, Downgraded, Quarantined, Notice, Answer}`；`VerificationBudget{RemainingToolCalls, RemainingEvidenceRunes, MaxWindow}`；`PostAnswerVerifier{Lib, Meta, Provider, Model, Temperature, MaxRereads=1, MaxClaims=64}`。
- 触发正则：`reContrastTrigger`（反驳/相反/然而/but/however/counter/refut/contrast/vs…）、`reCompareQuestion`、`reCompareAnswer`、`reConditionMarker`、`reConditionClaim`、`reInferenceMarker`（因此/所以/综上/hence/therefore…）、`reClaimCitation`（`[^x]`/`{{quote:x}}`）、`reFootnoteDefLine`、`reVerifierMarker`（`【(?:核验降级|证据不足|待核实|已降级)…】`）、`reCitationInjection`、`reUniversalMarker`、`reHedgeMarker`。
- `NeedsVerification(question, answer, evidence)`：evidence 空→false；`splitClaimSentences` 为空→false；触发原因：
  - `multi_book_comparison`：≥2 distinctBooks 且（比较问句 || 比较答句 || ≥2 distinctWorks 且 refs≥2）；
  - `refutation_or_contrast`：answer 命中对比/反驳词 且（refs>0 || evidence≥2 || 比较问句）；
  - `conditional_qualifier`：answer 命中 reConditionClaim 或任一 evidence.Quote/Context 命中 reConditionMarker 或 AttributionDrift；
  - `multi_step_synthesis`：(≥3 claims && ≥2 evidence && (refs≥2 || 推理词)) 或 (推理词 && ≥2 claims && ≥2 evidence && refs≥2)。
- `VerifyWithBudget`：`reread` 回调检查 `budget.RemainingToolCalls/RemainingEvidenceRunes`；window=1（MaxWindow<1 则夹 1）；target Kind=="anchor" → `toolGetWindow(ctx,"",AnchorID,window)`，否则 BlockID；空/未找到→false。
- `verifyWithEvidence`：
  1. `spans=splitClaimSentences(answer)`，截断至 `maxClaims()`（默认 64）；
  2. `callModelVerifier`：可见证据最多 40 条（超出 `(N more visible evidence items omitted)`）；序列化 ref/kind/book/section/path/zone/contributor/role/stance/proposer/attribution_drift/quote/context/anchors；system 严苛提示（supported/contradicted/insufficient，考虑 voice/attribution/stance/conditions/scope，只返回 JSON `{"claims":[{index,claim,verdict,evidence_scope,reread}],"reread":{"anchor_id":"","block_id":""}}`）；`Model=v.Model, Temperature=0, MaxTokens=1800, BypassCache=true`；错误：ctx 取消/超时向上返回，其它 sanitize 到 200 字作 ModelError；响应非 JSON → ModelError `verifier response was not structured JSON`；
  3. 逐句：`det=deterministicClaimCheck(sp.text, evidence, evidenceByRef)`；`matchModelClaim`（index 匹配→claim 文本规范化相等/包含→文本包含≥6 字符→数量对齐按位置）；命中→`mergeModelVerdict`（model supported 但 scope 无可见证据且 det 非 supported → 降级 insufficient rule `ungrounded_supported`；model supported 但 det 为 contradicted/dropped_qualifier/voice_mismatch/attribution_drift → 采用 det；model contradicted 但 scope 空且 det 非 contradicted → insufficient rule `ungrounded_contradiction`；insufficient 补 det scope/note）；未命中→det，非 supported 且 Note 空加 `verifier 未对该句给出结构化结论，按可见证据保守判定`；`sanitizeEvidenceScope` 只保留 lookup 中存在的 ref 并汇总 IDs；
  4. 单次 bounded re-read：`modelReread` 非空或任一 claim 非 supported 时触发；`selectRereadTarget` 优先 model hint，其次未 supported claim 的引用/EvidenceScope 中无 Context 的 evidence，再次任意无 Context 的 anchor/block；成功后 `evidence=ledger.snapshotVisibleEvidence()` 重新 lookup，对未 supported claim 重跑 `deterministicClaimCheck`，变 supported 则更新并注 `"单次限定重读后，该论断可由可见原典证据支持"`，det contradicted 且原 insufficient 则更新；
  5. 全 supported → `Answer=answer`；否则 `Downgraded=true, Quarantined=true`，`annotateDowngradedClaims` 按 spans 偏移在句末标点前插入 `【核验降级：与本次可见原典证据不符，暂不采信】`（contradicted）或 `【证据不足，待核实：本轮已见原典不足以支持此表述】`（insufficient），并附 `buildVerificationNotice`（`> **回答后核验（post-answer verifier）**：...` + `> - #N verdict：note（可见证据范围：refs）`）；`Notice` 存 notice；`result.Answer=modified`。
- `deterministicClaimCheck(claim, evidence, lookup)`：
  - `citedRefs=claimCitationRefs`；items=lookup 命中；`missingCited` 记录；items 空时用 `termOverlap` 最佳 evidence（shared>0）；`missingCited && items==0` → invalid_citation；items==0 → insufficient `no_visible_evidence`；
  - 逐 item：AttributionDrift → contradicted `attribution_drift`；非作者角色/非正文区域而 claim 提“作者” → contradicted `voice_mismatch`；Stance refute/oppose/reject/ironic/contrary 且 claim 非反驳且无否定 且 (overlap≥2||cov≥0.5) → contradicted `stance_inversion`；Stance endorse/support/assert 且 claim 反驳 且 overlap → 同样；claim 无条件而 evidence 含条件无限定 → contradicted `dropped_qualifier`；claim 无 hedge 且 evidence 有 hedge 且 claim 含全称词 → contradicted `dropped_qualifier`；
  - 子句级 `splitAssertionClauses`：每 claim 子句匹配 bestCov evidence 子句；bestClause 空/shared==0/(cov<0.34 && shared<2) → 子句不支持；否定/反驳/支持词（`reNegation`/`reRefuteStance`/`reSupportStance`）检测到极性/立场反转 → contradicted（rule `stance_or_polarity_inversion` / `stance_inversion` / `polarity_inversion`）；全部子句覆盖 → supported（`deterministic_supported`）；部分覆盖 → insufficient `partial_support`；无覆盖 → insufficient `no_clause_supported`；
  - 输出：contradicted 优先；supported 时若 missingCited 注 `"部分引用不在可见证据中"`。
- 词项工具：`cjkStopRunes`（的/了/是/在/和/与/也/都/就/而/及/或/以/为/对/于/其/之/者/有/被/把/中/上/下/着/过/得/地/很/更/最/不/没/并/则/即/同）；`extractClaimTerms`（CJK 连续段遇 stop rune 截断，段长 2..6 入整段+重叠 bigram；拉丁 ≥2 且非停用）；`termOverlap`（精确共享 + 双向子串包含均计 shared；coverage=shared/len(claimTerms)）；`stripClaimMarkup`；`splitAssertionClauses`（，,；;。！!？?\n）；`splitClaimSentences`（跳过脚注定义行、`> **回答后核验`/`> - #`/`>   可见证据范围`、#标题/---/```；去 list/quote/数字前缀；句界 。！？!?；; 与英文句点（非小数点/数字）；过滤无实质文本；记录 byte span）；`claimCitationRefs`/`extractClaimRefs`；`selectRereadTarget`；`annotateDowngradedClaims`；`buildVerificationNotice`；`sanitizeVerifierText`。

## 9.2 API 层（internal/api）

### 服务与并发模型
- `Server{svc *service.Service, stores sync.RWMutex, writer sync.Mutex, ctx, cancel, socket string, latest atomic.Pointer[stream]}`；`NewServer` 创建 ctx/cancel。
- `engine()` 每次调用新建 `pipeline.Engine`，但 `BudgetTracker` 用 `lib.Config.Build.DefaultBudget` 新建（与 service 共享 Budget 的绑定：若 Provider 实现 `WithBudget` 则注入这个新 tracker，否则用 Service 的）。**语义**：API 侧 build/query 预算按次新建，非跨请求累计。
- `ListenAndServe`：unix socket 路径先 `MkdirAll 0700`/`Chmod 0600`；TCP 默认 `127.0.0.1:7331`，非 loopback 需 `ARDEA_ALLOW_REMOTE=1`；`http.Server{ReadHeaderTimeout: 5s}`；Shutdown 10s 并等 writer。
- 中间件：仅允许 `localOrigin` 的 CORS（scheme http/https、无 userinfo/path/query/fragment、hostname==localhost 或 IP loopback），否则 403 `origin denied`；OPTIONS→204；未知路由走 mux 但 `errorWriter` 把默认文本改为 `fail` 格式；`MaxBytesReader(16<<20)`。
- `route(method, pattern, handler)` 包装：
  - 除 `POST /api/v1/books` 外 POST/PUT/DELETE：`s.writer.TryLock()`，失败 409 `library is busy`；build 路由通过 `runBuild` 在结束时 Unlock（成功获取后不立即释放）。
  - `GET /api/v1/books/{id}/mindmap`、`/matrix`：`stores.RLock`。
  - `PUT /api/v1/books/{id}/lens`、`GET /api/v1/impact`、`POST /api/v1/syntopical`：`stores.Lock`。
  - `PUT /api/v1/config`、`POST /api/v1/config/import-magpie`：额外 `library.AcquireLock(ctx, lib.Root)`（s.writer 已持）。
  - `POST /api/v1/reindex`：`stores.Lock`（socket 移出 .ardea）。
  - `GET /api/v1/wiki`、`/wiki/{slug}`、`GET /api/v1/read` 等只读：`stores.RLock`。
  - 其余 handler 直接调 service。
- `decode`：`DisallowUnknownFields` + 单 JSON value；`decodeOptional` 允许空 body；`number`/`boolean`；`stringList` 支持 string 或 []string；`scopeFromRequest` 合并 query 与 body（append + NormalizeScope）；`resolveScopedBookIDs`：scope 空→bookIDs；id 集合空→`no books match the requested scope`；与 bookIDs 求交。

### 路由与 handler 要点
- `GET /api/v1/books/{id}/mindmap|matrix`：`pipeline.LoadBookMindmap/Matrix(lib, id, activeRev)`。
- `PUT /api/v1/books/{id}/lens`：`service.SetBookLens`（PrimaryLens/SecondaryLenses/SectionLensOverrides）。
- `POST /api/v1/syntopical`：`pipeline.SyntopicalMatrix(ctx, SyntopicalOptions{Question, Issues, Terms, BookIDs, Scope})`。
- `GET /api/v1/impact`：带 `?book_id=` 调 `ComputeBookImpact`，否则 `ListPendingAlignments`。
- `GET /api/v1/books/{id}/pages/{page}`：page 为非负整数；dpi 来自 query（默认 150，范围由 parser 校验）；`service.RenderBookPage`；`ErrInvalidBookPage` → 400。
- `GET /api/v1/plugins`：`ListPlugins` 转 `publicPlugin` 白名单字段；`POST /api/v1/plugins/{id}/doctor`：`run=true` 一律 403（HTTP 不运行外部 fixture）；仅静态检查。
- `GET /api/v1/health`、`/api/v1/library`（config publicConfig + counts + curation：aliases/merges/pins/books/taxonomy）、`GET /api/v1/books`（ListBooks + stats）。
- `POST /api/v1/books`：多部分/JSON 导入（source_path 等）；`AddOptions{FromAPI:true,...}`；外部路径经 `externalPath`（禁止 plugins 配置目录/store 目录）；`ErrBookImportBusy`→409？
- `DELETE /api/v1/books/{id}`：`RemoveBook`。
- `PUT /api/v1/books/{id}/classification`：支持 tags/clear_tags/profile/parser_hint/tag_source/index_only 等；`SetBookClassification`。
- `GET /api/v1/map`：`engine().LoadMap`。
- wiki：`GET /api/v1/wiki`（ListWikiPages）；`GET /api/v1/wiki/{slug}`（ReadWikiPage / 找不到 404）；`PUT /api/v1/wiki/{slug}` → `editWiki`（见下）；`POST /api/v1/wiki/{slug}/rebuild` → `RebuildWikiPage`。
  - `editWiki`：`AcquireLock`；`ReadWikiPage` 得 old；检查 `\r\n`→`\n` 后若以 `---\n` 开头但正文（`raw[4:]`）没有 `\n---\n` → 400 `unclosed frontmatter`；`wiki.ParsePage(old.RelPath, *markdown)`；`page.Slug != old.Slug` → 400 `cannot change page slug`；`wiki.RenderHumanEditedPage(old, page.Frontmatter, page.Body)`；`replace(lib.WikiDir(), page.RelPath, []byte(page.RawMarkdown))`（OpenRoot+O_EXCL 0600+rename 原子写）；`pipeline.SyncWikiPage(ctx, Meta, page)`。
- `GET /api/v1/read?ref=&window=`：`svc.Read(ref, window)`。
- `GET /api/v1/anchors/{id}`：`Meta.GetAnchor`。
- `GET/POST /api/v1/search`：`searchHandler` 禁止 `mode` 参数（存在→400）；query 参数/body 合并 `q`/`query`；`limit`（默认 10，上限？由 service 夹取）、`expand`、`explain`、`book_ids`、`genres`/`genre`、scope 合并；`svc.Search`。
- `POST /api/v1/query`：`Question` 非空、`MaxWindow>=0`；`engine().Query(QueryOptions{Question, BookIDs, Scope, Save, SaveSlug, PageType, MaxWindow})`。
- `POST /api/v1/build`：`startBuild` 见下。
- `POST /api/v1/export` / `POST /api/v1/export/{format}`：`handleExport`：format 路径优先→body→默认 `obsidian`；outDir 默认 `<lib>/export/<format>`；`externalPath`；scope+tags 别名合并→`resolveScopedBookIDs`；仅当 scope 非空或显式 BookIDs 传入时加 `ExportOptions{BookIDs: resolved}`（**nil=全库，空切片=空导出**）；format `obsidian|md`/`html`；`result.OutDir = outDir`（保留客户端视图）。
- `POST /api/v1/lint`：`decodeOptional` → `engine().Lint(LintOptions)`。
- `POST /api/v1/reindex`：若 unix socket 在 `.ardea` 内，先 `os.Rename(socket, .api-<rand>)` 并在 defer 移回；`latest.Store(nil)`；`svc.Reindex`。
- jobs：`GET /api/v1/jobs`（limit）、`GET /api/v1/jobs/{id}`、`GET /api/v1/jobs/{id}/events`（SSE）。
  - `events`：取 `s.latest`；若 id 不符读 `Meta.GetJob`：不存在 404；Running/Pending 且无活跃 stream → 409 `no active stream for job`；已完成 → 构造临时 stream 发布 `done`（裸 Job）；设置 `Content-Type: text/event-stream`、`Cache-Control: no-cache`、`X-Accel-Buffering: no`；循环：写 progress（若变化）→ terminal 非空写并返回 → `http.ResponseController.Flush()` 失败返回 → select `changed`/ctx.Done。
- config：`GET /api/v1/config`（publicConfig 去 APIKey、Plugins=nil）；`PUT`（updateConfig）；`GET /api/v1/config/magpie?dir=`（discoverMagpie）；`POST /api/v1/config/import-magpie`；`POST /api/v1/config/test`（ProbeConnection，200 返回 ok/error）。
  - `updateConfig`：读磁盘 `ardea.toml`；读 `.ardea.credentials.toml` 取 llm.api_key（错误除 NotExist 都返回）；`llmKey=cfg.LLM.APIKey 若 credentials 有则覆盖`；旧 provider/base/env 记录；清空 `cfg.LLM.APIKey`、`APIKeyEnv`；保留 `cfg.Plugins` 并置 nil 后 `decode(r,&cfg)`（防请求改写 legacy plugins）；恢复 cfg.Plugins；`sameProviderEndpoint`：同 provider+规范化 base 时若请求未给 key/env 则回填旧 key/env，若给了 env 且等于旧 env 则回填旧 key；换 endpoint 且请求 env 等于旧 env → 清空 env（旧 env 对应旧端点）；`configimport.SaveConfigAtomic(lib.Root, cfg)`；`svc.ReloadLibraryConfig()`；返回 publicConfig。
  - `importMagpie`：`externalMagpie(dir)` → `FindSource(source_id)` → 读磁盘 cfg+credentials→`ApplyMagpieSource`→SaveConfigAtomic→ReloadLibraryConfig。
- `stream`：`publish(kind,data)` 序列化 SSE `event: kind\ndata: json\n\n`；kind=="progress" 覆盖 progress，否则 terminal；关闭并新建 `changed` channel 唤醒读者。
- `runBuild`：`defer s.writer.Unlock()`；ctx=WithCancel(s.ctx)；ProgressFn 加锁更新 job.DoneItems/TotalItems/UpdatedAt 并 `Meta.UpsertJob`（失败 cancel）+ publish progress；`engine().RunBuild`；JobCompleted；错误或 saveErr → JobFailed（若 s.ctx.Err()!=nil → JobCanceled）记 ErrorMsg；最终 UpsertJob(context.WithoutCancel(ctx)) 失败再标 Failed；publish `done` `{Job, Result}`。
- `plugin_paths.go`：`resolvedPath` 逐级 Lstat 找最长存在前缀 + `EvalSymlinks` 再拼后缀（拒绝断链）；`externalPath` 拒绝目标落在 `filepath.Dir(mgr.ConfigPath)` 或 `mgr.StoreDir` 内（大小写不敏感 `filepath.Rel(lower,lower)` 后 `filepath.IsLocal`），返回 `path unavailable for import or export`；`externalMagpie` 用 DefaultMagpieDir + externalPath。

### API 候选问题
| ID | 位置 | 严重度 | 摘要 |
| --- | --- | --- | --- |
| F-API-1 | server.go route | 中 | 所有写操作（含 build、edit wiki、classification）用 TryLock 立即 409 `library is busy`，无排队/重试 |
| F-API-2 | server.go POST /books | 中 | POST /books 不持 s.writer 也不持 stores.RLock，导入期间可与 reindex 交换 .ardea 并发（依赖 service 库锁，但 svc.Meta/Lexical 指针可能被换） |
| F-API-3 | server.go lock 分层 | 中 | editWiki 仅 writer+AcquireLock 就写 SQLite（SyncWikiPage），未持 stores.RLock；reindex/lens/classification 用 stores.Lock，锁层级不一致 |
| F-API-4 | server.go decode | 低 | 413/400 错误直接返回底层 JSON 解析文本；Map 无大小计数限制（仅 16MB 总限） |
| F-API-5 | server.go route 错误映射 | 低 | 仅 ErrInvalidBookPage 映射 400；ErrOCRQualityRejected/ErrConcurrentBookMutation/ErrBookImportBusy 等业务错误多为 500 |
| F-API-6 | server.go updateConfig | 中 | 先 library.AcquireLock 再 SaveConfigAtomic 再 ReloadLibraryConfig（无锁改内存，且忽略 customProvider）；APIKeyEnv/credentials 迁移逻辑复杂易漏 key |
| F-API-7 | server.go startBuild | 中 | 创建 job 后 goroutine 异步失败时客户端只能通过 SSE 得知；stream 仅保留最新一次（旧 stream 被替换后旧 job 的进度事件丢失） |
| F-API-8 | server.go events | 低 | 已完成 job 的 `done` 事件序列化裸 `model.Job`，与活跃 stream 的 `{Job, Result}` 结构不一致 |
| F-API-9 | server.go startBuild | 低 | Mode 校验用 ToLower/TrimSpace 但 opts.Mode 原样传入 pipeline（"FULL" 等大小写可能走错分派） |
| F-API-10 | plugin_paths.go externalPath | 低 | 只阻止插件配置/存储目录；导出目录可指向任意可写路径（本地无鉴权工具，需文档提示） |
| F-API-11 | server.go searchHandler | 中 | `mode` 参数存在即 400；GET /search 也 decodeOptional body（某些代理会丢 body） |
| F-API-12 | server.go ListenAndServe | 中 | 无 TLS/鉴权，仅靠 loopback 绑定+CORS 本地 Origin；`ARDEA_ALLOW_REMOTE=1` 时任意远端可读写全库与凭据配置接口（config/test、import-magpie） |
| F-API-13 | server.go engine() | 低 | 每次请求新建 BudgetTracker（按 DefaultBudget），与 Service.Budget 不一致；API 侧 build 预算不跨请求共享、query 预算不受 `--budget` 控制 |
| F-API-14 | server.go /reindex | 低 | 仅当 unix socket 路径前缀匹配 `.ardea/` 才移走；若 socket 在 .ardea 深层子目录也无影响（同一目录被删除）；defer 移回失败以 errors.Join 附加 |

## 9.3 CLI 层（cmd/ardea）

### main.go
- `cliOptions{libraryDir, jsonOutput}`；`cliVersion` 可 `-ldflags -X main.cliVersion=` 注入；`newRootCmd` 注册全部子命令：`init, add, plugins, search, read, reindex, books, build, map, mindmap, matrix, syntopical, impact, wiki, query, lint, serve, mcp, export, config`。
- `printJSON`（缩进 2 空格）；`newEngine(svc)` = `pipeline.NewEngine(svc.Lib, svc.Meta, svc.Lexical, svc.Provider, svc.Budget)`；`scopeFlags`→`model.NormalizeScope`；`resolveScopeBookIDs` 见 9.2。
- 命令：
  - `init [dir]`：`library.Init`；输出 `Initialized Ardea library at %s (%d files created)`。
  - `add <path...>`：`service.Open`；`signal.NotifyContext(Interrupt,SIGTERM)`；`AddOptions{ProgressFn, Parser, Title, Author, Genre, Reparse}`；进度 `[%3d%%] msg` 到 stderr；JSON 输出 `[]*AddResult`；文本打印 `[added]/[skipped]`、锚迁移、warnings。
  - `search <query>`：`svc.Search{Query: strings.Join(args, " "), BookIDs, Genres, Scope, Limit(默认 10), Expand, Explain}`；文本 `[source | score] BookTitle(loc PageLabel)` + snippet + `evidence:`/`explain:`。
  - `read <ref>`：`service.Open(WithSkipBleve)`；`svc.Read(ref, window=-1)`；文本打印书名/HeadingPath/页码/前文/目标/后文/脚注/`Referenced by Wiki:`。
  - `reindex`：`Open(WithSkipAllIndexes)` + `MigrateLegacyWorkspace` + `svc.Reindex`；输出 `Reindexed %d books (%d sections, %d anchors)`。
  - `books ls`（`Open(WithSkipBleve)` + ListBooks）；`books rm <id>`（RemoveBook，打印 archived/preserved）；`books tag <id>`（读 `Lib.Books` 或 `Meta.GetBook` 的 classification，`--tag`/`--profile`/`--clear-tags` 组装 `BookClassification{Profile,Tags,ParserHint}`→`SetBookClassification`；未指定任何 flag 报 `specify --tag, --profile, or --clear-tags`）。
  - `build`：`--mode full`（preview 提示 deprecation 仍继续执行）、`--budget 0`（<=0 用 ardea.toml 默认；>0 传 `WithBudget`）、`--dry-run`、`--book`、`--concurrency`、`--force` + scope；进度 `[stage done/total] msg` 到 stderr；dry-run 输出估算；成功输出 `Build complete: %d cards, %d concepts, %d topics, %d wiki pages (%d human-preserved sections), spent $%.4f`。
  - `map [--depth 1-3 默认2]`：`LoadMap`；文本打印 topics `● Title — Intro`、subtopics、conceptIDs。
  - `wiki ls/show <slug>/rebuild <slug>`：ls/show 直接 `library.Open`（不打开索引）→`pipeline.ListWikiPages/ReadWikiPage`；rebuild 走 service + `engine().RebuildWikiPage`。
  - `query <question>`：`QueryOptions{Question, BookIDs, Scope, Save: save||saveSlug!="", SaveSlug, PageType(默认 synthesis), MaxWindow(默认1)}`；输出 Answer + SavedPath/SavedSlug。
  - `lint [--deep] [--counterfactual]`：`Open(WithSkipBleve)` + `engine().Lint`；文本输出计数、issue 列表、Coverage Gaps；`ErrorCount>0` 返回错误 `lint failed with %d error(s)`（退出码 1）。
  - `serve [--addr 127.0.0.1:7331] [--unix]`：`api.NewServer(svc).ListenAndServe(ctx, addr, unixSock)`。
  - `mcp`：`mcp.NewServer(svc).Serve(ctx, os.Stdin, os.Stdout)`。
  - `export [--format obsidian|html] [--out ./export]` + scope：`Open(WithSkipBleve)`；scope 非空时 `ResolveScope`（nil 转空切片）→`ExportOptions{BookIDs: ids}`；格式分派 obsidian/md、html；输出 `Exported %d pages (%d files) in %s format to %s`。
  - `config show/import-magpie/test`：show 用 `library.Open` + RedactKey；import-magpie：`DiscoverMagpie`→（list 只列不保存）→`LoadDiskConfig`→`ApplyMagpieSource`→`SaveConfigAtomic`（**不调用 ReloadLibraryConfig**，下次服务 Open 生效）；test：`Open(WithSkipBleve)` + `ProbeConnection(model 默认 FastModel)`；JSON 输出 ok/model/latency/reply/error；失败返回 `probe %s failed (%s): %w`。
  - `mindmap <book_id> [--format summary|markmap|canvas]`：`Open(WithSkipBleve)`→`Meta.GetBook`→`pipeline.LoadBookMindmap(lib, bookID, activeRev)`；canvas 经 `export.ExportMindmapCanvas`。
  - `matrix <book_id> [--format markdown|html]`：`LoadBookMatrix`→`ExportMatrixMarkdown/HTML`。
  - `syntopical <question> [--book] [--issue] [--term] + scope`：`SyntopicalMatrix`；文本打印每 issue 的 `[issue x work_id] status: label`。
  - `impact [book_id]`：无参 `pipeline.ListPendingAlignments`；有参 `engine().ComputeBookImpact`；文本统计 AffectedPages/AttributionDrifts/GapCandidates/CounterevidenceCandidates。
  - `plugins` 组（见下）。
- 退出码：`cliExitError{code,msg}`；`exitCodeOf`：nil 0，cliExitError code，context.Canceled 130，其他 1；`main` 打印错误（若 cliExitError.msg 非空才打印）后 os.Exit。
- `plugins` 组：
  - 普通命令直接 `library.Open` 轻量检查（不打开索引/不执行可执行文件）：`list`（`svc:=&service.Service{Lib:lib}`→`ListPlugins`，输出 ID/Command/Args/ext/cap/auto/timeout/env/ocr/ocrTarget/profiles/by_ext）、`doctor [id] [--run]`（`DoctorPlugins`；`run` 时 applicableRan==0 → 退出码 2；有 failed→1；ctx 取消→130；flag 解析错误 exit 2）。
  - `install <pkg> [--replace]` / `uninstall <id> [--purge-data]` / `register <id> --command ... --arg --ext --cap --allow-auto --timeout 1800 --env-pass` / `enable|disable|remove <id>`：`plugins.NewDefaultManager()` 后直接操作机器配置（`UpdateMachinePlugins` 修改 Enabled）；**不通过 service reload**（CLI 一次性进程，无活动注册表）。
  - `plugins config <id> [set <key> <value> | set <key> --secret-stdin | unset <key>]`（plugin_config.go）：`NewDefaultManager`→`GetSettingsView`→`pluginSettingEdit`→`SaveSettings`→`printPluginSettings`。
- `plugin_config.go`：
  - `newPluginConfigCmd`：flag `--secret-stdin`；自定义 flag 错误固定 `invalid config flag, use --secret-stdin for secrets`（防把敏感值回显到错误）。
  - `pluginSettingEdit(view, args, stdin, in)`：`SaveSettingsInput{ExpectedConfigRev: view.ConfigRev}`；`len(args)<2` 报错；key 在 view.Settings 中查找 kind（未知→`unknown setting`）；`unset <key>`（len==2 && !stdin）→`UnsetKeys`；`kind=="secret"` 必须 `--secret-stdin` 且 len(args)==2；读 stdin 上限 1<<20+1，要求 UTF-8 有效，剥一个 `\r\n` 或 `\n`，空→`empty secret, use unset to remove it`，`out.Secrets[key]=value`；非 secret：`stdin || len(args)!=3` 报 `expected set <key> <value>`；bool 仅 true/false；int ParseInt；number ParseFloat 且有限；其余原样字符串；`out.Values[key]=value`。
  - `printPluginSettings`：构造 fields[{Key,Type,Visible,Status,Error}]（secret 用 `view.SecretStatus`，非 secret 在 Values 中→"set"，否则 "unset"）；ActiveEndpoints 有 http:// 时加警告 `"HTTP endpoint uses unencrypted transport"`；JSON 输出 id/config_rev/config_status/effective_processing/active_endpoints/fields/warnings/errors；文本每行 `key\ttype visible=%t status=%s` + errors；**不输出任何 secret 值**。

### CLI 候选问题
| ID | 位置 | 严重度 | 摘要 |
| --- | --- | --- | --- |
| F-CLI-1 | main.go newConfigCmd import-magpie | 中 | `import-magpie` 只 SaveConfigAtomic，不调用 service.ReloadLibraryConfig（无运行中服务，可接受），但若同一命令内后续需读取新配置（无），仅影响 API 行为一致性 |
| F-CLI-2 | main.go newBuildCmd | 低 | `--mode preview` 只打印 notice 不改写为 `inspect`，由 pipeline 内部兼容（需确认 pipeline 对 preview 处理与 inspect 一致） |
| F-CLI-3 | main.go newBooksCmd tag | 低 | 构造 BookClassification 只带 Profile/Tags/ParserHint 三个字段，调用 SetBookClassification 会把 WorkID/IndexOnly/PrimaryLens 等保持原样（setBookClassification 非空覆盖逻辑），但 SecondaryLenses 等不会清空（符合 API 语义） |
| F-CLI-4 | main.go config show | 低 | `library.Open` 不应用 `Experiments.ApplyDefaults` 与 credentials env 解析？`library.Open` 已解析 credentials，RedactKey 对空 key 保空 |
| F-CLI-5 | main.go plugins list/doctor | 低 | 直接 `library.Open` + `&service.Service{Lib:lib}` 绕过完整 Service Open；`ListPlugins` 内 `GetPluginSettings` 校验依赖插件存储；`doctor` 仍会 `plugins.NewDefaultManager` 等 |
| F-CLI-6 | main.go plugins install/uninstall | 中 | CLI 直接修改机器配置后不调用 reloadPlugins（不同于 service 路径）；正在运行的 `ardea serve` 进程不会感知新插件/禁用（需重启），文档应说明 |
| F-CLI-7 | main.go newImpactCmd | 观察 | impact 不带 `--json` 时仅打印统计（无细节页）；有 book_id 时 `ComputeBookImpact` 会读 wiki 但用 `WithSkipBleve`（词法不可用）——ComputeBookImpact 是否依赖 Lexical 需确认（见 05 文档） |
| F-CLI-8 | plugin_config.go | 低 | secret 仅识别 `\r\n` 或 `\n` 结尾各剥一个；若输出来源为 PowerShell 可能带 `\r`（非换行结尾）残留到 secret |
| F-CLI-9 | main.go newSearchCmd | 低 | `search` 不打印 `OutOfScope` 提示（那是 agent 专属）；`--explain` 只打印 notes，不打印 score 分解细节对象 |
| F-CLI-10 | main.go newQueryCmd | 低 | `--slug` 隐含 save 但 `--type` 默认 synthesis；`SaveSlug` 无效字符/路径穿越由 service/pipeline 校验（需确认） |
| F-CLI-11 | main.go | 低 | `add` 批量导入对每个文件独立 `AddBook`，一个失败即整体退出，已成功的保留（无事务回滚汇总，属设计） |
| F-CLI-12 | main.go newMindmapCmd | 观察 | canvas 输出为 JSON Canvas 文本到 stdout（未做 `.canvas` 文件写入）；可被脚本重定向 |
| F-CLI-13 | main.go newSyntopicalCmd | 观察 | `Args: ExactArgs(1)` 而未 join args，多词 question 需加引号；与 query/search 不一致 |

## 9.4 补充：周边 Go 入口（已读，未纳入 UI）

- `cmd/ardea-desktop/main.go`（85 行）+ `headless_vivahead.go`：`init()` `runtime.LockOSThread()`；`-library/-L` → `library.ResolveDesktopLibrary(dir, resolveDevFallback(), "")`（resolveDevFallback 顺序：ldflags `defaultDevLibrary` → dev 构建的 `ARDEA_DEV_LIBRARY` → dev 构建时 `test-lib/ardea.toml`）→ `service.Open` → `pipeline.NewEngine(...)` → `ui.NewApp(s,e)`（UI 不在本次范围）→ `app.RunApplication` 开窗、DockBadge、自动更新 `CheckForUpdatesAsync`（条件 `AppVersion!="0.0.0" || ARDEA_CHECK_UPDATES=="1"`）。桌面端直接 `service.Open` 全量初始化（含 prepareIndexes），无额外锁。
- `internal/buildinfo/{buildinfo,dev,release}.go`：按 `dev` build tag 切 ProductName/DataName/Development/DockBadge 常量，无运行逻辑。
- `plugins/parser-docx-go/main.go`（206 行）：独立插件进程（file-batch v1 协议，`-request request.json`：{protocol_version:1, source_path, output_path, format:"docx"}；`filepath.IsLocal` 双路径校验且 Source≠Output）。只读 zip 内 `word/document.xml`（`maxDocumentXMLBytes=64MiB` 限流读取），自写 XML 解码器按文档序遍历：`tbl/tr/tc` 最多 1 层（嵌套表→`invalid("nested tables are unsupported")` 直接失败）、`p/style/@val` 前缀 `Heading1..6` 判 heading、`t/tab/br` 拼文本、表格行以 `\t` 连接、段落以 `\n` 连接成 `table` 块；**不解析脚注/尾注/页眉页脚/图片/列表编号**。总文本 `maxTotalTextBytes=64MiB`；`ARDEA_PLUGIN_DATA_DIR` 存在时写 `state.json{blocks}`（0700）；输出 JSON 原子写（同目录临时文件+rename）；stderr 发 `ARDEA_PROGRESS {"percent":..,"message":..}`（10%、100%）。
- 候选问题：F-DOCX-1（低/中）嵌套表格直接拒绝整本书而非降级（兼容性）；F-DOCX-2（低）非 ASCII/本地化 heading 样式名（如"标题 1"）不被识别为 heading，标题层级丢失；F-DOCX-3（低）表格内 heading 被当纯段落；F-DOCX-4（低）未做 zip 条目数/总解压大小限制（只读单个受限条目，风险有限）；F-DOCX-5（观察）插件用 `format:"docx"` 强校验，与内建 parser 的格式命名需一致。
