# 06 · 检索、模型调用、Wiki 存储与导出

> 覆盖 `internal/retrieval`（retrieval.go 614、ppr.go 397）、`internal/llm`（provider.go 78、composite.go 81、cache.go 173、budget.go 450、openai.go 1132）、`internal/wiki`（pages.go 147、lock.go 388）、`internal/export`（html.go 171、obsidian.go 366、book_views.go 268、pptx.go 12）。
> 数据流：检索层把查询变成词项/命中/窗口 → llm 层发请求/缓存/记账 → 构建层写 wiki → wiki 包做页面解析、人工章节合并、正式回链判定 → export 把 wiki 渲染为离线 HTML/Obsidian 与阅读视图导出。

## 6.1 检索基础（internal/retrieval）

### 6.1.1 词项抽取与消歧
- `ExtractUnicodeTerms(q)`（`retrieval.go:33`）：CJK（Han/Hiragana/Katakana/Hangul）连续段输出**重叠 bigram**（长度 1 输出单字），非 CJK 字母数字 word 连续且 len≥2（或单个数字）才输出；全部小写、去重保持原序。→ 下游 Bleve 查询与子串打分都用这套 term；单字中文查询词少，多字词拆 bigram 可能产生噪声匹配。
- `ResolveSectionBlockMatch(ctx, meta, sectionID, rawQuestion, maxBlocks)`：当命中是节级（无 BlockID / kind=section）时，用 IBF（inverse-block-frequency，`log(1+(n-df+0.5)/(df+0.5))` 下限 0.25）在节内 body 块里找最相关 block；无命中或无可选块 → `MatchKind="section_navigation_only"`，返回 body[0] 或 blocks[0]；有命中 → `matched_block`。`ResolveSectionBlocks` 为 deprecated 包装。
- `ContiguousHeadingSections(ctx, meta, bookID, revID, sectionID)`：同 HeadingPath 前后各 1 节（同标题独立节也会被视作续章 → F-RET-6）。
- `SelectArgumentBlocks(ctx, meta, sections, rawQuestion, maxBlocks=2)`：跨节合并 body 块，IBF 选主块；若 maxBlocks>1，加入：(a) 该节 claims 锚点 active 且 stance∈{refute, ironic, report} 的 `verifiedRebuttalBlocks`；(b) 含 contrast marker（然而/但是/谬误/反驳/相反/并非如此/实则/不过/错误/however/reject/fallacy/mistake/on the contrary/nevertheless/refute）且与主块/问题共享词；(c) 主块含对比 marker 且位于更前的共享词块；(d) 命中 anaphor marker（上述说法/这种推论/前述观点/此说/这一看法/这种看法/this view/such a claim/that argument/above claim）但未被选中的 → 返回 `hasUnresolvedAnaphor=true`，调用方（query）追加提示。**stance=report 被当作 verified rebuttal**（F-RET-2）。
- `InterleavedMultiTermSearch(ctx, lex, base, terms, excludeBlockIDs, limit=8)`：逐 term 独立检索（最多 12 term，perTermLimit=max(limit,8)），按 rank 轮询交错合并，去重键优先 BlockID 否则 DocID，设 `MatchedTerm`；空 lex 报错。
- `BuildBookChannelCoverage(ctx, meta, cards, bookIDs, restricted)` + `FormatCoverageSummary`：按书统计已抽取节/跳过节/解析节/词法索引节（=解析节，注释承认无独立词法探针）/卡片解释节，输出 `## 检索覆盖范围（Coverage）`。空+restricted 提示"当前筛选范围内没有匹配的书目；不能据此推断全库空白"。每书每节调用 `ListSectionBlocks`（N+1，F-RET-3）。

### 6.1.2 条件 PPR 与重排（ppr.go，默认关闭）
- `RunBoundedPPR(cfg, units, edges, seeds, limit)`：`Enabled=false` 直接 `(nil,nil)` 零分配；`AllowedBookIDs` 为空视为"不允许任何书"返回空；`AllowedRelations` 默认 `pprExplicitEvidenceRelations={defines,answers,supports,refutes,qualifies,supersedes,resolves,foreshadows,cites,cross_ref}`（显式排除 SKOS broader/narrower/related/skos:*），传入非白名单关系直接报错 `ppr: relation %q is not an explicit evidence relation`。
- 节点过滤：ID 非空去重、书在白名单、`ActiveRevisionByBook[u.BookID]` 必须存在且 `==u.RevisionID`；边过滤：关系白名单、Status 空或 "active"、两端在节点集、边 BookID/RevisionID 允许、`model.ValidateEdge(from.Kind, relation, to.Kind)` 通过；**去重键为有向 (from,to)**（同一对节点的不同关系完全合并为一个邻边）。
- 截断：从 seeds 做确定性 outbound BFS 求 hop，按 seeds→hop 升序→node ID 排序取前 `MaxNodes`（默认 256），保留的 seeds 均匀 teleport；迭代 power iteration（alpha 默认 0.85、maxIter 50、tolerance 1e-8、dangling 重分配）；输出 `PPRHit{NodeID,BookID,RevisionID,SectionID,BlockID,Score,Hop,MatchKind:"graph_navigation_only"}` 按 score desc→nodeID 排序截断 limit。**输出仅可作导航线索，不得直接升级为正式引文**（契约）。
- `ApplyOptionalRerank(ctx, enabled, r, query, candidates, limit)`：未启用或 r nil 时原样返回零开销；否则 `r.Rerank` 错误包 `rerank: %w`。
- 候选问题 F-PPR-1：MaxNodes 截断按跳数+ID 而非 PPR 分数，高相关但跳数远的节点可能被裁；F-PPR-2：edge 去重把同对节点多关系合并（丢关系语义，但导航用途可接受）；F-PPR-3：BFS 只沿出边，种子节点的入边邻居不可达；F-PPR-4：`hop` map 中未出现在 candidates 的边应已被 kept 过滤。

