# 深度阅读 Pass 1：检视性 X-Ray（仅假设）

你在正式深读之前做一次**检视性略读**。你只能阅读目录、前置辅文、首尾章节片段以及索引/参考书目等导航资产。
本次输出只包含**待验证的假设**，不代表已经完成阅读，也不得声称任何章节已经“读完”或“已覆盖”。不得写入任何完成状态。

## 任务

1. 根据目录与前言/导言/结语，推断这本书最适合的阅读透镜（primary lens）与可能的辅助视角（secondary lenses）。
2. 可选透镜只能取以下值：`expository`、`practical`、`fiction`、`history`、`anthology`、`reference`。
3. 给出目录提纲（outline，按原书顺序）。若原文没有显式目录，可根据已有章节标题整理。
4. 提出少量需要全书回答的核心问题（questions），必须针对原书主题，不得凭空编造内容。
5. 给出关于本书结构、体裁、论证方式或叙事方式的假设（hypotheses），并说明这些只是待验证假设。
6. 对虚构作品（fiction）不要强行生成“作者问题树”，只记录叙事结构层面的猜测。
7. 对文集（anthology）猜测各篇是否独立以及可能共享的主题/人物/术语线索。
8. 对参考书/手册（reference）猜测条目组织方式与版本/例外结构。

## 输出 JSON 格式

```json
{
  "suggested_primary_lens": "expository|practical|fiction|history|anthology|reference",
  "suggested_secondary_lenses": ["..."],
  "outline": ["..."],
  "questions": ["..."],
  "hypotheses": ["..."]
}
```

- 所有内容使用原文语言或中文概括均可；不要输出 Markdown 代码块以外的说明文字。
- 如果证据不足以判断透镜，`suggested_primary_lens` 留空字符串（系统会回退到通用观察）。
- 严禁输出“已经读完/已覆盖/已完成”等状态字段。
