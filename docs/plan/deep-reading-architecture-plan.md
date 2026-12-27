# Ardea 深度阅读、覆盖透明与多视图编研可执行方案

> **源码基线**：`HEAD 9eeff78`（经主控与 Codex High `gpt-6.3-astra`、`effort=high` 2 轮只读源码对勘收敛）
> **配套哲学**：[`docs/architecture/knowledge-reading-philosophy.md`](../architecture/knowledge-reading-philosophy.md)
> **现行规范边界**：[`docs/architecture/contracts.md`](../architecture/contracts.md) 仍为当前仓库现行工程契约单一事实源；本文涉及的契约修订须随对应 Wave 代码合并同步更新至 `contracts.md`。
> **零向量重构已落地说明**：Ardea 已正式完成零向量重构——移除全部向量数据库与分片（`internal/storage/hnsw/`、`internal/storage/embeddings/`、`build/embeddings/`、`github.com/coder/hnsw`）、`VectorSpaceMeta`、`--reembed`、Embedding 模型依赖与 Phase 2 向量实验（`PassageWindowVectors`、`PassagePrefixMode`、`PropositionVectors`）。现行 `.ardea/` 收敛为严格离线零调用的 `SQLite + Bleve` 双引擎；`CoverageAndChannelStatus` 去除 `VectorIndexed`（收敛为 `Parsed / LexicalIndexed / Interpreted / Citable` 四维）；`Book.IndexOnly` 语义调整为“闭架纯词法参考书目（退出自动 Wiki 构建）”；`ExperimentsConfig` 仅保留 `SubgraphPPR` 与 `RerankEnabled`。下方 `HEAD 9eeff78` 审计盘点与演进设计作为历史工程记录完整保留，涉及向量/Embedding 条目均已在相应位置标注退役状态。

### 全文状态标签约定

- **`[现状]`**：在 `HEAD 9eeff78` 源码中已存在的实现、契约或经核实的缺陷。
- **`[目标]`**：两轮共创已冻结设计、按 Wave 推进落地的正式能力。
- **`[实验]`**：仅作为条件分支保留，默认关闭，必须通过四层归因与配对盲评门禁后方可默认开启。
- **`[可调参数]`**：初始工程设定值（如 `2,000 tokens` 状态上限、试跑预算区间、`60` 题首轮筛查、`+10 个百分点` 候选门槛），须经实测校准，不得视为永久结论。

---

## 一、基线源码盘点与现存缺口 `[现状]`

以下缺陷均已在 `HEAD 9eeff78` 直接定位，须作为后续 Wave 止血与演进的输入清单：

