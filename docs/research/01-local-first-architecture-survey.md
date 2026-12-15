# 个人单机、本地优先“Agent + 按需 LLM-Wiki”图书馆架构调研

## 结论与推荐架构

本场景的关键不是把 5000 万字“预先理解完”，而是建立一个**可重建的检索底座 + 不可丢失的原文与人工知识层 + 按查询逐步增加语义结构的派生层**。最合适的形态不是传统 Wiki、向量库或 GraphRAG，而是一个“小型文本操作系统”：原文和锚点是内核事实，全文/向量索引是缓存，体裁知识是带证据的插件化派生物，Wiki 页面只是按需生成的视图。

本报告用三个标签区分结论性质：**[已验证]** 表示由规范、项目文档或研究支持；**[设计建议]** 表示针对本场景的工程方案；**[待实验]** 表示应由你的 50 本藏书实测后决定的参数或能力。

### 推荐的默认栈

| 层 | 默认选择 | 原因与工程判断 |
|---|---|---|
| 原始文件与版本 | 普通文件系统 + SHA-256 内容寻址 | **[设计建议]** 不需要对象存储；50 本书的规模用目录和哈希即可，源文件永不原地覆盖 |
| 权威元数据/人工知识 | SQLite `core.sqlite` | **[设计建议]** 单文件、事务、备份简单；人工层与派生层可以物理分离 |
| 可重建派生数据 | SQLite `derived.sqlite` | **[设计建议]** FTS、解析段落、候选实体、LLM 卡片均可删除重建 |
| PDF/EPUB 解析 | Docling 为主，格式原生解析器为退路 | **[已验证]** Docling 当前支持 PDF、EPUB、纯文本等，并提供阅读顺序、布局、表格、OCR 与 lossless JSON；代码 MIT。其 PDF 流程可利用页面分隔线辅助多栏阅读顺序。citeturn944879view3turn883829search1turn883829search2 |
| 中文词法 | `jieba-rs`/自定义词典 + FTS5 预分词字段 | **[已验证]** `jieba-rs` 为 MIT，2026 年仍有更新；Tantivy 官方也明确列出 `tantivy-jieba`、`cang-jie` 作为中文 tokenizer 方案。citeturn659409search5turn659409search24turn944879view2 |
| 第一阶段全文检索 | 首选 SQLite FTS5；达到复杂查询瓶颈后切 Tantivy | **[设计建议]** FTS5 足以覆盖 50 本书；Tantivy 是嵌入式 Rust 库而非搜索服务器，MIT，支持 BM25、phrase、incremental indexing 和第三方中文 tokenizer。citeturn944879view2 |
| 语义向量 | USearch 单文件索引 | **[已验证]** USearch 是嵌入式、Apache-2.0、单文件取向的向量检索库，2026 年仍持续发布。citeturn944879view1turn327792search6 |
| 极简备选向量 | `sqlite-vec` | **[已验证]** 极小、纯 C、无依赖、直接嵌入 SQLite，但项目自己明确标记为 pre-v1，接口可能破坏性变化；2026 年新 ANN 功能仍处于 alpha，因此不建议把不可重建数据绑定到它。citeturn944879view0turn222120search2 |
| Embedding | BGE-M3，**只给导航节点/热点段落做 embedding** | **[已验证]** BGE-M3 支持 100+ 语言、dense/sparse/multi-vector 和最长 8192 token，1024 维；模型卡为 MIT。citeturn327792search0turn108290academia37turn384252search0 |
| 精排 | 默认关闭；困难查询对 top 20–50 启用 `bge-reranker-v2-m3` | **[已验证]** 该模型是多语 cross-encoder，模型卡为 Apache-2.0。citeturn327792search16turn384252search2 |
| Agent 接口 | MCP + 同一套内部 CLI command bus | **[已验证]** 2026-07-28 MCP 稳定规范支持 tools/resources、结构化输出，并将工具 Schema 提升至完整 JSON Schema 2020-12。citeturn619213search1turn619213search2 |

这里**不建议一开始引入 Tantivy**。SQLite FTS5 配合“预分词字段 + CJK bigram 影子字段 + alias 字段”已经能解决最重要的中文问题，工程上只有一个数据库库依赖。只有当你需要复杂 phrase/proximity、海量候选或 FTS5 索引调优困难时，再把全文索引替换为 Tantivy；它应始终是可重建副本，而不是权威存储。Tantivy 本身是库而非 Elasticsearch 式服务器，因此仍符合“拒绝重型中间件”的约束。citeturn944879view2

