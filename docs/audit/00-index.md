# 00 · Ardea 底层核心底座 深度 Review · 总索引

> 范围：Ardea 全部非 UI 的 Go 源码（`internal/*` 19 个包 + `cmd/ardea` + `cmd/ardea-desktop` + `plugins/parser-docx-go` + `internal/buildinfo`），约 50k 非测试行。`ui/` 按用户要求不审；`repos/`（ragflow / LightRAG / graphrag 等参考仓）不在范围。
> 方式：逐文件通读源码，按数据与功能流向整理成「血缘文档」，再从全局回看归纳问题。**未修改任何业务代码**；仅新增 `docs/audit/` 文档。
> 用户目标（m00001 / m00017）：① 交付文档 + 问题清单；② 涉及底层技术查文档补上下文。

## 文档地图（建议按 01 → 分册 → 10 读）

| 文件 | 内容 | 适合回答 |
| --- | --- | --- |
| `00-index.md`（本页） | 范围、地图、溯源方法、统计、局限 | 「这份 review 覆盖了什么、怎么用」 |
| `01-architecture.md` | 分层依赖图、磁盘布局、三条主血脉（导入 / 管线 / 检索问答）、锁与事务地图、8 条不变量、跨模块问题 | 「整个系统怎么转，一份数据从哪来到哪去」 |
| `02-model-storage.md` | `internal/model`（实体与状态）、`internal/storage/sqlite`（表与查询）、`internal/storage/bleve`（索引与过滤） | 「某个字段/表存哪、谁写谁读」 |
| `03-anchor-parser.md` | `internal/anchor`（归一化/铸锚/三级迁移/回填/隔离）、`internal/parser`（txt/md/epub/pdfium/质量统计/分节/插件宿主） | 「引文如何逐字回投、解析器产出什么」 |
| `04-workspace-library.md` | `internal/workspace`（注释/线程/输出/pinboard）、`internal/library`（配置/CAS/锁/插件注册表/桌面状态）、`internal/configimport` | 「库目录与用户态怎么持久化、锁在哪」 |
| `05-pipeline.md` | `build` 编排、S1 卡片、S2 概念、S3 主题、S4 Wiki 编译、Deep Reading（xray/2A/2B/3/4）、Syntopical、Outputs、Query、Lint、Impact | 「知识是怎么被 LLM 抽取/组织/编译成页面与证据图」 |
| `06-retrieval-llm-wiki-export.md` | `retrieval`（术语/覆盖率/PPR/多词）、`llm`（provider/缓存/预算/SSE 客户端）、`wiki`（页面/锁定合并）、`export`（HTML/Obsidian/思维导图/矩阵/PPTX） | 「检索与问答怎么找证据、LLM 怎么调、页面怎么导出」 |
| `07-plugins-eval-mcp.md` | `plugins`（清单/归档/租约/ACL/设置 schema 与存储/Manager）、`eval`（盲评与准入）、`mcp`（stdio 服务） | 「解析插件边界与凭据隔离、评估方法、外部接入」 |
| `08-service.md` | `internal/service` 9 个文件（Open/锁、commit 事务、scope 分类书架、plugins、wiki、OCR 升级、outputs/pages、query_refs、book_state） | 「唯一协调者的事务/缓存/锁细节」 |
| `09-agent-api-cli.md` | `agent`（events/runner/tools/verifier）、`api`（HTTP+SSE 全部路由与锁）、`cmd/ardea`（CLI 子命令）、补充：desktop/buildinfo/docx 插件 | 「问答 agent 如何取证与核验、对外接口」 |
| `10-findings.md` | **问题清单汇总**：8 高危 / 约 55 中危 / 约 110 低危与观察（含已排除项与复核状态）、修复优先级、设计决策点 | 「哪里坏了、先修什么」 |
| `11-glossary.md` | 术语表（数据对象→证据→管线→检索问答→存储→插件），每项附产生者/消费者/落盘 | 「某个名词是什么、对应哪段血脉」 |

## 溯源方法（拿到任意一条线索怎么顺藤摸瓜）

1. **从一句引文/脚注追到原文**：`wiki/*.md` 的 `[^a_x]` / `{{quote:a_x}}` → `11-glossary` Anchor → `build/anchors/<book>.jsonl`（真源）→ `Anchor.BlockID/At/Exact` → `build/doc-ir/<book>@<rev>.json` 的 Block `RawText` 切片校验（见 03、05.4）。
2. **从一份文件追到所有派生数据**：`sources/sha256/...` → `build/doc-ir` → SQLite `sections/blocks/footnotes` → S1 `cards` + `anchors` → S2 `concepts/claims` → S3 `map.json` → S4 `wiki/*.md` / deep `build/reading/...` → Bleve 索引（见 01 §1.3、05）。
3. **从一次问答追到证据**：`agent.Runner` 的 `turnLedger.VisibleEvidence`（tools.go）→ `finalizeAnswer` 的 `liveAllowed` + `BackfillMarkdown` → `PostAnswerVerifier`（verifier.go）→ `RunResult.CitedAnchorIDs`（见 09）。
4. **从页面反查为何被重编译/跳过**：frontmatter `SourceCardHashes/Anchors/Fingerprint` → `s4_wiki.go` `buildPageFingerprint`/`compilePage`（见 05.4）。
5. **从磁盘不一致反查锁/事务**：`01-architecture §1.5` 锁表 + `service/commit.go` revision intent + `plugins/lease.go`（见 08、07）。

## 覆盖统计与完成度

- 逐行通读的非测试 Go 文件：`internal/*` 全部（agent 4、anchor 4、api 2、buildinfo 3、configimport 1、eval 2、export 4、library 11、llm 5、mcp 1、model 9、parser 14、pipeline 15、plugins 12、retrieval 2、service 9、storage 8、wiki 2、workspace 2）+ `cmd/ardea` 2 + `cmd/ardea-desktop` 2 + `plugins/parser-docx-go` 1。
- 文档 11 份、约 2,000+ 行；每分册末尾/表格给出文件:函数/行号、常量值与候选问题编号（F-*）。
- 高危问题 8 项（见 10.1），其中 F-X-1/F-EXP-12/F-S4-1/F-READ-2 已回读源码复核，F-PLG-L1/F-SYN-3/F-READ-6/F-QUERY-1 为静态推断待测试复现。

## 局限与未做

- **未运行测试/未动态复现**：全部结论来自源码阅读与静态推理；标「待核实」的问题需写回归测试或最小复现确认。
- **未审 UI**（`ui/`、`assets/` 的展示层）；桌面端仅审了启动入口与 `buildinfo`。
- **未审 `repos/`**：多份第三方参考仓库（LightRAG、RAGFlow 等）非本项目运行代码，不纳入审计。
- **测试文件未审**（`*_test.go`），但测试可能暴露预期行为；需要时可按 10.4 优先级补读对应包测试。
- 文档中的行号基于当前 HEAD 工作树（未提交改动）；代码变更后行号可能漂移，以函数名/符号为准。
