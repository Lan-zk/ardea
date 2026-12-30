# 04 · 工作区、库配置与源文件（workspace / library / configimport）

> 回答：用户资产（批注/会话/产物/书签/白板）存哪；书库目录/配置/策展/插件注册表/凭据如何加载与保存；源文件 CAS 如何落盘。
> 相关契约：`docs/architecture/contracts.md` §7、§9、§10、§12。

## 4.1 workspace（用户主权层，`internal/workspace`）

目录：`<lib>/workspace/`，子目录 `annotations/`、`outputs/`、`threads/`、迁移备份 `.migration-backup/`、标记 `.migrated.json`；单文件 `pinboard.json`、`bookmarks.json`。全部 `writeJSONAtomic` → `writeBytesAtomic`（`store.go:270-315`：临时文件 `.tmp-*`、0600、Sync、Rename，同目录原子替换）。

### 4.1.1 对象与存储格式
| 对象 | 文件 | 定义 | 关键字段 |
| --- | --- | --- | --- |
| `Annotation` | `annotations/<bookID>.json`（数组） | `store.go:44-58` | `ID, BookID, Scope(book/section/anchor), SectionID, ParagraphIdx, Quote, Note, Tags, Original{RevisionID,Quote,SectionPath,PageLabel}, Anchor *model.Anchor, SourceRemoved` |
| `OutputDoc` | `outputs/<id>.json` | `store.go:109-123` | `Kind(md/ppt/outline), Title, ThreadID, Summary, Markdown, Slides, Rows, Cites, QueryRefs, Version` |
| `Thread` | `threads/<id>.json` | `store.go:151-165` | `Title, BookIDs, Model, Depth(fast/standard/deep), Scope, ScopeShelfIDs, SelectedEvidence []QueryRef, Messages []ThreadMessage, Archived, Pinned, Version` |
| `ThreadMessage` | 内嵌 | `store.go:133-148` | `Role, Text, Model, Cites, QueryRefs, Trace []AgentTraceStep, PartialReason, ScopeSummary, ScopeBookIDs, OutputID, Failed, SpentUSD` |
| `QueryRef` | 内嵌 `workspace-private` | `store.go:78-90` | `QRefID, BookID, RevisionID, BlockID, RawStart, RawEnd, Exact, Prefix, Suffix, SectionPath, PageLabel`（普通问答/白板引文，不写 `build/anchors/`） |
| `Pinboard` | `pinboard.json` | `store.go:93-106` | `Items []PinboardItem{ID,BookTitle,Note,Ref QueryRef,AddedAt}, Version, UpdatedAt` |
| `Bookmarks` | `bookmarks.json` | `store.go:708-724` | `Items []Bookmark{ID,BookID,BookTitle,SectionID,SectionTitle,PassageIdx,Label,CreatedAt}, Version` |

- ID：`NewID(prefix)` (`store.go:211-220`) 12 随机字节 hex，前缀允许 `[A-Za-z0-9_-]`。
- `SortThreads` (`170-184`)：`Pinned` 降序，再 `UpdatedAt` 降序，同值保持稳定；两者都空时按 ID 升序。
- 路径安全：`validateRoot` 仅非空；`validateName` 拒空/`.`/`..`/`/\\:*?"<>|NUL`（bookID/threadID/outputID 均过此校验；annotation ID 不做路径化）。

### 4.1.2 并发与版本
- 乐观并发（`SaveThread` `368-397`、`SaveOutput` `436-465`、`SavePinboard` `673-705`、`SaveBookmarks` `750-782`）：读盘上 `version`；若 `diskVersion > localVersion` 返回 `VersionConflictError`（`Unwrap()==ErrVersionConflict`）；新版本 `next=max(local,disk)+1`；成功后回写 local.Version。
- **锁覆盖**：批注（`UpdateBookAnnotations`/`SaveBookAnnotations`/`LoadBookAnnotations` 用 `<workspace>/.annotations.lock`）、pinboard（`.pinboard.lock`）、bookmarks（`.bookmarks.lock`）加锁；**Thread/Output 的 Save 没有文件锁，且 `existingVersion` 与写之间无锁** → 两个进程/协程同时保存可双双通过版本检查后覆盖（lost update）。`LoadWorkspaceData` 无锁遍历全部 json。
- 批注的读-改-写必须走 `UpdateBookAnnotations(libRoot, bookID, fn)` (`542-566`)：锁内加载→`fn` 返回 `(next, changed, err)`→changed 时保存。
- `LoadThread`/`LoadOutput` 缺失文件返回零值+nil（调用方需判 `ID==""`）。
- `writeBytesAtomic` 里 `f.Chmod(0o600)` 后 `Sync` 再 `Close` 再 `Rename`；无目录 fsync。

