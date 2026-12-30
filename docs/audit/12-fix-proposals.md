# 12 · 修复方案探索（Fix Proposals）

> 对应 `10-findings.md` 的 8 项高危 + 3 组跨模块系统性问题。只做方案分析与取舍，**不含代码改动**。
> 写法约定：每个问题先给「现状/目标」，只有确实存在路线分叉时列 A/B 选项并写明推荐与理由；没有分叉的直接给推荐做法。
> 修复原则（沿 `AGENTS.md` 与 `docs/architecture/contracts.md`）：效果优先于指标；证据可溯源、不降级、不崩；跨存储写入要么原子要么可恢复（intent/前滚），不做「两边各自最后写赢」。

---

## 1. F-X-1 两套分区清单写同一个 `partitions.json`

### 现状与根因
- `internal/pipeline/s4_wiki.go:1209 partitionManifestPath` 在 `pageType=="source"` 时返回 `build/reading/<book>/<rev>/partitions.json`，`:1540` 用 `MintPersistentID("part", hubSlug, secIDs, ancIDs)` 分配 `PartitionID`，并负责子页 `_dN` 的 slug 分配、legacy 匹配、human 保护与清理（`:1695` 写回，`:1733 finalizePartitionPlan` 落盘）。
- `internal/pipeline/reading_mindmap.go:1033 projectReadingViews` 无条件写同一路径；`:1039 buildPartitions` 以「矩阵行」为分区，用 `MintPersistentID("part", bookID, title)` 生成另一套 ID，并独立做 slug 分配（`:1207`）和 retire。
- 结果：谁后运行谁覆盖对方清单。S4 再读到时看到的是 reading 的行分区，ID 对不上 → 触发 legacy 匹配失败 → 新分配 `_dN` 并把对方条目 retire。`RefreshReadingViewWikiSlugs`（`:1300 LoadPagePartitions`）也被波及。

### 方案
**A（推荐）：拆分所有权——S4 独占 wiki 分区清单，reading 视图只读/只写自己的展示产物。**
- `partitionManifestPath` 去掉 source 特例，统一走 `build/partitions/<hubSlug>.json`（source 的 hubSlug 即书页 slug）。
- `reading_mindmap.go` 不再写 `partitions.json`：`projectReadingViews` 的布局映射（row→section 列表）改写到独立文件（如 `build/reading/<book>/<rev>/reading-rows.json`，只记录展示索引，不做 slug/ID 分配）；`buildPartitions` 删除。
- `RefreshReadingViewWikiSlugs` 改为读 S4 的 `build/partitions/<hubSlug>.json` 做 section→slug 映射；矩阵/思维导图只存 `SectionID/UnitID`，slug 由读取或 refresh 这一处注入。
- 兼容：旧库里那份混合文件视为 legacy 忽略；S4 已有 legacy 匹配（扫描 `wiki/<dir>/<hubSlug>_d*.md` 与 `SourceCardHashes`），能自然收敛到正确 `_dN`；无需数据迁移脚本。
- 改动面：`s4_wiki.go`（路径、`loadPartitionManifest` 调用方）、`reading_mindmap.go`（删 `buildPartitions` 与写盘、Refresh 数据源、`projectReadingViews` 返回的 `partitionsHash` 替换为 rows hash）、对应测试。

**B：合并为单一 manifest，双索引（分区 + 矩阵行）。**
- 一个文件同时存 S4 分组分区和 reading 行索引，统一 ID 公式。
- 不推荐：行（跨节的多命题目录）与 S4 分区（子页语义维度）本来不是同一对象，硬塞一个条目列表会产生「一个行跨多个分区」或「一个分区被多个行引用」的二义；还要写迁移与旧文件合并。可等 A 稳定后若确实需要统一视图再评估。

