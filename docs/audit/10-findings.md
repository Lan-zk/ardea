# 10 · 问题清单（汇总 / Consolidated Findings）

> 由 02–09 分册的全部候选问题汇总去重、按风险分级。每行给出：编号 / 位置（文件:函数或行）/ 严重度 / 问题与影响 / 流向线索。
> 严重度定义：**高** = 破坏核心不变量（证据可溯源、不降级、不崩）、数据损坏或安全边界；**中** = 错误结果/明显性能或一致性缺陷；**低** = 边界/可维护性/小概率；**观察** = 设计取舍需知晓，不算缺陷。
> 复核状态：标注「已核实」的是本轮回读源码确认；「待核实」的来自分册静态推断，需测试复现。

## 10.1 高危（High）

| # | 位置 | 严重度 | 问题与影响 | 状态 |
| --- | --- | --- | --- | --- |
| F-X-1 / F-READ-1 | `internal/pipeline/s4_wiki.go:1540` `planPartitions` vs `internal/pipeline/reading_mindmap.go:1207` `buildPartitions`（两者都写 `build/reading/<book>/<rev>/partitions.json`，见 `s4_wiki.go:1224/1254` `manifestPathFor/partitionManifestPath`、`reading_mindmap.go:1033`） | **高** | 两个模块用不同 ID 公式（`MintPersistentID("part", hubSlug, secIDs, ancIDs)` vs `MintPersistentID("part", bookID, title)`）写同一份分区清单，互相覆盖/retire 对方条目；同一 `_dN` 子页的 PartitionID 在两次运行间跳变，持久化 ID 契约被破坏，且 reading 视图 WikiSlug 回填会读到被覆盖的清单 | 已核实 |
| F-EXP-12 | `internal/export/book_views.go:19` `outline` | **高** | DFS `visit` 无 visited 集合；mindmap 的 parent 引用若成环且可达 → 无限递归栈溢出（`if len(out) != len(m.Nodes)` 只在返回后检查，救不了环） | 已核实 |
| F-PLG-L1 | `internal/plugins/lease.go` `writeRun/checkRuns` | **高** | RunRecord `Pending=true` 从未转非 pending，`checkRuns` 对 Pending 无条件判活；进程异常退出后租约记录永久阻塞插件卸载/GC 直到重启 | 待核实 |
| F-SYN-3 | `internal/pipeline/syntopical.go` `SyntopicalMatrix` | **高** | `MaxWorks` 只截断展示 works，positions/cell status 仍由全部 works 计算 → 被隐藏书的立场仍影响可见 cell 的 conflict/consensus 判定，用户看到的对照结果与真实计算不一致 | 待核实 |
| F-S4-1 | `internal/pipeline/s4_wiki.go:2469` `sanitizeAnchors`（save 前 `:2641` 调用） | **高** | 重编译时对已变非 active 的锚标签**直接删除标签且不加「待核实」标记**（与 `quarantineInvalidAnchors` 不同），页面留下的断言失去证据标注，违反「不可回投不得静默保留证据」的不变量 | 已核实 |
| F-READ-2 | `internal/pipeline/reading_mindmap.go:536` `unitStatusForDisplay` | **高** | 只检查 `AnchorID != ""` 即标 `AnchorActive`/`verified_evidence`（默认值亦为 AnchorActive），不查锚点 DB 状态；锚后续 orphaned/漂移后读取视图仍显示「已验证」 | 已核实（当前仅 MintAnchorChecked 产生的锚为 active，风险在陈旧视图） |
| F-READ-6 | `internal/pipeline/reading_pass2.go` `normalizeDrafts` | **高** | quote 未在原典逐字命中时仍保留 unit（降级为 hypothesis + block context 无锚），模型复述命题作为证据单元进入证据图 | 待核实 |
| F-QUERY-1 | `internal/pipeline/query.go` `queryPromptContextScopedWithQRefs` | **高** | 节卡片 4500 / 窗口 6000 runes 截断时静默 `break` 无省略说明（只有 Wiki 节有说明），违反「截断必须显式」契约，模型会把缺上下文当全部 | 待核实 |