## 6.2 模型调用层（internal/llm）

### 6.2.1 接口与组合
- `ModelProvider`：`ChatText/ChatJSON/EstimateCost`；`StreamProvider` 扩展 `ChatStream`；`ChatRequest` 含 Model/Messages/Temperature/MaxTokens/SchemaName/JSONSchema/Tools/ToolChoice/BypassCache；`ChatResponse` 含 Content/ToolCalls/FinishReason/Model/tokens/CostUSD/CacheHit。
- `CompositeProvider{Chat, ChatModel}`：透传；`SupportsStream`/`ChatStream` 在底层非 StreamProvider 时退化为普通 ChatText 后一次性回调 `OnTextDelta`；`WithBudget` 浅拷贝并向下透传（若底层实现 `WithBudget`）。
- `ProbeConnection(ctx, provider, model)`：发 `"Reply with OK only."`、MaxTokens 128、Temperature 0、BypassCache=true，返回耗时与内容（doctor/连接检测用）。

### 6.2.2 文件缓存（cache.go）
- `ChatFingerprint` / `chatFingerprintWithEnv(req, baseURL, jsonMode, temperature)`：`v2\0mode\0baseURL(trim /)\0model\0MaxTokens\0json(Messages)\0sha256(JSONSchema)\0temperature(float -1)` 的 SHA-256；**注意 Tools/ToolChoice 不参与指纹**，但带工具的请求被强制 BypassCache（`ChatStream` 与缓存读写条件 `len(req.Tools)==0`），不会错用缓存；`SchemaName` 不参与指纹但 `JSONSchema` 参与。
- `FileCache`：`<dir>/<key[:2]>/<key>.json`；`path` 拒绝空、`/\`、`..`；`Get` 失败/解析失败返回 `(nil,false)` 静默未命中；`Put` 写临时文件 `.tmp-*`→Write→Sync→Close→Rename（唯一带 fsync 的原子写之一）；进程内 RWMutex 串行。

### 6.2.3 预算记账（budget.go）
- 价格表 `modelPrices` 顺序匹配（子串，gpt-4o-mini 在 gpt-4o 前）：gpt-4o-mini 0.15/0.60、gpt-4o 2.50/10.00、deepseek-chat 0.27/1.10、qwen-plus 0.40/1.20、text-embedding-3-small 0.02/0；已知免费 local/none/ardea-local-hash-v1；未知模型 `EstimateCost` 回退默认 0.50/1.50，`EstimateCostStrict` 返回 `ErrUnknownModelPricing`。**无 deepseek-flash/reasoner、qwen-max 等型号条目**（配置默认 auto/deepseek-flash 会走默认价 → 估算偏差，F-LLM-1）。
- `EstimateTokens`：CJK rune 1.5 token，其他非空白 0.35，向上取整。
- `BudgetTracker`：`limitUSD<=0` 不限；`Reserve(est)` 在 `spent+shared+reserved+est > limit` 时标 incomplete("budget exceeded") 并返回 `ErrBudgetExceeded`（注意 `Reserve` 超限直接拒绝，无部分预留）；`RecordReservation(id, cost)` 释放指定预留（id=0 释放最老）；`RecordShared`/`Record` 超限只标 incomplete 并返回错误；`ReleaseReservation(id)` 取消；`MarkIncomplete` 记录原因（去重拼接）；`Breakdown`/`Spent`/`LimitUSD`/`Remaining`。`Release(estimated)` 私有方法按金额释放最老匹配项。pending 的 `order` 切片在取消/释放中间元素时 O(n) 删除（小规模可接受）。
- 候选问题 F-LLM-2：`RecordShared`/`RecordReservation` 超限后**已花超的部分仍被计入 spent**（标记 incomplete 但不回滚），调用方必须检查 `recorded` 后的错误；openai.go `sendChat` 在 `RecordReservation` 返回错误时直接返回错误并丢弃响应内容（请求已实际完成）→ 超限时丢失结果。
- F-LLM-3：`Reserve` 在 `limit<=0` 返回 `(0,nil)`——无预算时 reservation id 始终 0，`RecordReservation(0,...)` 走"释放最老"分支；无 pending 时无害，但若混用无限/有限 tracker 语义不同。
- F-LLM-4：`estimateMessagesTokens` 忽略 ToolCalls/Tools schema；`sendChat` 的 completionEst 取 MaxTokens（未传时 512），可能严重低估预留。

### 6.2.4 OpenAI 兼容实现（openai.go）
- 构造：默认 `MaxRetries=3`、backoff 2s；自定义 Transport（Dial 15s、TLS 15s、ResponseHeader 180s、IdleConn 90s）；`normalizeBaseURL` 空→`https://api.openai.com/v1`，无路径补 `/v1`；`FallbackBaseURLs` 去重追加。
- `WithBudget`：克隆 provider（锁内读 resolvedBase）绑定新 tracker。
- `ChatText`：调 `chat(jsonMode=false, deferCache=false)`；若错误文本含 `"cut at its length"`（旧版截断文案，实际 ErrOutputTruncated 文案为 `"llm: output truncated (finish_reason=length)"`，**该分支基本永不触发**，死代码，F-LLM-5）则 BypassCache + MaxTokens≥24576 重试一次。
- `ChatJSON`：补默认模型/温度；fingerprint；`chat(..., jsonMode=true, deferCache=true)`；`stripCodeFences`→`extractJSON`（取首个 `{`/`[` 到最后一个对应闭括号）→`json.Unmarshal`；失败则**带 `"Return valid compact JSON only."` 续问 + MaxTokens≥16384 重试一次 live**；仍失败返回 `llm: decode JSON response: %w`；成功后非 BypassCache 且非缓存命中时写缓存 `cleaned`。注意重试时追加消息但**指纹仍是原始 req**（缓存键未含追加的提醒消息 → 若第一次成功则写入原键，不影响正确性；若原请求文本相同但此前失败，则不会再试）；且重试后如果成功，缓存写入的 `cleaned` 是第二次响应而指纹对应该第一次请求——可接受但需注明。
- `chatWithStream`：缓存查询（无 tools）；估算 prompt tokens（messages + JSONSchema）；`sendChat`；若 `finish_reason=="length"` 且无 toolCalls：若 MaxTokens≥32768 返回 `ErrOutputTruncated`，否则 BypassCache + MaxTokens=32768 重发（回调 `OnTextReset`），累加 tokens/cost，仍 length → ErrOutputTruncated；空内容且无 toolCalls → `llm: empty completion`；成功写缓存（!deferCache）。错误未 wrap 成 typed（除 ErrOutputTruncated）。
- `sendChat`：每次先 `budget.Reserve(estCost)`（EstimateCost(promptEst, completionEst)）；构造 payload（jsonMode 时 `response_format`：有 JSONSchema→`json_schema{name:SchemaName||"response", schema}`，否则 `json_object`）；`postChatWithStream`；无 choices 报错；usage 全 0 时用估算；`budget.RecordReservation(resID, cost)`。
- 端点解析 `resolveEndpoint`：单 URL 直用；多 URL 首次逐个 `probeHealth`（GET `<base>/health`，3 秒超时，200 或 404 视为健康，503 每秒重试最多 3 次），成功后固定 `resolvedBase` 直到请求网络错误时清空重试；全部不可达报 `llm: all chat endpoints unreachable (...) ; check service status`。凭据安全：仅当 `allowCredentialForBase(primary, base)`（同 scheme+host+port，规范化后相等）才附加 `Authorization: Bearer <key>`；跨源 fallback 不发送 key，且 401/403 时错误附加提示 `(cross-origin fallback endpoint did not receive primary API key; update base_url to the active endpoint)`。
- `postChatWithStream`：始终 `Stream=true` + `stream_options.include_usage=true`；超时 attemptCeiling=20min（每个 attempt 单独 WithTimeout），SSE 空闲 180s（timer 到点关闭 body → 报 `stream idle timeout`）；重试 `attempts = maxRetries+1`，指数退避 cap 30s，尊重 `Retry-After`（仅整数秒，cap 30s）；网络错误清 resolvedBase 后重试；2xx 但 `Content-Type` 含 `text/event-stream` → `readSSEChatResponse`（首字节前 `OnTextDelta` 包装记录 emittedDelta；SSE error 若瞬时标记→转 `errEmptyStreamContent` 触发重试（若已 emitted 则回调 OnTextReset），否则 `fatalStreamError` 不重试；`errEmptyStreamContent` 且已有一次尝试时降级 `Stream=false` 再试）；非 SSE 200 用 `io.LimitReader(16<<20)` 读 JSON；空内容（非 length）视为错误重试；错误状态：
  - 400/422 且 `degradations<3` 且非 tools 参数拒绝：依次降级 `stream_options`→`response_format`→`stream`（每次一种，重发），tools 参数拒绝直接返回错误；**这一降级对 jsonMode 的 `response_format` 取消后仍会按 JSON 解析内容**（解析失败再走 ChatJSON 重试）。
  - 401/403/404/429/408/5xx：429/408/5xx 可重试；其他直接失败。非 2xx 响应体限 1MB 用于错误文案。
