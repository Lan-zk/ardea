# 08 · Service 编排层（internal/service）

> 覆盖非测试文件：service.go 2551、commit.go 517、scope.go 460、plugins.go 789、wiki.go 544、ocr_upgrade.go 425、outputs_and_pages.go 188、query_refs.go 208、book_state.go 126。
> 定位：Service 是 CLI / API / MCP / pipeline 与存储（SQLite/Bleve/文件系统/CAS）、插件系统、LLM Provider 之间的唯一协调者；所有跨文件系统写操作都应经 `library.AcquireLock` 或 `AcquireLockWait`。

## 8.1 生命周期与依赖装配（service.go）

- `Service` 字段：`Lib *library.Library`、`Meta storage.MetaStore`、`Lexical storage.LexicalIndex`、`Parsers *parser.Registry`、`Provider llm.ModelProvider`、`Cache *llm.FileCache`、`Budget *llm.BudgetTracker`、`skipBleve`、`skipAllIndexes`、`customProvider`、`parserConfig{path, injected}`、`pluginConfigErr`、`inFlight map[string]importTask`、`closeMu`、`inFlightMu`。
- `Open(libraryDir, opts...)`：
  1. `library.Open(libraryDir)` 读配置/curation；
  2. 应用选项：`WithPluginsConfig(path)`、`WithParserRegistry(reg)`、`WithProvider(p)`、`WithBudget(usd)`（默认 `lib.Config.Build.DefaultBudget`）、`WithSkipBleve()`、`WithSkipAllIndexes()`；
  3. `workspace.MigrateLegacyWorkspace(lib.Root)`；
  4. 若 `lib.Pins.BookMeta` 或 `lib.WikiRules.PinnedPages` 非空：加库锁 → `library.MigrateCuration` → `lib.Reload()`；
  5. `applyDefaults`（`Experiments.ApplyDefaults`）；
  6. `parserConfig.load()`：无 injected 时读本机 `plugins.toml`（`DefaultPluginsConfigPath` 或自定义 path；自定义 path 的 store 为同目录 `plugins-store`、锁 `plugins.lock`，默认 path 用 `plugins.NewDefaultManager`），对每个 `cfg.Parsers` 用 `runtimePlugin` 构造 `parser.FileBatchPlugin` 注册进 `parser.NewDefaultRegistry()`（builtin 顺序 markdown/txt/epub/pdfium）；加载失败则降级默认 registry 并记录 `pluginConfigErr`（`LegacyPluginWarnings` 输出警告，含 `ardea.toml` 中旧 `[plugins.*]` 禁用提示）；
  7. 加库锁（Open 全程持锁）：`prepareIndexes(lib, skipAllIndexes, provider)`（见 8.2）；
  8. 非 skipAllIndexes 时打开 SQLite `sqlite.Open(lib.SQLitePath())`；`!skipBleve` 时打开 Bleve `bleve.Open(lib.BlevePath())`（失败关闭 SQLite 返回 `open bleve: %w`）；
  9. 别名术语注入：遍历 `lib.Aliases.Aliases` canonical+aliases → `lex.AddTerms(terms)`；`syncBleveDisambiguation(lib, lex)`；
  10. `Cache`（`lib.Config.LLM.CacheEnabled` 时 `llm.NewFileCache(lib.LLMCacheDir())`）；
  11. `Budget = llm.NewBudgetTracker(budget)`；`Provider`：自定义或 `buildProvider(lib, cache, budget)` = `OpenAIProvider{BaseURL, APIKey, ChatModel: FastModel, Temperature, Cache, Budget}` 包一层 `CompositeProvider{Chat, ChatModel: FastModel}`（**所有强/审/快模型共用同一个 OpenAI 兼容 endpoint，请求级 `req.Model` 指定具体模型名**）；
  12. 若 plugins.toml 存在且未注入 registry：`PluginManager().CleanupTrash(ctx)`（忽略错误）。
- `buildProvider` 不读取 Strong/Audit 模型为 provider 字段，仅作为请求 model 名由 pipeline 传入。
- `ReloadConfig`：重新 `parserConfig.load()` → 失败重置 Parsers 并记录错误；成功则 `ReloadLibraryConfig`（`Lib.Reload` + ApplyDefaults + 重建 Cache/Budget/Provider，**忽略 old customProvider**）。
- `ReloadLibraryConfig`：重建 BudgetTracker、Provider（即预算清零）；**未加库锁、未加任何互斥**。
- `Close`：幂等关闭 Lexical/Meta 并置 nil；无锁保护并发使用。
- 错误哨兵：`errLexicalUnavailable`（WithSkipBleve 下词法搜索不可用）、`errBleveRequired`（AddBook/Reindex 需要 Bleve）、`ErrBookImportBusy`、`ErrConcurrentBookMutation`、`ErrCommittedIndexRecoveryNeeded`、`ErrOCRQualityRejected`、`ErrInvalidBookPage`。

## 8.2 缓存代次与启动恢复（prepareIndexes / reindex / recoverPendingTransactions）

- `prepareIndexes(lib, skip, provider)`（持库锁调用）：
  1. 临时 `Service{Lib, skipAllIndexes:true, Provider:provider}` 执行 `recoverPendingTransactions`（恢复提交/删除事务，见 8.3）；
  2. `skip` 返回；
  3. `loadRevisions(lib)` 读 `build/revisions.json`；
  4. 计算 `expected := generationFor(state)`（`digest(state)` = sha256(json)）；读 `.ardea/generation.json`：
     - 文件不存在且 `len(state.Books)>0` → replay=true；
     - 存在但解析失败或与 expected 不符 → replay=true；
     - `.ardea/meta.sqlite` 或 `.ardea/bleve` 不存在 → replay=true；
  5. 若存在 `.ardea.old` 或 `.ardea.staging-*` 目录 → replay=true 并记录 stale 待删；
  6. replay 时执行 `reindexLocked(ctx, ReindexOptions{})`（若失败：`cache generation requires ardea reindex: %w`），成功后删除 stale 目录。