## 10.2 中危（Medium）

### 存储 / 模型（02）
| # | 位置 | 问题 | 备注 |
| --- | --- | --- | --- |
| F-SQL-1 | `storage/sqlite` `ListBookStats` | `CardCount` 从未被 SQL 填充 | service 层已补（F-SVC-33），SQLite 直接调用者见 0 |
| F-SQL-2 | `UpdateBookClassification` | 无条件覆盖 `profile`，部分更新清空 | 需改合并语义 |
| F-BLEVE-1 | `ListBookStats` | `IndexDocument` 不清旧文档，孤儿 section/block 残留 | 需确认总是先 DeleteBook |
| F-BLEVE-2 | 标签过滤 | SQLite LOWER 不敏感 vs Bleve keyword 敏感 | 标签大小写不一致 |
| F-BLEVE-3 | `aliasToIds` | 持久化在 bleve 索引目录，与代次交换一致性待核 | |
| F-SQL-3 | `GetAttributionWindow` | 脚注无 RefByBlockID 回退取 section 前 N 块语义可疑 | |
| F-ANCHOR-2 | `MintAnchorAt` vs `MintAnchorChecked` | Block.NormText=="" 时节文本拼接不一致 → offset 漂移 | |
| F-ANCHOR-3 | `anchor/migrate.go` | Tier2 模糊匹配不标 ambiguous，与 Tier1 不一致 | |

### 管线（05）
| # | 位置 | 问题 |
| --- | --- | --- |
| F-S1-1 | `s1_cards.go:514` | 二次修正不更新 Summary/Mentions；rejected claims 仅内存丢弃无审计 |
| F-S1-2 | `s1_cards.go:373` | JobID 固定 `build_s1_<mode>` 重跑覆盖；anchors/cards 文件与 SQLite 非原子 |
| F-S1-3 | `s1_cards.go:290` | 旧卡 Model/PromptHash 为空即视为匹配；`AttributionDrift` 不触发重抽 |
| F-S2-1 | `s2_concepts.go:712` | 归并/拆分全由 LLM 裁定且无持久化审计/指纹缓存，不可复现 |
| F-S3-1 | `s3_map.go:267` | topic 命名/合并只存 map.json，无命名审计 |
| F-S4-2 | `s4_wiki.go` `compilePage` | 增量 patch 先展开编号脚注再交模型，可改写旧正文 |
| F-S4-3 | `s4_wiki.go` `savePageScoped` | human 章节按 hash 保留，模型改写非 human/边界漂移可能丢人工内容或留过期内容 |
| F-S4-7 | `s4_wiki.go` `pages` | 概念页配额 + 子串匹配 direct evidence 计数，短概念名误计数/误丢概念组 |
| F-READ-3..5, 7..12 | reading_* | 2B 复用分支锚点重建悬空风险；fiction NarrativeOrder 与 sec.Seq 混比；genericScopeKeyThreshold=12 硬编码；单元链只连最近前节等 |
| F-SYN-1 / 5 | `syntopical.go` | cell 状态用全局 positions；Meta 缺失时全部历史版本 cards 被接受 |
| F-OUT-1 | `outputs.go` `GenerateStructuredOutput` | `CitedAnchorIDs` 未按 active 过滤 |
| F-QUERY-3 | `query.go` `saveQueryPage` | QRef 提升先写 anchors JSONL 后写 SQLite，失败无回滚 |
| F-QUERY-4 | `query.go` `queryWikiPagesScoped` | 每次查询全量扫描 wiki 正文，无页数/字节预算 |
| F-QUERY-6 | `query.go` `queryBlockCandidatesScoped` | 每次 Query 都先调 fast 模型扩展 query（延迟/成本） |
| F-LINT-2/3/4 | `lint.go` | 脚注引号解析错位；Deep 每 anchor 一次调用无 batch 且任一失败中止；uncited_claim 行启发式易漏 |