### 4.1.3 旧工作区迁移（`migrate.go`）
- 来源 `legacySources` (`51-54`)：`.ardea/workspace.json`、`.ardea.old/workspace.json`（均在可重建缓存目录，Reindex 会清）。
- `MigrateLegacyWorkspace(libRoot)` (`74-225`)：
  1. 读标记 `.migrated.json`（`migrationMarker{Version=1, MigratedAt, Sources, Consumed map[relPath]sha256, Backups, 计数..., FromArdea, Conflict}`）；对每个 legacy 文件算 sha256，若 `Consumed[key]==hash` 跳过。
  2. 无 pending：有标记→返回 `AlreadyMigrated=true`（带历史统计）；无标记→空结果无迁移。
  3. 多来源内容字节不一致→`conflict=true`。
  4. 所有**唯一内容**（按 hash）全部 JSON 解析成功后才动 workspace（失败不留半迁移状态）。
  5. `backupLegacy` 把原始字节原子写入 `<workspace>/.migration-backup/<ardea-workspace.json|ardea-old-workspace.json>[-N]`（同名同内容复用，不同内容加序号）。
  6. 依次应用每个解析结果 `applyParsedLegacy` (`286-320`)：
     - Threads：`normalizeLegacyThread` 补 ID（thr_/msg_）；非法 ID→新 `thr_` 并记 rename；已存在相同 ID：`sameThreadContent`（忽略 Version 与 message ID）相同则跳过，否则分配 `allocateUniqueThreadID` 新 ID 并记 rename；`Version<=0` 置 1。
     - Outputs：同理（`sameOutputContent` 忽略 Version）。
     - 交叉修复：threads 消息的 `OutputID` 用 outputRenames、outputs 的 `ThreadID` 用 threadRenames 改写（仅本次 payload 内的重命名）。
     - Annotations：按 bookID 分组（空/非法 bookID 直接报错）；补齐 Scope（Anchor→anchor，SectionID→section，否则 book）与 `Original{Quote}`；与已有同 ID 相同（`sameAnnotationContent` 全字段 JSON 相等）跳过，否则新 `ann_` 改名追加；每 book 一次 `SaveBookAnnotations`。
  7. 写新标记：合并原标记的 Consumed/Sources/Backups/计数（计数累加），写回并返回 `MigrationResult`。
- 注意：改名映射只在单个 parsed payload 内生效；跨 payload（两来源不同内容且互有引用）引用不会级联改写。

## 4.2 library（配置/策展/注册表/凭据/CAS）

### 4.2.1 目录与初始化（`library.go`）
- `Init(dir)` (`76-146`)：创建 `sources/sha256`、`schema/page-types`、`schema/prompts`、`wiki/{topics,concepts,entities,sources,syntheses,questions}`、`curation`、`build/{doc-ir,cards,llm-cache}`、`.ardea`；把内嵌 `templates/` 复制到库（`gitignore.tmpl`→`.gitignore`），已存在文件不覆盖；返回 `InitResult{Root, CreatedFiles}`。
- `Open(dir)` (`149-171`)：要求 `ardea.toml` 存在 → `Reload`。
- `Library` 结构 (`31-43`)：`Root`, `mu RWMutex`, `Config`, `WikiRules`, `PageTypes`, `Prompts`, `Aliases`, `Merges`, `Pins`, `Books`, `Taxonomy`；仅 `GetTaxonomy/SetTaxonomy` 走锁（`46-67`），**`Reload` 直接写字段无锁**（reader 并发风险）。
- `Reload` (`174-217`) 顺序加载：`ardea.toml` → `schema/wiki.toml` → `schema/page-types/*.toml` → `schema/prompts/*.md`（磁盘覆盖内嵌，缺失内置补默认）→ `curation/{aliases,merges,pins}.yaml` + `books.yaml` + `taxonomy.yaml`。