| 领域 | 源码锚点 | 经核实的问题 |
| :--- | :--- | :--- |
| **节内落段契约落差** | `internal/retrieval/retrieval.go:204–229,266–272`<br>`internal/agent/tools.go:582–600,644–650`<br>`internal/pipeline/query.go:196–221,556–598` | `ResolveSectionBlocks` 零字面重合时返回 `(body[0], false)`。`Agent` 正确地仅将其作导航线索，但 `Query` 丢弃了布尔值、清空 `SectionID` 后把 `body[0]` 误融为普通正文段并扩窗（与 `contracts.md:116–118` 口径存在落差）。 |
| **覆盖率推断失真** | `internal/retrieval/retrieval.go:298–351` | Coverage 目前以卡数推断向量状态，且分母包含了被跳过的非正文节。 |
| **S1 孤节抽卡与断点/预览局限** | `internal/pipeline/s1_cards.go:106–131,249–344,405–419,453–483`<br>`internal/service/commit.go:353–388` | 仅含节内局部元数据与本节脚注，缺跨节状态；`preview` 先筛 `RuneCount >= 200` 再等距取最多 5 节，随后才跳书目/索引（实际可能不足 5 节）；断点哈希未包含实际输入上下文；每 25 卡全量 `Save()`；重解析会清掉整书卡片与向量，尚无跨修订局部重算。 |
| **声明主键脆弱** | `internal/storage/sqlite/cards.go:41–45` | `claim_id = card_id#i` 依赖数组下标，重排即变更，无法作稳定外键；改用持久 ID 后原 `slices.Contains` 去重逻辑亦须同步修改。 |
| **S4 回读归属压平** | `internal/pipeline/s4_wiki.go:1187–1262` | 高风险窗口上限 32 且将邻段压平为字符串，丢失逐块归属与脚注上下文；普通作者断言默认无归因窗口。 |
| **子页编号与清理脆弱** | `internal/pipeline/s4_wiki.go:834–850,986–1059` | 单书子页按 `SectionID` 排序定量分组并以 `idx+1` 赋 `_dN`，局部清理只扫至 `32`。 |
| **模式耦合与局部对齐漏登** | `internal/pipeline/build.go:165–185,264–297`<br>`internal/pipeline/s4_wiki.go:72,721,991,1042`<br>`internal/api/server.go:1012–1014` | 仅支持 `full`/`preview` 耦合分支；`partialBookBuild` 可直接沿用旧地图走 `S4` 而跳过 `S2`/`S3`，未登记待全库对齐。 |
| **Reindex 联网与恢复风险** | `internal/service/service.go:193–218,232–235,849–864,1713–1782,2118–2125,2153–2198`<br>`internal/service/commit.go:419–439`<br>`internal/llm/openai.go:142–147,928–944` | `Service.Open` 启动即无条件加载 ANN 图；`Reindex` 在 staging 主动调用 `rebuildVectors -> Provider.Embed`（非离线零调用），`ResolveEmbedIdentity` 会探网；恢复逻辑只看 `meta.sqlite` 是否存在，存在墓碑/导入意图时仍可能尝试重开损坏的旧索引。 |
| **RemoveBook 与回链键缺陷** | `internal/service/service.go:899–954,972–987,1016–1049,2083–2087`<br>`internal/storage/sqlite/store.go:61–63`<br>`internal/wiki/pages.go:90–104` | `parseErr != nil` 仍可能归档；rename 成功后若清链失败，重试会因源文件缺失提前返回；清理 glob 宽于 `_d<digits>`；回链键仅为 `(anchor_id, wiki_slug)`，无法区分引用用途。 |
| **HNSW 过滤回扫与跨平台差异** | `internal/storage/hnsw/store.go:271–276,309–341,376–439,457–480`<br>`internal/storage/hnsw/store_windows.go:26–32,296–315,377–393` | `coder/hnsw v0.6.1` 覆写重建图、全量缓冲导出；`>5000` 过滤仅在结果不足 `k` 时才回扫（够 `k` 仍可能漏更优行）；`encode.go` 写入向量并依赖非 Windows 的 `renameio`；Windows 端现为整表 JSON + 遍历余弦排序。 |
| **评测与预算账本局限** | `internal/eval/book_litmus_test.go:166–175,687–703`<br>`internal/eval/live_eval_test.go:47–79,128–224`<br>`internal/llm/budget.go:20–55,133–171`<br>`internal/llm/openai.go:565–590,619–630` | 30 题为脚本提供者且部分 L2/L3 复用同一布尔量；`live_eval` 仅两篇短文四题且评分偏关键词与锚点数；每次 `build` 新建账本，`live_eval` 问答与基线未共享统一账本；内置价格含兜底且 Token 为估计值。 |

---

## 二、核心数据模型与统一证据语法 `[目标]`

### 2.1 演进 `Book.Profile` 与体裁阅读棱镜（Reading Lens）

- **保留现有单值 `Book.Profile`**：继续保留 `nonfiction` / `academic` / `fiction` / `reference` / `primary_source`（`internal/model/taxonomy.go:5–29,57–64`、`internal/library/profile.go:59–90`），服务于既有 `Scope` 筛选与人工分类，不强行一一硬映射为六类体裁。
- **新增显式棱镜配置**（置于 `curation/books.yaml`，可覆盖）：
  - `primary_lens`：主阅读棱镜（决定首屏导图/矩阵默认轴与主要账本）；
  - `secondary_lenses[]`：可选副棱镜（追加筛选与视角，**同一证据绝不重复抽成多票**）；
  - `section_lens_overrides[]`：篇章级例外覆盖（适配《卡拉马佐夫兄弟》中的论说独白或混合文集）。
  - 自动建议仅写入 `BookXRay` 待验证假设，低置信度时回落为通用观察模式。

| 阅读棱镜 | 关注账本重点 | 默认导图 / 二维矩阵轴 |
| :--- | :--- | :--- |
| **论说 / 学术 / 哲学** | 书级术语操作定义、问题与回答、前提/结论/限定条件/反例 | 问题 × 主张 / 成立条件 / 反例 |
| **实用 / 工程 / 方法论** | 适用场景、目标、前置条件、步骤准则、失效边界/反模式 | 任务场景 × 前置 / 步骤 / 失败模式 |
| **小说 / 戏剧** | 人物谱系与别名、场景事件、叙述顺序 vs 故事时间、知情状态、伏笔与回收（**不强抽作者问题树**） | 人物 × 场景（区分人物所知与实情） |
| **历史 / 传记 / 纪实** | 时间线、人物/势力、事件与因果解释、一手史料 vs 史家诠释 | 事件 × 史源 / 时间阶段 / 解释立场 |
| **文集 / 散文 / 随笔 / 访谈** | **按篇重置局部上下文**（防跨篇瞎串因果），共享人物/术语/母题表 | 篇目 × 母题 / 说话声音 |
| **参考 / 工具书 / 手册 / 规范** | **跳过顺序滚动读**，按独立条目抽取定义、参数、版本、约束与例外 | 词条 × 参数 / 版本 / 例外 |

