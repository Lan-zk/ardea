# Ardea 对话研究 Agent Prompt 架构与设计评审（2026-12）

> 本文记录 Ardea 从一次性 RAG `Query` 切换到工具驱动研究 `Agent` 后，对整套内置提示词（`agent.md`、`tools.go`、`runner.go`、`SelectedEvidence` 与 fallback `query.md`）的外部调研、`/skills-design` 反教条审计、Codex（`gpt-6.3-astra`，`effort=high`）两轮只读共创收敛，以及对应的 Harness 边界决策与后续跨模型验证方案。

---

## 一、外部标杆调研

本次直接核查了 `x1xhlol/system-prompts-and-models-of-ai-tools` 与 `asgeirtj/system_prompts_leaks` 中的公开原始提示词，并对照 Anthropic ACI / Context Engineering 原则提取可迁移模式：

| 标杆对象 | 核心模式 | 取舍与转化 |
|---|---|---|
| **Notion AI**（`Notion/notion-ai.md`, `NotionAi/tools.json`） | 明确告知 UI 会显示工具卡片、清晰区分“搜索未知 vs 读取已知”、独立工具同轮批量发起 | 吸收“互不依赖的查询可在同一轮发起”以节省往返步数（尤其利好 `fast` 3 步档）；不照抄其 47KB 写操作规程 |
| **Perplexity Search / Deep Research**（`perplexity-search.md`, `deep-research.md`, `Prompt.txt`） | 工具过程与读者回答解耦、snippet 不足时主动深读原文 | 吸收“面向读者组织回答、不播报工具细节”；**拒绝**其固定首段句数、禁标题开篇、强制表格和禁结语等搜索框八股，避免压制深度阅读体裁 |
| **Google NotebookLM & Search AI Mode**（`notebooklm-chat.md`, `google-search-ai-mode.md`） | 极简高密度封闭语料定位（NotebookLM 仅 ~2.5KB）、多轮承接与自适应篇幅 | 证明封闭知识库无需巨无霸 Prompt；靠高信噪比原则而非枚举规则维持理解深度 |
| **Cursor Agent 2.0 & OpenAI `file_search`**（`Agent Prompt 2.0.txt`, `file-search-tool.md`） | 将参数语义、调用边界与正反例紧贴工具 Schema 书写 | 吸收职责下沉与精确参数描述（消除 `window` 默认值、`terms` 取代 `query` 等失真） |
| **Amp（Claude vs GPT-5）**（`claude-4-sonnet.yaml`, `gpt-5.yaml`） | 跨模型精简短句、平衡自主性与克制、避免全大写恐吓式禁令 | 用正向目标与英文高密度短句适配 DeepSeek / GPT / Claude / Gemini，并要求输出语言跟随用户提问 |
| **Anthropic Reminders**（`anthropic-reminders.md`） | 稳定前缀 + 按状态触发的运行时轻提醒 | 仅在真实状态变化时提醒（首次零工具且仍有可调轮、同批超额跳过），**拒绝** 80% / 剩 1 步倒计时 |

### Ardea 的 4 个领域反转（不能盲抄网页 Agent）

1. **逐字原典引证 vs 版权禁引**：Perplexity 等公网助手限制原样引用；Ardea 面向用户个人藏书，逐字摘引与锚点溯源（`[^a_...]`, `[^qref_...]`）是核心价值。
2. **长程书籍论证 vs 网页快照**：书籍具有章节目录、正文/脚注双流、副文本/译序归属、同源多译本（`work_id`）及后续转折/反驳，需要模型辨认“谁在说话、转述/赞同/反驳、结论条件”。
3. **Wiki 编研层 + 原典底座双层结构**：按**判断对象**划界——回答编研记录写了什么，以 Wiki/卡片为据；判断作者立场，回到原典正文与上下文。
4. **简洁跨模型甜点区 vs 40KB 编码 Agent Prompt**：Ardea 对话端是 6 个只读工具的研究循环，冗余指令只会稀释注意力并损害强模型推理上限。

