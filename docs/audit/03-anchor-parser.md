# 03 · 解析与锚点血缘（anchor / parser）

> 回答：书文件 → Doc-IR（`CanonicalDocument`）怎么变；锚点怎么从原文铸出、跨版本怎么迁移、Wiki 里的引用怎么回填成脚注。
> 相关契约：`docs/architecture/contracts.md` §1、§2、§3、§8。

## 3.1 解析总入口（`internal/parser/parser.go`）
- `Parser` 接口 (`parser.go:30-34`)：`Name()`, `Supports(ext)`, `Parse(ctx, ParseOptions) (*model.CanonicalDocument, error)`。
- `ParseOptions` (`parser.go:14-27`)：`BookID, RevisionID, SourcePath, OriginalName, SHA256, ParserHint(auto|markdown|txt|epub|pdfium|<plugin>), SectionMinRunes, SectionMaxRunes, TitleOverride, AuthorOverride, GenreOverride, ProgressFn`。
- `Registry.Resolve(ext, hint)` (`parser.go:67-102`)：
  - 显式 hint（非 auto）→ 必须已注册且 `Supports(ext)`。
  - auto：按注册序，内置 `markdown/txt/epub/pdfium` 先命中即返回；插件只有 `FileBatchPlugin.AllowAuto=true` 才参与；多个自动插件支持同扩展名报错要求 `--parser`。
  - **扩展名歧义点**：`.md` 同时被 `markdown` 与 `txt`（`TXTParser.Supports` 含 `.md/.markdown`）支持，注册序 markdown 在前所以 auto 走 markdown；显式 `--parser txt` 也可解析 md。
- `NewDefaultRegistry` (`sectionizer.go:14-21`) 注册顺序：markdown, txt, epub, pdfium。

## 3.2 解析器实现与产物

### 3.2.1 通用装配（`internal/parser/sectionizer.go`）
- `document(o, name)` (`23-41`)：构造 `CanonicalDocument`（`SchemaVersion:"1"`，Book.Format=源扩展名小写，BookID/RevisionID/SHA256 来自 opts，Revision.ParserName=name；标题默认 `OriginalName` 去扩展名，若 `TitleOverride` 非空优先）。
- `addBlock(d, kind, raw, level, page)` (`54-67`)：
  - 正文块进 `d.Blocks` 前缀 `blk`，脚注块进 `d.Footnotes` 前缀 `fn`；ID = `<revID|bookID>_<blk|fn>%06d`（`idScope` `43-52`，优先 revID）；`Seq = len(list)+1`；同时计算 `NormText, NormToRaw = anchor.Normalize(raw)`。
  - **注意**：`addBlock` 返回 `&(*list)[seq-1]`，调用方后续若 append 同列表可能导致切片扩容、已取指针悬空（现有调用方都立即使用返回值，未持有跨 addBlock 的指针；新增代码需注意）。
- `finish(d, o)` (`69-86`)：`Sectionize` → 建立脚注映射并把每个脚注 `RefByBlockID/SectionID` 绑定到**第一个引用它的正文块**（若已有 RefByBlockID 则跳过）→ `buildCoverageAndNav(d)`。

### 3.2.2 `Sectionize(d, minRunes, maxRunes)` (`sectionizer.go:90-165`)
- 默认 `maxRunes=6000`；`minRunes<=0` 或 `>maxRunes` 时取 `maxRunes/2`。
- 逻辑：
  1. 保留旧 `Sections` 按 `SectionID` 的 Title/HeadingPath（供重分段时沿用）。
  2. 遍历 `d.Blocks`，以 heading 更新 `levels/path`（弹出 `>=level` 的祖先）；以 `first.SectionID`（插件 `SectionHint` 预先打的 `hintN` 标记）与遇到新 heading 作为分组边界。
  3. 每组按总字符数算 `parts = ceil(total/maxRunes)`、`target = max(minRunes, total/parts)`；逐块装箱：`len(BlockIDs)>0 && (RuneCount+size > maxRunes || balanced)` 时封段（`balanced` 条件 `parts>1 && RuneCount>=minRunes && (RuneCount>=target || 剩余不足 minRunes)`）。首块超标时整块保留（不可拆分）。
  4. 生成 `SectionID=<revID|bookID>_s%04d`，`Seq` 从 1 递增，累计 `PageStart/PageEnd`，`Zone/Contributor/ContributorRole = ClassifySectionZone(HeadingPath, Title, Contributors)`。
  5. 回填每个 `Block.SectionID`；`d.Revision.CharCount += total`（每组一次）。