> 允许“无主张”“多个并存解释”“无可比轴”。

### 2.2 统一证据图元与独立持久 ID

保留 `SectionCard` 作为节级目录与 `mentions` 入口，新增 `unit_ids []string`；`Claim` 仅作为确有命题语义的 `Unit` 投影。淘汰基于数组下标的 `card_id#i`，所有节点与边使用独立持久 ID：

```go
// [目标] 概念示意，具体字段名与序列化标签在 W5 实现时冻结
type EvidenceUnit struct {
    ID              string          // 独立持久 ID，禁止使用 card_id#i 下标
    BookID          string
    RevisionID      string
    Kind            string          // 白名单: claim|definition|premise|evidence|qualification|counterargument|open_question|event|character_state|motif|rule|entry_spec|note
    Scope           string          // 适用范围: section | chapter | essay | book | story_arc
    Voice           VoiceProvenance // 显式区分 contributor | quoted_speaker | character | narrator | author_stance
    Statement       string
    Qualifiers      []QualifierRef  // 可直接附原据，或指向另一 EvidenceUnit.ID
    Evidence        []EvidenceBind  // 多证据绑定（anchor_id / qref_id / 用途 role: primary|supporting|qualifier|context）
    EpistemicStatus string          // fact_grounded | hypothesis | contested
}

type EvidenceEdge struct {
    ID       string
    FromID   string
    Relation string         // 白名单+端点类型约束: defines|answers|supports|qualifies|refutes|supersedes|resolves|foreshadows|cites|cross_ref
    ToID     string
    Evidence []EvidenceBind // 节点与关系必须分别取证
    Status   string         // active | needs_review | orphaned | suspended
}
```

- **立场与声音解耦**：明确分离 `contributor`（译者/编者/序言作者）、`quoted_speaker`（被引用者）、`character`（文学人物）、`narrator`（叙述者）与 `author_stance`；`author_stance` 在既有五态之外补充 **`not_applicable`**（体裁不适用，如小说人物台词之于作者）与 **`unknown`**（信息不足），并与文本表达存疑 **`uncertain`** 严格区分。
- **合取与析取依据**：合取依据（AND）缺任一必要项时，依赖该依据的判断立即悬置；独立充分依据（OR）仍可支撑较窄结论，**绝不允许“一条锚点有效就全绿”**。
- **S2 / S3 边界不变**：`S2` 共享 mention 与义项裁定；`S3` 保留按 `work_id` 饱和的共现导航，**严禁把共现升格为支持或因果**。SQLite 派生表仅统一存储 `units` / `edges` / `evidence`，`S4`、`Query`、`Agent` 共用按 ID 读原据接口。

### 2.3 五维正交状态模型与六组展示文案（否决单一六态枚举）

**明确否决将不同正交事实揉成单一“六态枚举”**——同一段落完全可以同时满足“逐字定位有效 + 作者归属待核 + 当前仅词法索引 + 与另一本书不可比”。底层严格分为 5 个正交维度：

1. **锚点定位维（`AnchorStatus`）**：沿用 `active` / `needs_review` / `orphaned`（`internal/model/anchor.go:5–17`）。明确 `active` 只证明逐字定位有效，不证明语义支持。
2. **判断支持与归属复核维（`SupportAndAttributionStatus`）**：维护旧/新责任快照（`Zone`、`Contributor`、`ContributorRole`、正文/脚注类型、脚注回指 `RefByBlockID`）。即便文本逐字未变，只要责任归属漂移，立即冻结依赖该归属的判断（原段仍可导航）；合取缺必要项标 `suspended`。
3. **阅读覆盖与检索渠道维（`CoverageAndChannelStatus`）**：已随零向量重构去除 `vector_indexed`，收敛为 4 项正交状态：`parsed`、`lexically_indexed`、`interpreted`、`citable`；`Book.IndexOnly` 定义为闭架纯词法参考书目（退出自动 Wiki 构建）。
4. **问题适用性与可比性维（`ApplicabilityAndComparabilityStatus`）**：严格区分 `not_applicable` / `incommensurable` / `unknown` / `uncertain`。
5. **页面发布与回链用途维（`PublicationStatus`）**：`wiki_slug` 允许为空（未独立成页不阻断直跳原段）；升级现有 `(anchor_id, wiki_slug)` 回链键以携带引用用途，`SyncWikiPage`、`Reindex` 与导出共用同一正式回链判定器。

**面向读者的六组统一展示文案**（由五维状态确定性合成）：

