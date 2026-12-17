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

## 快速上手（Quickstart）

```bash
# 1. 编译纯 Go 单二进制（零 CGO）
CGO_ENABLED=0 go build -o bin/ardea ./cmd/ardea

# 2. 初始化个人书库目录
./bin/ardea init ./my-library

# 3. 零 Token 导入书籍与毫秒级全文检索（MD / TXT / EPUB / 原生 PDF）
./bin/ardea -L ./my-library add /path/to/book1.epub /path/to/book2.pdf
./bin/ardea -L ./my-library books ls
./bin/ardea -L ./my-library books rm <book_id>
./bin/ardea -L ./my-library search --mode lexical "恩典"
./bin/ardea -L ./my-library read <anchor_id_or_book:seq>

# 4. 配置 ardea.toml 模型接口后，预演预算并构建 LLM-Wiki 与知识地图
./bin/ardea -L ./my-library build --mode preview --dry-run
./bin/ardea -L ./my-library build --mode full --budget 2.0
./bin/ardea -L ./my-library map --depth 2
./bin/ardea -L ./my-library wiki ls

# 5. 溯源问答写回、健康体检与本地 API 守护服务
./bin/ardea -L ./my-library query --book <book_id> --save "grace-and-freedom" "恩典与自由的关系是什么？"
./bin/ardea -L ./my-library lint
./bin/ardea -L ./my-library lint --deep --counterfactual
./bin/ardea -L ./my-library serve --addr 127.0.0.1:7331

# 6. 原生 GPU 桌面端（Viva）、一键安装 macOS Dev 应用、MCP 与多形态导出
bash scripts/install_dev_app.sh   # 打包安装 Ardea Dev.app 并链接 ~/.local/bin/ardea
go run ./cmd/ardea-desktop -L ./my-library
./bin/ardea -L ./my-library mcp
./bin/ardea -L ./my-library export --format obsidian --out ./vault-out
./bin/ardea -L ./my-library export --format html --out ./site-out
```

更多 Schema 与人工主权配置请见 [docs/guides/schema-customization.md](docs/guides/schema-customization.md)；外部 Agent Skill 见 [skills/ardea/SKILL.md](skills/ardea/SKILL.md)；复杂 PDF 插件见 [plugins/parser-docling/README.md](plugins/parser-docling/README.md)。

## 快速导航

- **正式架构设计规范**：[docs/architecture/design.md](docs/architecture/design.md)
- **核心工程契约**：[docs/architecture/contracts.md](docs/architecture/contracts.md)
- **任务规划与路线图**：[docs/plan/implementation-plan.md](docs/plan/implementation-plan.md)
- 文档总览：[docs/README.md](docs/README.md)
- 前期技术调研归档：[docs/research/](docs/research/)
- 品牌标识：[assets/brand/ardea.svg](assets/brand/ardea.svg)