- `reindexLocked(ctx, opts)`（持库锁）：
  1. `workspace.MigrateLegacyWorkspace`、`Lib.Reload`、`ApplyDefaults`；非 customProvider 时 `s.Provider = buildProvider(...)`（**注意 Budget 不变**）；
  2. `loadRevisions`；对每个未删除 book 读取 active `doc-ir`（校验 BookID/RevisionID/SHA256 与 manifest 一致，否则 `active doc-ir mismatch for %s`）；
  3. 预校验 `build/map.json` JSON 可解析、所有 book 的 anchors 文件（JSONL 或 JSON 数组）可读；
  4. 创建 `os.MkdirTemp(lib.Root, ".ardea.staging-*")`，打开 staging SQLite + Bleve → `stageSvc`；
  5. 注入 alias terms；`stageSvc.restoreConcepts`（map.json `concepts` → `ReplaceConcepts` + AddTerms）；`syncBleveDisambiguation`；
  6. 逐书：`applyClassificationToBook`、`UpsertDocument`、`Lexical.IndexDocument(ctx, doc, conceptMap)`、`reloadAnchors`（见下）、读 cards 文件按 RevisionID（或空）挑 active cards → `ReplaceBookCards`、`reloadReadingGraph`（见下）；
  7. `restoreCardConcepts(ctx, allActiveCards)`（用 map.json 的 CardConcepts 重建 `ReplaceCardConcepts(cardConcepts, directMatches)`，directMatches=claim 文本含概念术语）；
  8. `reloadWikiLinks(ctx)`（遍历 wiki/**/*.md，跳过 `.archive`、`index.md`、`log.md`，逐页 `wiki.SyncWikiPage`）；
  9. `writeGeneration(stagingDir, state)`；ctx 检查；
  10. 关闭 stageSvc；`syncDir(stagingDir)`；`os.RemoveAll(oldDir)`；`s.Close()`；`s.reindexSwap`：
      - 若 `.ardea` 存在 rename → `.ardea.old`（hadOld）；
      - rename staging → `.ardea`；失败回滚 old 并 reopenStores；
      - `syncDir(lib.Root)`；失败 rollbackSwap（删新 .ardea、恢复 old、reopen）；
      - `s.reopenStores(terms)`（重新打开 SQLite+Bleve、AddTerms、syncBleveDisambiguation，赋回 s.Meta/s.Lexical）；失败 rollbackSwap；
      - 删除 `.ardea.old`。
  - 返回 `ReindexResult{BooksIndexed, AnchorsLoaded, SectionsLoaded}`。
- `reopenStores(terms)`：skipAllIndexes 直接返回；`sqlite.Open` → `bleve.Open` → AddTerms → syncBleveDisambiguation → 赋值。
- `restoreConcepts`：读 `build/map.json`（不存在/空 → `buildConceptMap(ctx)` 只含 aliases）；有 `concepts` 时 `Meta.ReplaceConcepts` + `Lexical.AddTerms(canonical+aliases)`；返回 `buildConceptMap(ctx)`（aliases 合成 id `"c_"+小写空格转下划线` + DB ListConcepts）。
- `reloadAnchors(ctx, doc)`：
  - `loadAnchorRecords(bookID)`（`build/anchors/<bookID>.jsonl` 真源；支持首字符 `[` 的 JSON 数组或逐行 JSON；line 上限 4MB；缺 AnchorID 行跳过）；
  - 无文件（ok=false）→ `reloadCardAnchors`：从 `cards/<bookID>.jsonl` 为每个有 AnchorID+EvidenceQuote 的 claim 重铸 `anchor.MintAnchor`，保留原 AnchorID、CreatedAt=card.CreatedAt，去重后 `Meta.SaveAnchors`；
  - 有文件：逐条校验 status 合法；orphaned/needs_review 原样保留；active 但 `RevisionID != doc.Revision.RevisionID` → `Orphaned` + `MigrationNote="reindex revision mismatch"`；BlockID 不存在 → `Orphaned`+"reindex missing block"；`VerifyQuoteInBlock` 失败 → `Orphaned`+"reindex quote verification failed"；最终 `Meta.SaveAnchors(filtered)`（**不写回 JSONL**，见 F-SVC-8）。
- `reloadReadingGraph(ctx, doc)`：读 `build/reading/<book>/<rev>/{pass2a/*.json, pass2b/*.json, pass3.json}`：
  - units（去重 ID；修正 Qualifiers.UnitID 指向未知 unit → 清空）；
  - edges：校验 from/to unit 存在 + `model.ValidateEdge(fromKind, relation, toKind)`；按 EdgeID 与 `From|Relation|To` 双去重；记录 `edgeFromSection`；
  - anchors：unit quotes 用 `MintAnchorChecked`；edge evidence 用 `mintReadingReplayAnchorFlexible`（先当前节→block 所属节→遍历所有节）；只保存 SQLite 中不存在的锚（按 AnchorID）；
  - `Meta.ReplaceBookReadingGraph(ctx, bookID, units, edges)`。
- `updateCommitments(id, prune)`：`prune` 时 `os.OpenRoot(lib.Root).RemoveAll("build/reading/"+id)`；非 skipAllIndexes 时写 `.ardea/generation.json`。
- 原子写：`writeBytesAtomic`（MkdirAll → CreateTemp `.tmp-*` → Write → Sync → Close → Rename，无目录 fsync）；`writeJSONAtomic`；`persistBookAnchors`（CreateTemp `.anchors-*` → Write → Close → Rename，**无 Sync**）；`publishDocument`（`path+".tmp"` O_EXCL 0600 → Encode → Sync → Close → Rename）。

## 8.3 导入/修订提交/删除事务（commit.go / book_state.go）

### 8.3.1 清单与意图文件
- `build/revisions.json`（`RevisionsState{Version:2, Books map[id]BookStateRecord{SHA256, Generation, ActiveRev, Deleted}}`）是**唯一提交点**（rename 原子替换）。`loadRevisions` 兼容 v1 `map[id]rev`（Generation=1，从 doc-ir 补 SHA256）；校验 `Deleted == (ActiveRev=="")`、safeName 等；version>2 报错要求升级。`ensureRevisions` 仅无 manifest 的旧库按 `doc-ir` 的 CreatedAt 最晚者选 active（Generation=1）并落盘。
- `build/commits/<bookID>.json`（`commitIntent{BookID, SHA256, ExpectedGen, TargetGen=ExpectedGen+1, PrevRev, NewRev, CASRelPath, DocIRRelPath, Stage:staged|committed, CreatedAt, AnnotationAnchors, Undo map[string][]byte, NewCAS}`）。
- `build/tombstones/<bookID>.json`（`bookTombstone{TargetGen, BookID, Title, SHA256, SourcePath, CreatedAt}`）。
- `safeName(s)`：`filepath.IsLocal(s) && s != "." && !strings.ContainsAny(s, "/\\*?[]")`。

