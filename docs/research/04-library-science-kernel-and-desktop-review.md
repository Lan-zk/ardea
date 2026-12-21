# 现代图书馆学视角的 Ardea 内核与桌面端双轨评审与收敛报告

> **文档定位与调研背景**：本文档以 [03-modern-library-management-insights.md](03-modern-library-management-insights.md) 为起点，向外拓展现代图书馆学、知识组织（KOS）、数字人文、学术信息行为与现代发现层理论，并结合对 Ardea 当前源码（基线 `main` `dec0d99` 与当时工作树快照）的核查，完成与 Codex（`gpt-6.3-astra`，`effort=high`，只读）的 **2 轮独立评审与收敛辩论**。
>
> **并发安全说明**：为避免与并行开发会话冲突，本文档先作为独立调研与收敛结论归档；待并行改造收尾并重新核验各 P0 状态后，再择机回写 [plugin-and-taxonomy-architecture.md](../architecture/plugin-and-taxonomy-architecture.md) 与实施任务规划。

---

## 一、产品定位与核心优先级收敛

双方最终将 Ardea 的产品边界收敛为：

> **一个以原典证据为中心，帮助个人发现、核对、比较、积累和综合知识的深度阅读工作台。**  
> 图书馆学用于改善知识组织与信息发现，但绝不让个人用户承担图书馆员的编目工作。

当前最值得投入的三件事按严格先后排序：

1. **保证知识可信**——谁说的、说了什么、证据在哪里、是否真的支持结论；
2. **保证检索可信**——检索过什么、遗漏了什么、为什么选中这些证据；
3. **打通深度阅读闭环**——发现原文 → 核对上下文 → 保留研究现场与判断 → 返回现场 → 形成可追溯产出。

### 明确不照搬的误区

1. **不照搬重编目入库表单**：`work_id`、`contributors` 等元数据全部遵循“零摩擦默认 + 启发式/AI 建议 + 按需人工覆写”，绝不卡住导入流程。
2. **不引入庞大的先验外部词表**（中图法/杜威全表/重型本体库）：坚持 **Literary Warrant（文献保证原则）**，细分子标签、层级与规范关系从用户真实馆藏中自然生长。
3. **不把 Reference Interview 做成啰嗦的多轮盘问**：只有本地毫秒级探测到明显跨域撕裂或范围外高相关命中时才轻提示，单义问题与非交互 CLI 一律直答。
4. **不在桌面端引入违背“苍鹭编研室”克制感与 Viva 边界的重交互**：不搞信息流式算法推荐、不增常驻侧栏、不做重型无限白板或硬拗 Obsidian Live Preview（遵守 [DESIGN.md](../../DESIGN.md) 与 [viva-gaps.md](../viva-gaps.md) 的 `v0.7.1` / `1080×680` 最小窗口约束）。

---

## 二、源码对勘发现并双向核实的 7 项 P0 级隐患（须先于新功能核验/止血）

在推进任何图书馆学增强之前，以下 7 个经双方交叉验证的源码问题会直接破坏 Ardea 的核心契约，必须排在最前面核验并修复：