整体数据流建议如下：

```text
            PDF / EPUB / MD / TXT
                     │
                     ▼
            ┌─────────────────┐
            │ Source CAS      │  原文件 + SHA256
            └────────┬────────┘
                     │
                     ▼
          ┌───────────────────────┐
          │ Parser / Normalizer   │
          │ Docling + native path │
          └───────────┬───────────┘
                      │
          ┌───────────┴─────────────┐
          ▼                         ▼
 Canonical Text Stream        Layout/Page Evidence
 immutable per revision       bbox/page/footnote/etc.
          │                         │
          └───────────┬─────────────┘
                      ▼
             Stable Anchor Layer
       quote + context + position + hash
                      │
          ┌───────────┼──────────────┐
          ▼           ▼              ▼
    lexical FTS    nav embeddings   Lens cache
    seg/bigram     section-level    typed schemas
          │           │              │
          └───────────┴──────┬───────┘
                             ▼
                     Retrieval Kernel
             query → fuse → verify → expand
                             │
            ┌────────────────┼────────────────┐
            ▼                ▼                ▼
          CLI/MCP       attribution       Wiki materializer
                            check            cache/view
```

其核心原则是：**原文不是 Wiki 的输入缓存，而是永久事实层；Wiki 不是数据库，而是查询结果的一种可失效视图；图关系不是检索真相，而是带证据、可重建的导航辅助。**

## 微内核、关系模型与版本化 Schema

微内核应该只包含那些无论处理小说、神学还是工具书都成立的概念。**[设计建议]** 不变底座限定为六类对象：`DocumentRevision`、`TextSpan`、`Anchor`、`Actor/Entity`、`Assertion`、`Evidence`。诸如“命题”“宗派”“母题”“史观”都不进入内核枚举本体，而由 Lens 定义。这样才能避免今天为历史加一个字段、明天为神学再加二十个自由 JSON 键，最终无法迁移。

推荐把人工层与机器层物理分开：

```text
library/
  source/
    sha256/...
  db/
    core.sqlite          # 人类受保护；备份对象
    derived.sqlite       # 随时可 rm && rebuild
  index/
    vectors.usearch      # 可重建
    tantivy/             # 可选；可重建
  schemas/
    core/
    lenses/
  materialized/
    wiki/                # 可全部删除
```

`core.sqlite` 只存用户确认的别名、批注、纠错、书目元数据、人工关系和 pin 住的 Wiki 内容；`derived.sqlite` 存解析结果、机器候选、LLM 摘要、自动主题、向量映射及检索统计。SQLite WAL 是官方支持的单机并发模式；如果核心数据需要抵抗掉电，`synchronous=FULL` 比 `NORMAL` 提供更强的 commit durability，而派生库可以使用更激进设置，因为它可重建。citeturn619213search8turn619213search9

### 核心关系表

**[设计建议]** 数据模型不采用“任意节点 + 任意 edge JSON”，而采用少量稳定关系和类型化 Lens payload：

```sql
document(
  doc_id TEXT PRIMARY KEY,
  canonical_title TEXT,
  work_id TEXT,
  genre TEXT CHECK(genre IN
    ('humanities','history','theology','fiction','reference')),
  protected INTEGER NOT NULL
);

source_revision(
  revision_id TEXT PRIMARY KEY,
  doc_id TEXT NOT NULL,
  source_sha256 TEXT NOT NULL,
  parser_id TEXT,
  parser_version TEXT,
  created_at TEXT
);

text_span(
  span_id TEXT PRIMARY KEY,
  revision_id TEXT NOT NULL,
  parent_span_id TEXT,
  kind TEXT CHECK(kind IN
    ('book','part','chapter','section','paragraph','note','table','line')),
  ordinal INTEGER,
  canonical_text TEXT,
  text_sha256 TEXT
);

anchor(
  anchor_id TEXT PRIMARY KEY,
  span_id TEXT NOT NULL,
  exact TEXT NOT NULL,
  prefix TEXT,
  suffix TEXT,
  char_start INTEGER,
  char_end INTEGER,
  page_no INTEGER,
  bbox_json TEXT,
  context_hash TEXT,
  normalization_version INTEGER NOT NULL,
  anchor_status TEXT CHECK(anchor_status IN
    ('exact','relocated','ambiguous','orphaned'))
);

entity(
  entity_id TEXT PRIMARY KEY,
  entity_type TEXT NOT NULL,
  canonical_name TEXT NOT NULL
);

entity_alias(
  entity_id TEXT,
  alias TEXT,
  language TEXT,
  edition_scope TEXT,
  confidence REAL,
  provenance TEXT,
  PRIMARY KEY(entity_id, alias, edition_scope)
);

assertion(
  assertion_id TEXT PRIMARY KEY,
  lens_type TEXT NOT NULL,
  schema_id TEXT NOT NULL,
  subject_id TEXT,
  predicate TEXT NOT NULL,
  object_text TEXT,
  actor_id TEXT,
  stance TEXT,
  scope_span_id TEXT,
  payload_json TEXT NOT NULL,
  machine_generated INTEGER NOT NULL
);

evidence_link(
  assertion_id TEXT,
  anchor_id TEXT,
  role TEXT CHECK(role IN
    ('supports','attacks','defines','attributes','illustrates','mentions')),
  confidence REAL,
  PRIMARY KEY(assertion_id, anchor_id, role)
);
```