### 8.3.2 AddBook(ctx, srcPath, opts)
1. skipBleve/skipAllIndexes → `errBleveRequired`；
2. `os.MkdirTemp("", "ardea-import-*")`；`library.PreparePrivateSource(srcPath, job)` → `(shaHex, privatePath, bookID)`（0600 私有副本，bookID 由内容决定，见 04 文档）；`ctx,cancel` 绑定 `importTask{ID: job, Cancel, SHA256}`；
3. `AcquireLock(lib.Root)` → `beginImport(ctx, bookID, task, opts.Reparse)` → `expectedGen`；释放锁（defer finishImport）；
4. 标题/作者/体裁：opts 优先，其次 `lib.Pins.BookMeta[bookID]` 覆盖；`build := lib.Config.Build`、`policy := lib.Config.Parsers`；`refreshCurationBooksLocked`（需锁，此处已重新持锁？——注意：此处代码在 `AcquireLock` 之后但尚未 `unlock`！实际顺序：AddBook 初次锁在 beginImport 后 `unlock()` 立即释放，然后在 421 行处（`build :=` 前？）代码是：`unlock()` 在 beginImport 后已调用 `unlock()`，随后 421 行开始无锁？回看源码：`expectedGen, skip, err := s.beginImport(...)` 后 `if err... { unlock(); return }`；然后 `defer s.finishImport`；然后 **没有** unlock 调用，直到 421 行 `s.refreshCurationBooksLocked()` 之后 `unlock()` ——实际上 421 行之前（`build :=` 行）没有解锁，说明从 beginImport 到 `unlock()` 之间一直持锁，refreshCurationBooksLocked 后 `unlock()`；随后 `effectiveClassification` 在锁外调用（使用 s.Meta 读 DB 无需库锁））；
5. `effectiveClassification(ctx, bookID, genre)` 取分类（curation 记录优先，否则 DB 有字段时用 DB，否则 legacy genre）；`unlock()`；
6. `ext := filepath.Ext(privatePath)`；`selectParser(opts, classification, policy, ext, bookID)` → `resolveParser(ctx, reg, ext, sel)`（插件鉴权/回退 builtin，返回 warning）；`revID := library.NewRevisionID(parserName)`；
7. `p := parser.ParseOptions{BookID, RevisionID, SourcePath: privatePath, OriginalName: filepath.Base(srcPath), SHA256, ParserHint: parserName, SectionMinRunes/MaxRunes, TitleOverride, AuthorOverride, GenreOverride, ProgressFn}`；
8. **锁外** `p.Parse(ctx, parseOpts)`；`maybeOCR(ctx, reg, policy, parseOpts, doc)`（见 8.7）；附加 parser warning；
9. 组装 canonical 元数据：`doc.Revision.RevisionID` 用解析器产出的（maybeOCR 可能更换 revID）；`SchemaVersion="1.0"`；Book.BookID/SHA256/ActiveRevID、CreatedAt(保留)/UpdatedAt=now；Revision.BookID/RevisionID/CreatedAt；
10. `AcquireLockWait(ctx, lib.Root, 0)`（阻塞等待）；持锁：
    - `LoadCurationBooks` → `s.Lib.Books`；`applyClassificationToBook(&doc.Book)`；
    - `guardExistingRevisionUpgrade(ctx, bookID, expectedGen, doc)`：若既有 active rev（未删除）且 generation 匹配：若 doc.Warnings 含 OCR 风险警告前缀 → 保留旧版返回 Skipped；否则 `simulateAssetMigration` 若 risky（needs_review/orphaned/unmapped section annotations>0）→ 保留旧版 Skipped + 追加 warning；否则 nil 继续；
    - `commitImport(ctx, doc, privatePath, expectedGen)`；
    - 若 `doc.Book.TagSource != human`：`applyAISuggestedTagsLocked(ctx, bookID, nil, library.SuggestBookProfile(doc))`（失败返回错误但书已提交）；
    - 返回 `AddResult{BookID, RevisionID, Title, Format, Sections, Blocks, Footnotes, CharCount, ReboundAnchors, NeedsReviewAnchors, OrphanedAnchors, Warnings}`。
- `beginImport`：recoverPendingTransactions；loadRevisions；若 `(r.SHA256 != "" && != task.SHA256) || (book != nil && book.SHA256 != task.SHA256)` → `SHA-256 collision for %s`；检查 `inFlight[id]` → `ErrBookImportBusy`；若 `!reparse && r.ActiveRev != ""`：若 DB 行缺失或 ActiveRev 不一致，读 doc-ir 确认 SHA 后返回 `AddResult{Skipped:true, RevisionID: r.ActiveRev, ...}`；否则直接按 DB 返回 Skipped；否则登记 inFlight 任务返回 `r.Generation`。
- `commitImport`：
  1. recoverPendingTransactions；loadRevisions；`prev.Generation != gen || (prev.SHA256 != "" && prev.SHA256 != sha)` → `ErrConcurrentBookMutation`；Lexical 必须存在；rev 必须 safeName 且 != prev.ActiveRev；
  2. `old := Meta.ListAnchorsByBook(id)`（SQLite 当前锚，非 JSONL）；`migrated, stats := anchor.MigrateAnchorsWithOptions(old, doc, {AmbiguityToNeedsReview:true})`；
  3. 读 `workspace.LoadBookAnnotations(root, id)`：对所有 `Scope==anchor` 且有 Anchor 的 annotation 用 `annotationAnchorKey`(ID 或 anchor:<AnchorID>) 作键，取出锚集合 `selected`，再 `MigrateAnchorsWithOptions(selected, doc, {AmbiguityToNeedsReview:true})` → `prevAnchors[key]` / `migratedAnchors[key]`；`changed = len>0`；
  4. `doc.Book.SourcePath = "sources/sha256/<sha[:2]>/<sha><ext>"`；`doc.Revision.DocIRPath = "build/doc-ir/<id>@<rev>.json"`；构造 intent（`Undo["anchors"]` = 迁移前锚 JSONL 原字节，若 migrated>0；AnnotationAnchors=prevAnchors 若 changed）；`NewCAS = Lstat(CASRelPath)` 不存在；
  5. 写 intent 到 `build/commits/<id>.json`；defer：若返回 err 且 intent.Stage=="staged" → `rollbackIntent`；
  6. `library.PublishCAS(lib, input, sha, ext)`（atomic 写 sources/sha256/...，校验 sha）；`publishDocument(DocIRPath, doc)`；
  7. `persistBookAnchors(id, migrated)`（全量重写 JSONL）；若 changed → `workspace.UpdateBookAnnotations` 更新 annotation 锚；
  8. ctx 检查；`state.Books[id] = BookStateRecord{SHA256: sha, ActiveRev: rev, Generation: gen+1}`；`writeJSONAtomic(revisions.json, state)` = **提交点**；
  9. intent.Stage="committed"；Undo=nil；AnnotationAnchors=nil；写 intent log；`syncImport(ctx, doc, log, reparse = intent.PrevRev != "")`；失败 → `fmt.Errorf("%w: %w", ErrCommittedIndexRecoveryNeeded, err)`。
- `syncImport(ctx, doc, log, reparse)`（提交后或恢复前滚）：
  - `Meta.UpsertDocument`；`loadAnchorRecords(id)` 非空 → `Meta.SaveAnchors`；`Lexical.DeleteBook` → `syncBleveDisambiguation` → `Lexical.IndexDocument(buildConceptMap)`；
  - 若 reparse：`Meta.DeleteBookCards(id)`、删 cards 文件、`reloadWikiLinks`；
  - 把 `build/map.json` rename 为 `map.json.stale`（忽略不存在）→ 触发下次 build 重建；
  - `updateCommitments(id, reparse)`（reparse 会 prune `build/reading/<id>`）；
  - 删除 commit intent log。
