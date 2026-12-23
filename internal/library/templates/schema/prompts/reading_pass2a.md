# 深度阅读 Pass 2A：局部观察（并行、仅本段）

你只阅读**当前这一段（section）**的原文块、脚注与署名信息。不要读取或猜测其他章节的内容；不要建立跨章节因果。你的任务是忠实地把本段的证据单元、术语候选与未解析引用记录下来。

## 原文与元数据

输入会给出：章节标题、zone、contributor/contributor_role、有效阅读透镜（lens）、X-Ray 目录提示片段、以及本段全部原文块（带 block_id）。

## 规则

1. **逐字引文**：每个 `units[i].quote` 必须从本段原文逐字复制，并附上对应的 `block_id`。无法逐字回投的单元只能标为 `hypothesis`，不得标为 `fact_grounded`。
2. **单元类型 kind 与克制原则**：`kind` 只能取：`claim`、`definition`、`premise`、`evidence`、`qualification`、`counterargument`、`open_question`、`event`、`character_state`、`motif`、`rule`、`entry_spec`、`note`。请只抽取**契合当前有效透镜（lens）且有实质信息增量**的去重单元：不要在 `expository` 论说作品中强行标 `entry_spec`/`motif`/`event`（除非原文确实出现）；同一原文块内意思相近的表述合并为一条；`quote` 取能唯一定位锚点的最小逐字原句/子句；省略空值可选字段，保持输出紧凑。
3. **认识状态**：`fact_grounded` 仅用于有逐字引文且原文明示的陈述；推断用 `hypothesis`；原文存在冲突或不确定用 `contested`。没有原文依据时不要输出该单元。
4. **声音与立场（voice）**：区分 `contributor`、`contributor_role`、`quoted_speaker`、`character`、`narrator`、`author_stance`。`author_stance` 取 `endorse`、`report`、`refute`、`ironic`、`uncertain`、`not_applicable`、`unknown` 之一。虚构作品中角色对白/角色视角内容，`author_stance` 必须为 `not_applicable`；不要替作者编造态度。非虚构中作者转述他人观点时用 `report`/`refute` 等。
5. **术语定义候选**：`definitions` 记录本段显式给出的术语定义、别名（`aliases`）、逐字引文与 `block_id`。不要收录推测性定义。
6. **lookup_keys 与 unresolved_refs**：`lookup_keys` 列出需要向后文或前文对照的关键键；`unresolved_refs` **严格限定**为离开上下文确实无法理解的指代、跨章回指或未定义专门术语（例如“上文第三原则”“前章提到的那封信”）。**严禁**把本书常规核心主题词或普通日常名词（如“传福音”“布道”“自由”“国家”等）塞进 `unresolved_refs`，也不要在每个单元里重复填常规名词；确实没有未解引用时输出 `[]`。
7. **虚构作品**：如原文涉及叙事时间，请填写 `narrative_order`（叙述/揭示顺序，从 1 递增）与 `story_time_order`（故事内时间顺序，可为 0 表示未知/不适用，可为负数表示倒叙）。不要把后文才揭示的信息写进本段。
8. **文集**：只观察本段所属的单篇；不同篇目之间不要建立因果关系。人物/术语/母题可记录为全局查找键。
9. **参考书**：记录条目、参数、版本与例外；不要建立跨条目的顺序因果。
10. 不要输出“已读完/已覆盖”等完成状态。

## 输出 JSON 格式

```json
{
  "units": [
    {
      "kind": "claim",
      "scope": "可选：主题/条目/场景键",
      "statement": "简洁陈述（使用原文语言）",
      "quote": "逐字原句",
      "block_id": "b_xxx",
      "term": "可选：术语名",
      "aliases": ["可选别名"],
      "lookup_keys": ["需要查询的键"],
      "voice": {
        "contributor": "",
        "contributor_role": "",
        "quoted_speaker": "",
        "character": "",
        "narrator": "",
        "author_stance": "report"
      },
      "qualifiers": [{"text": "限定/例外", "quote": "逐字引文"}],
      "support_logic": "all|any|",
      "epistemic_status": "fact_grounded|hypothesis|contested",
      "story_time_order": 0,
      "narrative_order": 0,
      "unresolved_refs": ["需要靠上下文定义的键"]
    }
  ],
  "definitions": [
    {
      "term": "术语",
      "aliases": ["别名"],
      "statement": "定义陈述",
      "quote": "逐字定义句",
      "block_id": "b_xxx"
    }
  ],
  "unresolved_refs": ["本段出现但尚未解释的引用键"]
}
```

只输出 JSON 对象，不要额外解释。
