# 01 · 系统总图（血脉总览 / Data & Control Lineage）

> 本页是全部 8 个分册的「导航图」：从一份原始文件进入书库，到页面/卡片/锚点/检索/问答/导出，每条数据流向、落盘位置与锁点都在这里。细节与行号见各分册。

## 1.1 模块分层与依赖方向（只允许向下）

```
            ┌─────────────────────────────────────────────────────────────┐
  入口层    │ cmd/ardea (CLI)   internal/api (HTTP+SSE)   internal/mcp   │
            └───────┬───────────────────┬──────────────────────┬────────┘
                    │                   │                      │
  编排层    ┌───────▼───────────────────▼──────────────────────▼────────┐
            │ internal/service  （唯一协调者：锁、事务、缓存、Provider）  │
            │ internal/agent（Research loop + Verifier，经 pipeline）    │
            └───────┬───────────────────┬──────────────────────┬────────┘
                    │                   │                      │
  引擎层    ┌───────▼──────────┐ ┌──────▼───────┐ ┌────────────▼────────┐
            │ internal/pipeline│ │ internal/    │ │ internal/export     │
            │ (S1..S4 / reading│ │ retrieval    │ │ internal/eval       │
            │  / query / lint /│ │ internal/    │ │                     │
            │  impact / syntop)│ │ plugins      │ │                     │
            └───┬────┬────┬────┘ └──┬────┬──────┘ └────────┬────────────┘
                │    │    │         │    │                 │
  基础层    ┌───▼─┐ ┌▼───┐ ┌▼──────┐ ┌▼───┐ ┌▼────────┐  │
            │anchor│ │llm │ │storage│ │wiki│ │config   │  │
            │parser│ │    │ │SQLite │ │    │ │import   │  │
            └──────┘ └────┘ │+Bleve │ └────┘ └─────────┘  │
                            └───────┘                     │
  领域模型  ┌─────────────────────────────────────────────▼───────────┐
            │ internal/model（纯数据结构：Book/Section/Block/Anchor/Card/ │
            │ Concept/Claim/EvidenceUnit/Graph/Page/FiveDimStatus/...）    │
            │ internal/workspace（用户态：annotation/thread/output/pin）   │
            │ internal/library（磁盘布局、配置、CAS、锁、插件注册表）        │
            └───────────────────────────────────────────────────────────┘
```

硬边界（docs/architecture/contracts.md）：
- `parser` 只产出 `model.CanonicalDocument`；`anchor` 只依赖 CanonicalDocument + 模型。
- `pipeline` 不直接开 SQLite/Bleve，只用 `MetaStore`/`LexicalIndex`/`LLMProvider` 接口。
- 真实模型只在 `build` / `query` / `agent` / `search --expand` / `lint --deep` 调用；导入、默认检索、`read`、`export`、`reindex` 零模型调用零联网。
- 零向量：无 Embedding/HNSW/向量分片。

## 1.2 磁盘布局（书库根目录 `<root>/`）