这仍然允许 JSON，但 JSON 只是**有 Schema ID 的序列化 payload**，不能自由生长。MCP 目前已采用 JSON Schema 2020-12；该规范支持 `$defs`、组合 Schema 和 `unevaluatedProperties`，因此可以把每个 Lens 的允许字段锁死。citeturn619213search1turn619213search5turn619213search6

例如“命题 Lens”版本化 Schema：

```json
{
  "$id": "urn:library:lens:proposition:1.2.0",
  "$schema": "https://json-schema.org/draft/2020-12/schema",
  "type": "object",
  "required": ["claim", "speaker_role", "polarity"],
  "properties": {
    "claim": {"type": "string"},
    "speaker_role": {
      "enum": ["author", "quoted_actor", "narrator", "character", "editor", "unknown"]
    },
    "polarity": {
      "enum": ["asserts", "denies", "questions", "reports", "concedes"]
    },
    "target_claim_id": {"type": ["string", "null"]},
    "qualifier": {"type": ["string", "null"]}
  },
  "unevaluatedProperties": false
}
```

升级规则应使用 **Schema migration 而不是 prompt migration**。`1.x → 1.y` 只能新增可选字段或枚举兼容项；结构语义变化则创建新 major schema，同时保留旧记录和 migration function。**[设计建议]** 每条机器记录额外保存 `producer_model`、`prompt_hash`、`source_revision`、`schema_id`，这样模型更换后可以知道“哪些推断需要重算”，而不是把全部知识库重新生成。

这比纯图模型更适合本场景，因为论证关系和小说叙事并非稳定的二元事实。Argument Mining 文献长期把 claim、premise、support/attack 看成不同结构，并指出自然语言推理结构自动抽取本身就是困难任务；因此不能把一个自动生成的 `A --SUPPORTS--> B` 当成事实数据库。citeturn990723search4turn990723search10

## 混合召回与冷启动跨书发现

### 中文两字词不能依赖 FTS5 trigram

**[已验证]** SQLite 文档明确说明：FTS5 `trigram` tokenizer 的 full-text query 对**少于三个 Unicode 字符的 substring 不匹配任何行**。因此，“恩典”“圣灵”“自由”“理性”之类的两字词确实是结构性漏检，不是调 BM25 参数能解决的问题。LIKE/GLOB 在无法利用 trigram 时还可能退回线性扫描。citeturn222120search1turn222120search3

**[设计建议]** 不要改成“只用中文分词”，而应建立四个并行 lexical lane：

```text
L1 exact/raw phrase      原文精确串
L2 segmented BM25        jieba-rs + 用户词典
L3 CJK bigram shadow     所有重叠汉字二元组
L4 aliases/names         译名、旧译、简称、拉丁/英文原名
```

比如原文：

```text
奥古斯丁讨论自由意志
```

索引字段可以是：

```text
seg:    奥古斯丁 讨论 自由意志
bi:     奥古 古斯 斯丁 讨论 自由 由意 意志
alias:  Augustine Augustinus 奥斯定 圣奥古斯丁
```

这里 bigram 字段**不是用户可见正文**，只是人工生成 token 串，再交给 `unicode61` 做普通 token indexing。这样“自由”无需 trigram 即可命中，而且不要求写 FTS5 C extension。对三字以上 substring 仍可保留 trigram 作为最后一个 recall lane，但不要将它作为主中文 tokenizer。SQLite FTS5 官方也提供 custom tokenizer API，因此如果未来愿意承担编译部署复杂度，可以把预分词迁到 tokenizer 层。citeturn222120search1turn222120search46