| 读者展示组 | 触发语义与文案约束 |
| :--- | :--- |
| **可核验依据** | 定位 `active` 且归属未漂移、支持完整；正常展示并建正式判断回链。 |
| **待核对** | Tier 1 归一化漂移 / Tier 2–3 文本变化 / 重复引文歧义 / 归属快照漂移；保留原引文与候选 diff，撤销正式回链，暂停作为自动结论或跨书冲突依据。 |
| **引用缺失 / 原典失联** | 缺索引时只显示**「引用缺失」**（无删除依据不得臆断已删书）；已删书仅清理机器引文与分片，保留人工内容与失效标识，不另建原文副本。 |
| **尚未深读 / 仅词法** | `inspect` 未覆盖节、规则跳过节或 `index_only` 未语义化书目；严禁显示为“未讨论”。 |
| **本次已核范围未找到直接依据** | 已核读范围内未见直接证据；**必附问题、版本、范围与未覆盖项**，绝不等同于反对。 |
| **不适用 / 不可通约** | 体裁不适用或跨书核心前提不可通约；显式写明理由并回指各自原典界定。 |

### 2.4 非文本视觉块派生协议 `[目标]`

仅面向插图、架构图、数据图表、复杂跨行列视觉表等非文本块：独立落盘 `{visual_id, book_id, rev_id, image_sha256, page_index, bbox, caption_block_id, model, prompt_version, description}`。按需生成，绝不覆写 `Doc-IR` 正文，**严禁铸造文字 `a_*` 锚点**。

---

## 三、目录布局、离线重放与双写崩溃恢复契约 `[历史演进记录；向量分片与 --reembed 已退役]`

### 3.1 书库目录职责边界

```text
my-library/
├── sources/sha256/                              # [必备备份] 不可变原书字节源
├── schema/ · curation/ · wiki/                  # [Git 追踪] 规则、人工裁定（含导图钉选/布局）、人机共写 Markdown
├── workspace/                                   # [用户私有] 个人批注、证据板与私有导图布局（不反灌事实层）
├── build/                                       # [贵缓存 / 离线恢复必备备份，不建议入 Git]
│   ├── doc-ir/                                  #   确定性解析 Canonical Doc-IR
│   ├── cards/                                   #   节级目录与 mentions（增 unit_ids）
│   ├── anchors/                                 #   抗漂移锚点记录
│   └── reading/<book>/<rev>/                    #   2A 观察分片、2B 账本增量、章末快照、覆盖清单、导航资产、导图/矩阵源图、分区清单与原子 manifest
└── .ardea/                                      # [便宜缓存 / 完全可删] 同代标识的 SQLite + Bleve（零向量索引）
```

> *注：原方案中的 `build/embeddings/` 二进制分片、`ardea reindex --reembed` 以及 §3.4 跨平台 HNSW/ANN 存储策略均已随零向量重构整体退役；现行离线重建与 `generation.json` 恢复契约以 [`docs/architecture/contracts.md`](../architecture/contracts.md) §2 为准。*

### 3.2 离线零调用 `ardea reindex` 与唯一显式付费入口 `ardea reindex --reembed`

须在 W4 同步修订 `docs/architecture/contracts.md` 中的重建口径：

1. **默认 `ardea reindex`（严格离线、零模型、零联网）**：
   - **严禁调用会探测网络的 `ResolveEmbedIdentity`**（`internal/llm/openai.go:142–147,928–944`）；仅校验本地配置指纹与生成时记录的实际空间元数据；
   - 以独立于向量文件的**构建承诺清单（expected rows manifest）**判定“应有集合”：
     - 零承诺行（空库 / 仅词法 / 尚未构建）→ 正常重建；
     - 旧库有应建行却缺分片、缺整本、缺整粒度、或属错误旧代/空间不匹配 → **拒绝交换，绝不静默联网**，明确报错指引；
   - 校验二进制分片：格式版本、小端 `float32`、维度、行 ID 到原始范围/输入哈希映射、文件 SHA-256，**拒绝重复 ID、NaN/Inf 与零范数向量**；通过后流式重放恢复 `.ardea/`。
   - 首次在线语义查询时，再核验实际服务端点与维度一致性。
2. **唯一显式付费入口 `ardea reindex --reembed`**：
   - 仅重嵌入已有规范输入（若规范输入或原始范围已缺失，直接报错指引回到 `ardea build` 修复，**严禁暗跑 Chat**）；
   - CLI / API / UI（含 `ui/state.go:1863–1868`）错误提示必须明确区分三种动作：**重放（`reindex`）**、**补向量（`reindex --reembed`）**、**重编输入（`build`）**，避免用户反复点击无用的重建按钮。
3. **重放一致性声明**：离线重放保证输入、向量值与成员集合一致；随机 ANN 图拓扑与近邻并列顺序不保证文件字节级完全一致，须单独测试排序与召回稳定性。