- `ClassifySectionZone` (`167-267`)：
  - `isExplicitBodyChapterHeading`（`第N章/篇/卷/部`、`Chapter N` 等正则 `reExplicitBodyChapter` `270`）直接判 `body`。
  - `classifySingleHeading`：参考文献/索引/译序/编者序/自序/前言/目录/版权/致谢→`front_paratext|bibliography|index|back_matter`（带 contributor role 推断：translator/editor/preface_author）；`后记/附录/术语表`→`back_matter`；其余→`body`。
  - 子标题若为 `body/unknown` 则向上继承最近的 `front_paratext/back_matter/bibliography/index` 祖先。

### 3.2.3 内建解析器
- **TXT** (`txt.go:21-54`)：去 BOM，按行；空行 flush 段落；章节行（`chapter` 正则 `19`：`第…章` / `chapter X`）flush 并作为 level=1 heading；段落超 4000 rune 按句读标点切块（`splitLongTXTBlock` `56-81`）。
- **Markdown** (`markdown.go:26-96`)：goldmark + Footnote 扩展（不启用 HTML 渲染器以保留未引用脚注定义）。
  - 先遍历全树，把每个 `*ext.Footnote` 定义块经 `markdownText` 转文本后 `addBlock(BlockFootnote)`，按 `f.Index` 存 `FootnoteRef`。
  - 再 AST walk：Heading→heading(level)、Blockquote→quote、FencedCode/IndentedCode→paragraph（raw code，跳过子节点）、Paragraph/TextBlock→paragraph；`FootnoteList` 跳过；文本拼接见 `markdownText` (`98-121`)（Text 段 + 软/硬换行 + FootnoteLink 收集引用）。
- **EPUB** (`epub.go:155-395`)：
  - zip 安全限额：最多 4096 entry、单 entry 64MiB、总解压 256MiB、压缩比上限 100（`148-176`）；所有读取走 `LimitedReader`+累计 `readTotal`。
  - 读 `META-INF/container.xml`→OPF→`epubPackage`（title/creators/contributors/language/manifest/spine）。
  - 遍历 manifest：识别 nav（`properties` 含 `nav` 或 ncx），解析 HTML 并收集 TOC 映射 `heads[file#frag]=outline{title, level}`（`epubTOC` `117-146`；非 toc 的 nav 判空 href）；记录所有 `noteLink` 目标 `targets[file#frag]`。非 HTML 资源跳过并可在 spine 阶段警告。
  - 脚注提取：对每个已载入文档遍历节点，满足 `epubNote(n)` 或 `targets[key] && n.Data!="a" && isShortEPUBNoteContainer(n)`（≤3 个 p/div 且 ≤1500 rune）则整块作为 `BlockFootnote`，记 `notes[file#id]=BlockID`，`skip[n]=true`；
    - **注意**：`skip` 是全局 `map[*html.Node]bool`，跨文件共享节点指针安全；被标为 footnote 的节点在正文遍历时整体跳过。
  - spine 顺序遍历每个文件：先按 `heads[file]` 加 heading；DFS 节点：
    - `h1..h6`→heading；`blockquote`→quote；`p/li/pre`→paragraph；`div/td/th` 且子节点全 inline/text → 合并为一个 paragraph；其它元素递归子节点。
    - 标题去重：若与上一 block 是同 kind 同 raw 则跳过（`375-380`）。
    - 文本提取 `epubBodyText` (`96-116`)：跳过 `skip`、`noteLink`、`epubNote`；br 或遇到 p→换行。
    - 收集正文里指向 `notes` 的链接作为 `FootnoteRefs`（`Label`=链接文本）。
  - 元数据：TitleOverride 优先；作者：`creators` role=author 用`, `拼接；`contributors` 合并；`normalizeEPUBRole` (`431-450`) 映射 MARC relator（aut/trl/edt/aui/aft 等）。