| 路径 | 内容 | 写入者 | 读取者 |
| --- | --- | --- | --- |
| `ardea.toml` | 库配置（LLM/模型/预算/检索/构建/插件 legacy） | `configimport.SaveConfigAtomic`、API `PUT /config` | `library.Open` |
| `.ardea.credentials.toml` | LLM API Key（0600，明文密钥唯一存放处） | `configimport`、API config | `library.Open` → `Config.LLM.APIKey` |
| `books/<bookID>.json` | 书目录记录（Book + Classification + ActiveRevID） | `Meta` / commit | `library` / `Meta` |
| `sources/sha256/<xx>/<sha><ext>` | 原始文件 CAS（0444 硬链接复用） | `library.ArchiveSource` | parser / RenderBookPage |
| `build/doc-ir/<bookID>@<revID>.json` | CanonicalDocument 全量 IR（含每一 Block/Fn 的 NormText） | commit `publishDocument` | parser 下游锚点、agent、render、读取 |
| `build/cards/<bookID>.jsonl` | S1 抽取的 SectionCard（Claim/Mention/Summary） | S1 `commit` 全量重写 | S2/S3/S4、读取视图、Query、Agent |
| `build/anchors/<bookID>.jsonl` | 锚点真源（JSONL 追加/重写） | S1 commit、Service `SaveAnchors` | `reloadAnchors` → SQLite |
| `build/concepts/<...>` `build/map.json` | S2 概念/关系、S3 主题树 | S2/S3 | S4/Query/Retrieval |
| `build/revisions.json` | 修订提交日志（commitIntent + 状态） | `service/commit.go` | `recoverPendingTransactions`、reindex |
| `build/tombstones/<bookID>.json` | 删除书的墓碑 | `finishDeletion` | 启动恢复 |
| `build/reading/<bookID>/<revID>/` | deep 深读：`xray.json` `mindmap.json` `matrix.json` `partitions.json` `manifest.json` `run-report.json` `snapshots/` `pass2a/` `pass2b/` `audit-sections/` | reading pipeline | 读取视图、`read_book_structure`、Agent |
| `build/partitions/<hubSlug>.json` | 非 source 页分区清单 | S4 `planPartitions` | S4 重编译 |
| `build/pending-alignment.json` | 未完成跨书对齐记录 | `recordPendingAlignments` | `ListPendingAlignments` |
| `build/llm-cache/` | LLM 响应文件缓存（sha256 指纹） | `llm.FileCache` | 同指纹请求 |
| `build/s1/` `build/s4/` | S1 抽取中间产物、S4 增量 patch 暂存 | S1/S4 | S1/S4 |
| `.ardea/meta.sqlite` | SQLite 元数据库（books/sections/blocks/anchors/cards/concepts/units/edges/jobs/... ) | `storage/sqlite` | MetaStore 实现 |
| `.ardea/bleve/` | Bleve 全文索引（label 分词，不归一化投影） | `storage/bleve` | LexicalIndex 实现 |
| `.ardea.generation/` + `.ardea/...` staging | 索引代次交换（generation.json digest） | `service.prepareIndexes/reindexLocked` | 启动校验 |
| `wiki/` | 编译页面（source/concept/topic/hub/entity/work/synthesis/question/manual） + `log.md` + `.archive/` | S4/S2/S3/Query save/API edit | 检索/Agent/Export/Lint |
| `workspace/` | 用户态：annotations/、threads/、outputs/、query-refs、pinboard、bookmarks、reading_layout、shelves | workspace store | API/Agent |
| `schema/` | prompts/page-types/taxonomy/curation yaml | library | pipeline LLM 调用 |
| `.ardea.lock` | 库级 OS 文件锁（flock/LockFileEx，不删除） | `library.AcquireLock` | 全部写路径 |
| `plugins` 目录（机器级） | 机器插件注册表 `plugins.json`、installs/、data/、store（config/secrets rev 版本化） | `internal/plugins.Manager` | Service `reloadPlugins` |

## 1.3 主血脉：从原始文件到可检索知识

