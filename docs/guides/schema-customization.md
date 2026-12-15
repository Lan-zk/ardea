# Schema 自定义与人工主权指南

Ardea 遵循**“文件是真相，数据库是缓存”**原则。每个书库目录下的 `schema/` 与 `curation/` 均由纯文本配置文件构成，支持随时调整并通过 `ardea build --force` 或 `ardea wiki rebuild <slug>` 生效。

## 1. 扩展页面类型（`schema/page-types/*.toml`）

默认内置 6 类页面：`source`、`concept`、`entity`、`topic`、`synthesis`、`question`。你可以直接修改现有 `.toml` 或新增自定义类型（例如 `schema/page-types/doctrine.toml`）：

```toml
type = "doctrine"
directory = "doctrines"
title_prefix = ""
description = "教义或思想命题的跨书历史考辨"
sections = ["命题界定（原文明示）", "历史演变（跨书归纳）", "主要争议与反驳", "藏书空白（库中空白）"]
prompt_file = "s4_compile.md"
```

## 2. 定制各阶段提示词（`schema/prompts/*.md`）

- `s1_card.md`：节卡片抽取（控制立场 `author_stance` 判别与术语提取粒度）
- `s2_merge.md`：跨译本/跨语种概念归并裁定
- `s3_name.md`：主题簇命名与导语
- `s4_compile.md` / `s4_patch.md`：Wiki 编译与增量修补
- `query.md` / `lint_deep.md`：溯源问答与深度立场复核

## 3. 人工主权控制（`curation/*.yaml` 与段落级哈希锁）

- `curation/aliases.yaml`：手工声明跨语种/跨译本等价词（如 `Augustine: [奥古斯丁, 奥古斯汀]`）。
- `curation/merges.yaml`：配置 `force_merge` 或 `do_not_merge`（禁止合并列表具有最高优先级，S2 阶段永久遵守）。
- `curation/pins.yaml`：覆写书目元数据或钉选页面。
- **Wiki 直接编辑保护**：任意编辑器修改某篇 `wiki/**/*.md` 的某个 `##` 二级标题段落后，其内容指纹将与 Frontmatter 中的 `section_hashes` 不再一致，后续增量构建或单页 `rebuild` 会自动将该段落识别为 **Human-Owned** 并原样保留；若希望整页完全冻结，可在 Frontmatter 设置 `locked: true`。