- **PDF（go-pdfium WASM）** (`pdfium.go:31-99`)：
  - `webassembly.Init` 池 `MaxIdle=1,MaxTotal=1`，30s 取实例；`GetPageCount`；`GetBookmarks`（失败仅 warning）展平为 `heads[pageIndex]=[]outline`；逐页 `GetPageText` 得到非空行列表；进度回调按页。
  - `pdfBlocks` (`130-245`)：
    - 页眉/页脚检测：按奇偶页（页数<4 共用 side[0]）统计首/末行（数字归一为 `#`）出现次数，阈值 `max(2,(count+1)/2)`，同时剔除纯页码末行（`last == pageNum`）。
    - 逐页：先加书签 heading；再处理行：TOC 行（`...数字` 后缀 `isPDFTOCLine`）不判标题；`chapter` 正则→level1、`第N节`→level2 heading；项目符号/编号行 flush 段落；页首行若上块为未终止段落则续接（`continued` 机制，跨页合并同一个 Block 并保留每页 Locations；末尾连字符删除并调整上一 location 的 end）。
    - 段落终止：行尾终止标点，且（段落 ≥800 rune 或该行长度 < 0.78×本页行中位长度）时 flush。
    - `add` 给每块一个 `BlockLocation{PageIndex: 物理页 1-based, TextRange:[0,len(raw)]}`；`PageLabel="p. N"`；跨页合并后 `mergePageLabelRange` (`253-271`) 变 `p. a-b`。
    - 结束时 `EvaluateDocumentQuality`；`low_text` 时追加 `"Little text extracted; possibly scanned PDF."` warning 并同步到 Quality.Warnings。
  - `RenderPDFPagePNG` (`pdf_render.go:19-82`)：1-based 页渲染 PNG；dpi 上限 300；页面像素 `w*h <= 40,000,000` 限制；`ErrPDFPageRange` 区分越界。
- **外部解析插件宿主** (`plugin_host.go`)：
  - `FileBatchPlugin` 实现 `Parser`；`Parse` 流程：校验 id/启用状态 → `BeginExec` 或 `BeforeExec`（用于注入凭据/加锁，必要时复制结构体避免并发伪造）→ 创建 `os.MkdirTemp("ardea-parser-*")` → `library.PreparePrivateSource` 产出私有源 → 写 `request.json`（protocol_version=1, source_path 相对名, output_path=result.json, format）→ 子进程 `<Command> <Args> --request <path>`，`Dir=临时目录`，环境变量白名单 `pluginEnv`（PATH/HOME/TMP/TEMP/USERPROFILE/LANG/SYSTEMROOT/WINDIR/LC_* + EnvPass；剥离外部 `ARDEA_PLUGIN_DATA_DIR/SETTINGS_FILE`，失败返回 nil 直接报错，不继承父环境）；`RuntimeSettingsJSON` 写入 `settings.json`（0600）并设 `ARDEA_PLUGIN_SETTINGS_FILE`；`SecureJobDir(dir)` 收紧权限。
  - 超时默认 300s（`TimeoutSec`），`context.WithTimeout(parent)`；`runPlugin` 通过 `startTree` 创建进程树（unix Setpgid / windows Job Object + CREATE_SUSPENDED 分配 job 后恢复线程），超时 terminate→300ms→kill；日志仅保留最后 16 行 `readLogs`，带 `ARDEA_PROGRESS {percent,message}` 进度协议（限流 100ms）；含 secret 时清空日志并隐去进度消息，仅报 "Parsing document"。
  - `readResult`：Lstat 必须是普通文件 ≤256MiB、`os.SameFile` 再次确认（防替换），UTF-8 校验，`json.Unmarshal` 为 `ExtractedDocument`；有 secret 时 `redactExtracted` 在**反序列化后的字符串上**替换（含转义还原后），再 `AssembleCanonicalDocument`。
  - `AssembleCanonicalDocument` (`extracted.go:354-460`)：校验 `ProtocolVersion==1`、blocks 非空、ParserName 与 hint 一致、`ValidateParserID`、BookID/SHA256 派生（`b_`+sha 前 12）、RevID 生成；`validText` 校验 UTF-8/页码 ≤1e6/TextRange 为合法 UTF-8 边界（`332-352`）、bbox 归一化 [0,1]；footnotes key 唯一且文本合法；blocks kind 限 4 种 + heading level 归一 ≥1；`SectionHint` 生成 boundary（`hintN`）并挂旧 Section 标题；footnote refs 必须存在；`finish` 后再逐脚注检查未匹配 warning；`validateDocument`（`462-512`）全量不变量校验；`EvaluateDocumentQuality`。