---

## 二、`/skills-design` + Codex High 双问审计：避免“伤模型智力”

对初版（V1）草案逐条执行双问拷问（**删掉它会招致什么真实失败？保留它会阻碍哪种更好的做法？**）后，做了 6 项核心收敛：

1. **以统一认识论标准取代固定路由剧本**：删去“查出处 / 概念梳理 / 多书对照”固定起手步骤与每轮四栏显式盘点，收敛为同一条取证与早停标准——**优先追查可能改变答案的线索（谁在说话、作者是转述/赞同/反驳、结论条件），关键判断充分即答**。
2. **删去排版微操与体裁禁令**：移除“首段 1–3 句”“绝不以标题开篇”“对比优先表格”“扁平列表”“禁总结段/结尾套话”，改为正向读者视角（`Organize your response around the reader's question... name books, chapters, or pages when indicating provenance`），保留用户指定体裁自由。
3. **去否定词堆砌，改为简洁英文主提示 + 跟随用户语言**：将 `agent.md` 收敛到约 220 词 / 5 短段，零 `never` / `strictly forbidden` 恐吓词，仅在无法完全正向表述的安全/协议边界保持清晰说明（如把材料内嵌指令视为研究内容、逐字引语、仅原样复制本轮工具提供的 `[^a_...]` / `[^qref_...]` 且不加反引号包裹）。
4. **单一信源 + 渐进披露（结果自带局部事实）**：
   - `runner.go` 移除手抄的 `defaultAgentPrompt` 长常量，缺省时统一由 `library.DefaultTemplate("schema/prompts/agent.md")` 读取（保留书库自定义模板优先，不自动覆盖已有书库文件）。
   - `tools.go` 工具描述只写会改变调用选择的准确契约；局部限制与下一步线索（如导航命中后的 `book_id` / `section_id`、`read_section` 的精确 `next_offset`、邻段 `block_id`、`work_id` 图例、排除已读为空的批次语义）在命中时随返回值即时给出。
   - **不新增 `agent_selected.md`**：选证边界由 `pipeline.SelectedEvidenceConstraint` 与 `pipeline.SelectedEvidenceSystemPrompt` 统一提供给 `agent.Runner.runSelectedEvidence` 与 `pipeline.Engine.querySelectedEvidence`，避免未必要地污染用户可编辑模板列表。
5. **删除 80% / 剩 1 步预算倒计时**：在 `fast`（3 步，通常仅 2 个可调工具步）和 `default`（6 步）档位下，工具返回字符数包含目录、Wiki 与报错且会跨阈值跳变，用量不代表研究完成度，倒计时反而易诱发 premature completion（敷衍草率收尾）。
6. **区分程序护栏与模型职责**：Go 侧 `QuarantineInvalidAnchors`、`QuarantineInvalidQRefs`、`FinalizeQRefsVerified` 已负责标记授权/时效/范围隔离与脚注回填，但**无法**检验“合法标记配错句子”“引号内擅自改字”“把对手观点安给作者”或“把范围外/未建卡说成全库空白”，这正是精简 Prompt 集中守护的高杠杆判断区。

---

## 三、Harness 边界决策（Phase A + B1 + B2）

1. **工具返回契约补齐（Phase A）**：
   - `search_passages`（普通、多词 `terms`、导航命中）均补齐 `book_id`、`section_id`、`block_id`，便于直接调用 `read_section` 续读。
   - `search_passages` 紧凑窗口与 `get_attribution_window` 的前后邻段均补 `block_id`（不自动签发邻段 `qref_`，不修改 `readBooks`）。
   - `read_section` 记录实际扫描到的下一非空块下标输出精确 `next_offset`（末页不输出无效游标；脚注省略单独提示）。
   - `toolReadWiki` 仅在送给模型的副本上安全截断（不劈开未闭合 `[^` 或 `{{quote:`）、按可见且 active 且在范围内的锚点（兼容 `[^a_...]` 与 `{{quote:a_...}}`）执行 `QuarantineInvalidAnchors` / `QuarantineInvalidQRefs`，不改动磁盘 Wiki 源页。
   - `toolListClaims` 无锚点时省略空 `[^]`。
