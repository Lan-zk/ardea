# Ardea 插件开发与接入指南

本指南面向希望为 Ardea 开发或接入外部解析器插件的开发者，完整说明**插件边界、运行协议、输出结构、最小可运行模板、本机登记与书库路由、自检与排错**。

---

## 1. 插件定位与职责边界

### 1.1 当前开放的插件角色
Ardea 当前仅对外开放 **`parser`（解析器）** 这一类插件角色，用于扩展复杂 PDF 版面还原、扫描件 OCR、DOCX 等文件解析能力。

### 1.2 核心架构原则（极简且安全）
- **无运行时 `plugin.json`**：插件目录不需要清单文件，宿主也不做运行时自动发现或动态加载。
- **无常驻 sidecar / JSON-RPC / 宿主回调**：每次解析按需拉起一次性短命子进程，运行结束即退出。任何编程语言（Python、Go、Node.js、Shell 包装脚本等）都可以开发。
- **单一协议：`file-batch` v1**：宿主给插件一个只包含待解析文件副本与 `request.json` 的私有工作目录，插件把结构化提取结果原子写入 `result.json` 后退出。
- **Go 内核独占文档权威**：插件**只负责抽取文本、结构与定位**（`ExtractedDocument`）。以下工作全部由 Go 内核统一完成，插件不得越权或伪造：
  - `BookID`、`RevisionID`、`BlockID`、`SectionID` 分配
  - 锚点规范化（`anchor.Normalize`）与切章分节（`Sectionize`）
  - 解析质量度量（`EvaluateDocumentQuality`）与自动 OCR 升级门控（`ShouldAdoptUpgrade`）
  - SQLite / Bleve / HNSW 建索引与 S1–S4 知识编译

---

## 2. `file-batch` v1 调用协议规范

### 2.1 宿主如何启动插件
1. 宿主在临时目录下创建私有任务目录 `jobDir`（`ardea-parser-*`）。
2. 将原书按流式哈希复制到 `jobDir/input<ext>`（例如 `input.pdf`），写入 `jobDir/request.json`。
3. 固定子进程工作目录 `cmd.Dir = jobDir`。
4. 执行：
   ```text
   <command> [args...] --request <abs-path-to-request.json>
   ```
   其中 `<command>` 与 `[args...]` 来自本机 `~/.config/ardea/plugins.toml`。

### 2.2 `request.json` 格式
```json
{
  "protocol_version": 1,
  "source_path": "input.pdf",
  "output_path": "result.json",
  "format": "pdf"
}
```
- `protocol_version`：固定为 `1`。
- `source_path`：输入文件相对路径（位于当前工作目录 `jobDir` 下）。
- `output_path`：插件必须写入的结果文件名（固定为 `"result.json"`，位于 `jobDir` 下）。
- `format`：去掉前导 `.` 的小写扩展名（如 `"pdf"`、`"docx"`）。

### 2.3 输出与退出硬性要求
1. **退出码必须为 `0`**：非零退出码均视为解析失败，宿主会取末尾日志报错。
2. **原子写入 `output_path`**：先写入同目录临时文件，再通过 `os.replace` / `rename` 原子替换到 `output_path`（避免半截 JSON）。
3. **文件约束**：`result.json` 必须是普通文件（**禁止符号链接**）、合法 UTF-8 编码、体积 **`<= 256 MiB`**。

### 2.4 日志与实时进度协议
- **管道排空**：宿主将 `stdout` 与 `stderr` 合并到一个管道持续读取排空。第三方库往 `stdout` 打印日志**不会破坏协议**，也不会因为缓冲区满而卡死；若插件失败，宿主会保留最后 16 行日志用于诊断。
- **实时进度（可选）**：向 `stderr`（或 `stdout`）输出单行文本并立即 `flush`，格式为：
  ```text
  ARDEA_PROGRESS {"percent": 40, "message": "OCR 第 12/30 页"}
  ```
  其中 `percent` 必须是 `0..100` 之间的整数；宿主内部会按 100ms 节流刷新 CLI/桌面端进度条。

