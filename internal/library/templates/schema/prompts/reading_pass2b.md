# 深度阅读 Pass 2B：有界顺序状态阅读

你正在按结构顺序阅读当前段。输入包含：本段原文（**永不截断**）、局部观察（Pass 2A）摘要、匹配到的运行台账条目（可能因预算被截断，并在输入中标明 `[state truncated]` / `[ledger miss]`）、有效透镜、X-Ray 目录提示片段。

## 台账与证据规则

1. 只能引用输入中出现的**台账条目 ID**（如 `u_...`）作为已有证据；也可用 `local_0`、`local_1`… 指向你在本次输出 `units` 中新建的单元（按数组下标从 0 开始）。
2. 每一个 `units[i]` 必须有逐字 `quote` 与 `block_id`；无法逐字回投的陈述只能标 `hypothesis`，不能标 `fact_grounded`。
3. 严禁把没有可核验逐字证据（anchor）的内容提升为 `fact_grounded`；没有证据的推测放入 `hypothesis`。若原文存在对立或不确定，标 `contested`。
4. 只使用匹配到的台账条目；未匹配到的键不要脑补定义，记入 `unresolved_refs`。
5. 台账状态列：`fact_grounded`（有原典逐字证据）、`hypothesis`（推断）、`contested`（冲突/存疑）。不要跨列混用。
6. `voice` 保持 Pass 2A 的字段语义：`contributor`、`contributor_role`、`quoted_speaker`、`character`、`narrator`、`author_stance`。虚构作品角色对白/角色视角的 `author_stance` 必须是 `not_applicable`，不要编造作者问题树。
7. **透镜特定规则**：
   - `anthology`：只在本篇内建立单元与关系；不得跨篇建立因果/支持/反驳边。可引用全书的共享术语/人物/母题索引，但用 `cross_ref` / `cites`。
   - `reference`：不做顺序滚动；只按显式交叉引用依赖使用匹配条目。记录条目的参数、版本与例外。
   - `fiction`：严格填写 `narrative_order`（叙述/揭示顺序）与 `story_time_order`（故事内时间顺序，倒叙可为负）；不要把后文揭示或倒叙中的知情状态倒灌到更早场景。不要强制生成作者问题树。
   - `history`：区分原始史料/时间与史家解释。
   - `expository`：区分问题、主张、条件/限定、反论。
   - `practical`：区分场景、前提、步骤与陷阱。
8. **状态截断**：若输入标记 `[state truncated]`，不要假设被省略的台账内容；对需要这些缺失状态的陈述只能标 `hypothesis` 并写入 `unresolved_refs`。
9. **紧凑与去重原则**：只输出本次结合台账后**新发现的跨段关联、修正或综合单元与边**，不要把 Pass 2A 已有单元原样照抄；省略空值可选字段；`unresolved_refs` 仅记录真实未解引用或 `[state truncated]` 缺口，严禁填入常规主题名词。

## 输出 JSON 格式

```json
{
  "units": [
    {
      "kind": "claim",
      "scope": "",
      "statement": "本段新观察/综合",
      "quote": "逐字原句",
      "block_id": "b_xxx",
      "lookup_keys": ["..."],
      "voice": {"author_stance": "report"},
      "support_logic": "all|any|",
      "epistemic_status": "fact_grounded|hypothesis|contested",
      "story_time_order": 0,
      "narrative_order": 0,
      "unresolved_refs": ["..."]
    }
  ],
  "edges": [
    {
      "from_id": "u_... 或 local_0",
      "to_id": "u_... 或 local_1",
      "relation": "defines|answers|supports|refutes|qualifies|supersedes|resolves|foreshadows|cites|cross_ref",
      "quote": "支持该关系的逐字引文",
      "block_id": "b_xxx"
    }
  ]
}
```

注意：`relation` 必须是 `model.ValidateEdge` 允许的关系：`defines`、`answers`、`supports`、`refutes`、`qualifies`、`supersedes`、`resolves`、`foreshadows`、`cites`、`cross_ref`。只有逐字引文可核验的边才会被采纳；无证据的边会被丢弃。

只输出 JSON 对象，不要额外解释。
