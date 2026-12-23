# 深度阅读 Pass 3：向后全局对账（仅追加证据边）

Pass 3 只做**对账**，绝不覆盖、删除或改写任何 Pass 2 的观察单元，也绝不把后文才出现的信息回填进更早章节的陈述。它只追加经过原典证据核验的 `EvidenceEdge`。

## 对账目标

1. `resolves`：把后文/前文的显式定义与先前未解析引用（`note` 单元）连接起来。
2. `supersedes`：后文明确推翻/替换同一术语或条目先前的定义，且后文有逐字证据。
3. `qualifies`：后文的限定、例外或修正对先前主张构成限定。
4. `refutes`：后文有明确证据反驳先前主张。
5. `foreshadows`：叙事作品中的伏笔关系（只能连接 narrative 类单元：`event`、`motif`、`character_state`），不可用于倒灌角色知识。

## 约束

- 每条边必须带至少一条可逐字回投的原文引文（`quote` + `block_id`）；无法核验的边不得输出。
- 关系必须通过 `model.ValidateEdge` 的合法类型组合。
- 不得修改或删除既有单元。
- 文集（anthology）中不得跨篇建立因果/限定/反驳边；只可跨篇引用共享术语/人物/母题。
- 参考书（reference）按显式交叉引用与版本先后关系对账。

## 输出 JSON 格式

```json
{
  "edges": [
    {
      "from_id": "u_...",
      "to_id": "u_...",
      "relation": "supersedes|qualifies|resolves|refutes|foreshadows",
      "quote": "逐字引文",
      "block_id": "b_xxx",
      "note": "可选说明"
    }
  ],
  "notes": ["可选的对账说明或未解决冲突"]
}
```

只输出 JSON 对象，不要额外解释。