- `rollbackIntent(in, log)`：恢复 Undo（annotations/anchors 回原字节或删除）；按 AnnotationAnchors 恢复 annotation 锚；删除 doc-ir `.tmp` 与 doc-ir 文件；若 NewCAS 删除 CAS；删除 intent log。
- `recoverPendingTransactions(ctx)`：
  - 读 tombstones + `build/commits` JSON 列表；无 logs 时 `ensureRevisions`；`loadRevisions` 校验；
  - 无 tombs 且无 logs 直接返回；
  - 创建 scratch `.ardea.staging-recovery-*` 目录，`sqlite.Open`/`bleve.Open` 临时服务（`skipAllIndexes:true`）；遍历 state 中未删除且无 tombstone 的书 UpsertDocument 到临时 SQLite；
  - `tmp.applyPending(ctx, tombs, logs)`：
    - 每个 tombstone → `tmp.finishDeletion(ctx, tb)`（删除/归档/清理，见 8.4）；
    - 每条 intent 校验字段（BookID/日志名一致、NewRev safe、TargetGen=ExpectedGen+1、Stage 合法、NewRev!=PrevRev；NewCAS 时校验 SHA256 长度64/CAS 路径精确等于 `sources/sha256/<前2>/<sha><ext>`）；按 manifest state 分派：
      - `r.Generation==TargetGen && ActiveRev==NewRev && SHA==in.SHA256`：读 doc-ir 校验后 `tmp.syncImport(ctx, doc, log, in.PrevRev!="")`（前滚）；
      - `r.Generation==ExpectedGen && ActiveRev==PrevRev && in.Stage=="staged"`：`rollbackIntent(in, log)`（回滚）；
      - `r.Deleted && r.Generation >= TargetGen`：删除 log；
      - 其他：`commit intent conflicts with revisions.json: %s`；
  - 删除 `.ardea/generation.json`（强制重放）；若 `s.skipAllIndexes` 返回，否则执行 `s.reindexLocked`（完整重建 live 索引，并删除 `build/map.json`？否，verification）；
  - 对 `prepareIndexes` 的临时 service 来说 skipAllIndexes=true，不会 reindex；对 AddBook/RemoveBook/Reindex 调用的真实 service，会在锁内直接触发完整 reindex。
- `commitImport` 中 intent 的注释：manifest 决定前滚/回滚，即使进程死于更新 Stage 之前。

### 8.3.3 RemoveBook / finishDeletion
- `RemoveBook(ctx, bookID)`：校验 safeName；加库锁；`recoverPendingTransactions`；loadRevisions；检查 `inFlight`；`Meta.GetBook` 不存在但已知/运行中仍可继续；若 `rec.Deleted && !running` 直接返回空结果；组装 tombstone（TargetGen=rec.Generation+1，Title/SHA/源路径来自 DB 或 inFlight task 或 doc-ir）；`writeJSONAtomic(tombstonePath, tb)`（**先落删除意图**）→ `finishDeletion`。
- `finishDeletion(ctx, tb)`：
  1. 读 revisions；若 `tb.TargetGen != 0 && tb.TargetGen < rec.Generation` → `stale deletion intent`；若 rec.ActiveRev 非空且 tb.SourcePath 空 → 读 active doc-ir 补 SourcePath/SHA 并回写 tombstone；
  2. 若 inFlight 运行中：`task.Cancel()`、删除 inFlight 项；
  3. 若 `!rec.Deleted || tb.TargetGen > rec.Generation`：rec.SHA 补齐；Generation++；Deleted=true；ActiveRev=""；写 revisions.json（**删除提交点**）；
  4. `Meta.DeleteBook`；`Lexical.DeleteBook`；删除 `build/cards/<id>.jsonl` 与 `build/anchors/<id>.jsonl`；Glob 删除 `build/doc-ir/<id>@*.json`；
  5. CAS 清理：若 tb.SourcePath 非空且无其他未删除书的 SHA 与之相同（注意空 SHA 也视为共享）→ 若路径在 `sources/` 下：Chmod 0644 + Remove；
  6. `archiveSourceWiki("sources/<id>.md", id)`：非 human 页（可解析且无 human 编辑）rename 到 `wiki/.archive/sources/<id>.md` 并 `Meta.ReplaceWikiLinks(slug,nil,nil)`；human 编辑页解析失败/有 human → `WikiPagePreserved=true` 保留不动；子页 `^<id>_d[0-9]+\.md$` 遍历 `sources` 与 `.archive/sources` 目录调用同样逻辑（见 F-SVC-23）；
  7. `updateCommitments(bookID, true)`（prune `build/reading/<id>` + 写 generation）；`pruneMapAfterBookRemoval`；删除 tombstone 文件。
- `pruneMapAfterBookRemoval(ctx)`：读 `build/map.json`；若剩余书为 0：删除 map.json、`Meta.ReplaceConcepts(nil)`、刷新 Bleve concept aliases（若实现 `ReplaceConceptAliases`）；否则读剩余书 cards 重建 liveCards/allLiveCards：
  - 若 `tree.CardConcepts` 非空：删除不在 liveCards 的 key 并收集 liveConceptIDs；否则 legacy 回退按 Mentions/Surface 或 Summary+Claims 文本包含概念词判断 liveConceptIDs；
  - 过滤 Concepts、重建 ConceptTagCounts（按书分类 tags 与存活 card 的概念归属统计）、清理 DomainSplits、Topics 与 Subtopics 的 ConceptIDs、Edges（两端 live）；写回 map.json；`Meta.ReplaceConcepts`；刷新 Bleve aliases。