- `readSSEChatResponse`：`data:` 行解析 JSON chunk，支持 `delta.content`（含 `reasoning_content` 忽略）、工具调用分片按 index 组装、`chunk.Error` 分类、usage 累计（stream_options include_usage）；`[DONE]` 或 finishReason 后正常结束；未见 DONE 且无 finishReason → `llm: stream truncated before completion`；空内容且无 tools 且非 length → `errEmptyStreamContent`；畸形 chunk 在 DONE 前且无 finishReason → `llm: malformed stream chunk: %w`；toolCalls 按 index 排序组装为 `openAIToolCall`。
- `parseRetryAfter` 仅支持整数秒；`sleepCtx` 可被 ctx 取消。
- 候选问题：
  - F-LLM-5：`ChatText` 的 `"cut at its length"` 分支与当前 `ErrOutputTruncated` 文案不匹配（死代码），旧文案来自早期版本；实际截断重试已在 `chatWithStream` 内做（32768）。
  - F-LLM-6：SSE 流中 `reasoning_content` 被丢弃；若模型只输出 reasoning 无 content，会判定空内容而重试/失败（对推理型模型兼容性风险）。
  - F-LLM-7：`extractJSON` 取首个 `{` 到最后一个 `}`，若模型回复含多个 JSON 对象/尾注带 `}` 会切开错误文本；无平衡括号解析。
  - F-LLM-8：HTTP 非流式 JSON 响应读取上限 16MB，超限被截断后 `json.Unmarshal` 报错 `decode response`（无明确超限提示）。
  - F-LLM-9：缓存指纹不含 Tools/ToolChoice（虽然带 tools 时禁用缓存），若未来允许带 tools 缓存会串键；`SchemaName` 不在指纹内但 schema 内容在。
  - F-LLM-10：`postChatWithStream` 在 `errEmptyStreamContent` 降级为非流式后，payload 被就地修改且重试循环共享；后续 400 降级 switch 仍按 stream_options→response_format→stream 顺序，可能再次关闭已关的 stream（degraded=false 则跳过）——逻辑正确但可读性差。
  - F-LLM-11：`recorded=true` 在 `RecordReservation` 前设置；若 `RecordReservation` 返回 ErrBudgetExceeded，响应内容被丢弃但费用已入账（见 F-LLM-2）。
  - F-LLM-12：`probeHealth` 忽略 ctx 取消以外的健康检查差异（404 视作健康），对不提供 `/health` 且路径前缀不同的网关（如 `/v1` 代理）可能误判不可达/可达。