**C：reading 独占，S4 只读。**
- 不推荐：S4 是 `_dN` 子页的创建者/归档者/human 编辑保护者，slug 生命周期天然属于 S4；且 deep reading 可独立重跑，不重建 wiki 页，manifest 的 retire 将失去与页面存在的对应关系。

**推荐理由**：A 直击根因（一个文件两个 owner），改动集中且兼容旧数据；职责边界与现有代码主次（S4 编排页面、reading 是投影层）一致。B 是长期理想形态但需要重新定义「行」与「分区」关系，性价比低；C 违反当前 ownership。

**验证**：同一书连续执行 `build`→`deep reading`→`build`，断言 `build/partitions/<book>.json` 的 active 条目 PartitionID、Slug、SubpageNum 不变，`wiki/` 下无新增 `_dN` 孤儿页；`RefreshReadingViewWikiSlugs` 后矩阵/导图 slug 指向存在的页。

---

## 2. F-EXP-12 `outline` 无 visited 的 DFS 栈溢出

### 现状
`internal/export/book_views.go:19 outline`：`children[ParentID]` 建树后 `visit(id,depth)` 无 visited、无深度上限，只在遍历返回后用 `len(out) != len(m.Nodes)` 检查，环可达时先栈溢出。

### 方案（无实质分叉，直接给推荐）
改为迭代遍历（显式栈或队列）+ 每节点 visited 集合：
- 从根（ParentID==""）开始，逐层/逐节点 append；遇到 visited 节点立即返回 `fmt.Errorf("mindmap parent cycle at node %q", n.ID)`；深度上限（如 64）同样显式报错。
- 遍历结束后若 `len(out) != len(m.Nodes)` → 返回现有 `missing parent` 错误。
- 可选加固（防御纵深，不是替代）：`projectReadingViews` 生成 mindmap 时就验证树形（ParentID 必须指向已存在节点且无环），让坏文件根本写不出来。
- 理由：导出方的任何输入都可能来自旧版本/手改文件，必须在消费端兜底；迭代实现同时消除深链递归风险，O(n) 与现实现同阶。无需多方案。

**验证**：构造 parent 自环、A↔B 互环、指向缺失 parent 三种 mindmap JSON 输入，断言 `outline` 返回错误而非 panic；正常树输出顺序与现状一致。

---

## 3. F-S4-1 `sanitizeAnchors` 静默删掉失效引文

### 现状
`internal/pipeline/s4_wiki.go:2469 sanitizeAnchors` 对 `activeAnchor` 返回不存在/非 active 的 tag 直接 `return ""`；而 `:2573 quarantineInvalidAnchors` 对不允许的 tag 会在行尾补 `【待核实：原引用无效】`。两者语义不一致，重编译后失去证据的断言没有任何可见标记。

### 方案
**A（推荐）：统一语义，`sanitizeAnchors` 改为调用同一个「净化 + 标记」逻辑。**
- 把 `quarantineInvalidAnchors` 的逻辑抽成一个以 `(ctx, body, allowed, resolver)` 为参数的单函数：失效 tag 删除；若该行删后无任何有效 tag 且是非标题/非表格分隔/非 `---` 的非空行 → 行尾追加 `quarantineMarker`。
- `sanitizeAnchors` 的判定条件（锚不存在/非 active，或不在 effectiveAllowed）由 resolver 注入；DB 异常仍原样上抛，不吞。
- 注意 human 页在 `savePageScoped` 已有 `effectiveAllowed`（额外允许旧页 active 锚），统一函数直接沿用。
- 理由：不变量「失去证据的断言必须有可见的待核实标记」由单一实现保证；避免以后两处逻辑再漂移。

**B（不推荐单独使用）：检测到失效锚就拒绝保存、保留旧页并报 build warning。**
- 缺点：① 旧页往往正因引用失效锚才需要净化，拒绝保存等于把含失效锚的旧内容继续挂着；② 锚状态波动会让书页长期停在旧版本。可作为可配置的严格模式（如 `--strict-anchors`）附加，不作默认。

