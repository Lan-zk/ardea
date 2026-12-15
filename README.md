<p align="center">
  <img src="assets/brand/ardea.svg" alt="Ardea Logo" width="110" />
</p>

# Ardea

**Ardea**（苍鹭属学名 *Ardea*）是一个轻量级、本地优先（Local-first）的个人“Agent + 按需 LLM-Wiki”知识引擎。它面向约 50 本百万字级、跨人文社科、历史、神学、小说与工具书的个人藏书库，作为写作、学习与讲稿预备时的**受控认知沙盒（Bounded Epistemic Sandbox）**——让 Agent 通过 MCP / CLI 原语在个人认可的一手藏书池中检索、阅读并产出可溯源到原文锚点的结论，同时保持单机低运维。

## 目录结构

```text
ardea/
├── assets/
│   └── brand/
│       └── ardea.svg                              # 品牌视觉标识
└── docs/
    ├── README.md                                  # 文档目录索引
    └── research/
        ├── 00-architecture-overview.md          # 架构设计汇总与调研 Prompt
        ├── 01-local-first-architecture-survey.md  # 架构调研报告（方案一）
        └── 02-microkernel-oss-and-tradeoffs.md    # 深度调研：微内核、选型与权衡（方案二）
```

## 快速导航

- 文档总览：[docs/README.md](docs/README.md)
- 架构设计汇总：[docs/research/00-architecture-overview.md](docs/research/00-architecture-overview.md)
- 前期技术调研：[docs/research/](docs/research/)
- 品牌标识：[assets/brand/ardea.svg](assets/brand/ardea.svg)