### 8.4 分类/Curation/统计（scope.go）
- `ResolveScope(ctx, scope)`：规范化 scope；空→nil,nil；非空→`Meta.ResolveBookIDsByScope`，nil 转空切片（distinguish 无约束 vs 0 命中）。
- `applyClassificationToBook(b)`：若 curation 无该书记录且 b.TagSource==human 且已有 Profile/Tags → 保留；否则 `library.ApplyBookClassification(b, lib.Classification(bookID, genre))`。
- `effectiveClassification(ctx, bookID, legacyGenre)`：curation 记录存在 → `lib.Classification`；否则查 DB 书行，若其有 TagSource/Profile/Tags/WorkID/IndexOnly 任一 → 用 DB 字段组成 BookClassification；否则 legacy genre 推导。
- `SetBookClassification` / `ResetBookParserHint` → `setBookClassification(bookID, *c or nil)`：加库锁；刷新 curation；`c==nil` 时取 effective 记录，若 ParserHint 空直接返回 nil，否则只清 ParserHint；非 nil 时直接写 Profile/Tags/TagSource=human/Suggested*；ParserHint/Title/Author/WorkID 仅非空才覆盖；IndexOnly 仅 true 才置；PrimaryLens 非空覆盖；SecondaryLenses/SectionLensOverrides 仅 len>0 覆盖；校验 DB 中书存在；`SaveCurationBooks`；重读 curation；`syncBookClassification`。
- `SetBookLens`：独立设置 PrimaryLens/SecondaryLenses/SectionLensOverrides（可清空）；同样保存+sync。
- `ApplyAISuggestedTags` / `applyAISuggestedTagsLocked`：合并 AI 建议（`MergeAISuggestedClassification` 保留 human TagSource/Tags）；若当前 TagSource==human 跳过 sync。
- `UpdateBookMetadata`：写 curation 的 Title/Author/WorkID/IndexOnly，TagSource 空则补 human；保存+sync。
- `syncBookClassification`：DB 更新字段（`Meta.UpdateBookClassification`），若有 doc-ir 则 `ApplyBookClassification(&doc.Book)` + `Lexical.DeleteBook` + `syncBleveDisambiguation` + `Lexical.IndexDocument`；DB 无 doc-ir 时只更新 DB。
- `SaveShelves` / `SaveConceptRelations`：加锁读 curation taxonomy，仅替换对应部分保存并重载 `s.Lib.SetTaxonomy`。
- `SetPinnedPages`：读 pins，NormalizeTags(slugs)，保存 `curation/pins.yaml`，更新 `s.Lib.Pins`。
- `ListBookStats`：`Meta.ListBookStats` + 遍历 DB 书，若有 cards 文件则统计 RevisionID==ActiveRevID 的卡数填充 `CardCount`（修正了 SQLite 层 F-SQL-1 未填充的问题，仅顶层 service 路径生效）。

### 8.5 查询前置与 QueryRef 提升（query_refs.go）
- `PreflightQuery(ctx, scope, question)`（零模型调用）：Lexical.Search{Query:question, Limit:24}；每命中 TotalHits++；scope 非空且命中书不在 scope → OutOfScopeCount++ 并跳过；否则按书 Tags 顶级域（`/` 前半段）计数 topTags；若 topTags 中计数≥2 的域 ≥2 → `CrossDomainWarning`（“检索同时命中 %d 个不同学科标签域…”）；返回 `PreflightResult{TotalHits, TagCounts, CrossDomainWarning, OutOfScopeCount}`。
- `VerifyQueryRef` → `storage.VerifyQueryRefSpan(ctx, Meta, BookID, RevisionID, BlockID, Exact, RawStart, RawEnd)`。
- `PromoteQueryRefsAndSaveNote(ctx, threadID, msgID, title, markdown, refs)`：
  - 校验 msgID `^[a-zA-Z0-9_-]+$`；加库锁；
  - Phase 1（只校验不写）：遍历 refs，仅处理 `QRefID` 非空且 markdown 含之者：取书、要求 `bk.ActiveRevID == ref.RevisionID`；缓存的 doc-ir；`anchor.MintAnchorAt(doc, ref.BlockID, ref.RawStart, ref.RawEnd)`；要求 `ref.Exact != "" && a.Exact == ref.Exact`；首次触及某书时 `loadAnchorRecords` 载入 `byBook`；收集 promotion；`replacedMD = strings.ReplaceAll(replacedMD, ref.QRefID, a.AnchorID)`；
  - `rel = "notes/thread-"+msgID+".md"`；`checkExistingThreadNoteLocked(rel, replacedMD)`：已存在且 body trim 相同 → 返回既有页面（幂等）；内容不同 → 拒绝覆盖人类编辑；
  - Phase 2：逐 book 去重追加锚（按 AnchorID 判存在）→ `persistBookAnchors`；全部 promotion 锚 `Meta.SaveAnchors`；构造 frontmatter{Title, Slug:"thread-"+msgID, PageType:"note", Locked:true, UpdatedAt}；`wiki.RenderHumanEditedPage(nil, fm, replacedMD)`；`writeWikiPage`；`indexAndLogThreadNote`。

### 8.6 Wiki 写入与 Curation 规则（wiki.go）
- `SaveWikiPage(ctx, slug, newBody)`：加锁；`wiki.ReadWikiPage`；`wiki.RenderHumanEditedPage(existing, existing.Frontmatter, newBody)`（保留 human section 与既有锚/引用）；`writeWikiPage`（原子写 + `wiki.SyncWikiPage` 同步 SQLite links/backlinks）。
- `ToggleWikiLock`：改 frontmatter.Locked，`MarshalPage`，`writeWikiPage`。
- `SaveThreadNoteToWiki`：同 Promote 的 note 部分，校验 msgID，rel `notes/thread-<msgID>.md`，幂等检查，RenderHumanEditedPage(nil) → writeWikiPage → indexAndLogThreadNote。
- `indexAndLogThreadNote(slug,title)`：读 `wiki/index.md`；若 frontmatter.Locked 则只记录 log 不改 index；否则若 index 未含 `[[slug]]`：空内容初始化标题 "# 知识地图（Knowledge Map）"；确保结尾换行；在 `## 问答沉淀` 标题下（或文件末尾新增该标题）插入 `- [[slug]] title` 行（定位下一个 `\n## ` 之前）；`writeBytesAtomic`；最后 `wiki.AppendLog(wikiDir, "note", "保存研究笔记 [[slug]]：title")`。
- `writeWikiPage(ctx, rel, rendered)`：`writeBytesAtomic(wiki/<rel>)` → `ParsePage` → `wiki.SyncWikiPage(ctx, Meta, page)` → 返回 page。
- Curation 规则写操作（均加库锁、直接读写 yaml 文件、更新 `s.Lib` 内存字段）：
  - `AddCurationAlias` → `curation/aliases.yaml` 追加 alias（幂等）；**不更新 open Bleve terms**（F-SVC-64）；
  - `AddCurationMerge` / `AddCurationDoNotMerge` → `curation/merges.yaml` 的 ForceMerge/DoNotMerge 追加二元组（幂等）；**不调用 syncBleveDisambiguation**（F-SVC-65）；
  - `RemoveCurationRule(kind, title)`：alias 按 canonical 删整个条目；merge 按 `strings.Join(g," → ")==title` 删第一条；do_not_merge 按 `" ≠ "` 连接匹配；disambiguate 按 `d.Term==title` 删第一条；保存并更新 `s.Lib` 对应字段；
  - `AddCurationMerge`/`AddCurationDoNotMerge` 重复判断用 `slices.Equal(existing, pair)`（不规范化顺序）。