### 3.2.4 质量评估与 OCR 升级门槛（`quality.go`）
- `MeasureQuality` (`30-98`)：只统计 body 文本字符；逐行按 16-rune 滑窗跨全书去重统计 `DuplicateRatio`；控制字符/替换符占比 `GarbledRatio`；每页字符计数（有 TextRange 按切片计，无则整块均摊到首现位置所在页，来源 `Locations`）；`TextPages` = 1..min(PageCount,1e6) 中 `pageText>0` 页数；`LowTextPages` = diag 稀疏页或 `pageText<40`；`FootnoteCoverage=linked/total`。
- `EvaluateDocumentQuality` (`100-135`)：flags `low_text`（0 字符 或 低文本页≥20%）、`high_duplication`（≥0.35）、`high_garbled`（≥0.05）；Score=`(1-dup-garbled)×(1-lowRatio)`，0 字符为 0；Grade `ok|review`。
- `ShouldAdoptUpgrade(base, candidate)` (`137-174`)：候选校验+无高重复/高乱码；dup 增幅 >0.05 或 garbled 增幅 >0.005 拒绝；脚注覆盖率下降拒绝；逐页检查 base 有内容的页：candidate 该页必须仍有 ≥40 字符、≥90% 文本量、且 `preservesPage`（保留 8-rune 采样、按阅读顺序 LIS 校验）；有效文本量 `chars×(1-dup-garbled)` 不升或（页面未新增改善 且升幅 ≤5%）拒绝。

### 3.2.5 覆盖度与书后资产（`coverage_nav.go`）
- `buildCoverageAndNav` (`45-105`)：
  - 对每个 block（含脚注）产出 `BlockCoverageEntry`：默认 `content`；缺失 section/id/text → `parse_anomaly`；zone=bibliography/index → 对应 disposition；heading/zone=navigation/目录标题 → `navigation`；front_paratext/back_matter → `paratext`。
  - 建立 `pageLabel→BlockID` 映射：同页码出现第二次、或 block 属 index/parse_anomaly 时置空（禁止歧义索引解析）。
  - 对 zone=bibliography 的正文块生成 `BibliographyEntry{BlockID,RawText,ParsedYear(唯一 4 位年),Note}`；对 index 块按行 `parseIndexEntry` (`18-43`) 生成 `IndexEntry`（`Term/Subterm/PageLabels/SeeAlso/TargetBlockIDs/Resolution resolved|unresolved`；任一页码无法唯一解析则整条 unresolved 清空 targets）。
  - `NavAssets.GeneratedAt=now`。**生成顺序敏感**：`Coverage[i]` 依赖 `d.Sections` 已建好且索引 i 与 `d.Blocks` 对齐。

## 3.3 锚点系统（`internal/anchor`）

### 3.3.1 文本规范化（`norm.go:15-55`）
- `Normalize(raw) (string, []model.Span)`：
  - 逐 rune 遍历：丢弃上标 `¹²³⁴⁵⁶⁷⁸⁹⁰`；按 `norm.NFKC.NextBoundaryInString` 取组合序列，NFKC 后逐字符输出，**丢弃所有空白**；每个输出 rune 记录 Span{NormStart,NormEnd,RawStart,RawEnd}（字节偏移）。
  - 再在规范化文本上匹配 `\[\^?[0-9]+\]`（marker `13`），将这些字符从输出中删除并同步压缩剩余 Span 位置。
  - 结果：NormText 无空白、无上标、无数字角标；Span 表是 Norm 字节位置↔Raw 字节位置的双向血缘。
- 这是全系统引文回投（Anchor.Exact/Prefix/Suffix/NormOffsetHint）的唯一文本真相；`block.NormText/NormToRaw` 由它在解析期生成。

### 3.3.2 锚点铸造与校验（`anchor.go`）
- `MintAnchorChecked(doc, sectionID, evidenceQuote)` (`84-140`)：
  - Normalize(quote) 得 q；按 `doc.Sections` 找到 section（必须存在）。
  - **section 文本 = 该节正文块 NormText 顺序拼接 + 该节脚注 NormText 顺序拼接**（同上累计 offset）。
  - 遍历 body 块再 footnotes 块：`projectQuoteAndCount(b, q)` (`269-313`) 在 b.NormText 里找所有非重叠出现，通过 Span 表反投回 RawText 起点/终点，要求 `Normalize(raw)==q`（NFKC 兼容展开无法逐字回投时跳过该出现）；返回首个匹配位置与全节非重叠出现次数。
  - 首个匹配生成确定性 `AnchorID = "a_" + hex(sha256("bookID|revID|sectionID|normOffset|exact")[:16])`；同时设 `SectionID, BlockID, SectionPath, Attribution{zone/contributor/role/blockKind/refByBlockID}, PageLabel, Exact=rawText, Prefix/Suffix=前后各 40 rune(基于规范化节文本), NormOffsetHint=节内规范字节偏移, Status=active, CreatedAt=now`。
  - 返回 `(anchor, matchCount, error)`；`matchCount>1` 调用方可用于歧义判定。