**C（体验增强，可并入 A）：标记里保留原引用锚 ID 或引文文本，如 `【待核实：原引用 a_xxx 已失效】`。**
- 可在后续一并做，需注意带出原文是否会影响导出可读性；推荐至少保留锚 ID 便于回查。此非路线分叉。

**验证**：构造含 active 锚、needs_review 锚、orphaned 锚混排的页面输入，重编译后断言：失效 tag 被移除；对应行有且仅有一个 marker；标题/表分隔行不加 marker；SQLite 报错时保存返回错误且不落盘。

---

## 4. F-READ-2 `unitStatusForDisplay` 只看 AnchorID 字符串

### 现状
`internal/pipeline/reading_mindmap.go:536 unitStatusForDisplay` 默认 `Anchor=AnchorActive`，只要 unit 的 `Evidence` 有 `AnchorID` 非空就判 `verified_evidence`；不查 DB 锚状态。建视图时锚都是 `MintAnchorChecked` 新铸 active，但 reindex/迁移/人工处理/OCR 重解析之后锚会变 needs_review/orphaned，而 persisted 的 mindmap/matrix 不会刷新。

### 方案
**A（推荐）：视图生成时按 DB 状态计算 + 状态变更后刷新。**
- `projectReadingViews` 增加锚状态入参：读取该 rev 的锚状态快照（一次性 `ListAnchorsByBook` 或按 unit 锚 ID 集合批量取；已有 `Meta` 接口，避免逐条查询）。`unitStatusForDisplay` 按映射赋值：
  - 无锚 → `AnchorNeedsReview`（现状已如此）；
  - 有锚且全 active → `AnchorActive`；
  - 任一是 `needs_review` → `AnchorNeedsReview`；
  - 任一是 `orphaned`（或查无此锚）→ `AnchorOrphaned`。
  `model.SynthesizeReaderDisplay` 已把三种状态映射到不同徽章（`citation_missing`/`待核对`/`可核验依据`），上游无需改展示模型。
- 增加轻量刷新函数 `RefreshReadingViewAnchorStatuses(lib, meta, bookID, revID)`（复用 `RefreshReadingViewWikiSlugs` 的原子重写模式），在 `reloadAnchors` 迁移改变状态、`ResolveNeedsReviewAnchor`、OCR/reparse 切 rev 后调用；找不到视图文件就是 no-op。
- 理由：reading 视图是构建产物，和 wiki slug 回填是同一模式（已有 Refresh 函数），一致性最好；不在读路径实时查库可避免 Web/CLI 每次渲染都打 DB。

**B：读取时实时 join DB 重算 display。**
- 优点：永不过期，无刷新钩子；缺点：视图是嵌套 JSON（mindmap 节点、matrix cells、syntopical 输出多处复用 display），读时重算要遍历所有节点并批量查，且持久化文件与返回结果会不一致；可作为长期把 reading 视图改成「纯 SectionID 引用 + 读时投影」时的演进方向。现阶段不选。

**C：以锚状态 digest 作视图失效键，变了就整本重跑 deep reading。**
- 成本过高（deep reading 有真实模型调用），状态徽章问题不需要重抽证据；不选。

**验证**：建视图后把某锚改 needs_review / orphaned（走 service 正式路径），调用刷新，断言对应节点 display 变「待核对」/「引用缺失」，合法 active 锚仍「可核验依据」。

---

## 5. F-READ-6 引文未逐字命中仍保留 unit

### 现状
`internal/pipeline/reading_pass2.go:617 normalizeDrafts`：当 `draft.Quote` 非空但 `MintAnchorChecked` 失败，只追加 `Downgraded` 文本，unit 继续以 `hypothesis` + `block context` 进入证据图。即模型声称的「原文引用」不成立时，命题仍保留为证据单元。