- `CreateWikiPage(ctx,title,pageType,body)`：标题必填；pageType 默认 note；加锁；`uniqueManualWikiSlug`（`nonSlugASCII` 仅保留 a-z0-9 转 `-`，截 36 字符；base 空 → pageType；index/log 前缀 `page-`；冲突时重试 8 次加 4 字节随机 hex；全部占用报错）；`wikiDirForType`（先查 `lib.PageTypes` 自定义 Directory；否则 concept/topic/entities/source/claims/notes 映射）；body 空填模板；frontmatter Locked=true；`RenderHumanEditedPage(nil,fm,body)` → `writeWikiPage` → `AppendLog("create")`。
- `RenameWikiPage(ctx, slug, newTitle)`：改 Title/UpdatedAt，MarshalPage，writeWikiPage，AppendLog("rename")；slug/文件路径不变。
- `DeleteWikiPage(ctx, slug)`：禁止 index/log（按 slug 和 rel）；加锁；读取页面；`os.Remove`；`Meta.ReplaceWikiLinks(slug, nil, nil)`（只删该页作为源/目标的链接？见 F-SVC-62）；AppendLog("delete")。

### 8.7 OCR 升级（ocr_upgrade.go）
- `simulateAssetMigration(anchors, anns, candidate)`：`MigrateAnchorsWithOptions` 统计 Exact(即 ReboundTier1)/NeedsReview/Orphaned（anchors 与 annotation 锚分别累计）；统计 section annotation 在新文档中找不到 SectionID 且 HeadingPath 不匹配的 UnmappedSectionAnnotations；`risky()` = NeedsReview>0 || Orphaned>0 || Unmapped>0。
- `loadBookAssets`：Meta 打开 → `Meta.ListAnchorsByBook`；否则 JSONL；`workspace.LoadBookAnnotations`。
- `bookAssetSnapshotDigest`：把每个 anchor（"A"+id）与 annotation（"N"+id）JSON 序列化排序后 sha256，用于提交期 CAS 校验。
- `PreviewBookOCR(ctx, bookID, parserID, explicitUser)`：**不加库锁**（只读快照）；校验 bookID/parserID；loadRevisions 取 active；读 doc-ir 校验；resolve 源路径（相对库根或绝对路径）；`authorizedPlugin(ctx, parserID, parserSelection{ID, Purpose:"ocr_fallback", Scope:".pdf", Explicit: explicitUser})`；校验扩展；`revID := NewRevisionID(parserID)`；Parse（继承 Title/Author/Genre override，build 分节参数）；补齐 canonical 元数据（继承 base 的 CreatedAt/Language/Format/Profile/Tags/TagSource/Suggested*）；`parser.ShouldAdoptUpgrade(baseDoc, candidate)`；`MeasureQuality` 差值 AddedTextChars/Pages；`simulateAssetMigration` 统计；`RequiresConfirmation = !QualityOK || 任一风险>0`；返回预览（含 CandidateDoc 内存对象，`json:"-"`）。
- `CommitBookOCR(ctx, preview, acceptDegraded)`：加库锁；recoverPendingTransactions；校验 generation 与 BaseRevID 一致（`ErrConcurrentBookMutation`）；重载 anchors/anns 并比对 AssetSnapshotDigest（不符拒绝）；`!QualityOK && !acceptDegraded` → `ErrOCRQualityRejected`；复制 CandidateDoc，校验 BookID/SHA256（补齐/一致）；解析输入源路径；重载 curation 并 `applyClassificationToBook`；`UpdatedAt=now`；`commitImport(ctx, &doc, input, preview.ExpectedGen)`；返回 AddResult。
- `guardExistingRevisionUpgrade`：见 8.3.2 步骤 10；OCR 风险警告前缀 `Automatic OCR upgrade requires manual preview and confirmation` 用于识别自动 OCR 产生的降级候选。
- `maybeOCR(ctx, reg, p, o, d)`：仅当 ParserHint=="pdfium" 且 Quality.PageCount>0 且 QualityFlags 含 "low_text" 且 `p.OCRFallback != "off"` 且 ocrParser != pdfium 时触发：
  - OCRParser 空 → 警告配置提示；`OCRFallback != "auto"`（prompt 模式）→ 仅提示 `Retry with --parser X --reparse.`；
  - auto：`reg.Resolve(ext, id)` 必须存在且是 `*parser.FileBatchPlugin`；`authorizedPlugin(... Purpose:"ocr_fallback", Scope:".pdf", Explicit:false)`；失败/不支持 ext → 警告 "Automatic OCR not authorized/…"；
  - 设 `o.ParserHint=target.Name()`、新 `o.RevisionID=NewRevisionID`、`target.Parse(o)`；
  - `parser.ShouldAdoptUpgrade(d, candidate)` 不通过 → 警告拒绝；
  - 若库中已有 active rev：`loadBookAssets` + `simulateAssetMigration`，risky → 返回保留旧的警告（前缀 `Automatic OCR upgrade requires manual preview and confirmation`）；否则返回 candidate。
  - 成功后 AddBook 继续使用 candidate 的 RevisionID（`revID = doc.Revision.RevisionID`）。