- `MintAnchor` (`76-79`) 丢弃 matchCount。
- `MintAnchorAt(doc, blockID, rawStart, rawEnd)` (`144-252`)：用户/引用指定原文区间铸锚：校验 Range/UTF-8 边界；Normalize(exact) 非空；要求所选区间与 block 的 NormToRaw 完全对齐（`localNorm[startNorm:endNorm]==q`）；按节拼接文本定位 `at`；生成同一哈希规则（注意与 MintAnchor 的 `exact` 同为原始字节区间文本）。用于需要选择**非首次出现**或精确选区。
- `VerifyAnchor(doc, a)` (`315-324`)：必须 active 且重新 `MintAnchor(doc, a.SectionID, a.Exact)` 得到完全相同 BookID/RevID/BlockID/Exact/Prefix/Suffix/PageLabel/NormOffsetHint/SectionPath（严格快照比对）。
- `VerifyQuoteInBlock(doc, a)` (`329-357`)：宽松校验（不强求 Prefix/Suffix/Offset 等），要求 active、BookID/RevID 匹配（若二者非空）、Exact 仍在指定 BlockID（若空则限定 SectionID）里逐字反投成功；用于读时验证。
- `AttributionSnapshot` (`69-74`)：{Zone,Contributor,ContributorRole,BlockKind,RefByBlockID}，用于归属漂移检测。

### 3.3.3 跨版本锚点迁移（`migrate.go`）
- 入口 `MigrateAnchors(oldAnchors,newDoc)` / `MigrateAnchorsWithOptions(..., MigrateOptions{AmbiguityToNeedsReview})` (`37-110`)。
- `newMigrateContext(newDoc)` (`127-173`)：把 `Blocks` + `Footnotes` 顺序装入 `migrateBlock{norm,runes,spans}`（缺 NormText 时 Normalize，缺 Span 但 NormText 一致时补 Normalize spans）；按 SectionID 建 `sectionText` 与每块在节文本内的 `blockNormOffset`。
- 三级级联 `find(old)` (`203-226`)：
  1. **Tier1 精确（规范化后）** `findTier1` (`228-258`)：全文所有块 `strings.Index` 找 q 的所有出现（每 rune 步进避免重叠漏）；`newCandidate` 通过 `rawForRange` (`511-539`) 用 Span 表取 raw 并验证 `Normalize(raw)==window`；同 contextScore 多命中时置 `ambiguous=true`。
  2. **Tier2 模糊** `findTier2` (`260-365`)：种子 = 原 prefix 尾 12 rune / suffix 头 12 rune / q 头·中·尾各 min(8,len) rune，在块上 `findAllRune` 定位候选 ±2 rune 起点/终点（跨块邻接也作为 seed）；短块（`len<=2*base+120`）且与 q 的 trigram Jaccard ≥0.70 时按步长 `base/8` 粗扫；候选长度集合 `fuzzyLengths`（base±delta，小段全枚举、大段 5 档）；Levenshtein 相似度 ≥0.85；选最优按 score→contextScore→offsetDist→blockIdx→start（`betterCandidate` `454-477`）。
  3. **Tier3 trigram Jaccard** `findTier3` (`367-428`)：块级 qSet 交集/|qSet| ≥0.70 预筛；短块整体评、长块按步长 `base/4` 滑动窗口 + 尾窗，再在最优附近 `±step` 精修单 rune。