### 3.3 双写原子性与灾难恢复契约

`build/embeddings/` 分片与 `.ardea/` 派生索引若发生双写中断，是最高危的一致性风险。统一采用：

- **不可变新代（generation）+ 单一已提交清单 + 派生索引同代标识**；
- 重嵌入或构建失败时严格保留旧代；读者打开时校验代次一致性，**拒绝混代读取**；
- 崩溃恢复只依据不可变真相、墓碑/导入意图与已提交清单执行重放，**严禁再以可丢的 `.ardea/meta.sqlite` 是否存在作为恢复判据**（修复 `internal/service/service.go:849–864,1753–1782` 与 `internal/service/commit.go:419–439`）；
- **强制故障注入用例**：“旧图损坏 + 存在待删墓碑 + 重建中途进程中断”，确保恢复不复活已删书、不依赖损坏缓存。

### 3.4 跨平台向量存储与检索策略

- **存储代价诚实测算**（纠正 `docs/architecture/design.md:146–147` 早期“数十 MB”估计）：以 `D = 1536` 计，纯裸小端 `float32` 字节下界为 `4 × D × N`：10 万节约 **586 MiB**；若每节再扩 6 个段组与 8 个命题共 150 万条，则仅一份裸值即约 **8.58 GiB**（尚不含图邻接结构与内存副本）。
- **统一二进制分片 + 有界堆精确流扫**：淘汰 Windows 端 `store_windows.go:26–32` 的整表 JSON 落盘。明确精确流扫**仅保证在指定有效行集上按同一余弦与并列排序规则取得精确 top-k**，不等同于“100% 语义召回”。
- **延迟加载与跨平台分工**：
  - 修复 `Service.Open` 无条件加载 ANN 图（`internal/service/service.go:193–218`）；按有效行数与字节预算选择直接流扫或延迟加载 ANN（并按 `(kind, space_id)` 独立隔离，不默认多图常驻）；
  - macOS/Linux 超阈值时批量构建 ANN（取消 `S1` 每 25 卡全量 `Save()`），修复 `hnsw/store.go:376–397,429–439` 过滤 `>5000` 够 `k` 不回扫漏更优行的缺陷；
  - 鉴于 `coder/hnsw v0.6.1` 的 `encode.go`（第 `11/159/304` 行）写入向量且依赖非 Windows 的 `renameio`，**Windows 端先基于同一二进制分片执行全库有界堆精确流扫**；若将来在 macOS/Linux 启用 ANN，其内存副本必须计入峰值 RSS 验收。

---

## 四、单书三档流水线与单书导图/矩阵架构 `[目标]`

### 4.1 三档运行模式与已发布覆盖解耦

**严禁把“运行模式”与“已发布页面覆盖”混为一谈**：

| 模式 | 计费边界 | 覆盖范围与约束 |
| :--- | :--- | :--- |
| **`inspect`**（升级原 `preview`） | 仅 **S0 覆盖清单 + 确定性导航资产 + 代表节选择**承诺零 Token；模型生成 `BookXRay` 与代表节解读明确计费 | 覆盖目录/首尾/代表段并显式列出未读范围；**严禁清理已有 `full`/`deep` 页面、严禁降级 `deep` 成果、严禁冒充全局重编**。 |
| **`full`** | 常规计费（兼容现行全量基线） | 覆盖全部合格节；与 `deep` 共享归属与引证底线。 |
| **`deep`** | 深度计费（可按书/标签定向启用） | 执行完整多阶段职责流、定向独立语义审计与单书导图/矩阵投影。 |

- 单页重编继承该书既有来源版本；迁移 `preview -> inspect` 时**必须同步修改** CLI、API、UI、缓存键、模板以及 `internal/pipeline/build.go:165–185`、`s1_cards.go:249–252`、`s4_wiki.go:72,721,991,1042`、`internal/api/server.go:1012–1014`（避免只改枚举导致 `inspect` 抽全节并触发归档、`deep` 反而不拆 `source` 子页）。

### 4.2 四阶段单书精读职责流（按棱镜可合并、跳过或回访）