```
[原始文件 (pdf/epub/docx/md/txt)]
   │  AddBook (service.go)
   ├─ ① CAS ArchiveSource → sources/sha256/<xx>/<sha><ext>   (0444, 硬链接复用)
   ├─ ② parser 选择：selectParser(显式/自动) → 内建 parser 或 插件(plugins.BeginExecution+租约)
   │     └─ CanonicalDocument{Book, Revision, Sections[], Blocks[], Footnotes[]}
   ├─ ③ quality / OCR 升级判定（ocr_upgrade.go）→ 必要时 maybeOCR / PreviewBookOCR
   ├─ ④ commitImport（commit.go，库锁内）:
   │     ├─ publishDocument: 写 DocIR JSON（tmp→fsync→rename）
   │     ├─ SQLite: UpsertBook/ReplaceSections/ReplaceBlocks/ReplaceFootnotes
   │     ├─ revisions.json: staged intent → committed
   │     └─ applyPendingTransaction 恢复前滚/回滚
   ├─ ⑤ 索引同步 syncImport: Bleve.IndexDocument / anchor reindex / concepts
   └─ ⑥ 锚迁移 MigrateAnchors（旧锚 → 新文本，Tier1/2/3 级联）
           ↓
[Durable 层：doc-ir + SQLite + Bleve + cards + anchors.jsonl]

[LLM 管线 pipeline.RunBuild]
   ├─ S1 (fast 模型) 逐节抽卡：claims/mentions/summary → MintAnchorChecked → active/needs_review
   │     └─ 写 build/cards/<book>.jsonl、build/anchors/<book>.jsonl、SQLite cards/anchors/jobs
   ├─ S2 (strong/audit) 概念归并：concept candidates → merge/split → concepts/claims/relations
   ├─ S3 (strong) 主题树：concept → topic/subtopic → map.json
   ├─ S4 (strong) 编译 Wiki 页：source hub + 子页(按配额拆分)、concept/topic/entity/work 页
   │     ├─ 证据包 evidence packs ≤24 条/批 8 → active anchors only（drifted 显式省略）
   │     ├─ LLM 产出正文 + `[^a_x]`/`{{quote:a_x}}`/`[^qref]` → 引文校验/隔离 → 合并 human 章节
   │     └─ wiki/*.md（frontmatter: SourceCardHashes/Anchors/PageType/Locked/Subpages）+ log.md
   └─ Deep Reading (xrya→2A→2B→3→4)：fast+strong
         ├─ xray.json / pass2a/ / pass2b/ / snapshots/ / pass3.json / audit
         ├─ EvidenceUnit + EvidenceEdge → SQLite ReplaceBookReadingGraph
         └─ 视图投影：mindmap.json / matrix.json / partitions.json（与 S4 共用同一路径，见 F-X-1）
```

## 1.4 主血脉：检索与问答

```
[查询]
  ├─ service.Search: normalize → Scope/Genres → Lexical.Search(Bleve, RRF k=60, 词法) → 可选 expand(fast 模型)
  │      └─ RetrievalHit{Book/Section/Block, Score, Snippet, Explain}
  ├─ pipeline.Query: query 扩展(fast) → card/wiki/window 检索 → 组装上下文(QRef) →
  │      strong 模型回答 → 引文回填/隔离 → 可选保存 synthesis/question 页 + PromoteQueryRefs
  └─ agent.Runner: 工具循环(list_books/search_passages/read_section/get_attribution_window/
                         read_wiki/list_claims/read_book_structure)
        ├─ turnLedger 记录 visibleEvidence（Quote/Attribution/Stance/Drift 快照）
        ├─ finalizeAnswer: liveAllowed(active+scope) → BackfillMarkdown → Quarantine
        └─ PostAnswerVerifier: NeedsVerification → 模型核验 + deterministicClaimCheck
               → 单次 bounded re-read → 降级标注 + 替换答案
```

## 1.5 锁与事务地图（写路径）

| 锁 | 范围 | 持有者 | 说明 |
| --- | --- | --- | --- |
| `library.AcquireLock(root)` = `.ardea.lock` 进程内 gate + OS flock | 跨进程库写互斥，5s 超时（`AcquireLockWait` 共享超时） | `service.Open`(prepareIndexes)、`AddBook`、`Reindex`、wiki 编辑、config 保存、curation | 锁文件不删除；进程崩溃由 OS 释放 |
| `service.mu`/stores RWMutex | 进程内索引指针交换 | service 方法 | 实现要点见 08 分册 |
| API `s.writer`(TryLock) + `stores` RW | HTTP 层的粗粒度读写互斥 | internal/api | 见 09 分册 F-API-* |
| Bleve/SQLite 自身锁 | 单进程 | storage | `.ardea` 目录代次替换需要无打开句柄 |
| plugins 租约/锁 | 插件执行与卸载/GC | internal/plugins | shared lease + exclusive lease，见 07 分册 |
| workspace 注释/pin/bookmark 文件锁 | 单文件读改写 | internal/workspace | threads/outputs 无锁（F-WS-1） |