### 方案
**A（推荐）：区分「有引文声明」与「纯推断」两类 draft——带 quote 而不可逐字回投的直接拒绝。**
- `quote != ""` 且匹配失败 → 记入 `res.Rejected`（带原因与原 quote 片段，进 shard 输出供审计），不生成 unit；`quote == ""` 的 draft 仍按 hypothesis + context 进入（这是合法的推断型单元）。
- 2A 提示词本就要求逐字 quote；若上线后 Rejected 比例高，再加「同节重试一次：把失败 quote 列表回传模型只重写这几条」（新增一次模型调用，属成本换召回，不在首版）。也可在拒绝前对空白/全半角做归一化匹配？（`MintAnchorChecked` 已经归一化）不再加模糊匹配。
- 理由：证据单元里的 Quote 字段是「可溯源」承诺；逐字失败却保留会把模型改写带进证据图并让 `hypothesis` 标签失去区分度。严格拒绝保住语义，且 Rejected 有审计可调 prompt。

**B：保留单元但清空 Quote 并去掉任何引文声明（只留 statement hypothesis）。**
- 优点：召回不丢陈述；缺点：模型把改写伪装成引文的失败被静默消化，单元来源不可回溯，且与 A 在「Quote 为空 hypothesis」的语义上会混淆。若确实需要保留推断，应让模型在第二次修正时主动去掉 quote 字段重出，而不是服务端改写。

**C：用 Tier2/3 模糊匹配给一个 needs_review 锚。**
- 不推荐：contracts 明确「无法逐字回投不得标 active」；且 deep reading 的 unit 定位本应精确，模糊匹配会把「模型记错原文」变成看似有据的候选锚，污染后续迁移与人工确认队列。

**验证**：单测：quote 为改写句（不可命中）→ Rejected 且无 unit/锚；quote 为空的有 block 的 draft → hypothesis 保留；quote 逐字命中 → fact_grounded + active 锚。增加一个指标/日志统计 Rejected 率供 prompt 调优。

---

## 6. F-QUERY-1 上下文预算截断静默

### 现状
`internal/pipeline/query.go:924` Wiki 节超 4500 runes 有省略提示（`omittedWiki`），但 `:965` 节卡片循环 `>4500 break`、`:1045` 窗口循环 `>6000 break` 无任何提示，模型会误以为已经看到全部材料。

### 方案
**A（推荐）：三处截断统一「显式省略计数 + 提示句」。**
- cards 循环与 windows 循环各记录 `omittedCards`/`omittedWindows`（以及被跳过节名或 count），在对应段落拼一个与 Wiki 分支同风格的说明（如 `（另有 N 条节卡片因单次预算未展开；未展开内容不代表无原文论据）`）。
- 抽一个小 helper `appendBudgetNote(sb, label, omitted)` 保证三处文案一致；预算常量保持现状。
- 理由：契约「截断必须显式」；改动小、不改检索策略、无行为风险。

**B：超预算直接报错（fail closed）。**
- 缺点：常规长书查询会大面积失败，交互不可用；不选。

**C：改为预算分配/分页二次取证。**
- 长期改进（如按锚点/节相关度分配预算，或让模型按需请求展开）。但 C 仍需先做 A 的显式说明，且 C 设计面大；建议先 A，后续如需提升查询质量再单独设计 C。

**验证**：构造超 4500/6000 runes 的合成输入，断言 prompt 含省略计数提示、不静默丢条；未超限时不出现提示。

---

## 7. F-SYN-3 `MaxWorks` 截断展示但不截断判定

### 现状
`internal/pipeline/syntopical.go:861` 截断 `works` 仅影响展示循环，`:890` 的 `positions := syntopicalPositionsForIssue(..., books, ...)` 用全量 `books`，`syntopicalCellStatus`（`:709`）用全量 positions 判定 conflict/support/conditional → 被隐藏的 work 会影响可见 cell 的状态。