### 高频词、译名与语义检索

**[设计建议]** 查询流程应先判断“查词”还是“查概念”，而不是所有查询都 embedding：

```text
query
  ├─ normalize unicode / punctuation
  ├─ alias lookup
  ├─ lexical:
  │    exact + phrase + segmented + bigram + metadata
  ├─ semantic:
  │    section/chapter embedding, optionally passage embedding
  ├─ RRF fusion
  ├─ diversity caps: max N hits / book / chapter
  └─ optional cross-encoder rerank
```

RRF 特别适合这里，因为 lexical BM25、alias exact 和 dense cosine 的原始分数不可直接比较；RRF 只依赖各 lane 的名次。其原始论文就是用于融合多个不同检索系统的 ranked list，并在论文实验中优于大多数单一排序。citeturn108290search36turn108290search1

高频词不宜简单 stopword 化。例如“恩典”“阶级”“国家”“自由”可能在一本书中高频，却正是研究对象。**[设计建议]** 更稳妥的规则是：

1. 保留所有词用于 recall；
2. BM25/IDF 自然抑制 corpus-wide 高频词；
3. 对查询中 IDF 极低的词降低 fusion 权重，而非删除；
4. 引入 phrase/proximity 和字段权重；
5. 每本书 top-k 限额，避免某一本高频书淹没结果；
6. alias exact 和标题匹配给予独立 lane，不与普通词频竞争。

译名问题应建立**版本/领域可限定的 alias 表**，例如 `Augustine → 奥古斯丁 / 奥斯定 / 圣奥思定`；检索扩展只扩成同一 `entity_id` 下的别名，不让 LLM 临时自由改写。这样可以同时处理港译、台译、旧译和宗教传统差异。**[待实验]** alias expansion 的候选上限建议从 4–8 个开始，否则人名较多的历史书会造成 query drift。

Dense embedding 应承担“词面不存在但概念近似”的 recall，而不是取代全文索引。BGE-M3 的设计本身同时覆盖 dense、sparse、multi-vector，且支持中文与较长输入；但中文检索研究也显示 dense retriever 的跨领域泛化并非自动可靠，因此 lexical+dense hybrid 更稳妥。citeturn327792search0turn108290academia37turn108290search31

**小说隐喻是无法保证解决的边界。** “白鲸象征执念”这种问题，正文可能从未出现“执念”；仅靠 lexical 无法召回，generic embedding 也未必把象征关系编码正确。**[设计建议]** 小说 Lens 应逐步积累 `motif card`，但只在用户查询、阅读批注或热点章节首次触发时生成。这种关系属于**解释性候选**，必须明确标成 `interpretive_hypothesis`，不能提升为原文事实。没有读取正文或人工解释，系统无法可靠保证发现隐喻。

### 低 Token 冷启动导航图

完全零预处理不可能提供可靠跨书“隐性关联”；至少必须读取书名、目录或部分正文。RAPTOR 等研究说明，多层摘要确实能改善长文档整体检索，但它需要先聚类和摘要所有 chunk，恰好违背本场景希望避免全量 LLM 预计算的约束。citeturn125468academia12

**[设计建议]** 冷启动只建一个非常薄的 `navigation graph`：

```text
Book
 └─ Chapter/Section node
      ├─ title
      ├─ deterministic top terms
      ├─ named entities / aliases
      ├─ 1 embedding
      └─ optional 80–150 token capsule
```

Capsule 不需要读整章。第一版可以输入：

```text
章节标题
+ 前 1200–1500 字
+ 后 600–1000 字
+ TF-IDF/关键词前 20
+ 若干代表段落
```

然后只生成：

```json
{
  "themes": ["自由意志", "原罪"],
  "named_concepts": ["奥古斯丁"],
  "questions": ["人的意志是否能独立趋善？"],
  "scope_note": "章节主要讨论……"
}
```

这种“选择少量代表上下文，而不是递归压缩全 corpus”的方向与近期 topic-description 研究中 selective-context summarisation 的经验一致；该研究发现选择少量代表材料在其实验中往往比层层压缩更稳定。citeturn125468search4turn125468search17

跨书边只在**两节点 lexical overlap、alias overlap 或 embedding similarity 达阈值**时创建 candidate edge：

```text
chapter A ──candidate_related──> chapter B
          evidence:
            shared_terms = [...]
            shared_entities = [...]
            cosine = ...
            status = machine_candidate
```