## 6.3 Wiki 页面模型与人工编辑保护（internal/wiki）

### 6.3.1 解析（pages.go）
- `ReadPageFile` / `ListWikiPages`（WalkDir 跳过 `.` 开头目录，只读 `.md`，任意解析失败中止）/ `ReadWikiPage`（先按 slug+`.md` 与各 PageTypes.Directory/slug+`.md` 快路径，验证 `p.Slug==slug`；否则全量 List 线性找）——`ReadWikiPage` 慢路径 O(all pages) 且 slug 校验防止路径穿越（`filepath.IsLocal` + 不含 `/\`）。
- `ParsePage`：frontmatter 以 `---\n` 开始、`\n---\n` 结束（无结尾 YAML 时当正文）；slug 缺省取文件名；`AnchorIDs=ExtractAnchorIDsWithMap(body, fm.Anchors)`；`WikiLinks=ExtractWikiLinks(body)`。
- `SyncWikiPage`：`ExtractWikiLinks` 出 wikilink 边（Kind=wikilink, Weight=1）+ `EvaluateFormalBacklinks` → `Meta.ReplaceWikiLinks`。
- `EvaluateFormalBacklinks`：正文先 `CitationBody`（`ExpandNumberedCitations(md, anchors)` 展开编号脚注 → 去 `reDefinition` 定义的 a_ 脚注定义行）；匹配 `reCitation = \[\^(a_[\w-]+)\]|\{\{quote:(a_[\w-]+)\}\}`；`{{quote:}}` role=quote；`[^a_x]` 默认 citation，若前文紧邻 `“Exact”`（或 Exact 自带中文引号且前缀以其结尾）则 role=quote；锚点必须存在、`Status==active` 且 `!AttributionDrift` 才产 backlink（key 为 (id,role) 去重）→ 这与"needs_review/orphaned 不进 formal backlinks"一致。

### 6.3.2 渲染与人工章节（lock.go）
- `render` 系列：`RenderPage(fm, body)` 用 `sectionHashes(body)` 覆盖 `SectionHashes`（machine baseline）并 Marshal；`RenderHumanEditedPage(existing, fm, body)` 对每个 section：新 hash 与旧 section hash 相同且旧 owner 非空 → 继承旧 owner（通常是 "human"），否则 "human"——**注意此函数把所有 section 的 owner 缺省都设为 "human"**（只要 existing 为空或旧 hash 不同即写 human），实际调用方需只在人工保存路径使用。`MarshalPage` 简单 `---` YAML + 空行 + body（确保结尾换行）。
- `SplitSections`：按行扫描，跳过 fenced code（``` 或 ~~~，要求闭合 fence 同字符、长度≥开 fence、其余空白）；只在 fence==0 且行首精确 `## ` 处切分；preamble 为第一个 H2 之前；section.Body `TrimSpace`。`heading` 只取 `## ` 后 trim，重复标题用 occurrence（`heading#2`...）。
- hash 与归属：`HashText` = `sha256:` + 前 16 字节 hex，归一 CRLF→LF 并 TrimSpace；`sectionHashes` 键： preamble `__preamble__`、section `heading`（第 1 次）或 `heading#N`（第 N 次，N=occ+1）。
- `IsPreambleHumanOwned` / `IsSectionHumanOwned`：existing nil / 空内容 → false；stored 为空或 "human" 或 `HashText(body)!=stored` → human。occ>0 且新键缺失时回退查无后缀 `heading` 键（兼容标题重复变化）。
- `HasHumanEdits`：Locked、任一 owner=="human"、preamble/section human-owned 任一即 true。
- `MergePreservingHumanSections(existing, generatedBody)`：Locked → 返回 existing.Body 全文 + `["* (page locked)"]`；否则分别对 generated 的每个 section 检查旧页同 key 且 `IsSectionHumanOwned` → 保留旧 section；**生成模板中不存在的旧 section 若为 human-owned 则追加保留**（位于生成 sections 之后，原顺序）；preamble 同理；输出格式：preamble + `## Heading\n\nbody` 以 `\n` 分隔，尾部 TrimSpace+"\n"。`humanOwned` 返回键列表。
  - 候选问题 F-WIKI-1：生成页若删掉了某个机器所有（非 human）的 section，`MergePreservingHumanSections` 不会保留（正确，属机器刷新）；但"生成模板中不存在但旧页为 human-owned"的 section 被追加到**末尾**，可能破坏逻辑顺序（如"原文明示"被移到附录后）。
  - F-WIKI-2：`renderHumanEditedPage` 语义把所有未变 section 也标 human（若旧页无 SectionHashes，owner=human）→ 若用于自动重写路径，首次重写会把机器内容锁成 human；需核对调用方（`s4_wiki.go` 的 `renderCompiledPage` 是否调用它）。
  - F-WIKI-3：`sectionHashes` key 依赖 heading 文本，模型/人工改 heading 会生成新 key、旧 key 丢失 → 旧 section 被视为新 section（human 内容若改标题仍因旧 section 不在 generated 中且 human-owned 被追加保留，但会出现重复标题两个 section）；`IsSectionHumanOwned` 对 occ>0 回退查无后缀 key 可能与另一个同名 section 混淆。
  - F-WIKI-4：`EvaluateFormalBacklinks` 仅识别紧邻中文引号的 quote role 回退；`{{quote:}}` 之外的手写引号引文不会识别为 quote role；且 `CitationBody` 的 `reDefinition` 只匹配 `^\[\^a_...\]:` 且续行缩进恰好 4 空格，缩进不同会残留定义行被当引用或漏删。
  - F-WIKI-5：`HasHumanEdits`/`MergePreservingHumanSections` 对重复标题的 occurrence 基于当前旧页顺序；若人工增删同名 section 导致编号移位，hash 键错位会被判为 human-owned 而保留错误内容（相对安全但可能保留过期内容）。
  - F-WIKI-6：`AppendLog` 直接 `O_APPEND` 写无锁无原子，并发（s4 与 query/service）可交错；日志无轮转。
  - F-WIKI-7：`ExtractAnchorIDsWithMap` 先 `CitationBody`（会展开编号脚注）再正则，避免编号被重复计入；但 `{{quote:}}` 内联引用与 `[^a_x]` 同时存在会各计一次（去重 map 处理）。