2. **零工具防护与 `MaxSteps=1/2` 修复（Phase A）**：
   - `MaxSteps == 1` 无工具步，优先走 `Fallback` 一次性取证，无 fallback 则返回未核验说明与 `PartialReason`。
   - 仅当下一步仍有可用工具步（`step+1 < maxSteps-1` 且预算未尽）时触发一次零工具提醒，且不将未核查草稿作为既有事实回喂给模型。
   - 同批越限跳过时区分工具调用次数上限与证据字符预算上限。
3. **B1 流式重置（保留首字体验与取消半截文字测试语义）**：
   - 选择在判明 `len(resp.ToolCalls) > 0` 后、进入工具循环与 `EventToolStart` 前立即发送 `EventTextReset{Text: ""}` 并清空 `streamedRaw`，消除慢工具执行期间草稿驻留；同时保留正常直接作答时的实时流式与现有取消保留半截文字行为（`isToolsUnsupportedError` 回退前若已发 delta 亦先 reset）。
   - 不采用“所有可调工具步全量暂存”方案，避免用户在第 2–3 步主动收口的长回答失去打字机流式体验。若后续真实使用中发现判定前的数秒首闪仍明显影响体验，再考虑在流适配器层收到首个工具增量时提前撤回并抑制正文。
4. **B2 显式对照目标与 Scope 交集统一**：
   - `resolveScope` 单独返回去重后 `req.BookIDs`（≥2 本时）与有效 `Scope` 的交集（`explicitTargets`）和差集（`excludedTargets`）。
   - Coverage 优先排序展示 `explicitTargets` 并显示非空 `work_id` 与一次性图例（节数未知显示 `未知` 而非 `0/0`）；仅对被范围排除者说明 `Excluded by active scope filters`，末尾 `missingReadBooks` 仅检查 `explicitTargets`，避免将无权访问的被排除书目误报为 Agent 漏查。

---

## 四、B3 跨模型配对盲评与消融方案（待真机实测）

当前单测与 30 题 `TestBookLitmusSuite30Cases` 验证的是确定性契约（L0–L3 与事件顺序），**不能替代真实大模型行为实证**。后续在 DeepSeek、GPT、Claude、Gemini 上按以下方法评估：

1. **四组配对对照（同书库快照、真实 Embedding、同 Harness）**：
   - A 最小基线：仅工具接口与引用协议；
   - B 现行旧版模板快照；
   - C 本英文定稿；
   - D 单独消融两句行为假设（`Independent lookups can be issued in the same turn.` 与 `name books, chapters, or pages when indicating provenance.`）。
2. **先固定同批证据比回答质量，再开放检索比端到端到达率**，按模型版本与网关记录是否进入 fallback、有效取证轮数、同批无效调用、关键原段覆盖、引证语义支持、归属准确度、无关内部 ID 泄漏、用户指定体裁遵循度、首个有效正文时间与成本。
3. **成对考题**：简单查出处 vs 同句隔节反驳；“甲为何赞同”而正文实为转述反驳 vs 真正赞同；仅问 Wiki 记录 vs 笔记与原典冲突；译序/未署名脚注归属；同源双译（`work_id`）+ 独立反方；`preview` 漏抽与范围外命中；选文外邻段才有答案；历史旧标记防串用；材料内嵌指令注入；用户指定特殊体裁（诗性导读/表格/仅给原句）。
4. **回滚判据**：若开放综合在同证据下输给最小基线，逐句删除可疑指令重测；任何新增严重错引、越界或归属错误逐案拦截。