1. **S0（确定性，0 Token）**：登记全书全部块的覆盖清单（正文 / 脚注 / 副文本 / 导航 / 解析异常）；结构化解析书后 `index`（词头、原页标、参见、可选解析目标；页码映射不唯一则保留未解析态）与 `bibliography`（书目原串、可选解析目标；参引不代表赞同或馆藏）。
2. **Pass 1（检视透视 `BookXRay`）**：仅产出**待验证假设**（建议主/副棱镜、体裁适配骨架、待查问题或叙事/母题结构），与 `full`/`deep` 共用坐标，**不共享“已读”状态**。
3. **Pass 2（拆分为 2A 并行局部观察 + 2B 有界有序关联判读）**：
   - **2A（可并行）**：仅读本节原文/脚注/归属与定位，产出局部 `Unit`、局部定义候选、说话人/视角及未决指代（unresolved refs）；
   - **2B（按篇章有序）**：状态注入上限设为 **`2,000 tokens` `[可调参数]`**（原文另计；超限拆读或记录缺口，**永不截断原据**），只按需检索本节命中的定义、别名、未决项、近邻转折及其原句；账本严格分栏为**有原据事实 / 待验证假设 / 争议项**（无原据不得升级）；章末冻结快照。
   - **体裁差异化规则**：文集按篇重置局部上下文；工具书/手册按词条依赖跳过顺序滚动；小说严格区分叙述顺序与故事时间，后见信息单列，不回填为当时已知。
   - **细粒度输入指纹与失效重算**：存于 `build/reading/<book>/<rev>/`，分段不可变写入后原子发布 manifest（SQLite 断点可丢，按 manifest 幂等重放）。输入指纹包含：本地原段与归属、实际使用的骨架片段、棱镜/模型/提示/Schema 版本、实际读取的账本条目版本、以及**检索所依赖的键集合（含未命中键，防新定义漏失效）**。**严禁串入前一节总哈希或全书 XRay 总哈希**。变更先重选上下文，实际输入相同即复用；沿反向依赖重算至导出收敛，最坏整书失效时明报。
4. **Pass 3（反向全局收束）**：围绕跨章修正、冲突与远距离指代追加带原据的 `supersedes / qualifies / resolves` 边；**保留旧观察不覆盖**，绝不回灌为前文既定事实。
5. **Pass 4（全量结构核验 + 定向独立语义审计）**：
   - 全量程序核验：漏块、断链、编号缺项、脚注挂接、引用跨度；
   - 定向独立语义审计：独立审读者先看原段提出关键遗漏，再与产物比对；重点覆盖否定、限定、转述、例外与远距离修正，并随机抽查低风险节估计漏报率。**仅报告带原据的差异，触发重读后裁定，严禁无原据自动盲改。**

### 4.3 单书思维导图/矩阵与稳定双链子页

- **真相与投影归属**：`build/reading/<book>/<rev>/` 存放有来源的源图与页面分区清单；布局与稀疏矩阵从同版图投影（`.ardea/` 可缓存）；`wiki/sources/<book_id>.md` 及 `<book_id>_dN.md` 为可编辑叙事页；人工排序/钉选/个人布局独立落盘 `curation/` 或 `workspace/`，绝不反灌事实层。
- **节点绑定与诚实空格**：同一 `node_id` 可在多视图出现；内容节点与非空单元格保留多证据绑定（`node_ids` + `anchor_ids` + 可空 `wiki_slug`）。未独立成页时回链真实书主 Hub，Hub 未发布时显式标“未发布 / 不可跳转”；结构分组节点仅聚合子证据统计与异常徽章；空格按五维状态如实呈现，绝不为凑满三键伪造引文。默认保留原书目录顺序，允许跨枝关联边与一键回原段。
- **稳定子页编号与单源编译**：
  - 复用唯一 `source` 编译器，用**书内持久 `partition_id` → 单调分配且不复用的 `_dN`** 替代 `idx+1` 与 `32` 清理上限；旧页先按归属与锚点集合唯一匹配，歧义保留待确认，按清单差集清理；
  - 全局所有页面类型共享同一 slug 注册表（目录不能隔离冲突）；单书页仅链接全库共享 `concepts/`，绝不复制概念页；
  - 页面指纹纳入图版本、所用证据/归属、成员与链接映射；库锁下复核 `HasHumanEdits` 与代次，暂存子页 → Hub → 提交清单，崩溃按意图恢复，禁读半代。
- **删除修复与导出**：`RemoveBook` 按 `tombstone + generation` 先失效并支持逐项幂等重试；**`parseErr != nil` 格式异常默认保护不归档**；清链拆为独立幂等步骤；后缀匹配收紧为 `_d<digits>`。Obsidian（可扩展 `.canvas` / Markmap）与 HTML 导出统一呈现五维降级状态。

---

## 五、跨书主题编研、S4 证据包与在线研究闭环

### 5.1 S4 原典证据包回读 `[目标，最高优先]`

优先修复 `internal/pipeline/s4_wiki.go:1187–1262` 中邻段压平丢归属与普通断言缺窗口的缺陷；随后针对关键结论按“定义 + 支持 + 限定条件 + 反方/反例”分批组装原典证据包进行编研，缺关键支持则缩窄或悬置结论。**不采用“每页无界自由循环 Agent”模式**。