### 4.2.2 配置与凭据（`LoadDiskConfig`/`LoadConfig` `230-270`）
- `LoadDiskConfig(path)`：只读 `ardea.toml` + 同目录 `.ardea.credentials.toml`（`[llm].api_key` 覆盖），**绝不读环境变量**；版本 `>CurrentConfigVersion(1)` 拒绝（防止旧版覆盖新版配置）。
- `LoadConfig(path)`：在 LoadDiskConfig 上，若 `llm.api_key` 为空且 `llm.api_key_env` 非空 → `os.Getenv` 注入到内存。写回必须用 `configimport.SaveConfigAtomic`（不会持久化环境密钥）。
- `LoadSchemaWiki`：版本校验 `CurrentWikiSchemaVersion(1)`；默认 `MaxCardsPerPage=24` 仅在 `SaveSchemaWiki` 归一（读取不自动补）。
- `LoadPageTypes`：`*.toml`，Type 缺省取文件名；`SavePageType`/`SavePageTypeRaw` 校验 `^[a-z0-9][a-z0-9_-]*$`，Directory 缺省 `<type>s`；`DeletePageType`。
- `LoadPrompts`：`*.md` 文件名即 key，内嵌 `templates/schema/prompts/*.md` 兜底。
- `DefaultTemplate(relPath)` (`675-681`)：`path.Clean` + 拒绝 `.`/`..` 前缀后读内嵌模板；`DefaultIndexTemplate()`。
- 原子写：`writeFileAtomic`（`691-726`，临时文件+perm+Sync+Rename），Save* 用 0644；凭据单独 0600。

### 4.2.3 策展与分类（`library.go`）
- `LoadCurationBooks` / `SaveCurationBooks` (`358-404`)：`curation/books.yaml`；保存时归一 Title/Author/WorkID trim、Profile/SuggestedProfile `NormalizeProfile`、Tags/SuggestedTags `NormalizeTags`。
- `LoadCurationTaxonomy` / `SaveCurationTaxonomy` (`370-425`)：`taxonomy.yaml` 的 Shelves/Relations；Save 归一 TagsAll/TagsAny/ExcludeTags/Profiles；`normalizeConceptRelations` (`427-449`) 丢弃空 Subject，Broader/Narrower/Related `NormalizeTags`。
- `LoadCuration` (`625-646`)：aliases/merges/pins YAML（缺失文件空值）。
- `Classification(bookID, legacyGenre)` (`454-480`)：`l.Books.Books[bookID]` 存在→归一后返回（全书库最高优先）；否则若 `l.Pins.BookMeta[bookID].Genre` 非空覆盖 legacyGenre；legacyGenre 为空→零值；是已知 profile→`{Profile: 归一}`；否则 `{Tags:[genre]}`。
- `ApplyBookClassification(b, c)` (`483-501`)：Title/Author 仅非空覆盖；`WorkID/IndexOnly/Profile/Tags/TagSource/SuggestedTags/SuggestedProfile/ParserHint` **无条件覆盖**（Profile 未归一、Tags 浅拷贝）。
- `MergeAISuggestedClassification(current, tags, profile)` (`606-622`)：始终写 Suggested*；若 `TagSource==human` 只更新建议不改用户值；否则非空 tags 覆盖 Tags、非空 profile 覆盖 Profile，并置 `TagSource=ai_suggested`。
- `MigrateCuration(root)` (`520-602`)：把 legacy `pins.BookMeta` 迁到 `books.yaml`（title/author/genre 冲突直接报错；genre 已知 profile→Profile 否则并入 Tags；TagSource 空补 human），清空 BookMeta；把 `schema/wiki.toml` 的 `pinned_pages` 合并进 `pins.PinnedPages` 并清空原字段；只在有变化时原子写各文件。
- `SaveCurationPins` (`504-515`)：PinnedPages/HiddenNodes 归一，BookMeta 保证非 nil。
- `Version` 常量（`25-28`）：Config=1、WikiSchema=1。

