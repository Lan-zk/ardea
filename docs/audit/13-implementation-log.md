# 13 · 修复实施记录（Implementation Log）

> 对应 `12-fix-proposals.md`。本节记录实际落地的代码变更、验证结果与未实施项；业务语义遵循 `docs/architecture/contracts.md` 与 `AGENTS.md`。

## 波次 1（不变量修复）

| 项 | 文件 | 变更 |
|---|---|---|
| F-EXP-12 | `internal/export/book_views.go` | `outline` 改为迭代栈 + `visited` 集 + `maxOutlineDepth=64`；环/超深返回明确错误，不再无限递归。 |
| F-QUERY-1 | `internal/pipeline/query.go` | 节卡片 >4500 runes、归因窗口 >6000 runes 截断时记录 `omittedCards`/`omittedWindows` 并在上下文末追加省略提示。 |
| F-S4-1 | `internal/pipeline/s4_wiki.go` | `sanitizeAnchors` 先缓存 active 锚集合，再统一委托 `quarantineInvalidAnchors`：失效引文删除并打 `【待核实：原引用无效】` 标记，不再静默吞引用。 |
| F-SYN-3 | `internal/pipeline/syntopical.go` | 先截断 `works` 并同步过滤 `books` 再算 positions；报告新增 `TotalWorks` / `OmittedWorks`。 |

## 波次 2（职责与一致性）

| 项 | 文件 | 变更 |
|---|---|---|
| F-X-1 | `internal/pipeline/s4_wiki.go`、`internal/pipeline/reading_mindmap.go`、`reading_pipeline_test.go` | S4 独占 `build/partitions/<hubSlug>.json`（去除 source→reading 目录特例）；deep reading 不再写 `partitions.json`，改写 `build/reading/<book>/<rev>/reading-rows.json` 仅作展示索引；删除两套分区匹配/ID 逻辑中的 reading 侧 `buildPartitions`；`LoadPagePartitions` 与 `RefreshReadingViewWikiSlugs` 统一读 S4 清单。 |
| F-READ-2 | `internal/pipeline/reading_mindmap.go`、`internal/wiki/reading_status.go`、`internal/service/service.go`、`internal/service/commit.go` | `unitStatusForDisplay` 接收 DB 锚状态映射（缺失按 orphaned），非 active 锚不再显示 `verified_evidence`/可引用；新增 `wiki.RefreshReadingViewAnchorStatuses` 原地重算 matrix/mindmap 状态并重算结构节点；接入 `reloadAnchors`、`ResolveNeedsReviewAnchor`、`syncImport`。 |
| F-PLG-L1 | `internal/plugins/lease.go`、`manager.go`、`internal/parser/plugin_host.go`、`internal/service/plugins.go`、`lease_test.go` | Pending 运行记录在 `cmd.Start` 成功后经 `ExecSession.MarkStarted` 原子改写为子进程 PID（Pending=false）；`checkRuns` 对 Pending 仅在同一启动且 host PID 存活且未超 `pendingRunTTL=2min` 时判活；单测覆盖 MarkStarted/实例不匹配/TTL 过期。 |

## 波次 3（证据纯度与信任边界）

| 项 | 文件 | 变更 |
|---|---|---|
| F-READ-6 | `internal/pipeline/reading_pass2.go`、`reading_normalize_test.go` | 有 quote 但无法逐字回投的 draft 直接进入 `Rejected`，不再降级保留为 hypothesis；空 quote 推断与逐字命中路径保持不变；新增单测。 |
| F-SVC-8 | `internal/service/service.go` | `reloadAnchors` 检测到状态/迁移说明变化时先回写 `build/anchors/<book>.jsonl` 真源再写 SQLite 镜像。 |
| F-API-12 | `internal/api/server.go` | 非 loopback 监听在 `ARDEA_ALLOW_REMOTE=1` 下强制要求 `ARDEA_API_TOKEN`，缺失拒绝启动；配置 token 后所有请求校验 `Authorization: Bearer`（常量时间比较），失败 401。 |
| F-API-1 | `internal/api/server.go` | 写锁忙 409 响应附带 `Retry-After: 1`。 |
| F-API-6 | `internal/service/service.go` | `ReloadLibraryConfig` 保留注入的自定义 provider（`customProvider` 时不重建）。 |
| F-LIB-1 | `internal/library/library.go` | `Reload` 先加载全部配置到局部变量，再在 `l.mu` 下一次性原子替换字段。 |
| F-MCP-1 | `internal/mcp/server.go` | `query_library` 的 `save`/`slug` 写入需显式设置 `ARDEA_MCP_ALLOW_WRITES=1`，默认拒绝。 |
| F-WS-1 | `internal/workspace/store.go` | `SaveThread/DeleteThread`、`SaveOutput/DeleteOutput` 各自增加 `.threads.lock` / `.outputs.lock` 文件锁，与 annotations/pinboard 一致。 |
| F-SVC-64/65 | `internal/service/wiki.go`、`internal/service/scope.go` | 新增 `syncBleveCuration()`：curation alias/merge/do_not_merge/remove/shelves/relations 写入后立即向已打开 Bleve 推送词典与消歧规则，不再等重启。 |
| 9.1 文件↔SQLite | `internal/wiki/pending_sync.go`、`internal/service/wiki.go`、`internal/api/server.go` | Wiki 文件写成功但 SQLite 同步失败时写入 `wiki/.pending-sync.json`；`Service.Open` 时 `ReplayPendingWikiSync` 重放并清理。 |

## 波次 4（性能与可复现性，部分实施）

| 项 | 文件 | 变更 |
|---|---|---|
| F-SVC-12 | `internal/service/service.go` | `loadSectionConcepts` 增加按 `map.json` + cards 目录文件 `(name,mtime,size)` 指纹的进程内缓存，写路径变化自动失效。 |
| LLM 决策审计 | `internal/pipeline/audit_log.go`、`reading_pass2.go` | Pass 2A 每节写入 `build/audit/llm-decisions.jsonl`（prompt hash / input digest / model / output digest / accepted / rejected / downgraded，不存原文）。 |

## 未实施 / 主动取舍

- **F-API-2（POST /books 不持 writer/stores 锁）**：尝试统一加锁后与既有并发契约测试 `TestHTTPImportAllowsReindexAndDelete`（导入期间允许 reindex / delete 取消 OCR）冲突，已回退。该并发依赖 library 文件锁与取消机制，真正重构需要把导入拆成状态机，不在本轮范围。
- **波次 4 其余项**：`ListSectionBlocksByBook` 批量查询、`queryWikiPagesScoped` 候选预筛、`saveQueryPage` 多步 intent、S1/S2/S3/S4 决策审计接线、S4 结构化 patch 校验未实施；保留在 12 号文档作为后续计划。
- **测试覆盖**：F-X-1 连续 build/deep 幂等专项测试、F-READ-2 锚状态刷新专项测试仍建议补；现有 `reading_pipeline_test.go` 已改用 `reading-rows.json` 与 S4 manifest 路径。

## 验证记录

```
go build ./...                                                    # 通过
go test ./internal/pipeline ./internal/wiki ./internal/export \
        ./internal/api ./internal/mcp ./internal/plugins \
        ./internal/workspace ./internal/library ./internal/retrieval ./internal/llm ./internal/storage/...
# 346 passed / 7 failed / 6 skipped；7 个失败均为本机缺少 python3 的插件脚本测试（exit status 9009）及 marker 未生成，非本次改动
go test ./internal/service -run ...                               # 非 python 用例全部通过
```