不让 LLM 直接发明“有关系”。只有当 Agent 真正沿这个边探索时，再读取双方正文并生成“为什么相关”的证据化 materialization。这是把昂贵语义理解推迟到访问时，而不是让冷启动承担它。

## 稳健锚点、解析迁移与 PDF 漂移

W3C Web Annotation 已经提供了两个重要原语：`TextPositionSelector` 使用字符位置，速度快但对文本修改脆弱；`TextQuoteSelector` 保存 `exact` 以及可选的 `prefix`/`suffix`，能用文本内容重新定位。W3C 文档明确指出 position selector 对资源修改很脆弱，而 quote selector正是内容寻址式替代。citeturn222120search8turn222120search22

实际系统也不应只用其中一个。Hypothesis 的 PDF anchoring 实现目前就是先尝试 position，验证 quote 是否仍匹配；失败后再使用 quote 和位置提示寻找候选，并结合 prefix/suffix 上下文。citeturn536536search1

**[设计建议]** 每个 anchor 存四层信息：

```json
{
  "revision": "sha256:...",
  "position": {"start": 173204, "end": 173248},
  "quote": {
    "exact": "……",
    "prefix": "前文约 64–160 字",
    "suffix": "后文约 64–160 字"
  },
  "structural": {
    "chapter_path": ["第三章", "第二节"],
    "page": 137,
    "bbox": [72.1, 183.0, 493.2, 231.8]
  },
  "fingerprint": {
    "exact_hash": "...",
    "left_simhash": "...",
    "right_simhash": "...",
    "normalizer": "zh-text-v3"
  }
}
```

迁移到新解析版本时按以下顺序 resolver：

```text
position exact match
        │ fail
        ▼
exact quote + prefix/suffix exact
        │ fail
        ▼
exact quote, nearest old position / same chapter / same page
        │ ambiguous
        ▼
context fingerprint similarity
        │
        ▼
bounded fuzzy quote match
        │
        ├─ one high-confidence candidate → relocated
        ├─ several candidates          → ambiguous
        └─ none                        → orphaned
```

重要的是**宁可 orphan，也不要错误重挂**。Hypothesis 在真实实践中已经暴露这一精度/召回权衡：fuzzy quote 可以在文本变化后重新定位，但也可能找到语义不相干的相似片段；其维护者明确指出不存在同时最大化 recall 和 precision 的简单规则。citeturn536536search0turn536536search23

因此 **[设计建议]** 自动迁移必须有门槛，例如：

```text
quote exact             +0.45
prefix exact            +0.15
suffix exact            +0.15
same chapter            +0.08
relative position close +0.05
context fingerprint     +0.12
--------------------------------
>= .90 auto-relocate
.70-.90 ambiguous
< .70 orphan
```

这些权重是 **[待实验]**，不能作为通用常数。

对于双栏和密集脚注，必须同时保存**逻辑文本顺序与物理位置**。Docling 当前 PDF pipeline 提供 layout、reading order，以及利用可见横/竖分隔线辅助排序的选项；但没有任何 parser 能保证所有古籍扫描、特殊排版和脚注都正确。因此解析错误本身要成为可见状态，而非被 canonical text 隐藏。citeturn883829search1turn883829search2turn944879view3

推荐每次 reparse 都创建新的 `source_revision / parse_revision`，旧 revision 永不改写。anchor migration 是一个明确任务：

```text
parse-r17
   │
   ├─ 96.8% anchors exact/relocated
   ├─  2.6% ambiguous
   └─  0.6% orphan
```

只有 ambiguous/orphan 进入人工视图。这样 parser 升级不会导致所有人工批注“跟着段落 ID 漂移”。

## 五类体裁透镜与归因防幻觉

Lens 的职责不是拥有正文，也不是创建另一套知识库，而是把**同一组 anchored spans**投影成不同结构。每个 Lens 必须遵守：

```text
input:  spans + context + core entities
output: schema-validated records + evidence anchors
never:  modify canonical text
never:  create unanchored factual assertion as confirmed
```

五类实例可如下设计：

| 体裁 | Lens 核心记录 | 示例 |
|---|---|---|
| 人文社科 | `Proposition`, `ArgumentMove`, `ConceptUse` | “作者主张 X”；“此段让步后反驳 Y” |
| 历史 | `EventClaim`, `Historiography`, `SourceAttribution` | “作者把某事件解释为制度原因”；不是只存“事件发生” |
| 神学 | `ScriptureReference`, `DoctrinePosition`, `TraditionAttribution` | “引述罗 5:12”；“此解释归于奥古斯丁传统，而非作者本人” |
| 小说 | `CharacterState`, `NarrativeEvent`, `MotifHypothesis`, `Focalization` | “由人物 A 说”；“母题候选：黑暗/失明”；解释必须降级为 hypothesis |
| 工具书 | `Entry`, `Definition`, `CrossReference`, `UsageConstraint` | “词条定义”；“参见 X”；“适用范围为……” |