### 4.2.4 解析器插件注册表与授权（`plugins.go`）
- 路径：`DefaultPluginsConfigPath()` = `ARDEA_PLUGINS_CONFIG` 或 `~/.config/ardea/plugins.toml`；store 目录 `DefaultPluginsStoreDir()` = `ARDEA_PLUGINS_DIR` 或 `<configDir>/plugins-store` 或（win）`<UserCache|UserConfig>/Ardea/plugins`、其他 `~/.local/share/ardea/plugins`；锁 `DefaultPluginsLockPath()` = 同目录 `plugins.lock`。
- `MachinePluginsConfig{SchemaVersion(0..2), AutoGrants []AutoGrant, Parsers map[id]MachineParserEntry}`；`MachineParserEntry` (`20-43`) 字段含 ConfigStatus/EffectiveProcessing/ConfigTrustDigest/ConfigRev/HasSettings/Source/Name/Description/Version/Processing/Instance/Digest/Entry/Command/Enabled *bool/Args/Extensions/Capabilities/AllowAuto/TimeoutSec/EnvPass。
- `ValidateParserID` (`76-85`)：`^[a-z0-9][a-z0-9_-]*$`，且保留 `auto/markdown/txt/epub/pdfium`。
- `MachinePluginsConfig.validate` (`87-135`)：
  - ConfigStatus ∈ {"",ready,not_applicable,incomplete,invalid}；EffectiveProcessing/Processing ∈ {"",local,local_service,remote_service}；ConfigRev ≥0。
  - `Source==""|"manual"`：必须 Command 非空，禁 Instance/Entry。
  - `Source=="managed"`：`safePluginPath(Instance)` 且不含 `/`、Digest 非空、`safePluginPath(Entry)`；禁 Command/Args/EnvPass。
  - 未校验 Extensions/TimeoutSec/Name/Version 等。
  - `AutoGrant.validate` (`141-151`)：LibraryPath/LibraryIdentity/Digest 非空；Purpose ∈ {ocr_fallback,by_extension,by_profile,book_hint}；PluginID 合法。
- `LoadMachinePlugins` (`153-169`)：缺失返回空配置；`DisallowUnknownFields` 解析 + validate 包裹错误。
- `SaveMachinePlugins` (`171-208`)：validate；若路径是默认路径→`BindPluginsStore(path, store)`（将 store 目录绑定到 canonical 注册表路径，`.registry-binding` 首次 `createOnce` 写入，不同路径拒绝，防 registry 被替换后复用 store）；SchemaVersion==2 且旧文件版本<2→`createOnce(path+".v1.bak", old)`；写 0600。
- `createOnce` (`367-387`)：临时文件+Sync+`os.Link` 发布，已存在视为成功（无覆盖）；依赖硬链接支持。
- `UpdateMachinePlugins` (`350-364`)：在 `plugins.lock` 下 load→mutate→save。
- 实际执行摘要：`ManualParserDigest` = `"manual:"+sha256(Command+0x00+strings.Join(Args,0x00))`；`EffectiveDigest` managed 用 entry.Digest。
- `autoGrant` (`270-296`)：要求 parser 已注册；DirectoryIdentity(libraryDir)；mode=EffectiveProcessing（空则 Processing）；若 scope 空且（有 ConfigTrustDigest 或 HasSettings 或 mode 非空且非 local）→要求显式 scope；scope 非空时：ocr_fallback 必须 `.pdf`、by_extension 必须 `.` 开头 len≥2 无 `/\*`，且 trim 一致；mode=remote_service 必须有 ActiveEndpoints + ConfigTrustDigest；生成 `AutoGrant{ConfigTrustDigest, Scope, LibraryPath(规范化路径), LibraryIdentity, PluginID, Digest, Purpose}`。
- `GrantAutoScoped` (`302-314`)：成功则 scope 非空时升级 SchemaVersion=2，去重追加。
- `HasValidAutoGrantScoped` (`320-340`)：要求 enabled + AllowAuto + ConfigStatus ∈ {"",not_applicable,ready}；生成当前 grant 精确匹配存在，或 legacy（无 scope 的）grant 匹配（仅对未配置 local parser 成立）。
- `RevokeAutoGrantsForPlugin` / `RevokeAutoGrantsForStaleDigest` (`342-348`)。
- `DirectoryIdentity` (`244-256`)：`EvalSymlinks`→Abs→Clean；identity：unix `unix:dev:ino`，windows `win:volHigh? VolumeSerialNumber:FileIndexHigh:FileIndexLow`（`dir_id_*.go`）。
- 安全细节：`BindPluginsStore` 检查 registry 不是非常规文件、store 是目录、marker 是常规文件且内容等于 canonical 路径，父目录 0700。