### 2.5 环境变量白名单、`ARDEA_PLUGIN_DATA_DIR` 与超时清理
- **环境变量隔离**：子进程默认**只继承**系统基础变量：`PATH`、`HOME`、`TMPDIR`、`TEMP`、`TMP`、`USERPROFILE`、`LANG`、`SYSTEMROOT`、`WINDIR` 以及 `LC_*` 前缀变量；**绝不继承宿主中的 LLM / Embedding API Key**。
- **持久化数据目录（`ARDEA_PLUGIN_DATA_DIR`）**：宿主为每个插件分配独立的可写持久化数据目录，并通过唯一环境变量 **`ARDEA_PLUGIN_DATA_DIR=<绝对路径>`** 注入给插件（不修改 `request.json`）。
  - 不可变安装包目录本身在升级时会切换，因此模型缓存、本地状态必须写入 `ARDEA_PLUGIN_DATA_DIR`（禁止依赖修改安装目录自身）；
  - 建议按 `cache/` 与 `state/` 自行组织，写入文件需支持并发安全与原子替换；卸载默认保留该目录，不同来源的同名插件不共享旧数据。
- **手工登记 `env_pass`（仅限开发者手工接入）**：通过 `ardea plugins register` 手工登记时可显式声明 `env_pass`；**面向普通用户的 `.ardea-plugin` 安装包禁止声明 `env_pass`**，避免第三方包自行索取环境变量权限。
- **超时与取消**：`FileBatchPlugin` 默认超时 `300s`（`ardea plugins register` / 安装包默认 `1800s`，安装包上限 `7200s`）。超时或用户取消导入时，宿主先发送优雅终止信号，宽限 `300ms` 后强杀整个进程树。

---

## 3. `ExtractedDocument` v1 数据结构与校验规则

### 3.1 完整 JSON 示例
```json
{
  "protocol_version": 1,
  "parser_name": "my-ocr",
  "parser_version": "0.1.0",
  "metadata": {
    "title": "示例书名",
    "author": "作者名",
    "language": "zh",
    "genre": "nonfiction"
  },
  "diagnostics": {
    "page_count": 2,
    "low_text_pages": [2]
  },
  "warnings": [],
  "blocks": [
    {
      "kind": "heading",
      "raw_text": "第一章 导论",
      "heading_level": 1,
      "section_hint": {
        "start": true,
        "heading_path": ["第一章 导论"]
      },
      "page_label": "1",
      "locations": [
        { "page_index": 1, "bbox": [0.1, 0.1, 0.8, 0.18] }
      ],
      "footnote_refs": []
    },
    {
      "kind": "paragraph",
      "raw_text": "这是正文第一段，包含一个已确认的脚注引用。",
      "heading_level": 0,
      "page_label": "1",
      "locations": [
        {
          "page_index": 1,
          "bbox": [0.1, 0.22, 0.9, 0.35],
          "text_range": [0, 63]
        }
      ],
      "footnote_refs": ["fn1"]
    }
  ],
  "footnotes": [
    {
      "key": "fn1",
      "label": "1",
      "raw_text": "脚注原文内容。",
      "page_label": "1",
      "locations": [
        { "page_index": 1, "bbox": [0.1, 0.85, 0.9, 0.92] }
      ]
    }
  ]
}
```

### 3.2 关键校验红线（`AssembleCanonicalDocument`）
1. **`protocol_version`**：必须等于 `1`。
2. **`parser_name`**：可以留空（由宿主填充登记 ID），若填写则必须与本机登记 ID 完全一致。ID 必须匹配正则 `^[a-z0-9][a-z0-9_-]*$`，且**禁止占用内置保留名称**（`auto`、`markdown`、`txt`、`epub`、`pdfium`）。
3. **`blocks` 不能为空**：空文档会被直接拒绝。
   - `kind` 仅允许：`heading`、`paragraph`、`quote`、`table`、`entry`。
   - `raw_text` 必须是非空合法 UTF-8（不能全是空白字符）。
   - `heading_level` 必须 `>= 0`。
   - `locations[]`：
     - `page_index` 为 **1-based** 物理页码，范围 `1..1_000_000`；若填写了 `diagnostics.page_count > 0`，则不能超过 `page_count`。
     - `bbox`（可选）为归一化坐标 `[x0, y0, x1, y1]`，每项必须在 `[0, 1]` 区间内。
     - `text_range`（可选）为 `[utf8_byte_start, utf8_byte_end]`，必须满足 `0 <= start < end <= len(raw_text)` 且起止位置必须对齐 UTF-8 rune 边界。
     - 对 PDF 文档提供准确 `locations[].page_index` 后，桌面端精读器的**「原页对照」**功能会自动启用。