### 检索 / LLM / Wiki / 导出（06）
| # | 位置 | 问题 |
| --- | --- | --- |
| F-RET-2 | `retrieval.go` `SelectArgumentBlocks` | stance=report 也被当作 verified rebuttal 候选 |
| F-RET-3 | `BuildBookChannelCoverage` | 每书每节 `ListSectionBlocks`（N+1 查询） |
| F-LLM-1 | `budget.go` `modelPrices` | 缺 deepseek-flash/reasoner 等定价，StrictPricing 报未知/估算偏差 |
| F-LLM-2 / 11 | `budget.go` + `openai.go:sendChat` | 超限时已花费入账但丢弃已完成响应（浪费已付费结果） |
| F-LLM-6 | `openai.go` `readSSEChatResponse` | `reasoning_content` 丢弃，推理模型仅 reasoning 时判空失败 |
| F-WIKI-1/2/3 | `wiki/lock.go` | 人工新增 section 追加末尾打乱顺序；无 baseline 时未变 section 也标 human；标题变更致 hash 键丢失 |
| F-EXP-1 / 3 / 4 / 8 | `export/*` | 跨书页需全部书在范围、无锚非 source 页被范围导出排除、覆盖写不清理旧文件、HTML 跳过 `<a>/<img>` token 丢链接图片 |
| F-PPR-1..3 | `ppr.go` | MaxNodes 按 BFS 跳数截断而非分数；同对节点多关系合并；只沿出边扩散 |

### 插件 / Eval / MCP（07）
| # | 位置 | 问题 |
| --- | --- | --- |
| F-PLG-L7 | `acl_windows.go:checkStoreRoot` | store 根仅校验 owner，不校验 DACL 其他用户可写 |
| F-PLG-S1 | `settings_schema.go` | 明文 secret 进入 `RuntimeSettingsJSON/SecretValues`，注入路径需防泄漏（已有 0600 临时文件，需确认不落日志） |
| F-EVAL-1 | `blind_eval.go` | `CaseID` 空时 cluster 键退化 `"case:"` 全部聚为一类 |
| F-EVAL-2 | `blind_eval.go` | NetChangePP 分母含 incomplete 而分子不含，数值偏低 |
| F-MCP-1 | `mcp/server.go:query_library` | MCP 可无确认写 Wiki（save/slug），无授权/只读限制 |

### Service（08）
| # | 位置 | 问题 |
| --- | --- | --- |
| F-SVC-3 | `service.go:Search` | taxonomy narrower 术语直接拼进 query，无权重/字段隔离，可能主导 BM25 |
| F-SVC-8 | `service.go:reloadAnchors` | reindex 时 active→orphaned 只写 SQLite 不回写 anchors JSONL 真源 → 真源漂移 |
| F-SVC-11 | `reindexLocked` | swap 失败且 rollback reopen 也失败时 service 留 nil stores 无恢复 |
| F-SVC-12 | `syncBleveDisambiguation/loadSectionConcepts` | 每次读整 map.json 并解析全部 cards，O(all cards) |
| F-SVC-14 | `ReloadConfig/ReloadLibraryConfig` | 无锁改写 Parsers/Provider/Budget；忽略 customProvider 覆盖 |
| F-SVC-21 | `recoverPendingTransactions` | 恢复触发完整 reindexLocked，重置 Provider/Budget |
| F-SVC-24 | `finishDeletion` | 只归档 source/子页，不清关联 concept/topic/entity 页与 annotations（悬空引用） |
| F-SVC-27 | `scope.go:setBookClassification` | 字段清空语义不一致，IndexOnly 无法置回 false |
| F-SVC-35 | `query_refs.go` | 锚持久化与 wiki 写入非原子 |
| F-SVC-44 | `ocr_upgrade.go` | 非预览 reparse 不校验质量门槛，低质同源重解析可能静默替换 active |
| F-SVC-56 | `service/plugins.go` | 插件配置已保存但 reload 失败时内存 Parsers 仍旧 |
| F-SVC-59 | `service/wiki.go:writeWikiPage` | 写 md 文件与 sync SQLite 非原子 |
| F-SVC-62 | `DeleteWikiPage` | 其他页指向被删 slug 的链接可能悬空 |
| F-SVC-64 / 65 | `AddCurationAlias/Merge` | 修改 aliases/merges 后未注入 open Bleve / 未 syncBleveDisambiguation，重启前不生效 |