### 方案
**A（推荐）：把 `MaxWorks` 定义为「参与计算的工作数上限」——先截断 books 集合，再算 positions。**
- 在 `works` 截断后，同步把 `books` 过滤为 `work ∈ visibleWorks`，再用过滤后的 `books` 调 `syntopicalPositionsForIssue`；`SyntopicalReport` 增加 `TotalWorks`/`OmittedWorks` 字段并在 `scopeBooks` 里只放可见书。
- 理由：当前 `MaxWorks` 在 CLI/API/管线都未接线（全仓仅 struct 定义与这一处使用），没有兼容包袱；从语义上「用户看到的对照」与「判定依据」应一致；顺带减少计算成本。

**B：保留全量 positions 作判定，但在每行/报告显式标注「判定包含 N 部未展示作品」。**
- 适合「我要全库判定，只看前 N 列」的产品语义；需要改 API 展示与提示文案，且隐藏变量影响结论的困惑仍在。可作为显式 `DisplayMaxWorks` 在 A 之后按需增加，不复用 MaxWorks 名称。

**C：删除 MaxWorks 选项/默认 0。**
- 如果产品确定不做上限，可以删；但现在已有字段，保留且按 A 修正语义成本更低。

**推荐理由**：A 以最小代价恢复「展示=判定」一致性；若未来确实需要全库判定+局部展示，另设字段用 B 的提示语义，避免同一个参数两种含义。

**验证**：3 部 work、MaxWorks=2，其中第 3 部持相反立场；断言前两列 cell 状态只由前两部决定；报告含 TotalWorks=3/OmittedWorks=1。

---

## 8. F-PLG-L1 `Pending` 运行记录永久判活

### 现状
`internal/plugins/lease.go:70 writeRun` 在子进程启动前写 `RunRecord{PID: os.Getpid(), Pending: true}`；`BeginExecution`（`manager.go:454`）之后 `plugin_host.go:223` 才 `exec.Command` 启动子进程；`checkRuns` `:145` 把 `r.Pending` 无条件当活（除非 reboot）。进程崩溃后记录永在，卸载/GC 一直 `ErrLeaseBusy` 直到重启。另外 host 崩溃但子进程存活时，因为记录 PID 是 host，`processGone(host)=true` 会被误判为可删，卸载可能删掉正在运行的插件安装目录。

### 方案
**A（推荐）：把运行记录从「启动前占位」升级为「启动后登记」+ Pending 有界。**
1. `BeginExecution` 成功后由 `plugin_host.go` 在 `cmd.Start()` 返回后调用 `session.MarkStarted(cmd.Process.Pid)`：原子重写同一 run 文件，把 `PID` 改为子进程 PID、`Pending=false`（同目录 temp + rename，保留原文件名以便 Close 删除；Close 和 MarkStarted 用同一把锁/状态保护，`IsNotExist` 容忍）。共享租约在 host 进程存活期间仍持有，所以 Start 前的短暂窗口独占租约拿不到，不存在竞态。
2. `checkRuns` 对 `Pending` 记录：仅当 `!rebooted && !processGone(r.PID) && now-StartedAt < pendingTTL` 才视为活；否则删除。`pendingTTL` 取 BeginExecution→cmd.Start 的合理上限（如 2 分钟；该区间是同步紧邻的短窗口）。对非 Pending 记录维持 `!processGone(childPID)` 判活（能覆盖 host 崩溃后子进程残存的情况）。
3. `TryAcquireExclusiveLease` 的 `context.Background()` 改为传入可取消 ctx（顺手修 F-PLG-L2，可选）。

**B：不写 Pending 记录，等子进程启动后直接写最终记录。**
- 由于 `BeginExecution` 已先 `AcquireSharedLease`，宿主活着时独占租约拿不到，窗口内是安全的；host 崩溃则共享锁 OS 自动释放、无记录可判活——但这也意味着「host 崩溃后仍在跑的子进程」没有任何记录保护（除非写完记录前子进程已在跑，这个泄漏窗口风险较小）。B 比 A 少一次写盘，但需要重新梳理「无记录 + 持有共享锁」作为存活依据的语义，且共享锁在 Close 时就释放，与子进程实际存活解耦；不推荐单独用 B。