事务恢复：`commit.go` 的 `commitIntent` 写入 `build/revisions.json`（staged）→ 执行副作用 → 标 committed；崩溃后 `recoverPendingTransactions` 前滚已 staged/回滚未完成；`build/tombstones` 用于删除回滚。

## 1.6 关键不变量（契约层，及其“血管”位置）

1. **锚点逐字回投**：`MintAnchorAt/MintAnchorChecked` 用 Norm↔Raw Span 反投影；任何 active 锚的 `Exact` 必须是 block RawText 的子串。锚点状态机 `active/needs_review/orphaned` 只在 S1 迁移、reindex、人工 resolve 时变化。
2. **引文只能引用 active 锚**：各出口都做过滤——S4 `sanitizeAnchors`、Query `VerifyQueryRefInMeta`、Agent `liveAllowed`+`BackfillMarkdown`、Export `prepare`（非 active 标 `[待核对]`）、Wiki backlinks 只收 active `!AttributionDrift`。
   - 已知漏洞：`sanitizeAnchors` 静默删除（F-S4-1）；`GenerateStructuredOutput` 未过滤（F-OUT-1）。
3. **不可回投不得 active**：只有 `MintAnchorChecked` 找到唯一/投影成功才产 active；歧义→ `needs_review` + Candidate；Tier2/3 迁移→ needs_review。
4. **截断必须显式**：LLM 输入/检索上下文截断需带标记；已知违约：Query 节卡片截断静默 break（F-QUERY-1）。
5. **零模型路径**：AddBook(解析)/Reindex/Read/Search(默认)/Export 不调 LLM。API `POST /search` 带 `expand` 才调 fast 模型。
6. **凭据隔离**：`ardea.toml` 永不含 key；插件 secret 只经 `ARDEA_PLUGIN_SETTINGS_FILE` 0600 临时文件注入。
7. **持久化 ID 稳定**：`model.MintPersistentID(kind, parts...)` 用稳定键生成；卡片/分区/节点/单元 ID 不依赖序号。已知冲突：两套 partitions 清单公式（F-X-1）。
8. **人工内容保护**：wiki `Locked` 页不覆盖；`human` 章节按 hash 保留/合并（F-WIKI-*）。

## 1.7 跨模块系统性问题（详见 10-findings.md）

| 编号 | 类型 | 一句话 |
| --- | --- | --- |
| F-X-1 | 两写同一文件 | `build/reading/<book>/<rev>/partitions.json` 由 deep-reading `projectReadingViews` 与 S4 `planPartitions` 两套公式双写，PartitionID 不一致 |
| F-X-2 | 双层属性/状态快照 | 多处「先查再写」非原子（query save、wiki edit、config），跨文件与 SQLite 无事务 |
| F-X-3 | 词法/语义桥接 | taxonomy 别名/合并/扩展项直接拼进 Bleve query 或未注入 open 索引（F-SVC-3/64/65） |
| F-X-4 | 性能 N+1 | ListSectionBlocks/ListAnchorsByBook/全量 cards 解析在多处循环内（F-RET-3/F-IMPACT-3/F-AGT-13/F-SVC-12） |
| F-X-5 | Trust boundary | HTTP 无鉴权（F-API-12）、MCP 可写（F-MCP-1）、API config 改造凭据（F-API-6） |
| F-X-6 | UI/契约外溢 | 读取视图徽章只看 AnchorID 存在性（F-READ-2）、S4 静默去锚（F-S4-1） |