- 结果处理 (`50-108`)：
  - **Tier1 且 raw 与原 Exact 完全相同且非 ambiguous**：更新 RevID/SectionID/BlockID/SectionPath/PageLabel/NormOffsetHint/Exact/Prefix/Suffix，Status=active，清空 Candidate/MigrationNote；若旧 Attribution 与新归属不同则置 `AttributionDrift=true` 并写中文 note（不自动清评测标记）。
  - **Tier1 归一化漂移（raw 不同）或 ambiguous、Tier2/3**：Status=needs_review，保留原 Exact，写入 Candidate*（blockID/exact/prefix/suffix），MigrationNote；**永不静默 active**。
  - 无候选：Status=orphaned，保留原 quote。
  - `MigrationStats{Total,ReboundTier1,ReboundTier2,ReboundTier3,NeedsReview,Orphaned}`（Tier2/3 是 NeedsReview 子集）。
- 注意：tier2 不设置 ambiguous 标志（只有 tier1 有歧义标记）。

### 3.3.4 Wiki 引文回填/净化（`backfill.go`）
- 正则 (`13-22`)：`definition`（`[^a_x]: ...` 定义块含缩进续行）、`numberedDefinition`、`numberedRef`、`citation`（`{{quote:a_x}}` 或 `[^a_x]`）、`malformedCite`、`bareAnchorID`、`backtickFootnote`、`emptyParens`。
- `BackfillMarkdown(md, lookup)` → 保持 `[^a_x]` 形式；`BackfillNumberedMarkdown` → 转成顺序 `[^1]..[^N]` 并返回 `{"1":"a_..."}` 映射（`ExpandNumberedCitations` `52-72` 是逆操作：用 frontmatter anchors 映射把 `[^n]` 还原回 `[^a_x]` 并删掉机器生成的编号定义，人写编号脚注不动）。
- `backfill` (`85-183`)：
  - 删除所有 `[^a_x]:` 机器定义；收集已存在的人写编号定义 `reservedNums` 防冲突。
  - `sanitizeLeakedAnchors` (`193-229`)：反引号包裹脚注解包；`malformedCite` 若 lookup 有效→修正为 `[^a_x]`，否则丢弃；`cleanBare`（仅 numbered 模式）时把裸 `a_<hex>` 若可查→转 `[^a_x]`，否则删除；删空括号 `（\s*）`。
  - 遍历 citation：同一 quote 紧邻重复的 `[^a_x] [^a_x]` 去重（`115-119`）；inline `{{quote:...}}` 若前后是成对引号则去掉多余引号层（`122-136`）；首次出现的 anchor 调 `lookup(id)` 取 `(Anchor, Book)`，失败/未知报错；生成定义 `[^label]: 《书名》(page): "Exact"`（多行缩进 4 空格）；inline 引用直接插入 Exact（有单层外引号原样，否则包 `“...”、内层引号转单引号`）；先收集 `defs` 最后追加正文末尾。
- `NormalizeCitationTags` (`188-191`)：解包反引号脚注并将 `[^a_x:extra]` 归正 `[^a_x]`，供下游授权/隔离检查使用。

## 3.4 问题候选（详见 09-findings.md）
- F-ANCHOR-1 `addBlock` 返回切片元素指针，后续 append 可能使旧指针失效（当前调用方安全，属易踩坑）。
- F-ANCHOR-2 `MintAnchorAt` 与 `MintAnchorChecked` 在 `Block.NormText==""` 时的节文本拼接规则不一致（前者 `blockNormText` 会实时 Normalize，后者直接拼 NormText 空串），可能造成 offset 不对齐；需确认解析器是否总会填 NormText（是，但插件/手工文档可能为空）。
- F-ANCHOR-3 `migrate` Tier2 多候选不标记 ambiguous，与 Tier1 处理不一致（可能自动 needs_review 候选误导）。
- F-PARSER-1 `.md` 同时被 markdown 与 txt 支持；auto 第一个是 markdown，但显式 `--parser txt` 会当作纯文本（可能预期）。
- F-PARSER-2 EPUB `read` 读取 XML 时 `readBytes` 只计解码器消费量，尾部未消费字节不计入总量；畸形 XML 可能绕过部分总大小限额（有单文件 cap 仍生效）。
- F-PARSER-3 `pdfBlocks` 书签 `dest.PageIndex` 未做范围校验（越界项静默丢弃）；首/末行去页眉页脚对单页/短文档用 side[0] 统计可能导致正文首行被误删（阈值 max(2,..) 降低风险）。
- F-PARSER-4 Markdown 脚注定义 `markdownText` 收集段落间加 `\n\n`，但脚注块 `Seq` 顺序按文档树遍历（含潜在嵌套）。