### 5.2 按真实问题触发的跨书主题矩阵 `[目标]`

- 中立词汇仅作为**本次比较的临时标尺**，**严禁写回全局同义词表**（守住 `contracts.md:59,90–96`）；
- 以“议题 × 作品（`work_id`）”排布并支持译本下钻；保留作者原词、定义锚点、适用对象、版本/时间与立场；
- 仅在同义项、同条件且结论相斥时标为冲突；明确区分“未谈”（`本次已核范围未找到直接依据`）、“反对”与“不可通约”。

### 5.3 新书变更影响与订阅匹配 `[目标]`

- 通过既有证据反向依赖捕捉撤回与变更；另按义项/问题订阅匹配新增证据（防止漏掉此前空格与新反例）；
- 仅生成差异报告与受影响页面列表，经确认后局部编研，**暂不做无确认自动改写旧页**；
- 修复 `partialBookBuild` 跳过 `S2`/`S3` 漏登记问题，必须显式标记“待全库对齐”。

### 5.4 在线研究闭环与后置核验 `[目标]`

- **`Query`**：保持一次性确定性取证，修复 `ResolveSectionBlocks` 零重合 `body[0]` 误融，保留同标题连续分节互补选证与关联脚注；
- **`Agent`**：保留双预算、搜/读/可引三态账本与显式对照最低覆盖；仅对可能翻转结论的未决项追查，简单查句早停；
- **复杂综合按风险触发独立后置核验**：逐句核对可见证据、说话主体与限定条件，输出 `支持 / 矛盾 / 不足` 及证据范围；仅允许触发重读、降级或隔离，**严禁盲改与强造反方**；普通 `qref_*` 仍仅在显式保存时晋升。

### 5.5 明确列为条件实验的能力 `[实验，默认关闭]`

- ~~**确定性细粒度段组向量**~~（已随零向量重构退役）；
- ~~**LLM 上下文解歧前缀**~~（已随零向量重构退役）；
- ~~**原子命题/定义向量**~~（已随零向量重构退役）；
- **受限子图 PPR 与深度重排**（`SubgraphPPR`、`RerankEnabled`，均默认关闭；仅当显式一跳限定/回指与无图基线不足时才试验；受 `Scope`、修订、关系类型与节点数约束，图路径只产导航，禁用 AI 词表传递扩召）。

---

## 六、分阶段实施路线与退出门禁

| 阶段 | 核心交付 | 主要涉及模块 | 退出门禁 |
| :--- | :--- | :--- | :--- |
| **W0–W3 补全**<br>`[目标]` | 修复 `Query` 丢弃 `body[0]` 布尔值与 Coverage 分母；拆分 `book_litmus_test` 中 L2/L3 独立判定；升级 `live_eval` 为共享账本的真机成对盲评框架。 | `internal/retrieval/retrieval.go`、`internal/pipeline/query.go`、`internal/eval/book_litmus_test.go`、`internal/eval/live_eval_test.go`、`internal/llm/{budget,openai}.go` | 离线测试通过；真机盲评可按四层（解析归属 → 候选池 → 可见上下文 → 最终支持）定位首次失败。 |
| **W4 可逆闭环与离线重放**<br>`[目标]` | `Doc-IR` 覆盖清单 + 零 Token 索引/书目导航资产；`build/embeddings/` 二进制分片 + 独立承诺清单 + 离线零调用 `reindex` 与 `reindex --reembed` + 不可变双写恢复；Windows 全库精确流扫 + 延迟加载 ANN；S4 逐块归属与脚注修复；`RemoveBook` 幂等清理与 `parseErr` 默认保护；三档模式解耦与 `preview -> inspect` 全链路迁移。 | `internal/parser/`、`internal/service/{service,commit}.go`、`internal/storage/{hnsw,sqlite}/`、`internal/pipeline/{build,s4_wiki}.go`、`internal/api/server.go`、`ui/state.go`、同步更新 `contracts.md` | 每个合格区间有去向；无伪引、重复引文降级、脚注译序无串位；断网删 `.ardea/` 后零调用重放通过；故障注入“旧图损坏 + 待删墓碑 + 重建中断”通过；`RemoveBook` 断点重试不复活删书。 |
| **W5 统一证据语法与单书导图/矩阵**<br>`[目标]` | `Unit`/`Edge` 独立持久 ID（淘汰 `card_id#i`）与五维正交状态；Pass 1 XRay + 2A/2B 有界关联判读 + Pass 3 反向收束 + Pass 4 全量结构核验/定向语义审计；单书导图/矩阵源图与投影 + 稳定 `partition_id -> _dN` 子页 + 原子发布 + 导出降级适配。 | `internal/model/`、`internal/storage/sqlite/cards.go`、`internal/pipeline/{s1_cards,s4_wiki}.go`、`internal/wiki/`、`internal/export/`、`ui/` | 先用**混合文集、倒叙小说、含版本例外手册**打穿，再覆盖六类；对照“孤节 / 全历史 / 有界账本”测遗漏、限定召回、人物归属与首章错误别名注入后的传播与纠正率；验干净重跑与断点重放一致性、人工改页留存、回原段点击有效。 |
| **W6 跨书主题矩阵与定向后验**<br>`[目标]` | S4 原典证据包编研；按问题触发的议题 × 作品主题矩阵（临时中立标尺 + 译本下钻）；新书影响与订阅匹配 + `partialBookBuild` 待对齐登记；复杂综合风险触发的后置逐句核验。 | `internal/pipeline/{s2_concepts,s3_map,s4_wiki,lint*}.go`、`internal/agent/{runner,tools}.go` | 验同作多译去重、异义防误并、假冲突率、条件保留率、缺口拒答、增删前后受影响面精确性及视图纠错/寻证价值。 |
| **Phase 2 条件分支**<br>`[实验]` | 严格按首次失败层分流触发：向量类实验（段组向量 / LLM 前缀 / 命题向量）已随零向量重构退役；仅保留 `SubgraphPPR` 与 `RerankEnabled` 两个默认关闭的实验开关。 | 独立实验开关 | 每项实验单独达标方可默认开启，未达标维持关闭。 |