## 8.8 插件管理（service/plugins.go）
- `parserSelection{ID, Purpose, Scope, Explicit}`；`selectParser(opts, classification, policy, ext, bookID)` 优先级：`opts.Parser`（Purpose=book_hint，Explicit=!FromAPI）→ `classification.ParserHint`（book_hint，Explicit=false）→ `policy.ByProfile[profile]`（by_profile）→ `policy.ByExt[ext/无点]`（by_extension）→ 默认 `{ID:"auto", Purpose:"by_extension", Scope:ext}`（忽略 "auto"）。
- `authorizeParser(cfg, id, sel)`：未注册/disabled/ConfigStatus invalid|incomplete 拒绝；非 Explicit 时要求 `library.HasValidAutoGrantScoped(cfg, lib.Root, id, Purpose, Scope)`；返回 entry。
- `parserConfig.manager()`：默认 path 用 `plugins.NewDefaultManager()`；自定义 path 用 `{ConfigPath: path, StoreDir: filepath.Join(dir,"plugins-store") (abs), LockPath: filepath.Join(dir,"plugins.lock")}`。
- `runtimePlugin(id, entry)`：创建 `parser.FileBatchPlugin`（DataDir `<store>/data/<id>`；managed 时 Command = `<store>/installs/<instance>/<entry>`）；默认 `BeforeExec` 返回 `parser %q requires service authorization` 拒绝使用（防止绕过授权直接执行）；`authorizedPlugin` 覆写 `BeginExec` 调用 `mgr.BeginExecution(ctx, id, authorizeCb)`：回调内再次 `authorizeParser(*settings.Registry, id, sel)` 并 `reflect.DeepEqual(current, entry)` 确保快照未变；成功后把 session 的 Command/DataDir/RuntimeSettingsJSON/SecretValues/HasSecrets 写入 run（FileBatchPlugin 执行时用），返回关闭回调 `session.Close()`。
- `resolveParser(ctx, reg, ext, sel)`：by_extension 时 Scope=规范化 ext；`reg.Resolve(ext, sel.ID)`；若解析到 `*parser.FileBatchPlugin` → `authorizedPlugin(plugin.Name(), sel)` 并校验仍支持该 ext；出错时：Explicit 或 ctx 已取消直接返回错误；否则回退 `parser.NewDefaultRegistry().Resolve(ext,"auto")` 内置解析器并返回 warning `"%v. Using built-in parser %s."`；无内置 → 错误。
- `ListPlugins()`：读 machine config；默认 OCRFallback="prompt"；对每个 parser 构造 `PluginStatus`（含 Embedded MachineParserEntry 字段 + OCRFallback/OCRTarget/ByProfile/ByExt）；`HasSettings` 时调 `GetPluginSettings` 校验 ConfigRev/Digest/ConfigTrustDigest 一致 → 覆盖 ConfigStatus/EffectiveProcessing，否则标 invalid；补默认 Source=manual、Processing=local；LibraryGranted 若任一 AutoGrant 通过 `HasValidAutoGrantScoped`；返回排序列表。
- `DoctorPlugins(ctx, id, runCheck)`：按 ListPlugins 过滤 id；配置 invalid/incomplete 直接 fail；`doctorExecutable`（managed：Lstat 必须常规文件且 Unix 可执行位；manual：exec.LookPath）；`runCheck` 时 `authorizedPlugin(Explicit:true)` 后 `runDoctorChecks`：
  - 扩展 fixture：.txt `parser.DoctorTXT`、.md/.markdown `DoctorMarkdown`、.docx `DoctorDOCX`、.epub `DoctorEPUB` 解析出非空文本即 pass；.pdf 按能力（ocrOnly 跳过 digital）：`DoctorPDF(false)` digital 提取文本+page1 定位；`DoctorPDF(true)` scan OCR 要求含 "SCAN TEST"（不匹配为 warning）；其他扩展 untested；声明的 capability 未被 fixture 覆盖 → untested；
  - `ApplicableRan`、`Ran`、`DigitalOK`、`ScanOK`、`OK`（无 fail check）、Errors 汇总；未指定 id 不存在报错。
- `updatePlugins(ctx, mutate)`：`library.UpdateMachinePlugins(ctx, mgr.ConfigPath, func(cfg){ BindPluginsStore(mgr.ConfigPath, mgr.StoreDir); mutate(cfg) })` → `reloadPlugins(ctx)`。
- `reloadPlugins(ctx)`：`AcquireLockWait(ctx, lib.Root, 0)` → `s.ReloadConfig()`（失败返回 `plugins.toml saved but reload failed: %w`）。
- `RegisterManualPlugin` / `RemovePlugin` / `InstallPluginPackage` / `UninstallPlugin` / `CleanupPluginTrash` / `InspectPluginPackage` → 调用 `plugins.Manager`；写操作后 `reloadPlugins`。
- `GetPluginSettings` / `SavePluginSettings`（保存后 reloadPlugins）。
- `GrantLibraryPluginAutoScoped(ctx, id, purpose, scope, expected[ExpectedDigest/ExpectedConfigRev/ExpectedTrustDigest])`：在 updatePlugins mutate 中校验 entry 存在、EffectiveDigest/ConfigRev/ConfigTrustDigest 与预期一致、ConfigStatus 非 incomplete/invalid、scope 非空 → `library.GrantAutoScoped`。
- `SetPluginEnabled` / `SetPluginAllowAuto` / `GrantLibraryPluginAuto` / `RevokeLibraryPluginAuto`（按 DirectoryIdentity+cfg 路径、PluginID、Purpose 从 AutoGrants 删除）。

## 8.9 输出与页面渲染（outputs_and_pages.go）
- `RenderBookPage(ctx, bookID, pageIndex, dpi)`：取书；要求 `SourcePath` 扩展名 `.pdf`（大小写不敏感）否则 `ErrInvalidBookPage: PDF required`；相对路径拼库根；`parser.RenderPDFPagePNG`；`parser.ErrPDFPageRange` 包装为 ErrInvalidBookPage；返回 png,w,h。
- `ExportOutputPPTX(ctx, doc workspace.OutputDoc, outPath)` → `ExportPPTX`：临时文件 `.ardea-*.pptx` 于目标目录 → zip 写 `writeDeck` → z.Close/f.Close 全成功才 `os.Rename` 覆盖（保持旧文件直到成功）。
- `writeDeck`：手写 OOXML（presentationml/drawingml/relationships/content types/theme/slideMasters/slideLayouts/notesMasters/notesSlides/slides）：
  - 引用编号：doc.Cites 与 slides.Cites 中 anchor id 按出现顺序编号 `[n]`，末页 “原典引文与来源汇总” 列出 `[n] anchorID`；
  - 页序：封面（Title + Bullets=[Summary]）→ doc.Slides → 来源汇总页；
  - 每页 shapes：标题 3200、要点按 `step=4500000/max(1,len(Bullets))` 定位、脚注引用编号；notes slide 写 `s.Notes`；文本经 `xml.EscapeText`；主题色与字体固定。

## 8.10 候选问题表（08）