## 6.4 导出（internal/export）

### 6.4.1 过滤与准备
- `parseExportOptions(args ...any)`：支持 `ExportOptions`/`*ExportOptions`/`model.Scope`/`*model.Scope`/`[]string`/nil，其他类型报错。`ExportOptions{BookIDs, Scope}`：**nil BookIDs + 空 Scope = 全库；非 nil 空 BookIDs = 不导出任何书**。
- `resolveExportFilter`：scope 非空需 meta 并 `ResolveBookIDsByScope`；BookIDs 非 nil 与 scope 结果做交集（scope 为空则直接用 BookIDs）；返回 `(allowed, filtered, err)`；空 allowed 仅 `index.md` 通过。
- `pageMatchesFilter`：index.md 总保留；对 source 页（PageType=="source" 或 rel 以 "sources/" 开头）取 slug 去 `_dN` 后缀为 bookID；其余页遍历 `AnchorIDs` 查 `GetAnchor` 收集 BookID；**页面涉及的所有书都必须在 allowed 才导出**（跨书综合页只要有一本不在范围就被排除，F-EXP-1）。
- `prepare(ctx, meta, page)`：`CitationBody` 展开编号；meta nil 且有引用报 `missing citation metadata`；`pageAnchors` 包装 cache（每页独立缓存锚点）；`EvaluateFormalBacklinks` 得 formal 集合；按出现顺序遍历 `citation` 正则去重生成 notes：
  - `{{quote:id}}` 一律替换为 `[^id]`（输出页统一脚注形态）；
  - 锚点缺失 → note `{id, "[引用缺失]", "索引中未找到该锚点记录"}`；
  - `GetBook` 缺失/出错：出错返回错误，缺失 source=`[原典书目缺失]`；否则 `Author + FormatBookTitle(Title)`；
  - `Status==orphaned` 前缀 `[引用缺失] `；否则若非 formal 集合成员（needs_review/drift/未成正式回链）前缀 `[待核对] `；追加 SectionPath `" / "` 连接与 PageLabel；
  - quoteText=a.Exact；`needs_review` 或 `AttributionDrift` 时附加 AttributionDriftNote、MigrationNote、以及不同时的候选新译文 `"；候选新译文："+CandidateExact`；**导出不会删除/隔离失效锚点，只加前缀与说明**（与页面内联 `【待核实】` 互补）。