### Agent / API / CLI（09）
| # | 位置 | 问题 |
| --- | --- | --- |
| F-AGT-3 / 7 | `agent/tools.go:toolReadWiki` | restricted 模式只允许 `PageType=="source"` 且 slug==bookID，非 source 编译页在限定范围下全部不可读 |
| F-AGT-4 | `toolSearchPassages` | query 路径 Limit=limit*2 且 nav 占位可能挤掉正文；resolveHits N+1 |
| F-AGT-9 | `runner.go` | verifier 用 `vRes.Answer` 直接覆盖已 finalize 答案，未再走引文隔离（待核 verifier 自身是否 Backfill） |
| F-AGT-14 | `toolSearchPassages` | excludeRead 只在 RRF 后过滤，多词/单词路径都浪费名额 |
| F-API-1 | `server.go` | 所有写操作 TryLock 立即 409 无排队/重试 |
| F-API-2 | `POST /books` | 不持 `s.writer`/`stores.RLock`，导入期间可与 reindex 并发交换 .ardea |
| F-API-3 | `editWiki` | 持 writer+库锁写 SQLite 却未持 stores.RLock，锁层级不一致 |
| F-API-6 | `updateConfig` | 先库锁 Save 再无锁 ReloadLibraryConfig（忽略 customProvider）；凭据迁移易漏 |
| F-API-7 | `startBuild` | 新 stream 替换旧 stream，旧 job 事件丢失 |
| F-API-11 | `searchHandler` | `mode` 参数存在即 400；GET /search 也 decodeOptional body |
| F-API-12 | `ListenAndServe` | 无 TLS/鉴权，`ARDEA_ALLOW_REMOTE=1` 时远端可读写全库与凭据配置接口 |
| F-CLI-6 | `main.go plugins install/uninstall` | CLI 直接改机器配置不 reload，运行中 `ardea serve` 不感知（需重启） |
| F-CLI-1 | `import-magpie` | 只 SaveConfigAtomic 不 Reload（无运行中服务时可接受） |
| F-VER-1 / 2 / 5 | `agent/verifier.go` | mergeModelVerdict 遇 insufficient 不采用 det contradicted；停用词含"不/没"+词项覆盖启发式；verifier 改写答案未重走引文隔离 |
| F-AGT-2 | `runner.go:finalizeAnswer` | SelectedEvidence 模式 `QuarantineInvalidAnchors(..., empty)` 清掉所有 a_ 锚点引用；Meta==nil 时 liveAllowed 为空全部隔离 |

### 工作区 / 库 / 解析（03, 04）
| # | 位置 | 问题 |
| --- | --- | --- |
| F-WS-1 | `workspace/store.go` | `SaveThread`/`SaveOutput` 无锁，读版本与写间竞态丢更新 |
| F-LIB-1 | `library/library.go:Reload` | 无锁写字段，与 GetTaxonomy/SetTaxonomy 并发数据竞争 |
| F-LIB-3 | `library/plugins.go` | 依赖 os.Link 硬链接，FAT32/exFAT/网络盘首次写默认注册表失败 |
| F-LIB-4 | `configimport/magpie.go:FindSource("")` | 可能返回不可用 gateway |
| F-LIB-5 | `SaveDesktopPrefs` | 固定 `.tmp` 无锁，并发保存互相截断 |
| F-PARSER-2 | `parser/epub.go` | readBytes 只计解码器消费量，尾部未消费字节不计入总限额 |
| F-PARSER-3 | `parser/pdfium.go:pdfBlocks` | 书签 PageIndex 无范围校验；单页/短文档页眉页脚 side[0] 误删风险 |