| 编号 | 缺陷 | 源码依据 | 实际危害 |
|---|---|---|---|
| **P0-1** | **桌面保存 Wiki 破坏人工编辑主权** | [ui/app.go](../../ui/app.go#L1407-L1447) + [internal/wiki/lock.go](../../internal/wiki/lock.go#L88-L102)（对照 [internal/api/server.go](../../internal/api/server.go#L439-L448)） | 桌面保存与切换锁定时直接调用 `wiki.RenderPage` 并 `os.WriteFile`，`RenderPage` 会按新正文重算全部 `SectionHashes`，导致人工修改被误当成机器基线，下次 S4 编译或归档时会静默覆盖且跳过 API 回链同步。 |
| **P0-2** | **桌面证据状态与归档展示错乱** | [ui/views/inspector_view.go](../../ui/views/inspector_view.go#L199-L225)、[ui/state.go](../../ui/state.go#L436-L455,L797-L798)（对照 [s4_wiki.go](../../internal/pipeline/s4_wiki.go#L664-L676)） | ① `orphaned` 锚点默认显示为绿色“已验证 · active”；② `needs_review` 新旧候选 diff 展示反向（原文与候选对调）；③ `preview` 徽章在 SHA-256 指纹中搜索 `"preview"` 永不成立；④ Wiki 目录扫描未跳过 `.archive`，归档页可能重新出现在桌面。 |
| **P0-3** | **`MintAnchorAt` 脚注索引越界 Panic** | [internal/anchor/anchor.go](../../internal/anchor/anchor.go#L93-L96)（[mint_at_test.go](../../internal/anchor/mint_at_test.go#L109-L160) 未覆盖） | 找到脚注后仍先执行 `b := doc.Blocks[targetIdx]` 再判 `if inFootnotes`，当脚注索引大于等于正文块数量时直接越界 panic。必须修复并补充正文少、脚注多场景测试后，再作为 Query/批注/证据篮底座。 |
| **P0-4** | **桌面保存 `wiki.toml` 静默清空置顶列表** | [ui/views/settings_view.go](../../ui/views/settings_view.go#L491-L497) + [internal/library/library.go](../../internal/library/library.go#L381-L392) | 设置页保存 `SchemaWikiConfig` 时未携带 `PinnedPages`，而后端会整体重新序列化配置，导致原有页面置顶列表被静默抹除。 |
| **P0-5** | **Reader 排除脚注 + Query 强补无关卡片** | [sqlite/store.go](../../internal/storage/sqlite/store.go#L323-L325)、[query.go](../../internal/pipeline/query.go#L306-L308,L384-L401) | Reader 的 `ListSectionBlocks` 过滤了 `BlockFootnote`，导致脚注锚点无法跳转定位；Query 无匹配时硬塞最多 2 张无关卡片，且限书查询连该书自己的 `_dN` 来源子页都会排除。 |
| **P0-6** | **“本书作者”被误判高风险 + 歧义迁移未开启** | [s1_card.md](../../internal/library/templates/schema/prompts/s1_card.md#L3-L4) vs [s4_wiki.go](../../internal/pipeline/s4_wiki.go#L994-L1010)、[service.go](../../internal/service/service.go#L529) | S1 产出 `"本书作者"` 与 S4 白名单 `"author"/"作者"` 冲突，普通 `endorse` 挤占 32 条高风险上下文窗口；重解析仍未开启 `AmbiguityToNeedsReview`（能力已在 [migrate.go](../../internal/anchor/migrate.go#L37-L55,L221-L249) 实现）。 |
| **P0-7** | **`Reindex` 后 S1 卡片复用依赖 `job_items`** | [s1_cards.go](../../internal/pipeline/s1_cards.go#L161-L198)、[service.go](../../internal/service/service.go#L1693-L1748) | `Reindex` 重建缓存库但不恢复 S1 `job_items` 完成记录，可能导致重索引后下一次 `build` 重新安排大量已有合法卡片的抽取任务；复用判定应回归持久化卡片、输入与血缘本身。 |

---

## 三、两轮辩论冻结的 7 条核心架构决定

### 1. 作品身份（`work_id`）与章节责任主体（Paratext / Contributor）严格分治
- **核心原则**：作品身份用于控制重复贡献，章节责任主体决定立场归属，未知归属保持未知。
- **细化处理规则**：

| 文本类型 | 证据处理 |
|---|---|
| **已确认的原著正文** | 按 `work_id` 控制同书多译本/多格式的重复贡献 |
| **译序、评注、编者导言、文集单篇** | 保留独立贡献者（`contributor`）及副文本身份（`zone`），不被 `work_id` 吞并，也不冒充原著作者立场 |
| **未知归属（Phase 3A 落地前）** | 仅可用于粗粒度抽样预算平衡，**绝不能默认认定为原著正文或等价于“独立佐证共识”**，须保留归属不确定性 |
| **用户明确要求跨译本比较** | 保留所有相关译本并列对照 |

- **硬性纠偏**：**禁止根据相同 `work_id` 自动迁移跨译本锚点**（修正 `03` 文档第 15 行“无损桥接”的过度承诺；译本间不具备逐字相同的文本位置）。同时区分“作品覆盖度（`distinct_work_count`）”与“独立佐证数”（不同作品也可能共同转述同一原始材料）。

### 2. 策展真相单源归口，消除双配置漂移
- **`curation/books.yaml`**：唯一承担书目人工覆盖（标题/作者等）、`tags[]`、`profile`、可选 `work_id` 与编译排除开关（通过一次性迁移吸收并逐步停用旧 `curation/pins.yaml` 中的 `book_overrides`）。
- **`curation/pins.yaml`**：唯一承担页面置顶（置顶属于用户策展决定，`schema/wiki.toml` 仅保留编译规则）。
- **迁移契约**：旧字段仅在一次性迁移中读取，迁移完成后停止双源读取；冲突显式报告，禁止静默覆盖。

### 3. 单一编译排除开关 `index_only: true` + 全局/局部范围分离
放弃模糊的三态 `status`，在 `curation/books.yaml` 新增单一窄语义布尔开关 **`index_only: true`**（默认 `false`）：

| 能力维度 | `index_only: true` 行为 |
|---|---|
| 解析、原典阅读、全文词法索引 | 正常 |
| 全文搜索、问答按需引用 | 允许 |
| 自动 S1 抽卡及相关向量生成 | 跳过 |
| S2 规范归并、S3 聚类、S4 自动编译及配额 | 排除 |
| 既有引用、批注、人工内容、书库可见性 | 保留，不改变 |

必须守住四条硬约束：
1. **不承诺完整语义检索**：当前节向量依赖 S1 卡片（[s1_cards.go](../../internal/pipeline/s1_cards.go#L497-L502)、[service.go](../../internal/service/service.go#L2041-L2099)），`index_only` 书籍主要依赖词法召回，界面应诚实说明；
2. **历史卡片与双语扫描隔离**：开启开关后，历史卡片不得继续进入全局统计，同时处理 [s2_concepts.go](../../internal/pipeline/s2_concepts.go#L319-L323) 全量加载文档做双语候选扫描的问题；
3. **局部 `build` 不触动全局归档**：严禁拿过滤后的 `Scope` 直接跑带全局归档逻辑的 S4（[s4_wiki.go](../../internal/pipeline/s4_wiki.go#L571-L590)）；局部 `build --book/--tag` 只更新目标书 S1 与来源页，且须解除来源页对全局地图的依赖（[s4_wiki.go](../../internal/pipeline/s4_wiki.go#L118-L130)）；
4. **明确空范围与记录实际范围**：未指定 `Scope` 与指定后匹配零本书是两个状态（后者禁止回退全库）；`query --save` 默认身份须纳入规范化问题与 `Scope`，并记录实际参与的书目集合。

### 4. 普通 Query 采用工作区私有 `qref_*` 引用，正式发布才升级为共享 `a_*` 锚点
- 否决 Query 每次命中就静默往共享 `build/anchors/` 或 SQLite `anchors` 表写入 `active` 锚点（会破坏文件真相与普通查询的只读语义）。
- 普通问答与证据篮经 `MintAnchorAt`（修完 P0-3 后）逐字校验通过的临时证据，定义为**工作区私有证据引用 `qref_*`**：
  - 由内核分配 ID，仅允许模型从本轮实际提供的证据中选择；
  - 自包含 `{qref_id, book_id, revision_id, block_id, raw_start, raw_end, exact, prefix, suffix, section_path, page_label}`（明确 UTF-8 原始字节区间），随单条 `ThreadMessage` 保存并按轮次记录范围（修复 [workspace/store.go](../../internal/workspace/store.go#L90-L108) 当前仅存字符串引用与线程级 `BookIDs`）；
  - 独立 Output 保留自身引用定位副本，避免删除 Thread 后引用失效；
  - 历史点击时校验书目、修订、块、区间及逐字原文；修订变化后不得仅凭相同 `BlockID` 自动确认；原书删除时保留摘录并提示来源已移除；
  - 仅当用户显式“沉淀为 Wiki / 正式发布”时，重新持锁校验并完成正式 `a_*` 锚点持久化后才发布页面。

### 5. 放弃 S1 主观新字段与全局 `source_tier`/单一 `year`，提前建可重建 SQLite 派生索引
- **撤回项**：撤回在 S1 新增 `salience` / `target_surface`（避免 Prompt 膨胀及重复主观判断）；否决全局 `source_tier`（一次/二次/三次文献角色取决于具体研究问题，不能由 `profile` 静态推导）与单一 `year`（原著年代与译本/再版年代含义不同，须在有可靠来源时分开保存并保留不确定性）。
- **提前建可重建 SQLite 派生索引**：建立 `cards`（摘要、章节、修订、抽取覆盖率）、`card_mentions`（词面、类型、著作候选统计）、`claims`（命题、提出者、立场、锚点）与 `card_concepts`（复用 S2/S3 已确认映射），支撑统一检索、Query 去全盘扫 JSONL、与 Inspector `观点` 展示；**但不做未经验证的自动冲突矩阵、CiTO 关系推理或书目耦合**。
- 必须守住三条约束：
  1. **文件仍是真相**：SQLite 必须能从活跃修订 JSONL、地图与策展文件完整重建，S1 更新、重解析、删除、重建与规范调整须同步失效刷新；
  2. **区分直接相关与同节相关**：不能直接 `card_concepts JOIN claims` 就把整张卡的所有命题宣称为该概念的立场（[s4_wiki.go](../../internal/pipeline/s4_wiki.go#L225-L231) 已有整卡兜底），Inspector 须将“直接相关命题”与“同节相关命题”分开，后者默认折叠；
  3. **标注模型抽取属性**：展示提出者、章节责任主体、立场、命题、原文与证据状态，`report` 不归入赞成，`refute` 须显示被反驳的具体命题。高频未匹配著作候选仅可称为“未匹配馆藏的提及候选”。

### 6. S2/S3/S4 质量优化次序与已识别全库扫描热点
- **质量次序（先修身份与过滤顺序，再做算法与评测）**：
  - S2：隔离 `concept / entity / work` 身份空间（禁同名跨类型覆盖）→ 消歧未命中/同分保留未决态 → Bleve/S2/S3/S4 共用真实 `ConceptID`（停止从名称猜 ID，修复 [bleve/index.go](../../internal/storage/bleve/index.go#L537-L542,L590-L595)）→ 书目作者/标题仅作匹配候选 → 补齐 `work` 页类型分发（修复 [s4_wiki.go](../../internal/pipeline/s4_wiki.go#L516,L585-L590,L838,L951) 硬编码遗漏）→ 用真实样本对比名称与上下文混合向量；
  - S3：按作品聚合共现并设单书饱和上限，共现与语义相似度分别归一化，互为近邻仅计一次（暂不上小库易虚高的 PMI）；`TopicID` 簇分裂合并时不凭最大重叠率强行继承；
  - S4：修复 [s4_wiki.go](../../internal/pipeline/s4_wiki.go#L265-L267) 无匹配退回全卡的污染，先做有效证据收窄再选页、拆页与抽样，同时保留单书深度概念入口。
- **已确认的全库扫描性能热点（优先于更换底层向量引擎）**：
  - [s4_wiki.go](../../internal/pipeline/s4_wiki.go#L279-L314)：卡片 × 概念全量遍历与直接证据判断；
  - [s2_concepts.go](../../internal/pipeline/s2_concepts.go#L319,L509-L513,L624-L649)：全量加载 Doc-IR、重索引全部书、$\le 5000$ 概念两两算相似度；
  - [s4_wiki.go](../../internal/pipeline/s4_wiki.go#L964-L984,L1042-L1048) & [query.go](../../internal/pipeline/query.go#L635-L665)：逐书查章节并将全库覆盖送给模型；
  - [service.go](../../internal/service/service.go#L2067-L2099) & [ui/state.go](../../ui/state.go#L352-L370)：`Reindex` 为每张卡重扫正文/脚注，桌面刷新逐书加载全部章节和锚点只为统计数量；
  - [s1_cards.go](../../internal/pipeline/s1_cards.go#L250-L275,L299-L317) & [hnsw/store.go](../../internal/storage/hnsw/store.go#L376-L397)：S1 每节重写整书 JSONL、大规模带过滤检索 `k=graph.Len()` 拉全表。

### 7. 桌面端克制守则与轻量证据篮（Evidence Pinboard）
- **布局红线**：最小窗口 `1080px` 下，主侧栏 `232px` + Inspector `260px` + Reader 目录 `224px` 后正文仅剩约 `364px`（尚未扣边框与左右 `36px` 内边距），**绝不新增常驻侧栏**，也不把五舱塞进 `460px` 命令面板弹窗。
- **研究连续性优先**：打通“全文发现直达原文 → 上下章/脚注/阅读位置恢复/前进后退 → 保留证据 → 基于所选证据提问 → 返回研究现场”。
- **轻量证据篮（Phase 3B）**：复用 Inspector 或临时抽屉，不增一级导航或复杂文件夹，仅承担 4 个动作：**加入、移除、回看原文、基于选择提问**。其中“仅基于所选证据”必须成为严格检索契约：
  - 不额外召回全库 Wiki、卡片或语义邻居；
  - 仅按需读取所选原文必要上下文并明确展示扩展范围；
  - 证据不足即明确回答不足，失效证据先提示不静默替换；
  - 与 `qref_*` 共用定位和校验机制。

---

## 四、内核 8 项与桌面端 9 项最终裁决矩阵

### A. 内核层（8 项）

| 原议题 | 理论来源 | 联合裁决 | 最终收敛做法 |
|---|---|---|---|
| 1. 作品身份（`work_id`）与副文本/贡献者归属 | IFLA LRM 聚合体、TEI P5 | **强采纳** | 2B 引入可选 `work_id`（仅粗粒度预算平衡），3A 解析/IR 补全副文本 `zone`、章节 `contributor` 与多作者解析；禁止跨译本自动迁锚。 |
| 2. 主题标引权重与跨书平衡 | ISO 5963 主题分析原则 | **简化改造** | 不加 S1 `salience`；改用可观测信号（直接断言 + 标题摘要 + 单书饱和上限）与修复 S3 双算、S4 先收窄再拆页；暂不上 PMI。 |
| 3. 规范控制、SKOS `BT/NT` 与领域向量 | FRAD/FRSAD、W3C SKOS、Hjørland 领域分析 | **简化改造** | 先修实体类型隔离、消歧未决态、Bleve/S2 ID 统一与 `work` 分发；书目作者/标题仅作候选匹配；`BT/NT` 延后且首期仅限人工确认 1 跳；上下文向量须实测对照再切。 |
| 4. 全局文献层级（`source_tier`）与单一年代 | 一次/二次/三次文献理论 | **否决原方案** | 否决全局 `source_tier` 与单一 `year`；改在有可靠来源时区分保存作品年代/版本出版年并保留来源不确定性，文献角色在具体研究问题中判断。 |
| 5. CiTO、书目耦合、共被引与冲突矩阵 | CiTO、科学计量学、RLG Conspectus | **大幅延后** | 仅提前建可重建 SQLite 卡片/主张/提及派生索引，并在 3B 展示“未匹配馆藏的高频提及著作候选”；延后 CiTO、书目耦合、共被引与自动冲突矩阵，防止制造伪知识。 |
| 6. 统一检索、参考咨询与 Query 即时铸锚 | Bates 采莓模型、ALA RUSA Reference Interview | **简化改造** | **2B 即提前统一 Search 与 Query 的原典召回与 Scope 契约**（共享候选与融合，消费端保留段落多样性差异）；Query 删无关补足、用工作区私有 `qref_*` 即时逐字校验；参考咨询先做本地索引轻量范围提示。 |
| 7. 活跃度分级、策展事务与健康审计 | CREW 闭架分级、档案固定性 | **简化改造** | 三态 `status` 收敛为单一 `index_only` 布尔开关；`books.yaml` + `pins.yaml` 单源归口；复用已有 `ResolveNeedsReviewAnchor` 补全拒绝/回链；Lint 按“存储一致性 / 知识完整性 / 条件语义审计”三层重构。 |
| 8. 大馆藏存储与构建热点优化 | 大规模数字图书馆工程 | **强采纳** | 优先消除已确认的全库扫描热点（S4 卡片×概念全扫、每页重查全库覆盖、S2 全量重载 Doc-IR、书库刷新逐书查全量章节/锚点、S1 批量检查点），再优化 HNSW 批量替换与过滤检索。 |

### B. 桌面端（9 项）

| 原议题 | 理论来源 | 联合裁决 | 最终收敛做法 |
|---|---|---|---|
| 1. Bento-Box 全局分舱发现面板 | Blacklight / VuFind 发现层 | **合并简化** | `Cmd/Ctrl+K` 保持快速跳转，回车进入独立完整分组搜索结果页（直达原典高亮），不往 460px 弹窗塞五舱。 |
| 2. 书库分面、Focus Scope 与书籍档案 | OCLC FAST 分面导航 | **强采纳** | 复用现有书库视图（可折叠分面、始终可见/可清除的 Scope 药丸、按需打开的书籍档案与 `index_only`/真实覆盖率）。 |
| 3. Authority Browse 独立浏览页 | OPAC Authority Browse | **延后** | 先融入 Wiki 类型筛选与搜索分组，不增一级导航。 |
| 4. Inspector 空壳填实 + 精读手感 + 语义邻架 | IFLA Explore、Unsworth 学术原语 | **强采纳（拆分）** | 2B 填实真 `反链`、Reader 脚注/精确滚高亮/上下章/书内搜/阅读位置与前进后退（保持原始 `BlockID`）；3B 填实真 `观点`；“异见语义邻架”单列延后验证。 |
| 5. 多实例 Tab 与双栏对读 | 数字人文 Compare Editions / Synoptic Reading | **延后** | 4+ 再重构多实例状态树；前置期用返回历史、阅读位置恢复与证据篮临时对照满足核心需求。 |
| 6. Reference Interview + 多轮 + Pearl Growing | ALA RUSA、Bates 采莓 | **合并简化** | 优先做多选 Scope 芯片、基于选中原文/证据篮继续提问、保留轮次范围；不做强制多轮盘问。 |
| 7. Wiki 真入链/TOC + LibGuide + 研究档案夹 | LibGuides、Pirolli & Card 意义建构循环 | **合并简化** | 2B 补齐真入链与 TOC；3B 落轻量**证据篮（Evidence Pinboard）**；4+ 升级为多页结构化产出与 LibGuide。 |
| 8. 可视化规范策展、失锚队列与 Conspectus 看板 | 规范维护、Conspectus | **合并简化** | 在 Health 中提供可操作的待复核锚点与策展纠偏队列（修复 Map 写坏 `merges.yaml`）；暂不做重型馆藏评估仪表盘。 |
| 9. 知识地图图例、分面与三视角 | 引文网络、SKOS 导航 | **延后** | 近期仅补图例并修复 `semantic` 边误归入 `wikilinkEdges` 的分类错乱（[map_view.go](../../ui/views/map_view.go#L167-L182)）；三视角等关系数据可靠后再做。 |

---

## 五、收敛后的字段取舍与分阶段实施路线图

### 1. Phase 2B 前的字段取舍（反对过度预留）

| 字段 | 裁决 | 理由 |
|---|---|---|
| `tags[]` | **2B 实施** | 已有明确的分类、过滤与书架消费端 |
| `profile` | **2B 实施** | 已有架构决策，保持可选 |
| `index_only` | **2B 实施** | 窄语义编译排除开关，解决噪音书问题 |
| `work_id` | **2B 可选实施** | 仅在同阶段实际接入作品分组与去重时落地 |
| `contributors[]` / `Section.Zone` | **3A 随解析改造实施** | 优先由解析/IR 层提供，避免与现有 `Author` 形成两套人工真相 |
| `translator` / `BT/NT` / 关系边 | **延后** | 译者作为贡献者角色处理；词表关系待 4+ 按需验证 |
| 全局 `source_tier` / 单一 `year` / 三态 `status` | **否决** | 认识论或语义边界不成立，易制造长期契约负担 |

### 2. 分期里程碑

| 阶段 | 核心交付与验收门槛 |
|---|---|
| **Phase 0：止血与信任修复** | 完成 **P0-1 ~ P0-7** 全部核验修复及现有并行工作树验收。**门槛**：人工编辑永不静默丢失、失效证据绝不显示为绿色有效、脚注可定位、无关问题不获伪依据。 |
| **Phase 1：真实质量与规模基线** | 在原解析对比评测之外，补齐下方 9 类知识质量与大库性能基线，**用实测数据而非直觉裁定后续算法改动**。 |
| **Phase 2A：可靠事务与消热点** | 落地 `revisions.json` v2 事务、S1 批量检查点、失效传播，并消除 S2/S4/Reindex/桌面刷新的全库重复扫描热点。 |
| **Phase 2B：单主书库与统一发现（首个完整用户版）** | `books.yaml`（`tags` / `profile` / `index_only` / 可选 `work_id`）+ `pins.yaml` 单源置顶；**提前统一 Search 与 Query 原典召回** + 严格 `Scope`；桌面落分组全文搜索直达原文、书库分面与可见 `Focus Scope`、真实入链与反链、Reader 脚注/上下章/阅读位置与前进后退。 |
| **Phase 3A：结构化原典与责任归属** | `parser` 插件与 `Block.Locations`；由解析/IR 层提供副文本 `zone`、多贡献者、脚注与章节角色；落段落级独立批注（基于修好后的 `MintAnchorAt` 与保留原始 `BlockID` 的 Reader 渲染）。 |
| **Phase 3B：知识质量与研究积累** | S1 按章节责任主体归因；S2 实体隔离与 ID 统一；S3 作品归一化；S4 先收窄有效证据再拆页抽样；可重建 SQLite 卡片/主张/提及索引；桌面落 **轻量证据篮（4 动作 + 严格的“仅基于所选证据问答”契约）**、工作区私有 `qref_*`、真实 Inspector `观点` 列表、可选范围提示与未匹配著作提及候选。 |
| **Phase 4+：高阶研究与产出** | 基于证据篮的多页结构化产出与导出前核验、原页图像对照、多实例 Tab 与双栏对读、人工确认 1 跳 `BT/NT`、可靠引文网络与多视角地图。 |

### 3. Phase 1 最小质量与规模基线评测表

| 评测场景 | 关键验收指标 |
|---|---|
| 译者序与原作者立场冲突 | 责任主体归属正确率 |
| 同作品三个译本 | 虚假独立共识出现次数 |
| 同名异义跨领域 | 错误合并率、错误召回率 |
| 大书与小书讨论同题 | 独立作品证据召回率 |
| 反驳、转述、反讽 | 立场倒置率 |
| `preview` 未覆盖原文 | 错误宣称知识空白次数 |
| 无关问题 | 无依据回答比例 |
| 同段重复引文及脚注 | 精确回源成功率 |
| 人工编辑后重编、重索引 | 人工内容及引用保留率 |
| 大库性能实测 | 实际记录章节数、块数、概念数、卡片数、维度、过滤选择率下的构建/检索/重建/桌面刷新耗时 |

---

## 六、源码事实核查与透明纠偏记录

为确保后续决策建立在准确事实上，记录第 1 轮初步分析中经 Codex 复核并由我方二次核验后撤回或修正的判断：

| 原初步判断 | 源码核实结果与修正 |
|---|---|
| 缺失 `ResolveAnchorReview` | **已实现**：[service.go](../../internal/service/service.go#L1368-L1483) `ResolveNeedsReviewAnchor` 已含库锁与回滚，桌面 [ui/app.go](../../ui/app.go#L1060-L1079) 已接入；缺的是拒绝路径与复核后回链同步。 |
| `--force` 在 S1 未生效是 Bug | **撤回**：[cmd/ardea/main.go](../../cmd/ardea/main.go#L409) 明确定义为 `Force full Wiki recompilation`；强制重抽卡应另设明确操作并提示成本。 |
| HNSW 每次 Upsert 都重建 | **修正**：[hnsw/store.go](../../internal/storage/hnsw/store.go#L271-L303) 仅在覆盖已有 ID 或命中删除时重建，新增节点直接插入。 |
| `work` 降级后跳过子页和归档 | **修正**：[s4_wiki.go](../../internal/pipeline/s4_wiki.go#L431-L437) 降级后会走 `concept` 流程；真问题是新增 `work.toml` 后 `:516,585-590,838,951` 硬编码遗漏。 |
| S2 完全没有语境 | **修正**：[s2_concepts.go](../../internal/pipeline/s2_concepts.go#L258-L266,L375-L407) 已收集最多 3 书摘要供 LLM 判定；缺陷在向量只编裸名及同名词预处理。 |
| S4 自动选页只看频率 | **修正**：[s4_wiki.go](../../internal/pipeline/s4_wiki.go#L203-L235,L331-L373) 已计算直接证据数再按卡片数排序，缺的是独立作品维度。 |
| `lint --deep` 只看 8 个转折词 | **补充**：另有 `--counterfactual` 独立审计路径（[lint.go](../../internal/pipeline/lint.go#L514-L518)、[lint_counterfactual.go](../../internal/pipeline/lint_counterfactual.go#L15-L49)）。 |
| `pins.yaml` 是死配置 | **补充**：`PinnedPages`/`HiddenNodes` 无消费者，但 `BookMeta` 已用于导入覆盖（[service.go](../../internal/service/service.go#L418-L431)）。 |
| 桌面刷新逐书扫描卡片 JSONL | **修正**：[ui/state.go](../../ui/state.go#L352-L370) 实际逐书加载全部章节与锚点；卡片索引主要服务 Query 与观点查询。 |
| Viva 仍锁定 `v0.6.0` | **修正**：`AGENTS.md` 说明已落后，[go.mod](../../go.mod#L13) 当前为 `v0.7.1`。 |

---

## 七、延伸参考资料

1. **IFLA Working Group on Aggregates** — *Final Report of the Working Group on Aggregates*（增补型聚合体、表达式集合与编者聚合作品模型）。
2. **TEI Consortium** — *TEI P5: Guidelines for Electronic Text Encoding and Interchange*（`<front>` / `<body>` / `<back>` 副文本与文本结构划分）。
3. **ISO 5963:1985** — *Documentation — Methods for examining documents, determining their subjects, and selecting indexing terms*（已撤销标准，仅作为主题分析中“偶发提及 vs. 实质论述”方法论参考）。
4. **Birger Hjørland & Hanne Albrechtsen (1995)** — *Toward a New Horizon in Information Science: Domain-Analysis*（领域分析与“关于性（Aboutness）”的语境依赖）。
5. **W3C** — *SKOS Simple Knowledge Organization System Reference*（区分直接层级关系与传递闭包）。
6. **SPAR Ontologies** — *CiTO, the Citation Typing Ontology*（显式引用关系与引用意图本体）。
7. **Marcia J. Bates (1989)** — *The Design of Browsing and Berrypicking Techniques for the Online Search Interface*（采莓模型与演进式探索检索）。
8. **ALA RUSA** — *Guidelines for Behavioral Performance of Reference and Information Service Providers*（参考咨询面谈与范围澄清）。
9. **John Unsworth (2000)** — *Scholarly Primitives: what methods do humanities researchers have in common, and how might our tools reflect this?*（学术工作流七大原语）。
10. **Peter Pirolli & Stuart Card (2005)** — *The Sensemaking Process and Leverage Points for Analyst Technology as Identified Through Cognitive Task Analysis*（信息觅食与意义建构双循环）。
11. **University of Washington Libraries** — *Source Types: Primary, Secondary, and Tertiary Sources*（文献证据层级对研究问题的依赖性）。

---

## 八、实施验收记录（Waves S0–S4）

上述路线图已按 Wave S0 → S4 依次落地并通过全量构建与交叉编译门禁（`make check && make check-cross`）：

1. **Wave S0（信任止血与安全）**：修复人工编辑保护、`Query` 引文白名单与范围外透明提示、`Lint` 孤立/待核实/未引断言检查及安全卫生基线。
2. **Wave S1（知识质量与大库基线）**：落地 [quality_baseline_test.go](../../internal/eval/quality_baseline_test.go) 10 项确定性基线测试及大库规模基准。
3. **Wave S2（单主书库与统一发现）**：完成单源策展自动迁移（`books.yaml` / `pins.yaml` / `taxonomy.yaml`）、`index_only`、`work_id` 采样平衡、统一加权 RRF 检索、`ListBookStats` / `ListSectionFootnotes`；桌面端上线分组全文检索页、Wiki 真入链与 H2 TOC、Reader 脚注/BlockID 精确定位/上下章/阅读位置与前进后退、Library 书籍档案/书架/删书与重解析、Health `needs_review` 核验队列。
4. **Wave S3（归属精度、派生索引与证据板）**：
   - 内核：实现 EPUB 多创作者/贡献者与 `ClassifySectionZone` 副文本归属、`work` 页型、同义词多数投票与短 ID 消歧、S3 按作品饱和去重与 `TopicID` Jaccard 稳定性、SQLite 可重建 `cards`/`claims`/`card_mentions`/`card_concepts` 索引、`PreflightQuery` / `VerifyQueryRef` / `PromoteQueryRefsAndSaveNote` 与 `SelectedEvidence` 严格证据问答。
   - 桌面：上线 Inspector `观点`（区分直接命题与折叠同节非直接命题）与 `证据板`（钉入/排序备注/实时核验/仅基于证据板提问）、Thread 多选范围芯片/前置探测/`qref_*` 引用芯片与保存笔记晋升、Reader 段落直达提问与 Health 未收著作候选列表。
5. **Wave S4（研究综合、双栏对照与 SKOS BT/NT）**：
   - 内核：支持证据板驱动 `md`/`outline` 产出与 `QueryRef` 核验、`topic.toml` 馆藏接地阅读路径、人工确认 1-hop SKOS `relations` 持久化与 `Search`/`Query` 窄扩展。
   - 桌面：上线 Outputs 证据板生成综述/大纲与核验状态（按用户优先级延后繁重 PPT 编辑/翻页功能）、多实例文档标签页与 Reader `v.Splitter` 双栏对照精读、三视图知识地图（共现网 / 层级主题 BT/NT / 著作与提及对话网）及 SKOS 人工关系编辑；同步更新 [AGENTS.md](../../AGENTS.md) 与架构文档。