| ID | 位置 | 严重度 | 摘要 |
| --- | --- | --- | --- |
| F-SVC-1 | service.go:Open | 低 | Open 全程持库锁并在锁内跑 prepareIndexes（可能全量 reindex），阻塞其他进程 |
| F-SVC-2 | service.go:Search Genres | 低 | Genres 过滤每次 ListBooks 全表扫描；与 scope 合并逻辑重复 |
| F-SVC-3 | service.go:Search lexQuery | 中 | taxonomy narrower 术语直接字符串拼进 query，无权重/字段隔离，额外词可能主导 BM25 |
| F-SVC-4 | service.go:expandSearchTerms | 低 | expand 只看原始 query、失败静默 nil、无预算前置检查；请求显式 Model=FastModel |
| F-SVC-6 | service.go:ResolveNeedsReviewAnchor/applyReviewCandidate | 低 | 拒绝候选直接置 Orphaned（无 rejected 区分）；候选 prefix/suffix 均空时取首次出现，可能非原候选位置 |
| F-SVC-7 | service.go:persistBookAnchors/writeBytesAtomic | 低 | 无目录 fsync，persistBookAnchors 无文件 Sync；掉电可能丢最近写入 |
| F-SVC-8 | service.go:reloadAnchors | 中 | reindex 时 active→orphaned 只写 SQLite，不回写 anchors JSONL 真源，真源与索引漂移 |
| F-SVC-10 | service.go:ReindexWithOptions | 低 | skipAllIndexes service 上调用后 Meta/Lexical 保持 nil |
| F-SVC-11 | service.go:reindexLocked | 中 | swap 失败且 rollback reopen 也失败时 service 留下 nil stores，无恢复提示 |
| F-SVC-12 | service.go:syncBleveDisambiguation/loadSectionConcepts | 中 | 每次调用读整个 map.json 并解析 build/cards 全部 jsonl，O(all cards)；syncImport/分类变更均触发 |
| F-SVC-14 | service.go:ReloadConfig/ReloadLibraryConfig | 中 | 并发下无锁改写 Parsers/Provider/Budget；ReloadLibraryConfig 忽略 customProvider 覆盖自定义 Provider |
| F-SVC-15 | commit.go:publishDocument/applyPending | 低 | 崩溃遗留 doc-ir `<path>.tmp` 在 committed 前滚路径不被清理，长期堆积 |
| F-SVC-16 | commit.go:commitImport | 低 | annotation 锚迁移按切片下标对齐 key 数组（依赖 Migrate 保序保长）；有 annotation 锚时 changed 恒真，每 commit 重写 annotations |
| F-SVC-20 | service.go:AddBook | 低 | commitImport 成功后 applyAISuggestedTagsLocked 失败返回 error 但书已提交，调用方误判失败 |
| F-SVC-21 | commit.go:recoverPendingTransactions | 中 | 真实 service 上恢复会触发完整 reindexLocked（Reload+重建索引），且重置 Provider/Budget 状态 |
| F-SVC-22 | service.go:finishDeletion CAS 共享判断 | 低 | 其他 active 书 SHA256=="" 视为共享，阻止 CAS 清理（泄漏）；删除书的 SHA 不参与 |
| F-SVC-23 | service.go:finishDeletion wiki 归档循环 | 低 | 遍历 `.archive/sources` 时用非归档 rel 拼回 sources 原路径，第二个循环实际无效（只重复清链接） |
| F-SVC-24 | service.go:finishDeletion | 中 | 删除书只归档 source/子页 wiki，不处理关联 concepts/topics/entity 页与 workspace annotations（保留但可能悬空引用） |
| F-SVC-25 | service.go:finishDeletion | 低 | 不清理 workspace/annotations/<id>.json（保留数据但无归属） |
| F-SVC-27 | scope.go:setBookClassification | 中 | 字段清空语义不一致：WorkID/ParserHint/IndexOnly/SecondaryLenses 只能设不能（经此 API）清；IndexOnly 不能置回 false |
| F-SVC-31 | scope.go:save/load shelves | 低 | SaveShelves/SaveConceptRelations 读改写整文件，忽略并发外部编辑（库锁内无二次校验） |
| F-SVC-33 | scope.go:ListBookStats | 观察 | 顶层 service 已补 CardCount（SQLite 层 F-SQL-1 在 service 层被修正） |
| F-SVC-34 | query_refs.go:PreflightQuery | 低 | 仅取前 24 条命中统计 OutOfScopeCount/标签域，覆盖有限；未做词法扩展 |
| F-SVC-35 | query_refs.go:PromoteQueryRefsAndSaveNote | 中 | 锚持久化与 wiki 写入非原子：写 note 失败时新锚已落 SQLite/JSONL；JSONL 全量重写从 loadAnchorRecords 快照，若期间并发（库锁内无并发）风险低 |
| F-SVC-36 | query_refs.go:ReplaceAll qrefID | 低 | 直接子串替换 qrefID，若 ID 互为前缀可能误替换/顺序依赖 |
| F-SVC-37 | outputs_and_pages.go:ExportPPTX | 低 | 仅依赖目标目录可写；无 outPath 校验/扩展名要求；无 zip 大小上限 |
| F-SVC-40 | ocr_upgrade.go:PreviewBookOCR | 低 | 只读预览不加库锁，与并发 commit 竞态由 Commit 的 generation/digest 重校验兜底（但预览结果可能过期） |
| F-SVC-44 | ocr_upgrade.go:guardExistingRevisionUpgrade | 中 | 非预览 reparse 只对 OCR 风险警告或锚迁移风险拦截，不校验 ShouldAdoptUpgrade 质量门槛；低质同源重解析可能静默替换 active |
| F-SVC-45 | ocr_upgrade.go:maybeOCR | 低 | auto OCR 失败/未授权/被质量拒绝均降级为 warning 保留 pdfium 文本，用户可能忽略低文本覆盖 |
| F-SVC-47 | service/plugins.go:selectParser | 低 | API 导入 opts.Parser 视为非 Explicit（FromAPI→Explicit=false），需要 auto grant 才能用插件；行为与 CLI 不同 |
| F-SVC-50 | service/plugins.go:resolveParser | 低 | 非显式选择插件未授权/禁用/缺失时静默回退 builtin 仅返回 warning（可能掩盖配置问题） |
| F-SVC-56 | service/plugins.go:updatePlugins/reloadPlugins | 中 | 机器配置已保存但 reload 失败时返回错误，Service 内存 Parsers 仍是旧快照，后续操作可能用旧解析器 |
| F-SVC-57 | service/plugins.go:GrantLibraryPluginAuto | 低 | 非 scoped 授权无 ExpectedDigest 校验，存在 UI 展示后配置被换的 TOCTOU（scoped 版已防护） |
| F-SVC-59 | service/wiki.go:writeWikiPage | 中 | 先写 md 文件再 sync SQLite，两者非原子；sync 失败返回错误但文件已落盘（下次 reindex 修复） |
| F-SVC-60 | service/wiki.go:indexAndLogThreadNote | 低 | `## 问答沉淀` 定位依赖前缀换行，文件若恰好以该标题开头会识别失败改为文末追加 |
| F-SVC-61 | service/wiki.go:uniqueManualWikiSlug | 低 | 非 ASCII 标题（中文）slug 退化为 pageType 或 pageType-随机hex，可读性差 |
| F-SVC-62 | service/wiki.go:DeleteWikiPage | 中 | 只 ReplaceWikiLinks(existing.Slug,nil,nil) 清理该页关联；其他页指向该 slug 的链接是否清理由 Sync 语义决定（若保留会悬空） |
| F-SVC-64 | service/wiki.go:AddCurationAlias/RemoveCurationRule | 中 | 修改 aliases 后未把新 alias 注入 open Bleve（AddTerms）也不触发重索引，新别名在重启前不可检索 |
| F-SVC-65 | service/wiki.go:AddCurationMerge/DoNotMerge/RemoveCurationRule | 中 | 修改 merges 后未调用 syncBleveDisambiguation，disambiguate 规则在 open 索引上不生效直到重启/重建 |
| F-SVC-66 | service/wiki.go:SaveShelves/SaveConceptRelations | 观察 | 只替换对应部分保存；Search 实时读 s.Lib taxonomy，立即生效（但 Bleve 索引侧概念扩展需另行 reindex） |