4. **`footnotes` 与引用归属红线**：
   - `footnotes[].key` 必须非空且在全书结果中唯一；`raw_text` 非空合法 UTF-8。
   - `blocks[].footnote_refs[]` 中的每个 `key` 必须存在于 `footnotes[]` 中。
   - **严禁按位置临近瞎猜绑定**：如果无法确定某个脚注属于哪一段正文，请把该脚注保留在 `footnotes[]` 中、但**不要**把它写入任何 `block.footnote_refs`。Go 内核会自动将其独立保留，并生成 `"unmatched footnote <key> retained independently"` 警告。

### 3.3 自动 OCR 升级质量门控（`ShouldAdoptUpgrade`）
当内置解析器标记 `low_text` 并自动触发 OCR 插件时，Go 内核不会无条件替换原结果，而是校验新结果必须满足：
- 重复率 `< 0.35` 且较原版增幅 `<= 0.05`；
- 乱码率 `< 0.05` 且较原版增幅 `<= 0.005`；
- 脚注覆盖率不能低于原版；
- 原版中已有的非低文本页（`>= 40` 字符）不能丢失超过 `10%` 文本，且必须通过**阅读顺序校验**（采样片段的最长递增子序列 LIS 检查，防止双栏错序/乱序）；
- 整体有效文本覆盖有实质提升（新增文本页或有效字符数提升 `> 5%`）。

---

## 4. 最小可运行插件模板（纯 Python）

下面是一份可直接运行的最小 `file-batch` 解析器模板（不依赖第三方库，仅演示协议骨架）：

```python
#!/usr/bin/env python3
"""Minimal Ardea file-batch parser plugin template."""

import argparse
import json
import os
import sys
import tempfile
from pathlib import Path


def emit_progress(percent: int, message: str) -> None:
    payload = json.dumps({"percent": max(0, min(100, int(percent))), "message": message}, ensure_ascii=False)
    print(f"ARDEA_PROGRESS {payload}", file=sys.stderr, flush=True)


def write_json_atomic(target: Path, data: dict) -> None:
    target.parent.mkdir(parents=True, exist_ok=True)
    fd, tmp_name = tempfile.mkstemp(prefix=".ardea-", suffix=".json", dir=str(target.parent))
    tmp_path = Path(tmp_name)
    try:
        with os.fdopen(fd, "w", encoding="utf-8") as handle:
            json.dump(data, handle, ensure_ascii=False)
            handle.flush()
            os.fsync(handle.fileno())
        os.replace(tmp_path, target)
    except Exception:
        tmp_path.unlink(missing_ok=True)
        raise


def main() -> int:
    ap = argparse.ArgumentParser()
    ap.add_argument("--request", required=True)
    args = ap.parse_args()

    req = json.loads(Path(args.request).read_text(encoding="utf-8"))
    if req.get("protocol_version") != 1:
        raise RuntimeError(f"unsupported protocol_version: {req.get('protocol_version')}")

    source_path = Path(req["source_path"])
    output_path = Path(req["output_path"])
    emit_progress(10, f"开始解析 {source_path.name}")

    # 示例：将纯文本按空行切段；实际插件在此替换为 OCR / 版面识别逻辑
    raw = source_path.read_text(encoding="utf-8-sig", errors="replace")
    blocks = []
    for para in [p.strip() for p in raw.split("\n\n") if p.strip()]:
        blocks.append({
            "kind": "paragraph",
            "raw_text": para,
            "heading_level": 0,
            "locations": [{"page_index": 1}],
        })
    if not blocks:
        raise RuntimeError("empty document: no text blocks extracted")

    emit_progress(95, "写入提取结果")
    write_json_atomic(output_path, {
        "protocol_version": 1,
        "parser_name": "",
        "parser_version": "0.1.0",
        "metadata": {"title": source_path.stem},
        "diagnostics": {"page_count": 1, "low_text_pages": []},
        "warnings": [],
        "blocks": blocks,
        "footnotes": [],
    })
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
```

更完整的真实参考实现（含 Markdown/PDF/DOCX 处理、Docling 版面标签映射、脚注识别、进度输出与单元测试）见仓库内置示例：
- 实现源码：[plugins/parser-docling/ardea_parser_docling.py](../../plugins/parser-docling/ardea_parser_docling.py)
- 单元测试：[plugins/parser-docling/test_parser.py](../../plugins/parser-docling/test_parser.py)

---

## 5. 面向普通用户的插件打包规范（`.ardea-plugin`）

如果你希望普通用户无需配置命令行即可直接安装使用，请按以下规范交付标准 `.ardea-plugin`（ZIP 容器）安装包：

