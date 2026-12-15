<p align="center">
  <img src="assets/brand/ardea.svg" alt="Ardea Logo" width="110" />
</p>

# Ardea

**Ardea**（苍鹭属学名 *Ardea*）是一个开源、本地优先（Local-first）的个人藏书知识引擎。导入个人藏书（PDF、EPUB、Markdown、TXT）后，它会自动构建一套**持续生长的知识地图与主题 LLM-Wiki**，并确保 Wiki 中的每条论断都能一键溯源回原书的精确原文与上下文。

核心采用 **Go** 构建（内置 `SQLite + Bleve + HNSW` 混合检索与并发知识构建流水线，复杂 PDF 版面解析通过按需子进程插件扩展），先以 **CLI + 本地 API** 交付底层能力，后续基于 Go 原生 GPU 桌面框架 **[`vivaui/viva`](https://github.com/vivaui/viva)** 提供跨平台原生桌面体验，并支持向外部 Agent 暴露接口。

## 目录结构

```text
ardea/
├── assets/
│   └── brand/
│       └── ardea.svg                              # 品牌视觉标识
└── docs/
    ├── README.md                                  # 文档目录索引
    ├── architecture/
    │   └── design.md                              # 正式架构设计规范（v1.0）
    ├── plan/
    │   └── implementation-plan.md                 # 任务规划与分阶段实施路线图
    └── research/
        ├── 00-architecture-overview.md            # 早期架构构想汇总与调研 Prompt
        ├── 01-local-first-architecture-survey.md  # 前期技术调研报告（方案一）
        └── 02-microkernel-oss-and-tradeoffs.md    # 前期深度调研：微内核、选型与权衡（方案二）
```

## 快速导航

- **正式架构设计规范**：[docs/architecture/design.md](docs/architecture/design.md)
- **任务规划与路线图**：[docs/plan/implementation-plan.md](docs/plan/implementation-plan.md)
- 文档总览：[docs/README.md](docs/README.md)
- 前期技术调研归档：[docs/research/](docs/research/)
- 品牌标识：[assets/brand/ardea.svg](assets/brand/ardea.svg)