**[设计建议]** 所有 Lens 共用 `speaker_role`、`epistemic_status`、`scope_span_id`、`evidence_link[]` 四个字段，从而让归因验证成为内核能力，而不是各插件自行发明。

### “引文真实但立场倒置”必须单独验证

普通 RAG citation checker 往往只问：“引用内容与回答是否语义相关/蕴含？”这不能解决：

> 作者写道：“有人认为人的自由意志足以得救；然而此说忽视……”

如果只抽取第一句，引文是真的，但立场完全倒置。

Quote attribution 本身已经是独立 NLP 任务，而且现有研究分别处理“谁说了什么”、claim/premise、support/attack 与 rhetorical stance；这说明单纯有一段正确文本并不足以确认其发言者和论证角色。citeturn990723search1turn990723search3turn990723search4

**[设计建议]** 每个可对外输出的主张都通过四阶段 gate：

```text
A. provenance
   anchor 是否仍能解析？source revision 是否明确？

B. speaker
   这是作者、叙述者、人物、引述对象、编辑还是脚注作者？

C. discourse role
   ASSERT / DENY / REPORT / CONCEDE / QUESTION /
   SUPPORT / ATTACK / EXAMPLE

D. scope
   本句是否被下一句的“然而/但/所谓/有人认为”等反转？
```

实际送给 verifier 的最小单位不应是 quote，而应是：

```text
[上一段或 discourse lead-in]
[目标 quote]
[下一段或作者回应]
```

然后要求结构化输出：

```json
{
  "quote_valid": true,
  "speaker": "quoted_opponent",
  "stance_to_claim": "reports_then_attacks",
  "author_endorsement": "no",
  "confidence": 0.94,
  "decisive_anchor_ids": ["..."]
}
```

对于神学再加：

```json
{
  "scripture_voice": "...",
  "historical_theologian": "...",
  "book_author": "...",
  "tradition": "...",
  "is_author_position": false
}
```

历史 Lens 则分别记录：

```text
event_claim       “发生了什么”
source_claim      “某史料怎么说”
author_view       “本书作者如何解释”
school_view       “某史学流派如何解释”
```

不能把这四者 collapse 成 `fact`.

自动 entailment checker 只能作为 gate 之一，而不是最终证明。ALCE 研究表明 citation quality 本身需要独立评估；2026 年针对 attribution metric 的审计进一步发现，不同自动 evaluator 在不同数据集上会出现排名反转，没有一种 scorer 能无条件跨任务可靠迁移。citeturn990723search7turn990723search9

因此 **[设计建议]**：

```text
confirmed
  = anchor valid
  AND speaker unambiguous
  AND discourse stance consistent
  AND evidence contains decisive context

otherwise:
  candidate / contested / ambiguous
```

这会牺牲一点自动知识量，但能显著减少“真引文、假立场”这一类最危险错误。

## MCP/CLI 原语、按需 Wiki 与失效机制

MCP 应暴露**原子查书工具**，不要暴露“帮我研究整本书”这种大工具。2026 MCP 稳定 SDK 已支持 tools/resources 和结构化结果；工具 Schema 现在能使用完整 JSON Schema 2020-12，因此接口边界适合严格版本化。citeturn619213search1turn619213search2

**[设计建议]** MCP 与 CLI 共用内部 command handlers，例如：

```text
lib search ...
lib locate ...
lib read ...
lib neighbors ...
lib assertions ...
lib verify ...
lib materialize ...
```

建议最小原语如下：

```json
search({
  "query": "奥古斯丁 自由意志",
  "scope": {"books": [], "genres": []},
  "mode": "hybrid",
  "top_k": 20,
  "expand_aliases": true
})
```

返回不是自由文本，而是：

```json
{
  "hits": [{
    "span_id": "...",
    "anchor_id": "...",
    "book": "...",
    "chapter": "...",
    "snippet": "...",
    "scores": {
      "lexical_rank": 2,
      "alias_rank": 1,
      "semantic_rank": 8,
      "fusion_rank": 1
    }
  }]
}
```

其余核心工具：