## 10.3 低危 / 观察（节选，全量见各分册问题表）

- 低：F-ANCHOR-1、F-PARSER-1/4、F-WS-2、F-LIB-2/6/7、F-S1-3、F-S2-2、F-S3-3、F-S4-4/5/6/8、F-READ-3/4/7/10/11/13/14/15、F-SYN-2/4、F-OUT-2、F-QUERY-2/5/7、F-LINT-1/5/6/7、F-IMPACT-2/4/5、F-RET-1/4/5/6、F-LLM-3/4/5/7/8/9/10/12、F-WIKI-4/5/6/7、F-EXP-2/5/6/7/9/10/11、F-PLG-A1/L2/L4/L5/L6/S4/M2/M3/M9、F-EVAL-3/6、F-MCP-2/3/4、F-SVC-1/2/4/6/7/10/15/16/20/22/23/25/31/34/36/37/40/45/47/50/57/60/61、F-API-4/5/8/9/10/13/14、F-CLI-2/3/4/5/7/8/9/10/11/12/13、F-VER-4/6/7/8。
- 观察：F-SVC-33（ListBookStats CardCount 已在 service 层补）、F-SVC-66（SaveShelves 只替换对应部分，Search 实时读 Lib taxonomy）、F-MCP-6（通知也执行 tools/call）、F-CLI-12/13。
- **已排除**：F-PLG-M1（`settings_store.go` 双重 `release()`，但 `library/lock.go` 的 release 用 `sync.Once` 幂等，非缺陷；07 文档已改注）。

## 10.4 复核建议优先级（按投入产出）

1. **先修 6 个高危不变量破坏**：F-X-1（统一 partitions 写入方/ID 公式）、F-EXP-12（outline 加 visited+深度上限）、F-S4-1（sanitizeAnchors 改为带「待核实」标记或拒绝保存）、F-QUERY-1（截断显式注记）、F-SYN-3（状态只基于可见 works 或用全量显示）、F-PLG-L1（Pending 记录带 pid+启动时间判活）。
2. **证据链一致性**：F-SVC-8（orphaned 回写 JSONL）、F-QUERY-3/F-SVC-35/F-SVC-59（文件↔SQLite 非原子，补 intent/前滚）、F-READ-2（视图刷新时查锚状态）、F-OUT-1（active 过滤）。
3. **信任边界**：F-API-12（remote 模式强制 token/TLS）、F-MCP-1（写操作需显式开关）、F-API-2/3/6 锁层级统一到 service 库锁。
4. **性能**：F-SVC-12、F-RET-3、F-AGT-13（doc-ir 缓存体积）、F-QUERY-4（wiki 全量扫描预算）。
5. **可复现性**：F-S2-1/F-S4-2/F-READ-6（LLM 决策审计落盘：输入哈希+裁定+理由，便于回归）。

## 10.5 设计层面值得在下一版决策的点

1. **两套分区体系并存**（wiki `_dN` 子页分区 vs reading 视图分区）是 F-X-1 的根因：建议让 `reading_mindmap` 只读 S4 写入的清单，或把分区 manifest 提为单一 owner（如 `build/partitions/<hub>.json`）。
2. **LLM 输出可改写旧页**（F-S4-2）：增量 patch 模式应约束为「只返回新增/修改节的 JSON patch」并校验 diff，而不是让模型重写整页。
3. **证据「无锚保留」的语义**（F-READ-6/F-AGT-2）：需明确 hypothesis 级 unit 是否允许在矩阵/思维导图中以「未核实」样式出现；当前实现混在 verified 列表里，读视图未严格区分。
4. **双写文件系统 + SQLite 的一致性模型**：建议给每个跨存储写操作落一条 intent（类似 `revisions.json`），统一前滚/回滚，而不是各模块各自 try/finally。
5. **停止词表与启发式**（F-VER-2 含"不/没"、F-READ-3 单字 marker）：这类中文规则应在 `schema/` 可配置并附带单测样本，而非散落常量。