### 4.2.5 源文件 CAS 与私有副本（`cas.go`）
- `ArchiveSource(lib, srcPath)` (`13-15`) → `archiveSource(lib, src, expected="", ext=filepath.Ext(srcPath))`。
- `archiveSource` (`17-95`)：
  1. 读源→临时文件 `.archive-*`（在 `sources/sha256`）+ 同步 sha256；非 Windows 先 chmod 0444。
  2. 校验 expected 非空时相等，否则报 `private source SHA-256 mismatch`。
  3. 目标：`sources/sha256/<sum[:2]>/<sum><ext>`；MkdirAll；`os.Link(tmp, dst)` 发布不可变副本（不覆盖并发写）。
     - Link 成功：Windows 删 tmp、chmod dst 0444。
     - Link 失败且 IsExist：Windows 先删只读 tmp（避免 Remove 清除共享只读属性）；校验 dst 是常规文件且（非 Windows）perm==0444；重算 dst sha256 必须等于 sum（损坏报错）；Windows 补 chmod 0444。
  4. 返回 `(sum, dst, "b_"+sum[:12])`。
- `NewRevisionID(parserName)` (`97-99`)：`rev_<UnixNano>_<parserName>`。
- `PreparePrivateSource(srcPath, jobDir)` (`102-137`)：把源复制为 `jobDir/input<ext>`（O_EXCL、0600），边复制边算 sha；jobDir 为空则自建临时目录并在失败时清理；返回 `(sha, privatePath, "b_"+sha[:12])`。
- `PublishCAS(lib, privatePath, sha256Hex, ext)` (`140-149`)：校验 digest 长度 64 且 `filepath.Ext("input"+ext)==ext`（阻止扩展注入路径），再次走 `archiveSource` 校验内容一致后返回相对路径 `sources/sha256/<prefix>/<sum><ext>`（斜杠形式）。**用途**：外部解析器运行后可能篡改私有副本，发布前再次哈希比对原 sha。

### 4.2.6 桌面状态（`desktop_state.go`）
- `DesktopState` (`17-33`) 存 `~/.config/ardea/desktop.json`：最近库（最多 8）、阅读位置 map、UI 字体/排序/主题、更新源（`NormalizeUpdateSource` auto/cnb/github）、`AutoCheckUpdates *bool` 默认 true（`EffectiveAutoCheckUpdates`）。
- `SaveDesktopPrefs` (`112-136`)：读旧状态（忽略读错）→ update→写 `path+".tmp"` 0600→Rename；无锁、固定 tmp 名（并发可能冲突）。
- `ResolveDesktopLibrary(flagDir, defaultDevDir, statePath)` (`151-190`)：flagDir（不存在则 Init）→ last_library 有效→defaultDevDir→`~/Documents/Ardea Library`（不存在则 Init）；每次把选中库写回 desktop state。

### 4.2.7 文件锁（`lock.go` + 平台实现）
- `AcquireLock(ctx, root)`：锁文件 `<root>/.ardea.lock`，总超时 5s **分阶段**（进程内 gate 最多 5s，拿到后再给文件锁 5s）。
- `AcquireLockWait(ctx, root, timeout)`：同一 timeout 横跨两阶段；timeout<=0 由 ctx 控制。
- `AcquireLockPath(ctx, path)`：任意锁文件，`gateKey`/锁路径均为该文件绝对路径，默认 5s 分阶段。
- 实现 (`71-147`)：进程内 map `inProcGates[gateKey]` 容量 1 channel 做进程内互斥；`OpenFile(lockPath, O_CREATE|O_RDWR, 0600)` 不删除；轮询 `tryLockFile`（unix `flock(LOCK_EX|LOCK_NB)`；windows `LockFileEx(LOCKFILE_EXCLUSIVE_LOCK|FAIL_IMMEDIATELY)` 锁 1 字节）每 25ms；拿锁后 truncate+写 `pid=`；release 用 `sync.Once` 解锁并 Close、释放 gate。锁文件永不 unlink（避免 flock unlink 竞态，进程崩溃由 OS 自动释放）。
- 已知边界：不同 gate key（如 `AcquireLock(root)` 与 `AcquireLockPath(root/.ardea.lock)` 的 gateKey 分别是 root 与 lock 路径）进程内不互斥，但同一锁文件仍由 OS 文件锁串行化（进程内 flock 同一进程两次打开同一文件行为：Linux flock 按 open file description 互斥，可行但需注意；Windows LockFileEx 会阻塞同进程其他 handle）。