- 候选问题 F-EXP-2：notes 生成按 `citation.FindAllStringSubmatch(body)` 的出现顺序，但 `body = strings.ReplaceAll(body, "{{quote:"+id+"}}", "[^"+id+"]")` 在循环中对所有同 ID 替换（首见即全替换，后续 `seen` 跳过），body 上前文的 `[^id]` 引用在正文被保留而脚注定义在底部统一输出（HTML 渲染为 sup 链接；Obsidian 输出 `[^id]: source` 定义）。`{{quote:}}` 内联引文在 Obsidian 导出中**丢失原文引号文本**，只留 `[^id]` 引用与底部 note（引文在 `## 引文与出处` callout 里呈现）——是否可接受需记录为设计行为。
- F-EXP-3：`pageMatchesFilter` 对非 source 页在没有锚点时返回 false（0 本书）→ 任何无引用的 concept/topic/index 页在范围导出中被排除（index 除外）；跨书页面要求全部书在范围（见上）。
- F-EXP-4：`exportPages` 直接 `root.WriteFile` 覆盖目标文件，不清理输出目录中上次导出的旧页面（`OutDir` 已有 stale html/md 残留）；仅在 `os.SameFile(wikiDir, outDir)` 时拒绝覆盖源 wiki。
- F-EXP-5：`known` 校验要求 `p.Slug` 为单段（`filepath.Base(p.Slug)==p.Slug`），index/log 的 Slug 已被设为 `index`/`log`；子页 `_dN` 等单段 slug 可过；但正常 wiki slug（如概念/主题页 slug 是否含 `/`？若含则导出失败——需核对实际 slug 格式；从 s4 `Rel` 与 slug 设计看 slug 多为无斜杠 ID，但 `topic/xxx` 这类若存在会触发 `invalid or duplicate wiki slug`）。
- F-EXP-6：`prepare` 对 `GetAnchor` 的 DB 错误（非 ErrNoRows）会直接返回错误中止整个导出（`pageAnchors.GetAnchor` 只在 err==nil 时缓存 nil；ErrNoRows 归一为 nil,nil）。
- F-EXP-7：HTML `renderHTML` 仅链接文本节点中的 `[[slug]]`/`[^a_x]`，跳过 `<code>` 内文字与 `<a>`/`<img>`；inline 正则会替换已经过 `html.EscapeString(tok.Data)` 的文本，因此 label/slug 需 `html.UnescapeString` 再处理（实现正确）；但 `boundary` 正则用 `strings.Replace(h, "<h2>", ...)` 仅替换第一个匹配标签，边界标题若本身含 `<` 不会匹配（HTML 中 `<h2>` 文本被转义，标题含 `<` 时 class 不生效，低危）。

### 6.4.2 HTML / Obsidian 渲染
- `renderHTML`：不转义 frontmatter 内容除 title；`<h1>` 仅在 body 不以 `# ` 开头时补；`goldmark` 启用 Table/Strikethrough；HTML tokenizer 遍历：文本节点替换 inline（脚注引用 `[^id]` → `sup><a href="#id">[n]`，n 为 notes 序号；wikilink 若 slug 在 known 中 → 相对链接 `pages/<escaped>.html` 或 `../index.html`；未知 slug 只显示 label）；`<code>` 内字面；`<a>` 跳过（保留原样？代码里 `continue` 不输出该 token——**注意 `<a>` 开始/结束标签被跳过，但文本内容照常输出，金标生成的链接被剥离成纯文本**，F-EXP-8）；`<img>` 只输出 alt 文本（不打包资源，安全）；index 页附加按 PageType 分组的页面目录（`<h2>页面目录</h2>`）；notes 输出 `<h2>引文与出处</h2><ol>` 每项 `id=anchorID` blockquote quote + cite source；最后给 `原文明示/跨书归纳/库中空白` 三类 H2 加 class literal/inference/gap。
- `renderObsidian`：title 为 H1（body 未以 `# ` 开头时）；正文；notes 输出 `## 引文与出处` 下 `> [!quote] source\n> quote` callout 列表 + `[^id]: source` 脚注定义（**`[^id]` 定义只有 source，不含 quote 文本**；正文 `[^id]` 引用由 Obsidian 解析到该定义）。
- 候选 F-EXP-8：renderHTML 对 markdown 生成的所有 `<a>` 标签直接 `continue` 丢弃（含开始与结束标签），故正文中普通 Markdown 链接 `[text](url)` 会变成纯文本（仅 wikilink 与脚注保留链接能力）；`<img>` 同理。
- F-EXP-9：HTML 导出索引页 `p.Frontmatter.PageType` 分组按字典序；无分页/搜索；导出无 manifest/校验和。