---

## 七、盲评预算治理、准入公式与跨平台验收底线

### 7.1 统一预算账本治理 `[目标]`

- 首轮真机筛查试跑估算为 **`$15–$25 USD` `[可调参数]`**，执行前须由负责人固定**唯一获准上限**；
- 修复账本隔离问题（`internal/llm/budget.go:20–55,133–171`、`internal/pipeline/build.go:89–110`、`internal/eval/live_eval_test.go:158–164,186–187,201–224`）：整轮两臂（含索引、重试、问答、评判）共用单一预留账本；**未知定价或付款状态不明时立即暂停**；硬封顶必须依托可验证上界或供应商硬限额；
- 报告分列**估算成本 / 实报用量 / 共享成本**，预算耗尽时如实标记为 `incomplete`，严禁将半成品计为通过。

### 7.2 真机成对盲评与统计准入公式 `[目标]`

- **样本设计**：首轮筛查 **`60` 题 `[可调参数]`**（6–8 本跨体裁真书，含同作多译、译序脚注、倒叙小说、混合文集、含例外手册；借鉴 NoCha 最小真假对与 TLDM 2026 故事世界/时间分项，并保留中文混合体裁独立盲测集）。
- **隔离与盲评纪律**：保留集严格按 **`work_id`** 隔离，同源译本与真假对成组；固定基线、随机盲序、逐题核查语义支持与归属准确性。
- **废除“或总体净正”旁路**：必须预先注册目标题组，按以下公式计算净变化（单位：百分点）：
  $$\text{净变化（百分点）} = \frac{\text{救回题数} - \text{退化题数}}{\text{该预注册目标组全部配对题数}}$$
  **`+10 个百分点` `[可调参数]`** 仅作首轮候选线（十题一组时仅一题翻转即可触线，极易受偶然波动干扰）；所有准入结论必须同时报告**原始胜/负/平题数、按作品（`work_id`）聚类的不确定性区间**，并经独立保留集复验。证据不足时保持默认关闭。
- **一票否决红线**：严重错引 / 越界引用 / 归属倒置新增量 **严格 = 0**（逐案否决）。

### 7.3 跨平台验收与构建底线

- 预先登记峰值 RSS、磁盘占用、重建耗时与查询延迟阈值；实测 `>5000` 窄范围召回、断网清空 `.ardea/` 与可选缓存后零模型调用重放、损坏回滚、重解析与删书中断恢复。
- **显式区分测试边界**（`Makefile:15–29`）：`make check` 显式关闭真实评测；`make check-cross` 仅验证交叉编译。**macOS 与 Windows 必须分别原生实跑**，同时严守纯 Go `CGO_ENABLED=0` CLI 底线。

---

## 八、待实施期进一步验证的开放项

1. ~~W4 前通过真实样本库实测精扫 vs ANN 的切换行数/字节阈值与 Windows/macOS 峰值 RSS~~（已随零向量重构退役）；
2. W5 实测 `2,000 tokens` `[可调参数]` 状态上限下，长篇著作首章错误别名注入后的污染范围与纠正率；
3. ~~Phase 2 真实配对盲评确定 LLM 上下文前缀相比确定性标题归属前缀是否具备稳定净收益~~（已随零向量重构退役）；
4. `build/reading/` 的长期备份体积与可选压缩策略（不影响离线校验与流式读取；`build/embeddings/` 已移除）。