### 5.1 包目录结构与 `plugin.toml` 清单
```text
my-parser.ardea-plugin (ZIP)
├── plugin.toml
└── bin/
    ├── darwin-arm64/parser
    ├── linux-amd64/parser
    └── windows-amd64/parser.exe
```

根目录 `plugin.toml`（仅在安装期读取，运行时以 `~/.config/ardea/plugins.toml` 为唯一事实源）：
```toml
manifest_version = 1
protocol_version = 1

id = "my-ocr"
name = "我的 OCR 解析器"
version = "0.1.0"
description = "离线识别扫描版 PDF 中的中英文内容"
author = "Example Publisher"

role = "parser"
extensions = [".pdf"]
capabilities = ["ocr", "layout"]
processing = "local" # local | local_service | remote_service
timeout_sec = 1800

[targets.darwin-arm64]
entry = "bin/darwin-arm64/parser"

[targets.linux-amd64]
entry = "bin/linux-amd64/parser"

[targets.windows-amd64]
entry = "bin/windows-amd64/parser.exe"
```

### 5.2 打包硬约束
- **彻底语言无关，但交付物必须按平台独立可启动**：Go / Rust / C++ / Swift 可直接编译单文件；TypeScript / JS 可用 `bun build --compile` / `deno compile` / Node SEA；Java / Python 可附带精简运行时或启动器，或做成轻客户端连接本地服务。**宿主不提供 `[targets.any]`、不查找系统 `node`/`java`/`python`、不替换 `${PLUGIN_DIR}`、不执行 `post_install` / `[prerequisites]` 脚本**。
- **`entry` 必须是包内相对普通文件路径**：禁止绝对路径、`..`、符号链接、软/硬链接或 Zip Slip；插件通过自身可执行文件位置定位同包资源。
- **`processing` 诚实声明**：`local`（纯本地处理）、`local_service`（连接本机已有服务）、`remote_service`（将发送文档至远端服务）。
- **平台签名与公证**：Ardea 绝不自动剥离 macOS `com.apple.quarantine` 或绕过 Windows SmartScreen。面向终端用户公开发布时，请完成对应平台的代码签名与公证。

### 5.3 声明式插件配置页（`manifest_version = 2` 可选 `[[settings]]`）
如果你的插件需要用户在本机填写配置（例如切换本地/本机服务/远端服务、填写服务 URL、API Key、线程数、词典路径等），可将 `manifest_version` 设为 `2` 并声明 `[[settings]]`（无配置需求的插件继续使用 `manifest_version = 1`）：

```toml
manifest_version = 2
protocol_version = 1
processing = "local"

[[settings]]
key = "mode"
type = "select"
label = "处理方式"
required = true
default = "offline"

[[settings.options]]
value = "offline"
label = "离线处理"
processing = "local"

[[settings.options]]
value = "cloud"
label = "远端服务"
processing = "remote_service"

[[settings]]
key = "endpoint"
type = "url"
label = "服务地址"
required = true
show_when = { key = "mode", values = ["cloud"] }

[[settings]]
key = "api_key"
type = "secret"
label = "访问密钥"
required = true
show_when = { key = "mode", values = ["cloud"] }
```

契约要点：
- **8 种枚举类型**：`string`、`url`、`secret`、`select`、`bool`、`int`、`number`、`path`（`path_kind = "file" | "dir"`）；`false` 与 `0` 均为有效值。
- **单一模式选择器与条件显隐**：最多 1 个始终可见、必填的 `select` 可在各选项声明 `processing`；`show_when = { key, values }` 只能引用前置 `select` 或 `bool`。
- **运行时读取方式（`ARDEA_PLUGIN_SETTINGS_FILE`）**：`request.json` 保持不变。宿主会在本次任务私有目录生成 `0600` 临时文件并注入 `ARDEA_PLUGIN_SETTINGS_FILE=<绝对路径>`，内容为 `{"version":1,"values":{...}}`（仅含当前可见且校验通过的字段，不包含被 `show_when` 隐藏的字段）。
- **密钥隔离与输出脱敏**：请勿将 `secret` 打印到 `stdout`/`stderr` 或 `ARDEA_PROGRESS`。当插件配置含密钥时，宿主会阻止原始日志透传至文档警告、CLI、桌面报错或 HTTP 接口。
- **本地配置 CLI**：开发者可用 `ardea plugins config <id>`、`ardea plugins config <id> set <key> <value>`（密钥须用 `--secret-stdin`）、`ardea plugins config <id> unset <key>` 联调配置。