```text
read_span(span_id, before, after)
locate_quote(book_id, quote)
resolve_anchor(anchor_id, revision?)
list_aliases(entity_or_term)
expand_context(anchor_id, granularity)
find_related(span_or_topic, relation_mode)
list_assertions(subject, lens, status)
verify_assertion(assertion_id)
materialize_topic(topic, scope, freshness_policy)
explain_hit(hit_id)          # 为什么召回
```

`explain_hit` 很重要：Agent 应知道一个结果是“原词命中”“译名命中”还是“纯 semantic 相似”，否则 semantic recall 很容易被误当成原文明说。

### Wiki 不作为源数据

**[设计建议]** Wiki 页面应是一个带依赖集合的 materialized view：

```json
{
  "page_id": "topic:自由意志",
  "schema": "wiki-topic/2",
  "generated_at": "...",
  "query_plan_hash": "...",
  "dependencies": {
    "source_revisions": ["..."],
    "anchor_ids": ["..."],
    "assertion_ids": ["..."],
    "alias_revision": 17,
    "lens_versions": {
      "proposition": "1.2.0",
      "theology": "2.1.0"
    },
    "model": "...",
    "prompt_hash": "..."
  }
}
```

它不需要“审批后才能更新”。一旦 dependency 变化，页面自动进入：

```text
fresh → stale → regenerate-on-read
```

而不是创建人工待办。

真正要人工保护的只有：

```text
用户写的批注
用户确认的 alias
用户修正的 speaker/stance
用户 pin 的表述
用户手工建立的关系
```

机器产生的 summary、主题、candidate edge、embedding、Wiki 页面和自动 assertions 都应视为 disposable cache。这样便不会出现“每生成 100 条机器知识，就多 100 条待审批任务”的积压模型。

人工修正也不应该“批准机器 JSON”，而应尽量变成**小型、可复用约束**，例如：

```text
奥斯定 == 奥古斯丁
book X 中 “改革宗” ≠ book Y 中泛称“新教”
quote Q speaker = Calvin, not author
paragraph P is footnote, not body
```

这些修正进入受保护层，下一次重算自然继承，而不是维持一个巨大的人工审核队列。

## 成本数量级、实施顺序与可复现评测

以下是**[设计估算]**，不是项目 benchmark。需要明确假设，否则“本地很便宜”没有意义。

假设：

```text
总正文             50,000,000 汉字
平均中文 token      约 1.5 汉字 / token
≈                   33,000,000 input tokens

50 本书
每本 20–30 章
≈ 1,000–1,500 chapter nodes

段落/检索块平均      800 汉字
≈ 62,500 passage units
```

如果给所有 62,500 个 passage 建 1024 维 float16 embedding，仅裸向量为：

```text
62,500 × 1024 × 2 bytes
≈ 128 MB
```

加 ANN graph、ID、metadata 后仍大致是**数百 MB 级**，并非容量问题；真正成本是 embedding 计算、模型常驻内存以及每次 parser 变化后的重算。BGE-M3 官方文档列出的模型规模约 569M 参数、2.27 GB，因此它虽能本地运行，但对纯 CPU 的 ingest 延迟并不算“免费”。citeturn327792search0

因此推荐的初始 semantic index 只覆盖导航节点。假设 1,500 个章节 + 5,000 个动态热点段落：

```text
6,500 × 1024 × 2
≈ 13 MB raw vectors
```

几乎可以忽略。只有一个 query 连续命中某章、或者某主题被 materialize 时，再为该范围增量 embedding。这就是“semantic heat map”。

冷启动 LLM 也不应消费 3300 万 token。如果每章只取约 2,500 汉字代表文本：

```text
1,200 chapters × 2,500 chars
≈ 3,000,000 chars
≈ 2,000,000 input tokens
```

再假设每章生成 120–180 token capsule，输出约 15–22 万 token。这个数量级比全文摘要下降约一个数量级以上；实际 token/汉字比例依模型 tokenizer 而变化，因此应在 ingest 前对真实藏书抽样测量，而不是使用固定中文换算值。

### 最小可行实现顺序

**第一阶段只解决“能可靠找到原文”。** 实现 source CAS、Docling/native parser、canonical text revision、W3C-style quote/position anchor、SQLite FTS5 的 segmented + bigram 字段、CLI `search/read/locate`。此时完全不需要 LLM。FTS5 的两字词缺陷是明确已知的，因此 bigram lane 应从第一天存在。citeturn222120search1

