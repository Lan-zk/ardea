# Ardea 单主书库分面分类、解析插件与导入事务架构规范（演进提案）

> **文档定位**：本文档定义 Ardea 的单主书库分面分类（`books.yaml` / `pins.yaml` / `taxonomy.yaml` 含 `shelves` 与人工确认 SKOS `relations`）、统一 `Scope` 过滤、单一 `parser` 插件协议、`workspace/` 用户资产隔离（含 `pinboard.json` 与 `SelectedEvidence` 结构化产出）与导入事务架构，核心能力已随 Waves S0–S4 落地实现并同步归档至 [工程契约规范](contracts.md)。
>
> **工程红线**：严格遵守项目 [AGENTS.md](../../AGENTS.md) —— **效果优先于技术指标**、核心纯 Go（禁止 Rust）、默认依赖宽松协议（MIT / BSD / Apache-2.0，严禁将 GPL / AGPL 或专有视觉依赖内置进主仓）、强制真实模型闸门、禁止静默降级与幻觉补白。

---

## 一、总体架构收敛与八条冻结规范

本方案以“**先保真实知识质量与用户资产安全，再做最小必需外部扩展**”为原则，彻底放弃重平台化路线，将下一阶段架构冻结为以下八条硬规范：

| 编号 | 冻结规范 | 核心目的 |
|---|---|---|
| **1** | **默认单主书库 × 图书馆分面多标签** | 消除前置分库负担与一书多属重复存储；用多对多 `tags` 与单值 `profile` 驱动归类、过滤与 AI 提质。 |
| **2** | **首期仅支持 `parser` 一种插件角色** | 隔离 GB 级 Python/CV 生态与非宽松协议 OCR 工具；取消有状态 `viewer` 位图帧协议，延后 `producer`/`exporter`。 |
| **3** | **`~/.config/ardea/plugins.toml` 是本机注册与授权的唯一事实源** | 书库 `ardea.toml` 仅表达逻辑偏好，消除打开陌生书库时的任意命令执行（RCE）风险与跨机绝对路径漂移。 |
| **4** | **单一 `file-batch` 协议，取消运行时 `plugin.json` 与 RPC 握手** | 放弃 v1/v2 双协议长期维护；`stdout`/`stderr` 全作日志流，彻底免疫 Python C/C++ 扩展写 fd 1 污染结果，跨平台一致。 |
| **5** | **插件输出轻量提取流，Go 内核独占 Canonical IR 构造权** | 消除插件重复实现分节器与 ID 分配导致的差异，由 Go 内核统一完成 `BlockID`/`SectionID`、规范化、平衡分节与质量校验。 |
| **6** | **统一使用 `locations[]` 表达物理定位，脚注使用文档内部临时引用键** | 精确支持跨页段落高亮与未来 `go-pdfium` 原页证据对照；杜绝同页/同章脚注编号冲突与位置盲猜错绑。 |
| **7** | **单库锁 + 持久化 `generation` + 进程内取消表，明确逻辑提交点与崩溃恢复规则** | 允许长耗时 OCR 无锁执行且不阻塞其他操作，彻底根除删后重导 ABA 复活与崩溃后未提交 IR 被误收录的问题。 |
| **8** | **`workspace/` 独立保存用户资产，批注复用锚点算法并隔离存储** | 彻底修复 `ardea reindex` 与启动恢复清空批注/对话/产出的 P0 缺陷，同时防止批注混入共享 `Query` 证据池。 |

---

## 二、单主书库 × 图书馆分面分类与多标签体系

### 2.1 为什么采用“单主书库 + 分面分类”，而不是按书库或按书籍类型硬切分

1. **物理分库的弊端**：若将“按书库切分”当成日常分类手段，会带来前置决策焦虑、一书多属重复解析与重复抽卡、阅读批注与 Wiki 人工段落裂成多套无法同步，且直接阻断跨学科知识连接。
2. **反驳“按书籍类型硬切分”**：
   - 若“类型”指学科/体裁，单值分类依然解决不了“一书多属”（如《上帝之城》同属 `信仰`、`历史`、`政治哲学`），且会把同一专题下互证的专著、史料与文学作品拆进孤立抽屉；
   - 若“类型”指文档形态（扫描 PDF / 学术论文 / EPUB），形态只决定如何解析，不应决定知识如何组织。
3. **正确定位**：对绝大多数个人用户，**默认只需 1 个统一主书库**；物理多书库降级为高级逃生舱（仅用于工作/私密硬隔离、独立模型凭据或独立协作仓库）。

### 2.2 正交双分面模型