---

## 6. 本地联调、安装接入与能力自检（Doctor）

### 6.1 信任边界：本机权力清单 + 分库授权 vs 书库逻辑策略
- **本机注册表 `~/.config/ardea/plugins.toml`**（可用 `ARDEA_PLUGINS_CONFIG` 覆盖）：记录 `source = "managed" | "manual"`、`enabled`、`allow_auto`、不可变安装实例及本机分库授权 `[[auto_grants]]`。
- **分库自动授权**：书库 `ardea.toml` 的 `[parsers]` 仅表达逻辑偏好；任何自动调用（`ocr_fallback`、`by_ext`、`by_profile`、`book_hint`）必须同时获得本机 `allow_auto = true` 且在 `[[auto_grants]]` 中绑定该书库规范路径 + 目录身份 + 插件内容摘要。复制书库或插件升级后会自动要求重新确认。

### 6.2 通过 CLI 安装或本地联调
1. **安装标准化 `.ardea-plugin` 包（或本地开发目录）**：
   ```bash
   ardea plugins install ./my-parser.ardea-plugin
   # 升级覆盖已有同 ID 插件：
   ardea plugins install ./my-parser-v2.ardea-plugin --replace
   # 启停与卸载（默认保留 ARDEA_PLUGIN_DATA_DIR，加 --purge-data 一并删除）：
   ardea plugins disable my-ocr
   ardea plugins enable my-ocr
   ardea plugins uninstall my-ocr
   ```
2. **开发者直接联调本机可执行脚本（`manual`）**：
   ```bash
   ardea plugins register my-ocr \
     --command /path/to/venv/bin/python \
     --arg /path/to/my_parser.py \
     --ext .pdf --ext .docx \
     --cap ocr,layout \
     --timeout 1800 \
     --env-pass HF_HOME,TORCH_HOME
   ```
3. **按能力分项自检（`doctor`）与退出码**：
   ```bash
   ardea -L /path/to/library plugins doctor my-ocr
   ardea -L /path/to/library plugins doctor my-ocr --run
   ```
   - `doctor --run` 只针对插件声明的 `extensions` 与 `capabilities` 运行对应内置样本（例如纯 `.docx` 插件绝不跑 PDF 样本，OCR 样本不再硬卡死英文单词 `SCAN TEST`），输出分项状态 `pass | fail | warning | untested | skipped`。
   - **退出码契约**（普通输出与 `--json` 一致）：`0` 通过（允许非致命 warning）、`1` 至少一项 fail、`2` 参数/配置错误或 `--run` 无任何适用样本可测、`130` 用户中断。

### 6.3 解析器路由优先级总览
1. 用户显式 `ardea add ... --parser <id>`（桌面端/CLI 交互选择，仅需插件已启用）
2. 单书 `curation/books.yaml` 的 `parser_hint`（需本机分库授权）
3. 书库 `ardea.toml` 的 `[parsers.by_profile]`（需本机分库授权）
4. 书库 `ardea.toml` 的 `[parsers.by_ext]`（需本机分库授权）
5. 内置解析器（`markdown` / `txt` / `epub` / `pdfium`）
6. 若内置 PDFium 触发整书级 `low_text`（默认空文本或 `<40` 字页占比 `>= 20%`）且获授权，则调用 `ocr_parser`，并经 `ShouldAdoptUpgrade` 与锚点/批注迁移预检决定是否采纳。

---

## 7. 许可证隔离与常见排错

- **许可证隔离（GPL / AGPL 工具接入）**：Ardea Go 主程序保持 MIT/BSD/Apache-2.0 宽松依赖；MinerU、PyMuPDF 等 GPL/AGPL 组件可由开发者独立打包交付或作为本地服务桥接，不进入 Ardea 主仓。
- **高频报错排查**：
  - `parser_name "..." does not match "..."`：JSON 中的 `parser_name` 与登记 ID 不一致（建议留空或保持一致）。
  - `expected regular result.json <= 256 MiB`：未原子写入 `output_path`、写成了软链接或输出超限。
  - `invalid text or location in block N`：`raw_text` 为空/非 UTF-8、`page_index < 1`、`bbox` 超出 `[0,1]`，或 `text_range` 未对齐 UTF-8 字符边界。
  - 自动路由未触发：检查插件 `enabled`、`allow_auto`、以及当前书库是否已在本机确认过自动调用授权。