### 6.4.3 阅读视图导出（book_views.go）
- `outline(m BookMindmap)`：只按 ParentID 建树（忽略跨分支 edge，注释说明可成环）；检测缺失 ID/重复 ID；从 ParentID=="" 根 DFS；若访问节点数 != 总节点数 → `mindmap has a missing parent or parent cycle`。
- `publishedSlug(slug, PublicationStatus)`：未 published → ""；依次回退 slug→WikiSlug→HubSlug；含 `/ \ [ ] | # ^ \r \n :` 或等于 "."/".." → ""（防 Obsidian canvas 注入）。
- `mdEscaper`：转义 `\ | [ ] * ` < >`，CR/LF 变空格。
- `evidenceText(text, unitIDs, anchorIDs, FiveDimStatus, ReaderDisplayBadge, ScopeDisplayContext)`：`SynthesizeReaderDisplay` 生成 badge；仅当 badge.Group=="unexamined_or_lexical_only" 且缓存 display.Label 非空且非 verified 且 Coverage 无 IndexOnly/LexicalIndexed/Parsed 时才采用缓存 display（防止缓存标签覆盖新复核结果）；若 badge 声称 verified_evidence 但无 anchorIDs/unitIDs → 强制 Label="引用缺失"；拼接 `text · Label · 单元 IDs · 原据 anchorIDs`。
- `nodeText(n, canvas)`：structural_group 仅标题+非 verified 的 display label；其他节点 `evidenceText` + publishedSlug；未发布/不可跳转 → 追加 `" · 未发布 / 不可跳转"`；canvas 下 `[[slug]]`，否则 `[slug](sources/<escaped>.md)`。
- `ExportMindmapCanvas(m)`：按 outline 顺序排列 `canvasNode{type:"text", x=depth*440, y=i*200, w=400, h=168, text}`；分支边 ID=`MintPersistentID("branch", parent, child)`；`m.Edges` 各边取 e.ID 或 `MintPersistentID("edge", from, rel, to)`，label=relation (+ " · "+anchorIDs)；校验 edge 端点存在且 edge ID 不重复（否则报 `invalid or duplicate mindmap edge %q`）；输出 JSON（`nodes`/`edges`）。**分支边与内容边共用 edges 数组，若 m.Edges 某条边的 ID 恰好与 branch ID 相同会报重复**（极端）。
- `ExportMindmapMarkmap(m)`：按 outline 输出 `- ` 缩进；outline 失败时降级按原顺序平铺并写警告行 `- 目录层级待核对，以下按原顺序列出`。
- `matrixIndex`：rows/cols 先取声明轴（保留全空行），再按 cells 出现顺序补齐未声明坐标；同坐标多 cell 保留全部（`[]MatrixCell`）。
- `renderCells(cells, rev, asHTML)`：空 → "—"；每 cell ScopeNote.RevisionID 缺省补 rev；`evidenceText`；有 publishedSlug 时 HTML 用 `pageLink(slug, slug, true)`（链接到 `pages/<slug>.html`），md 用 `[[slug]]`；未发布但有 unit/anchor 追加 `" · 未发布 / 不可跳转"`；多个 cell 以 `<br>` 连接（**Markdown 表格单元格内 `<br>` 可渲染，但 mdEscaper 未转义 `|`？`mdEscaper` 会转义 `|`**）。
- `ExportMatrixMarkdown`/`ExportMatrixHTML`：表头第一列空，标题作 caption/H1；HTML 转义 title/row/col，cell text 经 evidenceText 再 html.EscapeString；**ExportMatrixHTML 未在 cell 中追加未发布提示的 HTML 链接（renderCells asHTML=true 只加 text+" · "+pageLink，无未发布提示；与 md 分支不一致，F-EXP-10）**。
- 候选 F-EXP-10：md 分支未发布+有证据追加"未发布/不可跳转"，html 分支没有；`renderCells` 的 `ScopeNote.RevisionID` 赋值在 range 值拷贝上修改再传给 evidenceText（循环变量 c 是拷贝，修改只对本次生效，OK）。
- F-EXP-11：`ExportMindmapCanvas` 布局坐标固定 440×200 网格，无重叠检测/长文本截断；节点数量大时 canvas 巨大。
- F-EXP-12：`outline` 的 DFS 无深度上限，深链/循环靠访问数检测（循环会导致无限递归——**实际 `visit` 无 visited 集，parent 环会递归栈溢出而非返回错误**；若存在环且某节点可达，DFS 无限循环；若环节点不可达则 `len(out)!=len(nodes)` 报错）。**F-EXP-12 为高危**：应加 visited 检测。

## 6.5 候选问题汇总（06）

| ID | 位置 | 严重度 | 摘要 |
| --- | --- | --- | --- |
| F-RET-1 | retrieval.go:ResolveSectionBlockMatch | 低 | IBF 下限 0.25，高频 term 仍得分，短问题单 bigram 命中即 matched |
| F-RET-2 | retrieval.go:SelectArgumentBlocks | 中 | stance=report 被当作 verified rebuttal 候选；对比 marker 为英文小写硬编码（lowered 文本 OK） |
| F-RET-3 | retrieval.go:BuildBookChannelCoverage | 中 | 每书每节 ListSectionBlocks（N+1） |
| F-RET-4 | retrieval.go:InterleavedMultiTermSearch | 低 | 每 term 一次独立 Bleve 查询（≤12），去重键 BlockID/DocID 混用 |
| F-RET-5 | retrieval.go:ExtractUnicodeTerms | 低 | CJK 仅 bigram，单字/三字词切分噪声 |
| F-RET-6 | retrieval.go:ContiguousHeadingSections | 低 | 同名标题的独立节被视作连续章 |
| F-PPR-1 | ppr.go:RunBoundedPPR | 低 | MaxNodes 按 BFS 跳数而非 PPR 分数截断 |
| F-PPR-2 | ppr.go:RunBoundedPPR | 低 | 有向边去重合并同对节点多关系 |
| F-PPR-3 | ppr.go:RunBoundedPPR | 低 | 只沿出边扩散，种子入边邻居不可达 |
| F-LLM-1 | budget.go:modelPrices | 中 | 缺少 deepseek-flash/reasoner、qwen-max 等型号定价，回退默认价估算偏高/偏低且 StrictPricing 会报未知 |
| F-LLM-2 | budget.go/RecordReservation+openai.go:sendChat | 中 | 超限后已花费用仍入账，sendChat 丢弃已完成响应 |
| F-LLM-3 | budget.go:Reserve | 低 | 无预算时 reservation id=0 与"释放最老"语义混用 |
| F-LLM-4 | openai.go:sendChat | 低 | completionEst=MaxTokens 未传时 512，估算偏差 |
| F-LLM-5 | openai.go:ChatText | 低 | `"cut at its length"` 分支与实际 ErrOutputTruncated 文案不匹配（死代码） |
| F-LLM-6 | openai.go:readSSEChatResponse | 中 | reasoning_content 丢弃，推理模型仅 reasoning 时判空失败 |
| F-LLM-7 | openai.go:extractJSON | 低 | 首 `{` 到末 `}` 截取，多 JSON/尾注含括号时错误 |
| F-LLM-8 | openai.go:postChatWithStream | 低 | 非流式响应 16MB 截断后仅报 decode 错误 |
| F-LLM-9 | cache.go:chatFingerprintWithEnv | 低 | 指纹不含 Tools/ToolChoice/SchemaName；当前靠禁用缓存规避 |
| F-LLM-10 | openai.go:postChatWithStream | 低 | 降级逻辑就地改 payload，可读性差 |
| F-LLM-11 | openai.go:sendChat | 中 | RecordReservation 超限返回错误时丢弃已获得响应（与 F-LLM-2 关联） |
| F-LLM-12 | openai.go:probeHealth | 低 | /health 404 视健康，路径前缀网关可能误判 |
| F-WIKI-1 | wiki/lock.go:MergePreservingHumanSections | 中 | 人工新增 section 追加到末尾可能破坏章节顺序 |
| F-WIKI-2 | wiki/lock.go:RenderHumanEditedPage | 中 | 未变 section 在新旧页无 baseline 时也被标 human（需核对调用方） |
| F-WIKI-3 | wiki/lock.go:sectionHashes | 中 | 标题变更导致 hash 键丢失/occ 回退混淆 |
| F-WIKI-4 | wiki/pages.go:EvaluateFormalBacklinks | 低 | quote role 仅识别紧邻中文引号；reDefinition 只匹配 4 空格缩进 |
| F-WIKI-5 | wiki/lock.go:MergePreservingHumanSections | 低 | 同名 section occurrence 移位导致 hash 错位，可能保留过期内容 |
| F-WIKI-6 | wiki/lock.go:AppendLog | 低 | O_APPEND 无锁无轮转，并发交错 |
| F-WIKI-7 | wiki/lock.go:ExtractAnchorIDsWithMap | 低 | 同一锚脚注+内联并存去重（正常）；ExpandNumberedCitations 覆盖仅 fm.Anchors |
| F-EXP-1 | export/obsidian.go:pageMatchesFilter | 中 | 跨书页面要求所有涉及书都在范围，筛选导出可能漏掉综合页 |
| F-EXP-2 | export/obsidian.go:prepare | 低 | `{{quote:}}` 一律转 `[^id]`，Obsidian 引文文本移至底部 callout；内联引文在正文消失 |
| F-EXP-3 | export/obsidian.go:pageMatchesFilter | 中 | 无锚点非 source 页在范围导出中被全部排除 |
| F-EXP-4 | export/obsidian.go:exportPages | 中 | 覆盖写输出目录不清理旧文件 |
| F-EXP-5 | export/obsidian.go:exportPages | 低 | slug 必须单段（无 `/`）否则导出报错（需核对实际 slug） |
| F-EXP-6 | export/obsidian.go:prepare | 低 | DB 错误中止整次导出 |
| F-EXP-7 | export/html.go:renderHTML | 低 | boundary class 正则对含 `<` 标题不生效（HTML 转义后） |
| F-EXP-8 | export/html.go:renderHTML | 中 | `<a>`/`<img>` token 被整体跳过，普通 Markdown 链接/图片只剩文本/alt |
| F-EXP-9 | export/html.go | 低 | 无分页/搜索/manifest 校验和 |
| F-EXP-10 | export/book_views.go:renderCells | 低 | 未发布提示 md/html 分支不一致 |
| F-EXP-11 | export/book_views.go:ExportMindmapCanvas | 低 | 固定网格布局无重叠检测/长文本处理 |
| F-EXP-12 | export/book_views.go:outline | **高** | DFS 无 visited 集合，parent 环可达时无限递归栈溢出（不可达环才返回错误） |