**C：host 退出时杀子进程（进程组/Job Object）。**
- 能根治孤儿进程问题但改动跨平台且会改变插件超时/取消语义，非本次缺陷最小解；可作后续增强。

**推荐理由**：A 同时解决「Pending 永久阻塞」与「host 崩溃后子进程保护」两个方向的问题，改动局限在 `lease.go`/`manager.go`/`plugin_host.go` 三处；`pendingTTL` 兜底避免任何未来分支漏掉 `MarkStarted` 时再次永久阻塞。

**验证**：单测模拟：①写 Pending 记录后删除 host 进程判断（用假 PID）→ `checkRuns` 返回无活运行；②Pending 记录超 TTL 即使 PID 活也清；③`MarkStarted` 后记录 PID=子进程、Pending=false；④Close 删除记录；⑤单写者并发 Start/Close 无残留。

---

## 9. 跨模块系统性问题的修复方向（中危）

### 9.1 文件 ↔ SQLite 双写一致性（F-SVC-8 · F-QUERY-3/F-SVC-35 · F-SVC-59 · F-SVC-35）
- **推荐（无需多方案）：真源单向不可逆 + 多步操作落 intent。**
  - `anchors/<book>.jsonl` 既然是真源，`reloadAnchors` 在 reindex 中把 active→orphaned 的变化必须回写 JSONL（先写 JSONL 临时+rename，再写 SQLite 镜像），否则 SQLite 永远领先真源，下次 open/reload 又翻回去。
  - `saveQueryPage`（promote qref + 写 wiki 页）：先写 intent（记录将要提升的锚 ID、目标页 slug、旧文件备份路径）→ 写 wiki 文件（原子 rename）→ 写 anchors JSONL → 写 SQLite → 清 intent；启动/recover 时按 intent 前滚或回滚（复用 `service/commit.go` 的 revisions.json 模式）。
  - `writeWikiPage` 先落 md 再 sync SQLite：把 SQLite sync 失败视为可重放（reindex 可重建），保持「文件优先、索引可重建」的既有原则，但应在返回错误的同时写入 `pending-wiki-sync` 列表供下次 open 重放，避免永久不一致。
  - curation 修改后（F-SVC-64/65）：同一库锁内对 open 的 Bleve 做增量同步（`AddTerms`/`syncBleveDisambiguation`）；若索引不支持增量或失败，将 `generation.json` 标记 stale，下次检索前触发一次 reindex，而不是等到重启。
- **不推荐**：文件写失败就忽略、仅靠 reindex 兜底（现在的行为）——用户看到的是「命令成功但重启后消失」。

### 9.2 锁层级与信任边界（F-API-1/2/3/6 · F-WS-1 · F-LIB-1 · F-API-12 · F-MCP-1）
- **推荐：在 `service` 暴露唯一的读写入口 helper，强制锁顺序 `library.AcquireLock → stores.RLock/Lock → s.writer`，所有 API 写 handler（含 `POST /books`、`editWiki`、`updateConfig`）都经 helper，不由 handler 自行拼锁。** 这把 F-API-2/3/6 的「漏锁」从评审问题变成接口不提供绕过方式的结构性修复；`updateConfig` 的 reload 也在锁内完成且尊重 customProvider。
- F-WS-1 `SaveThread/SaveOutput` 无锁：给 workspace store 加与 annotations 相同的文件锁（库内已有 `library.AcquireLockPath` 可复用），或在 service 层统一「所有 workspace 写操作都经 service 且持库锁」。推荐后者+进程内 mutex（跨进程 CLI 并发写同一 workspace 仍需要文件锁，所以两者都做：进程内 mutex + 文件锁）。
- F-LIB-1 `Reload`：写字段包裹 RWMutex（`Lib.mu`），配置读取接口返回快照或加读锁。
- F-API-12 远程模式：`ARDEA_ALLOW_REMOTE=1` 时强制要求 bearer token（环境变量或配置文件，启动时生成随机 token 打印到 stderr 仅一次）；未设置 token 则拒绝绑定非 loopback。推荐 fail-closed，因为当前远程模式等于把全库读写+凭据配置接口暴露给局域网。
- F-MCP-1：MCP `query_library` 的 `save/slug` 写能力默认关闭（配置 `mcp.allow_writes=false`），显式开启才注册写路径；同时 MCP 层加与 CLI/API 相同的库锁（现状由 service 保证，但 MCP 是外部进程，得确认所有调用都走 Service 加锁路径）。
- F-API-1 TryLock 立即 409：保留非阻塞语义避免请求挂死，但返回 `Retry-After` 头并在 UI/CLI 侧做 1 次短重试；属体验优化非 correctness。