## 4.3 configimport（Magpie 配置导入，`internal/configimport/magpie.go`）
- 发现 `~/.config/magpie`（或指定 dir）：`DiscoverMagpie` (`49-72`)。
  - Gateway：读 `gateway.json` 的 `addr`/`version`，`readGatewayKey` (`117-139`) 依次取 `caller-keys.json` 首个非空 `secret`、否则 `settings.json.lanKey`；`probeModels(baseURL,key)` (`141-173`) GET `/v1/models` 2s 超时，非 2xx 不可用；`pickDefaultModels` (`247-271`) 优先含 deepseek+flash，fast 候选 flash/mini/haiku/fast，strong 候选 pro/sonnet/5.4/5.3/opus，兜底 models[0]/fast；无模型时默认 fast=`auto/deepseek-flash`、strong=`auto/deepseek-v4-pro`。Gateway BaseURL=`http://<addr>/v1`。
  - Providers：读 `providers.json` 的 providers，需 Chat 非空 + `extractProviderKey(Key || Keys 中首个非 off 项)` 非空；`Available=true`（不探测）。
  - `FindSource(id)` (`274-292`)：空 id 优先返回**可用的** gateway，否则回退 `s.Sources[0]`（**可能返回不可用的 gateway，即使后面有可用 provider**）；非空按 ID 忽略大小写。
- `ApplyMagpieSource(cfg, src, fastModel, strongModel)` (`295-316`)：provider 置 `openai-compatible`、BaseURL、APIKey（内存）、清空 `APIKeyEnv`；模型参数空时用 src 默认（strong 兜底 fast）。
- `SaveConfigAtomic(libRoot, cfg)` (`328-364`)：拆分 `cfg.LLM.APIKey`：`ardea.toml` 中清空（0644 原子写），非空写入 `.ardea.credentials.toml`（0600），为空则删凭据文件；凭据写失败尝试恢复旧 `ardea.toml`。
- `RedactKey` (`388-397`)：空→空，≤6→`***`，否则 `***`+末 4 位。
- 注意：magpie discovery 只读本地进程，不写配置；`probeModels` 不校验返回结构（解码失败仍 accepted=true）。

## 4.4 问题候选（详见 09-findings.md）
- F-WS-1 `SaveThread`/`SaveOutput` 无锁，读版本与写间存在竞态，可丢失更新。
- F-WS-2 `MigrateLegacyWorkspace` 跨 payload 的改名引用不级联（多来源不同内容且互引时引用悬空）。
- F-LIB-1 `Library.Reload` 无锁写字段，与 `GetTaxonomy/SetTaxonomy` 并发期存在数据竞争；其余配置字段无锁读取接口。
- F-LIB-2 `ApplyBookClassification` 对 Profile 未归一、无条件覆盖无法做部分更新。
- F-LIB-3 `SaveMachinePlugins`/`BindPluginsStore`/`createOnce` 依赖硬链接（os.Link）；不支持硬链接的文件系统（FAT32/exFAT/部分网络盘）首次写默认注册表或 binding marker 直接失败。
- F-LIB-4 `FindSource("")` 可能返回不可用的 gateway（见上）。
- F-LIB-5 `SaveDesktopPrefs` 固定 `.tmp` 名且无锁；并发保存可互相截断/Error。
- F-LIB-6 `ArchiveSource` 不校验扩展名（PublishCAS 有校验），ArchiveSource 从本地路径调用相对安全。
- F-LIB-7 插件注册表 validate 不校验 Extensions（可为空/任意字符串）与 TimeoutSec 负数（运行期负数回退默认 5 分钟，语义不清）。