**第二阶段解决“重解析后还找得到”。** 建 anchor migration、ambiguous/orphan 状态和 parser regression corpus。拿 20–50 个最复杂页面——双栏、脚注、扫描页、章节跨页——作为固定 fixture，每次升级 Docling 都重新测。Docling 自身支持 reading-order 和 OCR 配置，但你的版式分布才是最终 benchmark。citeturn883829search1turn883829search2

**第三阶段才加 semantic navigation。** 为章/节建 BGE-M3 embedding，加入 alias dictionary，使用 RRF 融合 lexical/alias/dense；只有困难 query 才开 reranker。这样能单独测量语义索引到底增加了多少 recall，而不是一次性引入十个组件。RRF 是无需训练、适合异构排名融合的成熟基线。citeturn108290search36

**第四阶段实现 Lens，但只做一种。** 建议先做人文社科 `Proposition Lens`，因为它最直接检验“作者 vs 引述对象”“支持 vs 反驳”。Argument Mining 文献已经表明 claim、premise、stance、support/attack 是可区分但并不简单的任务。citeturn990723search4turn990723search10

**第五阶段加入 theology/history/fiction/reference Lens，然后才做 Wiki materializer。** 如果先做 Wiki，你会过早优化生成页面，而没有稳定的 anchor、provenance 与 invalidation 语义。

### 可复现评测集

建议从藏书中人工构造约 **300–500 个 query**，而不是使用通用 benchmark。分成以下类型，每类保持固定答案集和 anchor：

| 测试类型 | 样例 | 主要指标 |
|---|---|---|
| 中文短词 | “恩典”“理性” | Recall@20 |
| 译名 | 奥斯定 / Augustine | alias recall |
| 精确引文 | 句子片段 | MRR、anchor accuracy |
| 主题改写 | “人是否能靠自身意志趋善” | Recall@20 |
| 跨书关联 | 两作者类似/相反论点 | nDCG、人工 relevance |
| 小说事件 | 某人物何时第一次撒谎 | chapter/passsage recall |
| 隐喻 | “失明作为认识局限” | human graded recall |
| 立场陷阱 | 作者引用并反驳观点 | attribution accuracy |
| 宗派陷阱 | “某观点是谁的教义？” | actor/tradition accuracy |
| parser 漂移 | 重解析后的旧批注 | anchor survival |

检索 ablation 应至少比较：

```text
A raw FTS
B segmented FTS
C segmented + bigram
D + alias expansion
E + chapter dense
F + passage dense
G + reranker
```

这样才能回答“向量到底值不值得”。中文 passage retrieval 的研究已经提示 dense 方法的跨域能力并非稳定，因此如果 E/F 对你的神学或小说查询没有显著增益，就不应因为“RAG 标配”而保留。citeturn108290search31

Anchor benchmark 应做**受控扰动**：

```text
插入 1 个段落
删除 1 个段落
修改标点
繁简变化
OCR 字符修复
脚注顺序变化
parser reading-order 升级
重复 quote 出现两次
```

分别记录 `exact_recovery / correct_relocation / false_relocation / orphan`。其中 **false relocation 必须比 orphan 受到更重惩罚**；错误挂到另一个相似段落会生成看似有出处的错误知识，比无法定位更危险。Hypothesis 的 fuzzy anchoring 实践也体现了这一 precision/recall 权衡。citeturn536536search0turn536536search23

归因评测不能只测 citation entailment，而需要单独做**立场反转集**：

```text
“有人认为 X。然而……”
“虽然 X……但……”
“某宗派主张 X；作者随后批判”
“人物 A 说 X，叙述者否定”
“脚注编辑说 X，而正文作者不表态”
```

人工标注 `speaker / stance / author_endorsement / decisive_context`，然后分别测 exact accuracy。近期 evidence-based generation 研究和 attribution metric 审计都表明“有引用”与“引用正确支持当前主张”不是同一问题，而且自动评分器本身也需要在目标数据集上验证。citeturn990723search0turn990723search9

最终可接受的 MVP 标准建议设成：**词法 Recall@20 优先高于语义炫技；anchor false-relocation 接近零；所有对外 assertion 都能返回原始 anchor；机器生成知识可以全部删除后从原文重建；人工修正永不因 parser、embedding 或模型升级而丢失。** 其中前三项决定知识库是否可信，后两项决定十年后它是否还可维护。隐性跨书关联、作者真实立场和小说隐喻都不能在“不读取正文、也不预处理”的前提下得到无条件保证；架构能做的是让系统在需要时逐步读取更多证据，并且始终把“原文明示”“模型归纳”“解释性假设”分成不同可信等级。