### 9.3 性能与可复现性（F-SVC-12 · F-RET-3 · F-AGT-4 · F-QUERY-4 · F-S2-1）
- **缓存/批量**：
  - `loadSectionConcepts`/`syncBleveDisambiguation` 每次全量读 map.json+cards：按 `(path, mtime, size)` 或 generation digest 缓存解析结果，写路径失效；`Expend` 在全量 read 前加乐观快路径。推荐 mtime+size 缓存（不做复杂 LRU）。
  - `BuildBookChannelCoverage` / `resolveHits` 的 ListSectionBlocks N+1：给 MetaStore 加批量查询 `ListSectionBlocksByBook(bookID)`（一次 SQL IN），或按书一次加载 block 索引。推荐批量接口，避免在 retrieval 层做不稳定的缓存。
  - `queryWikiPagesScoped` 全量扫描 wiki：先按 frontmatter 的 `SourceCardHashes`/`Anchors` 过滤候选，再做正文子串匹配；或对 wiki 页加一张 SQLite FTS/LIKE 索引（后者的改动较大）。推荐先做候选预筛+页数上限，够用后再评估 FTS。
- **LLM 可复现性（F-S2-1/F-S3-1/F-S4-2 等）**：`build/audit/` 追加每阶段决策记录 JSONL：`{phase, prompt_hash, input_digest, model, raw_output_digest, accepted, rejected/downgraded}`；默认只存摘要与结构化结果（不存全量原文，避免体积与隐私），调试开关可存全量。推荐这个折中——能回答「同一输入两次为何不同」「哪条被拒」，又不膨胀书库。S4 增量 patch 的「模型可改写旧页」长期应改为返回结构化 patch 并校验（见 10.5），属独立改造，排在高危之后做。

---

## 10. 建议实施顺序（按风险与改动成本）

1. **波次 1（小改动、直接修不变量）**：F-EXP-12（visited+迭代）、F-QUERY-1（省略提示）、F-S4-1（统一 quarantine 语义）、F-SYN-3（截断先于计算）。
2. **波次 2（职责与一致性）**：F-X-1（拆分 partitions 所有权 + Refresh 改数据源 + 测试）、F-READ-2（视图按 DB 状态生成 + 刷新钩子）、F-PLG-L1（MarkStarted + Pending TTL）。
3. **波次 3（证据纯度与信任边界）**：F-READ-6（严格拒绝伪造引文）、F-SVC-8（orphaned 回写 JSONL）、API/MCP 锁与鉴权（9.2）、文件↔SQLite intent（9.1）。
4. **波次 4（性能与可复现审计）**：9.3 各项。

每项在合入前应有对应回归测试：高危 8 项均可写成纯单测/临时目录集成测试，无需真实 LLM（用假 Provider/fixture 输出）；F-X-1 与 F-READ-2 建议加一个「连续 build/deep 循环幂等」测试。