取代现行单值 `Book.Genre`（[internal/model/document.go](../../internal/model/document.go#L23)），拆为两个正交维度：

| 分面 | 性质 | 回答的问题 | 示例 | 约束 |
|---|---|---|---|---|
| **主题标签 `tags[]`** | 图书馆式扁平/轻量层级标签 | 这本书属于哪些学科、专题与虚拟书架？ | `["信仰", "历史/罗马史"]` | **多对多**（支持 `/` 层级前缀，按 `历史` 过滤自动命中 `历史/*`） |
| **处理画像 `profile`** | 文本形态与知识抽取策略 | 这本书该如何解析、AI 该如何抽卡？ | `nonfiction` / `academic` / `fiction` / `reference` / `primary_source` | 单值（默认 `nonfiction`） |

5 类收敛的 `profile` 语义：
- **`nonfiction`**（默认，社科/神学/哲学/历史论著）：重核心论点、论敌批驳与五态立场区分（`endorse` / `report` / `refute` / `ironic` / `uncertain`）。
- **`academic`**（学术论文/期刊专论）：重双栏版面、密集脚注、研究方法与实证依据、参考文献区识别。
- **`fiction`**（小说/戏剧/叙事文学）：重人物关系、叙事视角（不可靠叙述者）、核心母题与意象，不强行扭曲成学术命题。
- **`reference`**（技术手册/工具书/词典）：重术语定义、架构权衡、约束条件与条目精确检索。
- **`primary_source`**（原典/史料/书信/语录）：重原文忠实分段、注释剥离与跨译本对照。

### 2.3 真相层与派生缓存层

遵循“文件是真相，数据库是缓存”：
- **真相层（`curation/`，受人工主权保护）**：
  - 在 `curation/books.yaml`（或扩展 `curation/pins.yaml`）中持久化人工确认的书目分类，在可选的 `curation/taxonomy.yaml` 中定义组合书架与标签别名：
    ```yaml
    # curation/books.yaml
    books:
      b_a1b2c3d4e5f6:
        profile: nonfiction
        tags: ["信仰", "历史/罗马史"]
        parser_hint: ""            # 可选：单书逻辑解析器偏好（如 "mineru"）
        tag_source: human          # human | ai_suggested

    # curation/taxonomy.yaml（可选）
    shelves:
      - id: faith-history
        name: "信仰与历史"
        tags_all: ["信仰", "历史"]
    ```
  - **人工主权铁律**：AI 推断的标签只能写入待确认建议（`suggested_tags` / `tag_source: ai_suggested`）；一旦人工编辑或确认（`tag_source: human`），任何重建、重解析或 AI 刷新均严禁覆盖。
  - **旧库兼容**：现有单值 `Book.Genre` 自动平滑映射为 `tags`（或对应 `profile`），旧库零破坏升级。
- **派生缓存层（`.ardea/`，一条 `ardea reindex` 100% 无损重建）**：
  - SQLite 增加 `book_tags(book_id, tag)` 关联表与 `books.profile` 列；
  - Bleve（[internal/storage/bleve/index.go](../../internal/storage/bleve/index.go)）将单值 `genre` 升级为多值 `tags` + `profile`——建索引时自动展开层级前缀（`历史/罗马史` 同时写入 `历史` 与 `历史/罗马史`）。

### 2.4 统一 `Scope` 过滤与 AI 全链路提质

1. **统一过滤结构 `Scope`**（取代零散的 `BookIDs` / `Genres`）：
   ```go
   type Scope struct {
       BookIDs     []string // 显式书目
       TagsAll     []string // 交集（AND）：如 信仰 + 历史
       TagsAny     []string // 并集（OR）：如 信仰 或 哲学
       ExcludeTags []string // 排除（NOT）：如 -小说 -技术
       Profiles    []string // 处理画像过滤
   }
   ```
   统一生效于 5 个入口：混合检索（SQLite 解析 `Scope` → `book_ids` 下推 Bleve + HNSW）、桌面端「专注模式」（一键聚焦某书架，书库/地图/Wiki/问答同步收窄）、`ardea build --tag` 按范围编译控成本、`ardea export --tag` 按专题切片分享、CLI/API/MCP 透传（`--tag`、`--any-tag`、`--exclude-tag`、`--profile`）。

2. **在 AI 全链路（S0–S4 + Query）的 6 个实质提质节点**：
   - **导入后建议标签**：基于元数据启发式（0 Token）或 S1 顺带产出 `suggested_tags` 与 `suggested_profile`，供用户一键采纳。
   - **S1 节卡片抽取**（[internal/pipeline/s1_cards.go](../../internal/pipeline/s1_cards.go)）：向提示词注入 `[书名 | 分类: 信仰, 历史 | 体裁: nonfiction | 章节路径]` 语境；`schema/prompts/` 支持按 `profile` 分流抽取提示词变体，同时**共用同一套 `SectionCard` 结构校验与逐字锚点门禁**。
   - **S2 概念归并与跨领域自动消歧**（[internal/pipeline/s2_concepts.go](../../internal/pipeline/s2_concepts.go)）：当同名概念来自**完全无重叠标签域**且节向量语义簇距离较远时（如技术书的“状态/节点” vs 哲学书的“状态”），默认拒绝自动合并并建议拆分独立义项；同属相近标签域（如共带 `信仰`）的跨译本异名则提升候选召回权重。
   - **S3 知识地图与概念页配额均衡**（[internal/pipeline/s3_map.go](../../internal/pipeline/s3_map.go)、[internal/pipeline/s4_wiki.go](../../internal/pipeline/s4_wiki.go#L374)）：概念与主题簇附带标签分布，直观暴露**跨领域桥接节点**；`max_auto_concept_pages` 升级为支持按顶级主题簇/大类标签均衡配额，避免大部头小说或技术文档挤占全库自动概念页名额。
   - **S4 Wiki 跨书编译**：跨界概念按来源书目标签组织多学科视角立场对比，支持针对组合书架发起专题综合页编译。
   - **Query 溯源问答**（[internal/pipeline/query.go](../../internal/pipeline/query.go)）：先将 `Scope` 解析为确定 `BookIDs` 并复用白名单防幻觉隔离；**诚实区分“当前过滤范围外”与“藏书空白”**——若限定范围内未命中但全库其他标签下有相关内容，明确提示用户全库其他分类下的命中情况，不误报“库中空白”。

---

## 三、单一 `parser` 插件体系设计（含开发者/用户双视角收敛）

> **产品定位冻结**：Ardea 支持安装和管理**由开发者按平台独立交付的、可信的跨语言解析程序**。100% 语言无关（Go / Rust / Java / TS / Python / Swift / C++ 等），宿主绝不内置多语言包管理器，也不伪装提供 OS 级强沙箱或自动剥离平台签名隔离属性。

### 3.1 明确非目标（不做与延后项）

1. **彻底取消有状态 `viewer` 插件（PNG base64 + `pointer/key/wheel` 事件转发）**：
   - 位图流不支持文字选中、页内搜索和行内 `CiteChip` 溯源跳转，直接违背 Ardea 核心阅读原则；
   - 高分屏 PNG 编码 + base64 + JSON-RPC 帧传输性能不可接受，且不存在轻量跨平台的高保真 `.pptx`/`.docx` 交互渲染库；
   - **替代方案**：文本精读与检索由 Viva 原生承担；原典版面证据核对（排查 OCR 错字、双栏顺序、注号位置）未来复用已内置的 `go-pdfium`（`RenderPageInDPI` / `RenderPageInPixels`）配合块级 `locations[]` 按需出图；成品文件交由系统默认程序打开。
2. **延后 `producer` / `exporter` 插件**：
   - 现行 [ui/app.go](../../ui/app.go#L1298-L1305) 与 [ui/app.go:1740-1756](../../ui/app.go#L1740-L1756) 仅把问答硬切成 1 页占位幻灯片且截断至 64 字符，[ui/views/store.go](../../ui/views/store.go#L129-L142) 导出 Marp 时还会丢弃 `sl.Cites`（预览有证据、导出丢证据）。
   - 应先在内核补齐多页结构化产出、逐条证据绑定与导出前再核验，之后再结合可编辑性需求评估纯 Go 有限版式 PPTX 导出器，或按需在 `plugins.toml` 增加 `[exporters.<id>]`。
3. **永不插件化的内核能力**：Canonical IR 规整、抗漂移锚点与确定性回填、SQLite/Bleve/HNSW 存储检索、S1–S4 编译与人类主权、LLM/Embedding 凭据与预算。

### 3.2 双层配置、分库授权与执行边界

在保留“`plugins.toml` 是本机唯一运行时事实源 × 书库 `ardea.toml` 仅表达逻辑偏好”的同时，进一步明确**插件声明（开发者）**与**本机执行授权（用户）**的彻底分离：

1. **安装期包清单 `plugin.toml`（仅安装器读取，绝不直接授予执行权）**：
   - `.ardea-plugin` 为标准 ZIP 容器（开发者 CLI 额外支持本地目录安装）；根部 `plugin.toml` 仅声明 `manifest_version = 1`、`protocol_version = 1`、`id`、`name`、`version`、`description`、`author`、`role = "parser"`、`extensions`、`capabilities`、`processing`（`local` | `local_service` | `remote_service`）、`timeout_sec` 与平台入口 `[targets.<os>-<arch>]`（`entry` 必须为包内相对普通文件路径）。
   - **明确禁止**：`[targets.any]`、`${PLUGIN_DIR}`、托管包 `env_pass`、可执行 `[prerequisites]` 探测、`post_install`/`pre_uninstall` 脚本。
   - **安全安装与不可变生命周期**：采用 `archive/zip` + `os.OpenRoot` 防 Zip Slip / 软链 / 重名碰撞 / Zip Bomb；解压至宿主管理的不可变实例目录 `plugins/installs/<instance>/`，外部锁 `plugins/leases/<instance>.lock`（Unix `flock` / Windows `LockFileEx`）配合严格锁序 `M → L` 与 `runs/` 持久运行记录实现零守护进程升级、回滚与 `trash/` 延迟 GC。
2. **本机注册表（唯一运行时事实源，位于 `~/.config/ardea/plugins.toml`，机器锁 `plugins.lock` 保护）**：
   - 区分 `source = "managed"`（记录 `instance`、`digest`、`entry`，由宿主推导绝对路径与可写数据目录 `data/<id>/`）与开发者手工登记 `source = "manual"`（记录 `command`、`args`、`env_pass`，两者字段严格互斥）。
   - 新增独立开关 `enabled`（默认 `true`，停用时保留文件与配置但禁止任何调用）与 `[[auto_grants]]`：本机自动调用授权按六元组 `(canonical_library_path, library_directory_identity, plugin_id, artifact_digest, purpose, scope)` 绑定，其中 `purpose` 限定 `ocr_fallback | by_extension | by_profile | book_hint`，`scope` 精确限定具体扩展名/画像/书目，且含 `config_trust_digest` 校验。**移动/复制书库、陌生书库、插件内容摘要变化（含升级）或信任相关配置变更一律撤销旧授权并重新确认**；`remote_service` 仅在显式绑定目标地址并经本机单库弹窗确认后允许自动使用。
   - **统一鉴权入口**：CLI、桌面端与 HTTP API 共用同一解析器来源保留与鉴权逻辑（修复 `parserHint()` 压扁来源导致 `allow_auto=false` 被 `by_ext`/`by_profile` 绕过的缺陷）；HTTP API 对插件列表脱敏且禁止触发 `doctor --run`；`plugins.toml` 损坏时降级告警并保留内置解析器可用。
3. **书库策略（`<library>/ardea.toml` `[parsers]`，可安全入 Git 跨机同步）**：
   ```toml
   [parsers]
   ocr_parser = "docling"       # 仅逻辑 ID，绝不含本机命令或绝对路径
   ocr_fallback = "prompt"      # "off" | "prompt" | "auto"（必须同时满足本机 allow_auto + auto_grants）

   [parsers.by_ext]
   ".docx" = "docling"

   [parsers.by_profile]
   academic = "docling"
   ```
4. **旧 `[plugins.*]` 兼容、环境隔离与持久化数据目录**：
   - **停用旧命令自动执行**：打开包含旧 `[plugins.*]` 的陌生书库时**零命令执行**；
   - **环境变量白名单与 `ARDEA_PLUGIN_DATA_DIR`**：子进程仅继承基础系统变量（+ 手工登记的 `env_pass`），并由宿主唯一注入 `ARDEA_PLUGIN_DATA_DIR=<绝对路径>`（不修改 `file-batch v1` `request.json`；卸载默认保留数据，同 ID 异源重装不继承旧数据）；
   - **质量收紧与按能力分项 Doctor**：单页 `<40` 字保留在 `LowTextPages` 诊断，整书级 `low_text` 收紧为 `C == 0 || (N > 0 && 5*L >= N)`（`>=20%`）；所有人工/自动 OCR 升级统一走候选修订 + `ShouldAdoptUpgrade` + 锚点/章节批注迁移预检（含锁内快照复核）；安装仅做静态检查（「已安装，尚未测试」），用户主动测试按插件声明的扩展名与能力分项验证（`pass|fail|warning|untested|skipped`，CLI 退出码 `0/1/2/130`）。

### 3.4 通用本机全局插件配置页与声明式 `[[settings]]` 契约

1. **声明式配置（`manifest_version = 2`，完全通用化、语言无关）**：
   - 未声明 `[[settings]]` 的插件保持 `manifest_version = 1` 零变化；需要用户配置的插件（如切换本地/本机服务/远端服务、填地址/密钥/线程数/本地资源路径等）在 `plugin.toml` 中声明 `[[settings]]`。
   - **8 种固定字段类型**：`string | url | secret | select | bool | int | number | path`（`path_kind = "file" | "dir"`）。
   - **单一处理模式选择器与条件显隐**：最多允许一个始终可见、必填的 `select` 选项声明 `processing`（覆盖包顶层声明）；`show_when = { key = "...", values = [...] }` 仅允许引用前置 `select` 或 `bool`（禁止引用 `secret` 或循环引用），隐藏字段不参与必填校验、也不下发给插件。
   - **严格 URL 校验**：拒绝 userinfo（`user:pass@`）、query 与 fragment；`local_service` 仅允许本机回环地址；`remote_service` 默认 HTTPS（非回环 HTTP 标明未加密警告但不降级风险等级）。
2. **版本化本机全局存储与三条安全不变量**：
   - 非敏感配置存于 `<store>/config/<id>/<rev>.json`，密钥存于 `<store>/secrets/<id>/<rev>.json`（Unix `0700`/`0600`、Windows 用户私有 ACL），通过 `plugins.toml`（`schema_version = 2`）版本号指针原子提交，并绑定唯一本机注册表路径防止双注册表竞态。
   - **三条红线**：
     1. **配置变化不能使旧授权复活**：修改有效处理模式或有效目标地址时，主动撤销该插件全部书库的 `[[auto_grants]]`（防止 `A → B → A` 复活旧授权），并同步校验 `config_trust_digest`；
     2. **目标变化不能携带旧密钥**：密钥独立绑定 `(plugin_id, artifact_digest, credential_scope_digest)`；切换 URL、模式或升级插件摘要后旧密钥立即失效（`detached`），包括 Doctor 与手动运行在内绝不把 A 服务的密钥发往 B 服务；
     3. **单一 `M` 锁执行快照与输出脱敏**：`BeginExecution` 在单次机器锁内完成“最新配置/凭据读取 → 鉴权 → 租约获取 → 冻结快照”，随后释放锁执行；有密钥参与执行时默认抑制原始 stdout/stderr 尾行透传并对进度/报错做密钥脱敏。
3. **运行时交付（不修改 `file-batch v1` `request.json`）**：
   - 宿主在任务私有目录 `jobDir` 内生成 `0600` 临时文件 `settings.json`（`{"version":1,"values":{...}}`，仅含当前可见且合法绑定的字段），通过 `ARDEA_PLUGIN_SETTINGS_FILE=<绝对路径>` 注入插件，任务结束随 `jobDir` 清理。
4. **三态分离**：插件状态严格区分 `config_status`（`not_applicable | incomplete | invalid | ready`）、`grant_status`（`not_granted | granted | stale`）与 `test_status`（绑定 `(digest, config_rev)`，改配置后旧测试结果立即失效）。

### 3.5 单一 `file-batch` 协议与 Go 内核独占 IR 构造权

放弃长期维护双协议（现行代码连 `design.md`、[plugin_host.go](../../internal/parser/plugin_host.go#L138-L165) 与 [ardea_parser_docling.py](../../plugins/parser-docling/ardea_parser_docling.py#L548-L552) 三方都不一致），直接把官方 Docling 迁移到单一 `file-batch` 协议：

1. **执行与生命周期约定**：
   ```text
   <host-private-jobDir>/
   ├── input.<ext>       # 宿主复制的任务独立输入副本（不依赖共享 CAS 生命周期）
   ├── request.json      # {"protocol_version":1,"source_path":"input.pdf","output_path":"result.json","format":"pdf"}
   └── result.json       # 插件写临时文件后原子 rename 生成
   ```
   - 宿主通过 `--request <jobDir>/request.json` 拉起插件，**`stdout` 与 `stderr` 全作日志流**（彻底免疫 Python C/C++ 扩展写 fd 1 污染结果，无需在 Windows 下不可用的 `ExtraFiles`）。
   - 宿主按完整行限频读取日志流（修复 `progressWriter.Write` 分片误切行），识别可选单行前缀 `ARDEA_PROGRESS {...}`；进度丢失不影响结果正确性。
   - **严格验收与回收**：进程退出码必须为 `0`；`result.json` 必须是 `jobDir` 内的**普通文件**（拒绝符号链接，大小 `<= 256 MiB`）；使用 Unix 独立进程组（`Setpgid` + `-pgid` 先 `SIGTERM` 宽限后 `SIGKILL`）与 Windows Job Object 回收进程树；CLI 接 `signal.NotifyContext`，桌面端接 `context.WithCancel` 与进度/取消按钮。

2. **极简载荷 `ExtractedDocument` 与职责划分**：
   - **Go 内核独占职责**：`BookID`/`RevisionID`/`BlockID`/`SectionID` 分配、`anchor.Normalize` 原文投影、统一平衡分节（[internal/parser/sectionizer.go](../../internal/parser/sectionizer.go#L68-L160)）、脚注双向验证、字符与质量统计重算、Canonical IR 持久化（持久化书库相对路径，修复 `service.go:405,413` 绝对路径漂移）。
   - **插件输出载荷 `ExtractedDocument`**：
     ```json
     {
       "protocol_version": 1,
       "parser_name": "docling",
       "parser_version": "0.2.0",
       "metadata": { "title": "...", "author": "...", "language": "zh" },
       "warnings": [],
       "diagnostics": { "page_count": 320, "low_text_pages": [12, 13] },
       "blocks": [
         {
           "kind": "paragraph",
           "raw_text": "跨页续接后的完整正文①……",
           "heading_level": 0,
           "section_hint": { "start": false, "heading_path": ["第一部", "第三章"] },
           "page_label": "p. 12-13",
           "locations": [
             { "page_index": 12, "bbox": [0.10, 0.78, 0.90, 0.95], "text_range": [0, 36] },
             { "page_index": 13, "bbox": [0.10, 0.05, 0.90, 0.18], "text_range": [36, 90] }
           ],
           "footnote_refs": ["n17"]
         }
       ],
       "footnotes": [
         {
           "key": "n17",
           "label": "①",
           "raw_text": "脚注正文",
           "page_label": "p. 12",
           "locations": [{ "page_index": 12, "bbox": [0.10, 0.95, 0.90, 0.99] }]
         }
       ]
     }
     ```
   - **关键契约**：
     - `locations[]` 同步保留进 [internal/model/document.go](../../internal/model/document.go#L71-L86) 的 `model.Block`（`page_index` 为 1-based、`bbox` 为旋转后 `[0,1]` 归一化、`text_range` 为 `raw_text` UTF-8 字节半开区间；缺可靠坐标时省略，禁止伪造精度；删除 Docling 只读 `prov[0]` 的截断逻辑）。
     - 脚注用文档内部唯一临时 `key` 关联，**严禁靠位置盲猜硬绑**（修复 `ardea_parser_docling.py:269-307` 错绑同页前一段的 Bug）；无法确认归属的脚注保留为独立脚注并告警，允许独立检索与原页查看，不强行污染正文归因窗口。
     - `section_hint` 仅在具备可靠目录信息时提供，宿主将其转为临时边界供 `Sectionize` 使用，绝不伪造可引用正文。

3. **确定性路由、质量评估与诊断命令**：
   - **路由顺序**：显式 `--parser` > 单书 `parser_hint` > `by_profile` / `by_ext` > 内置解析器；取消依赖 map 顺序的隐式竞争，多候选冲突明确报错。
   - **默认 `ocr_fallback = "prompt"`**：桌面端/交互 CLI 提示风险由用户确认；`--json`/CI/API 不阻塞返回结构化诊断；仅当书库 `auto` 且本机 `allow_auto = true` 时自动重解析一次；严格区分“插件失败（保留可用内置结果+告警，绝不吞错）”与“用户取消（中止整次导入，不提交内置结果）”。
   - **质量门禁**：替代单一 `chars < 40 * pages`（[internal/parser/pdfium.go](../../internal/parser/pdfium.go#L232-L234)），计算总页数、有效正文页数、低文本页范围、重复/乱码检测与脚注覆盖率；自动采纳需同时过**完整性硬门槛**与**实质改善比较**（补齐缺字页且不破坏正常页与已有 `active` 锚点），有冲突交由人工拍板。
   - **诊断命令（不设虚假 `--probe`）**：`ardea plugins list`（静态读配置）、`ardea plugins doctor [id]`（静态检查）、`ardea plugins doctor <id> --run`（用仓库内置 1 页数字 PDF + 1 页扫描 PDF 走完真实 `file-batch` 协议端到端校验）。

---

## 四、导入事务并发与崩溃一致提交

现行 `AddBook`（[internal/service/service.go](../../internal/service/service.go#L308-L399)）持 `.ardea.lock` 跨整个外部解析、[internal/library/lock.go](../../internal/library/lock.go#L46-L85) 仅设双 5 秒等待、`RemoveBook` 删后移除墓碑与 CAS、以及多文件写入缺乏原子提交点（`:462-538`）。

**正式并发承诺**：**同库允许并行解析、串行提交；同书删除可立即使进行中的解析失效；跨进程靠持久化世代号拦截陈旧提交，不承诺多进程同时持有可写 Bleve 索引。**

### 4.1 升级 `build/revisions.json` v2 作为书籍状态逻辑提交点

```json
{
  "version": 2,
  "books": {
    "b_abc123def456": {
      "sha256": "完整64位SHA-256",
      "generation": 7,
      "active_rev": "rev_...",
      "deleted": false
    }
  }
}
```
- 删除书籍后**永久保留**该书条目并递增 `generation`、`deleted: true`，彻底根除删后重导 ABA 复活；
- 损坏的 `revisions.json` 必须报错（取消 [service.go](../../internal/service/service.go#L1324-L1342) 空文件当空映射）；v2 启用后取消 `:1428-1440` 无活跃修订时按最新时间隐式捞取未提交 IR 的逻辑（仅旧库一次性迁移允许）。

### 4.2 三阶段执行与必须守住的六条反例约束

1. **输入准备**：复制源文件到私有 `jobDir/input.<ext>` 并算完整 SHA-256（不再提前发布共享 CAS，避免异扩展名残留）。
2. **Phase A（短持 `.ardea.lock`）**：
   - 先完成任何挂起中断删除/提交恢复（统一恢复逻辑，废弃 `clearBookDerivedArtifacts` 不完整提前清墓碑）；
   - 校验完整 SHA-256 碰撞与去重；
   - 读取 `expectedGen`，在进程内短锁保护的 `inFlight[bookID]` 登记 `{ID, Cancel}`（同进程重复提交返回 `busy`）；释放 `.ardea.lock`。
3. **Phase B（无锁解析）**：
   - 仅读任务私有 `jobDir/input.<ext>`；
   - 若期间同进程调用 `RemoveBook`，直接递增 `generation`、`deleted: true` 并立即 cancel `inFlight[bookID]`（包括首次未提交导入，不能仅凭 SQLite 判断书籍是否存在）；
   - 任务退出清理 `inFlight` 时必须**比对唯一 `task.ID`**，防止旧任务误删新任务登记。
4. **Phase C（可取消等待重新获取 `.ardea.lock`）**：
   - 获锁后**再次检查 `ctx.Err()`**（防等锁期间被取消）与 `state[bookID].generation == expectedGen`；
   - 重新获取**当前最新有效存储句柄**（防期间 `Reindex` 关闭旧句柄）与**最新锚点列表**（防期间 `RunBuild` 新增锚点）；
   - **唯一提交顺序**：写提交意图日志 → 发布 CAS、新 Doc-IR、迁移后锚点（及独立批注迁移）→ **原子替换 `revisions.json` 且 `generation++`（逻辑提交点）** → 同步 SQLite/Bleve/HNSW 与回链/地图过期标记 → 清除提交日志。
   - **崩溃恢复**：提交点前崩溃回滚旧态，提交点后崩溃前滚补齐索引；已提交但索引失败返回明确“已提交、索引待恢复”。
5. **配套锁与引用修复**：CAS 删前引用检查改查持久化活跃书籍状态（不只查 SQLite）；解除 [internal/api/server.go](../../internal/api/server.go#L191-L208) 解析期持有的请求写锁与 `stores.RLock()`；C 阶段等待 `.ardea.lock` 支持随 `ctx` 取消（打破固定 5 秒超时对 `RunBuild` 的误杀）。

---

## 五、`workspace/` 用户资产独立存储与批注抗漂移

### 5.1 迁出 `.ardea/` 与下沉内核

现行 [ui/views/store.go](../../ui/views/store.go#L81-L83) 将用户对话、产出与批注存放在 `.ardea/workspace.json`，而 [service.go](../../internal/service/service.go#L779-L795,L1558-L1587) 的 `Reindex` 与启动恢复会整目录删除 `.ardea/` 与 `.ardea.old/`。

将持久化模型下沉至不依赖 Viva 的内核包，并拆出 `.ardea/`：
```text
my-library/
├── ardea.toml
├── sources/                         # 不可变原书 CAS
├── schema/                          # 提示词与页面模板（含 profile 变体）
├── curation/                        # 人工主权：aliases / merges / pins / books / taxonomy
├── wiki/                            # 人机共写知识库
├── workspace/                       # 用户持续资产（独立于 .ardea/）
│   ├── annotations/<book_id>.json   # 默认 Git 可追踪
│   ├── outputs/<output_id>.json     # 默认 Git 可追踪（注明可能含问答内容）
│   └── threads/<thread_id>.json     # 默认写入 .gitignore 实际忽略
├── export/                          # 可再生交付物（默认 .gitignore 忽略）
├── build/                           # 贵缓存与书籍状态机（revisions.json v2 / doc-ir / cards / anchors）
└── .ardea/                          # 严格还原为随时可删重建的纯索引缓存
```
- **持久化加固**：废除 `len+1` ID 生成改用唯一随机 ID；按对象唯一临时文件原子替换 + 磁盘版本校验；严禁静默吞掉读取与保存错误。
- **全入口前置幂等迁移**：必须在 `Service.Open`、`recoverInterruptedSwap` 以及 CLI `ardea reindex`（`WithSkipAllIndexes()`）等所有破坏性路径之前执行；同时检查 `.ardea/workspace.json` 与 `.ardea.old/workspace.json`，冲突双保留，旧库保留原有隐私边界并提示后再启用追踪，迁移失败阻止破坏性操作。

### 5.2 批注抗漂移（复用算法，隔离存储）

- 在 `workspace/annotations/<book_id>.json` 中区分 `scope: "book" | "section" | "anchor"`，内嵌 `original` 快照与独立 `anchor` 定位对象：
  ```json
  {
    "id": "ann_...",
    "book_id": "b_...",
    "scope": "anchor",
    "note": "这里需要结合前文理解。",
    "original": {
      "revision_id": "rev_1",
      "quote": "原始选文",
      "section_path": ["第一章"],
      "page_label": "p. 12"
    },
    "anchor": {
      "anchor_id": "a_...",
      "revision_id": "rev_2",
      "block_id": "rev_2_blk000012",
      "exact": "原始选文",
      "status": "active"
    }
  }
  ```
- **精确选文入口**：内核新增 `MintAnchorAt(doc, blockID, rawStart, rawEnd)`（替代仅找首个匹配的 `MintAnchor`），UI 保留展示文本到原始 `BlockID` 的映射。
- **算法复用、存储隔离**：重解析时分别对“知识锚点”与“批注锚点”调用 `MigrateAnchors`（补齐多候选并列时进入 `needs_review` 的歧义保护），各自独立持久化，**不混入 `build/anchors/` 与 SQLite `anchors` 表**（避免污染 [internal/pipeline/query.go](../../internal/pipeline/query.go#L606-L621) 证据池、S1 重写与桌面统计）。
- **前置修复**：将 [ui/app.go](../../ui/app.go#L184-L188) 人工确认 `needs_review` 绕过内核校验直接改 SQLite 状态、后台切库写错库（`:1035-1087,1257-1330`）、以及 `Reindex` 后重建 `a.engine`（`:1423-1439`）纳入 Phase 0。

---

## 六、分阶段实施路线与上线前最低回归验收门槛

### 6.1 分阶段实施路线

- **Phase 0（现存高危 P0 止血，不依赖插件或分类设计）**：
  - `workspace/` 迁出与全入口前置迁移（修 ID 碰撞、静默吞错、下沉内核包）；
  - 停用书库 `ardea.toml` 旧 `[plugins.*]` 命令自动执行；
  - 修复桌面端后台导入/问答切库写错库、`Reindex` 后重建 `a.engine`、`needs_review` 人工确认经由内核服务校验。
- **Phase 1（真实解析质量对照评测）**：
  - 使用私有、非 Git 跟踪的样书（纯扫描、混合扫描、双栏学术、密集脚注、跨页段落、正常数字 PDF）实测 `PDFium` vs `Docling` vs `MinerU`，人工核对错字率、阅读顺序、脚注归属与耗时，以实测数据定标采纳门槛。
- **Phase 2（单主书库底座：导入事务并发 + 图书馆分面分类骨架）**：
  - **2A**：`revisions.json` v2（`generation` + 提交点与崩溃恢复）+ 统一删除恢复 + `inFlight` 取消表 + API 锁调整 + Doc-IR 相对路径 + 互斥锚点迁移统计（修复 `anchor/migrate.go:64-81`）+ 重解析回链/地图过期同步；
  - **2B**：`curation/` 书目 `tags[]` + `profile` 真相、SQLite `book_tags`、Bleve 多值 `tags` 前缀展开、统一 `Scope` 下推至 `Search`/`Query`/`Build`/`Export` + 桌面端左侧分类树/自定义书架与「专注模式」。
- **Phase 3（单一 `parser` 插件体系 + 分类驱动 AI 提质）**：
  - **3A**：`plugins.toml` + `ardea.toml` `[parsers]` + 单一 `file-batch` 协议 + `ExtractedDocument` + 内核统一 IR 构造 + `Block.Locations` + 迁移官方 Docling（修复脚注盲猜与 `prov[0]`）+ 结构化质量诊断 + CLI/桌面/API 进度取消 + `ardea plugins list/doctor`；
  - **3B**：S1 按 `profile` 与标签语境抽卡、S2 跨标签域消歧保护、S3 地图标签视角与配额均衡、S4 多学科视角对比、导入后建议标签、Query 透明区分“过滤范围外”与“藏书空白”。
- **Phase 4（结构化产出、原页证据对照与导出）**：
  - 内核多页结构化产出 + 逐条证据绑定 + 导出前再核验 + 修复 Marp 丢引文与 64 字截断；
  - 基于 `Block.Locations` + `go-pdfium` 按需渲染原页进行证据核对；
  - 评估纯 Go 有限版式 PPTX 或可选外部 `[exporters.<id>]`。

### 6.2 上线前最低回归验收门槛

| 编号 | 验收场景 | 必须满足的结果 |
|---|---|---|
| 1 | 导入过程中删除同书（含首次未提交导入） | 不复活、不覆盖、不遗留错误引用 |
| 2 | 删除后重新导入，旧 OCR 任务完成（ABA） | 新修订不被陈旧任务覆盖 |
| 3 | 同书重复导入与并发重解析 | 无重复索引、无静默覆盖 |
| 4 | OCR 期间并发 `RunBuild` / `Reindex` | 新锚点完整迁移，不使用已关闭句柄，等锁可取消 |
| 5 | 提交流程每一步故障注入 | 重启后恢复到唯一一致状态 |
| 6 | 旧 `.ardea/workspace.json` / `.ardea.old` + CLI `Reindex` | 对话、产出、批注零丢失 |
| 7 | 打开含恶意 `[plugins.*]` 的陌生书库 | 任何旧命令均不被执行 |
| 8 | 插件 stdout/stderr 污染、超 256 MiB、符号链接、无效 IR | 不误判成功，明确拒收 |
| 9 | 插件超时或用户取消 | 不提交结果，受管子进程树正确回收 |
| 10 | 桌面导入/问答期间切换书库 | 不跨库提交或刷新错误界面 |
| 11 | OCR 字数反超但阅读顺序错乱/乱码 | 不自动替换可靠内置结果 |
| 12 | 一书多标签（如 `信仰 + 历史`） | 全库仅存一份 CAS/IR/批注，双标签均可命中 |
| 13 | 按标签 `Scope` 检索/问答 & 异域同名词 S2 归并 | 严格隔离白名单并区分“范围外”与“库中空白”；异域同名词不盲目混并；人工标签永不被覆盖 |

---

## 附录：关键架构决策与取舍记录（ADR 摘要）

| 被否决方案 | 否决原因 | 最终采纳方案 |
|---|---|---|
| **有状态 `viewer` 插件（PNG 位图帧）** | 破坏选字、搜索与 `CiteChip` 溯源；高分屏 JSON-RPC 性能差；缺轻量 PPTX/DOCX 渲染后端 | 砍掉 `viewer`；未来用内置 `go-pdfium` + `Block.Locations` 做原页对照，成品用系统程序打开 |
| **v1/v2 双协议长期共存** | 现行实现三方不一致；Go `ExtraFiles` 不支持 Windows；长期维护两套校验与日志解析无收益 | 单一 `file-batch` 协议，直接迁移官方 Docling，彻底免疫 C 扩展 stdout 污染 |
| **磁盘每书 `.lock` 文件** | 按 [lock.go](../../internal/library/lock.go#L30) 锁文件不 unlink 会永久堆积空文件，且长耗时 OCR 期间阻塞删书 | 单库锁 + `revisions.json` v2 持久化 `generation` + 进程内可取消 `inFlight` 表 |
| **运行时 `plugin.json` 清单** | 首期仅有手工注册的 `parser`，与 `plugins.toml` 双份配置必然漂移 | `plugins.toml` 为本机唯一事实源；`doctor --run` 走真实最小样本 |
| **批注直接混入共享 `anchors` 表** | 会把用户私密选文自动变成 [query.go](../../internal/pipeline/query.go#L606-L621) 可引用证据并污染桌面统计 | 复用 `Normalize` / `MigrateAnchors` 算法 + `MintAnchorAt`，独立存于 `workspace/annotations/` |
| **按书库或按书籍类型硬切分** | 制造前置分类焦虑、导致一书多属重复存储与批注分裂、阻断跨学科知识连接 | 默认单主书库 + 多对多 `tags` + 单值 `profile` + 统一 `Scope` |
