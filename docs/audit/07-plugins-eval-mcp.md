# 07 · 插件系统、评测与 MCP 服务

> 覆盖 `internal/plugins`（manifest.go 160、lease.go 153、lease_unix.go 25、lease_windows.go 65、lease_boot_darwin.go 8、lease_boot_other.go 20、acl_unix.go 38、acl_windows.go 115、archive.go 289、settings_schema.go 441、settings_store.go 477、manager.go 585）、`internal/eval`（eval.go 112、blind_eval.go 599）、`internal/mcp`（server.go 429）。
> 安全契约：插件凭据只存宿主私有目录（Unix 0600/Windows 用户私有 ACL），通过任务私有 `ARDEA_PLUGIN_SETTINGS_FILE` 注入；`ardea.toml`/`plugins.toml`/日志/HTTP 响应不得出现明文 secret。

## 7.1 插件清单与包校验（manifest.go / archive.go）

### 7.1.1 `PackageManifest`（plugin.toml）
- 字段：ManifestVersion(1|2)、ProtocolVersion(必须 1)、ID、Name、Version、Description、Author、Role(必须 "parser")、Extensions、Capabilities、Processing(local|local_service|remote_service，默认 local)、TimeoutSec(默认 1800，须 10..7200)、Settings、Targets(map["os-arch"]{Entry})。
- `DecodeManifest`：`io.LimitReader(r, maxManifestBytes+1)`，`maxManifestBytes=4<<20`；`toml.Decoder.DisallowUnknownFields()`；`validateID`（`library.ValidateParserID` + len≤64 + `validatePackagePath`）；Extensions 规范化小写加点、禁 `.`、`/\`、控制字符；`validateSettings`（见 7.3）；`checkSettingPresence` 用指针字段区分"缺省 vs 显式 false/空"：`readonly` 仅 url、`path_kind` 仅 path、option 的 `processing` 非空；`validatePackagePath` 同时防止 Windows 保留名（CON/PRN/AUX/NUL/CONIN$/CONOUT$/COM1-9/LPT1-9）、尾点/空格、`${`、`\ : < > " | ? *` 与控制字符。
- `MatchTarget(m, goos, goarch)`：必须存在 `goos-goarch` 目标，否则 `missing plugin target %q`。

### 7.1.2 包读取/复制（archive.go）
- 限制常量：`maxFiles=5000`、`maxFileBytes=512<<20`、`maxTotalBytes=2<<30`、`maxManifestBytes=4<<20`。
- `readPackage(ctx, pkgPath, staging)`：`filepath.Clean` 后 `os.Lstat`；三种来源：
  - 目录：`os.OpenRoot` + `WalkDir`，每个条目 `source.Lstat` 拒绝非常规/非目录（符号链接等），文件 `open` 回调二次 `os.Open` 并 `os.SameFile(info, actual)` 检测 TOCTOU（"source changed: %q"）；
  - `.zip`/`.ardea-plugin`：`zip.OpenReader`，目录条目必须 UncompressedSize64==0，文件条目 size≤maxFileBytes，验证 `f.Mode().Type()` 仅 ModeDir/0（拒绝符号链接等）；
  - 其他报 `expected a directory, .zip or .ardea-plugin`。
- `copyPackage(ctx, files, staging)`：按名称排序；`foldPath` 对 Unicode simple-fold 周期取最小 rune 做大小写折叠冲突检测（含非 ASCII 别名），同时登记隐式父目录，同折叠路径冲突 → `conflicting package path %q`；路径长度≤4096；`plugin.toml` 大小检查；累计大小检查；必须存在常规文件 `plugin.toml`（`missing plugin.toml`）。
- 写阶段：若 staging != "" 用 `os.OpenRoot(staging)`，所有目录 `MkdirAll`+`Chmod(0755)`；逐文件 `copyFile`：名字 + `\x00` + size + `\x00` 进 sha256 digest；`plugin.toml` 同时收集到 `manifest` buffer；`dst.OpenFile(name, O_WRONLY|O_CREATE|O_EXCL, 0644)` + `Chmod(0644)`；`io.Copy(io.MultiWriter(digest, file), io.LimitReader(packageReader{ctx,src}, item.size+1))`，校验 `n==item.size`（多 1 字节即 `content size mismatch`）；`packageReader` 每 Read 检查 ctx。
- 校验：`DecodeManifest(manifest)`；`MatchTarget`；确认 `target.Entry` 是已登记常规文件（非目录）→ `dst.Chmod(entry, 0755)`；`InstallPreview{Manifest, Entry, Digest:"sha256:%x", FileCount, TotalBytes, Existing, Conflict, Upgrade}`；返回 `ctx.Err()`。
- 候选问题：
  - F-PLG-A1：`Inspect`/`readPackage(staging="")` 仍完整复制所有文件进 sha256（受 2GB 上限），仅预览也读全部内容与校验，大插件包耗时/IO 高。
  - F-PLG-A2：`copyPackage` 在 staging=="" 时 `target.Entry` 仅校验 `dirs` 中存在且非目录（`dirs` 由文件/目录条目推导），但未验证 zip 声明 size 与实际不一致？——`copyFile` 总是执行（staging=="" 时 `dst=nil` 但仍旧 `io.Copy` 到 digest 并校验 n==size），实际一致。
  - F-PLG-A3：digest 包含 `plugin.toml` 内容与顺序无关的排序文件列表，但**不含目录条目**；空目录不影响 digest（合理）。`copyPackage` 将文件写入 staging 时用 `O_EXCL`，若 staging 预存在同名文件会失败（依赖 MkdirTemp 新目录）。

## 7.2 租约、运行记录与私有 ACL（lease*.go / acl*.go）

### 7.2.1 实例租约（lease.go）
- `AcquireSharedLease(ctx, storeDir, instance)` / `TryAcquireExclusiveLease(storeDir, instance)` → `acquireLease(..., exclusive)`：`validatePackagePath(instance)` 且不含 `/`；锁文件 `<store>/leases/<instance>.lock`（O_CREATE|O_RDWR, 0600）；release = `sync.OnceFunc(closing fd)`（不删除锁文件）；共享锁在 `ErrLeaseBusy` 时每 25ms 轮询直到 ctx 取消；独占锁非阻塞直接返回 busy；`ErrLeaseBusy = errors.New("plugin instance lease busy")`。
- `tryFileLease`：Unix `syscall.Flock(fd, LOCK_SH|LOCK_EX|LOCK_NB)`，EWOULDBLOCK/EAGAIN → ErrLeaseBusy；Windows `LockFileEx`（flags FAIL_IMMEDIATELY|EXCLUSIVE），lockViolation(33) → ErrLeaseBusy。
- `processGone(pid)`：Unix `syscall.Kill(pid, 0)` == ESRCH；Windows `os.FindProcess` errno 87（ERROR_INVALID_PARAMETER）。
- `bootID()`：darwin `sysctl kern.bootsessionuuid`；windows `NtQuerySystemInformation(SystemBootEnvironmentInformation=90)` 返回 boot GUID hex；linux `/proc/sys/kernel/random/boot_id`；其他平台 ""。
- `RunRecord{Instance, PluginID, PID, StartedAt, BootID, Pending}`；`writeRun(storeDir, instance, id)`：`runs/<instance>_<rand>.json`，临时文件写入、Sync、Close；**PID = 宿主自身 pid，Pending=true**（注释：启动前只知道宿主 PID，宿主退出不能证明子进程退出）。
- `checkRuns(storeDir, instance, id)`：扫描 `runs/*.json`（按 instance 前缀过滤）；非法记录（解析失败/字段缺失/PID 越界/size>64KB/非常规文件）一律视为"有活运行"返回 true；`rebooted = current!="" && r.BootID!="" && current != r.BootID`；`if !rebooted && (r.Pending || !processGone(r.PID)) { return true, nil }`；否则删除陈旧记录。
- 候选问题：
  - F-PLG-L1（高）：`writeRun` 永远 `Pending=true`，`checkRuns` 对 Pending 记录无条件判活（不看宿主 PID 是否已退出、也不看子进程）→ 任何一次异常退出（`ExecSession.Close` 未执行）留下的 run 记录会**永久阻塞 `Uninstall(purgeData)`/`detachData`/`CleanupTrash`**，直到重启（bootID 变化）才清理。且无法区分"宿主崩溃但子进程已亡"。
  - F-PLG-L2：`TryAcquireExclusiveLease` 使用 `context.Background()`，无法取消/超时（调用方均为即时非阻塞，可接受但 API 不一致）。
  - F-PLG-L3：`processGone` 在 Windows 用 FindProcess + Release，errno 87 判定不存在；若进程存在但无权限打开会被误判为仍存活（保守，安全方向）；Unix `kill(pid,0)` 对 EPERM 视为活着（保守，安全方向）。
  - F-PLG-L4：`checkRuns` 对任何非法记录返回 `true` → 一个损坏文件永久阻止卸载/GC（保守但无修复路径/告警）。

### 7.2.2 私有目录与 ACL（acl_unix.go / acl_windows.go）
- Unix `checkPrivate(path, dir, created)`：`Lstat`，要求 uid==geteuid、类型匹配（dir/regular）、文件 Nlink==1、权限位精确等于 0600（文件）或 0700（目录、nlink 不查）；`checkStoreRoot`：dir、uid 匹配、`Perm()&0022==0`（组/其他不可写；允许可读）。
- Windows `checkPrivate`：UTF16 路径；`GetFileAttributes` 拒绝 `FILE_ATTRIBUTE_REPARSE_POINT`（junction/符号链接）；类型匹配（dir/regular）；`processTokenOwners()` 取当前进程 TokenUser 与 TokenOwner（`GetTokenInformation(TokenOwner)` 原始缓冲转 `tokenOwnerInfo.Owner`）；若 `created` 则用 SDDL `D:P(A;OICI;FA;;;<userSID>)` 设置保护 DACL（`SetNamedSecurityInfo` DACL|PROTECTED_DACL）；`GetNamedSecurityInfo` 检查 owner 是用户或 ownerSID；DACL 必须恰好 1 个 ACE，`ACCESS_ALLOWED_ACE` 且 SID 等于用户 SID，否则 `unsafe plugin storage ACL` / `plugin storage ACL must be user-private`。`checkStoreRoot`：拒绝 reparse point、必须目录、owner 为用户。
- 候选问题：
  - F-PLG-L5：Unix `checkPrivate` 对目录不检查 Nlink（可以），但要求权限位**精确** 0600/0700：宿主若 umask 或外部 chmod 改动会直接失败拒绝运行，且创建阶段 `os.Mkdir(path,0700)` 受 umask 影响（Linux 默认 umask 022 不削 0700，但若 umask 077 仍 0700；若用户 umask 002 也 0700；精确 0700 一般满足；临时文件 `os.CreateTemp` 默认 0600）——低风险但需注意 Windows 上 `os.CreateTemp` 继承 DACL 由 created=true 路径重设。
  - F-PLG-L6：Windows `tokenOwnerInfo` 用 `unsafe.Pointer(&buf[0])` 从字节缓冲读取 SID 指针——`TOKEN_OWNER` 结构是 `{PSID Owner;}`，GetTokenInformation 填充的字节里该指针有效但指向的 SID 数据在**同一 buf 的什么位置**？Windows API 对 TokenOwner 返回的是 TOKEN_OWNER 结构，其 Owner 指针指向调用方缓冲内偏移？通常 GetTokenInformation(TokenOwner) 返回的指针指向 SID 已复制到缓冲尾部；Go 代码仅持有 buf 直到函数结束，返回的 ownerSID 指向 buf 底层数组（逃逸分析保证堆分配，仍有效）；但缓冲是本地 slice，返回后 GC 回收风险：ownerSID 为 `*windows.SID` 指向 buf，返回后 buf 不再被引用（ownerSID 持有该指针但 GC 看不到指针与底层数组的关系？`*windows.SID` 是类型化指针，指向 buf 内部元素，Go GC 会保活该数组）——低风险但脆弱。
  - F-PLG-L7：`checkPrivate` 的 `created` 参数在 Unix 未使用（仅 Windows 用），签名统一；`checkStoreRoot` Windows 不校验 DACL 仅 owner（store 根目录可能有其他用户可写 DACL 风险；子目录 `checkPrivate` 严格）。→ 记录中风险。
  - F-PLG-L8：`SecureJobDir(path)` 直接对已有任务目录调用 `checkPrivate(path, true, true)`：Unix 要求精确 0700 且 uid 匹配；Windows 会重置 DACL。

## 7.3 设置模式与求值（settings_schema.go）

- `SettingSpec`：Key/Type(string|url|select|bool|int|number|path|secret)/Label/Description/Placeholder/Group/Default/Required/Min/Max/Options/PathKind(file|dir)/Readonly/ShowWhen{Key,Values}。
- `validateSettings`：manifest_version 1 不允许 Settings；≤64 个设置；key `^[a-z][a-z0-9_]{0,63}$` 且唯一；`SettingSpec.validate`：
  - 文本长度上限 Label≤120 runes、Description≤4096、Group≤512、Placeholder≤1024；
  - secret 禁止 Default；path 必须 PathKind∈{file,dir}；Readonly 仅 url 且必须有非空 Default；Min/Max 仅数值类型且有限（int 须整且 |n|≤9007199254740991）；Options 仅 select 且 1..64、值非空唯一≤512、Label≤120；每个 option 的 Processing 要么全空要么全填 local|local_service|remote_service；ShowWhen 必须引用**前面已声明**的 select/bool，Values 非空≤64 且均为父选项合法值；Default 必须通过 `checked(default,"local",false)`。
  - **processing selector**：若某 select 的选项带 Processing 非空，则必须恰好一个、无 ShowWhen、Required 且 Default 非空；否则 `expected a single unconditional required processing selector with default`。
- `NormalizeSettingURL(raw, effectiveProcessing)`：
  - 拒绝空、`? # \`、控制字符、空格；`url.Parse` 要求无 Userinfo、Hostname 非空、Host 不以 `:` 结尾、scheme http/https；
  - host 小写；`netip.ParseAddr` 判断 IP；拒绝含 `%`（zone）或非法方括号/冒号；`loopback = host=="localhost"（去尾点）|| ip.IsLoopback()`；
  - `local_service` 仅允许 localhost/127.0.0.1/::1；`remote_service` 禁止 loopback 且非 HTTPS；`local` 不限制；
  - 规范化：IPv6 加 `[]`；去掉默认端口（https:443 / http:80）；其他端口 `net.JoinHostPort` 规范化；保留原 raw 中 authority 之后路径的转义大小写（用 `strings.Cut(raw, "://")` 取 authority 后截取 `path`）。
- `SettingSpec.checked(v, processing, runtime)`：bool 类型断言；number/int 接受 int/int64/float64/json.Number，范围检查，int 返回 int64；字符串类型（string/url/select/path/secret）要求 string、len≤16384、utf8 合法；select 必须命中 option；url 经 NormalizeSettingURL；path 拒绝空/NUL、runtime 时 `os.Stat` 校验存在及类型（file/dir）；secret 同 string 规则。
- `EvaluateSettings(m, values, secrets, pluginDigest)`：
  - 从 values/default 中找 selector（首个 Options[0].Processing 非空的 select）确定 `EffectiveProcessing`（非法值忽略并回退 m.Processing）；
  - unknowns：values 中未知 key 或 secret 类型 → `invalid(k,"unexpected value")`；secrets 中非 secret 规格 → `invalid(k,"unexpected credential")`；
  - 遍历 Settings：ShowWhen 基于 `e.Values[c.Key]`（仅当父项已 visible 且已求值）+`slices.Contains(c.Values, fmt.Sprint(parent))`，不满足则跳过（visible 不置位）；visible 后 secret 跳过值求值；非 secret 取 values 或 Default（Readonly 且值!=default → invalid）；空/缺 + Required → `missing(k)`（ConfigStatus 由 ready→incomplete，若已是 invalid 保持 invalid）；`checked` 失败 → invalid；url 收集进 `ActiveEndpoints`；
  - `remote_service` 且无 ActiveEndpoints → `missing("url")`；
  - `ConfigTrustDigest = settingsDigest({version:1, effective_processing, processing_selector_key, processing_selector_value, active_endpoints})`；
  - `CredentialScopeDigest = settingsDigest({plugin_id, plugin_digest: pluginDigest, effective_processing, active_endpoints})`；
  - 无 Settings：manifest v1 时 ConfigTrustDigest=""（兼容旧 digest-less grant），v2 保留；ready→`not_applicable`；
  - secrets：对每个 secret 规格：查找 record，若存在且（value=="" 或 ArtifactDigest!=pluginDigest 或 CredentialScopeDigest!=e.CredentialScopeDigest）→ `Detached[key]=true`；不可见跳过；缺失/空/detached 且 Required → missing；否则 `checked` 校验；runtime map 加入 **明文** secret 值；`SecretValues` 收集（供 redaction/注入）；`RuntimeSettingsJSON = {version:1, values: runtime}`（含明文 secret，序列化失败忽略）。
- 候选问题：
  - F-PLG-S1：`EvaluateSettings` 将明文 secret 写入 `RuntimeSettingsJSON`（设计上经 0600 临时文件注入插件），但该字段 `json:"-"` 不进视图；调用方必须保证临时文件不被日志/错误输出；当前 `SecretValues` 同时被用于 redaction，风险面集中在 manager/service 注入路径（见 08/10）。
  - F-PLG-S2：ShowWhen 只判断 `e.Values`（已求值可见值），父项若是 url/path 等其他类型不会被 `s.Visible` 置位前求值，链式依赖顺序要求声明顺序；未显式禁止 `ShowWhen` 引用后面的 key（validate 只查 `seen`，即必须先前声明，OK）。
  - F-PLG-S3：`selector` select 的 Default 合法性在 validateSettings 中只按 `checked(default,"local",false)` 校验——若 default 选项的 Processing 是 remote_service 且 URL 默认是 loopback http，`checked(...,"local")` 会放行（以 local 模式校验），运行时 EvaluateSettings 会按 remote_service 再校验并 invalid；仅报错时机晚，可接受。
  - F-PLG-S4：`NormalizeSettingURL` 对 `local_service` 不允许 `localhost.` 尾点？代码 `loopback := strings.TrimSuffix(host,".")=="localhost"`，但 local_service 分支判断 `host != "localhost"`（未去尾点）→ `localhost.` 被判非 loopback 而拒绝（小不一致）。`remote_service` 的 loopback 判定对 `localhost.` 为 true 会禁止 loopback http（正确方向）。
  - F-PLG-S5：`EvaluateSettings` 的 unknown-secret 检查 `specs[k].Type != "secret"` 当 key 不存在时 spec 零值 Type=""→invalid("unexpected credential")（正确）。
  - F-PLG-S6：`settingsDigest` 用 `json.Marshal` map（Go 保证 key 排序）稳定；字段顺序不影响。

## 7.4 设置持久化与安装管理（settings_store.go / manager.go）

### 7.4.1 设置存储（settings_store.go）
- `Manager{ConfigPath, StoreDir, LockPath}`（`NewDefaultManager` 取 `library.DefaultPluginsConfigPath/DefaultPluginsStoreDir(absolute)/DefaultPluginsLockPath`）。
- `privateDir(kind, id, create)`：validateID → `checkStoreRoot(StoreDir)` → 逐级 `<store>/<kind>/<id>` 创建 0700（`os.Mkdir` 0700，已存在则 created=false）并 `checkPrivate(dir,true,created)`。Unix 非 created 的已有目录要求精确 0700。
- 版本化存储：`<store>/config/<id>/<rev>.json`（非 secret values）、`<store>/secrets/<id>/<rev>.json`（`map[string]SecretRecord`）；`readRevision` 要求文件 0600 且非链接；`writeRevision` 临时 `.rev-*`→checkPrivate(created)→写→Sync→Close→目标若非存在须通过 checkPrivate（存在则须 0600 regular nlink=1）→Rename（无 fsync 目录）。
- `readState(id, e)`：非 managed → 合成 `PackageManifest{ID, Processing, ManifestVersion:1}`；managed → `installedManifest(id,e)`；若 `e.ConfigRev>0` 读 config/secrets 两个 revision，任一失败/为 null → `invalid plugin settings`；若 values 中出现 secret key → `invalid plugin settings`。
- `GetSettingsView(ctx,id)`：锁 `LockPath` → `LoadMachinePlugins` → 必须已注册 → `readState`（失败时返回 `ConfigStatus:"invalid"`、`Errors{"":"invalid plugin configuration"}` 的视图且 **err=nil**）→ `EvaluateSettings` → `ev.ConfigTrustDigest != e.ConfigTrustDigest` 时 `invalid("","configuration does not match registry")` → `view()` 附 `Digest: library.EffectiveDigest(e)`、`ConfigRev`、`Settings`、`SecretStatus`（"unset"/"set"/"detached"，detached 判定同 EvaluateSettings），并清空 `RuntimeSettingsJSON`/`SecretValues`/`Registry`。
- `settingsState.update(in, digest)`：
  - UnsetKeys 必须存在（否则 unknown setting），删除 values 与 secrets；
  - Values 中未知 key、secret 类型、Readonly → 拒绝（`setting %q is not writable as a value`）；
  - 先 EvaluateSettings；对 **所有 Detached** 的 secret：把存储记录的 `Value=""` 写回（注释：作用域改变后不得在以后切回原端点时复活旧凭据）；随后处理新 `in.Secrets`：`specs[key].checked(val, ev.EffectiveProcessing, true)` 必须通过且 Type=="secret"、val 非空、`ev.Visible[key]` 为真，否则 `invalid or inactive secret setting %q`；写入 `SecretRecord{Value, ArtifactDigest: digest, CredentialScopeDigest: ev.CredentialScopeDigest}`；返回重新 Evaluate。
- `persist(s, e, ev)`：`e.ConfigRev++`；`applyEvaluation`；先 `writeRevision(config)` 再 `writeRevision(secrets)`，secrets 失败时回滚删除刚写的 config revision；`removeRevision(kind,id,rev)` 删除文件。
- `SaveSettings(ctx, id, in)`：锁 → `BindPluginsStore` → LoadMachinePlugins → 必须 managed → `e.ConfigRev != in.ExpectedConfigRev` 报 `plugin config revision conflict` → readState → 无 Settings 报 `parser has no settings` → `update(in, e.Digest)` → 若 `e.ConfigTrustDigest != ev.ConfigTrustDigest || ev.ConfigStatus != "ready"` 则 `RevokeAutoGrantsForPlugin(&cfg, id)` → `persist` → cfg.SchemaVersion=2 → `SaveMachinePlugins`（失败时回滚删除本次两个 revision）→ `retire(id, in.ExpectedConfigRev, release)`。
- `retire(id, rev, release)`：在持锁状态把旧 rev 的 secrets/config 文件 `os.Rename` 为 `.retired-<rand>`，收集错误，**调用 release() 释放锁**，再删除改名后的文件。
  - F-PLG-M1（已复核排除）：`SaveSettings` 顶部 `defer release()` 且 `return v, m.retire(..., release)` 中 `retire` 再次调用 `release()`，但 `AcquireLockPath` 返回的 release 用 `sync.Once` 包装（library/lock.go:133-140），二次调用为空操作 → **非缺陷**锁**。若 `library.AcquireLockPath` 返回的 release 非幂等（如 close(channel) 或 `flock` 解锁后再关 fd），会 panic 或重复解锁；需核对 `internal/library/lock.go` 实现（acquireLockWait 的 release 是 `sync.Once`? 见 04 文档/源码）。
- `clearSettings(id, purge)`：始终 `os.RemoveAll(secrets/<id>)`；purge 时再删 config/<id>。
- `RegisterManualPlugin` / `RemovePlugin` → `changeRegistration`：校验 ID、锁、BindPluginsStore、Load；删除或写入 entry；若移除/旧 managed/EffectiveDigest 变化 → 撤销 auto grants；Save；若旧 managed 或移除则 `clearSettings(id, true)`。
- `commitInstall(cfg, p, e, foreign)`：`old=cfg.Parsers[p.ID]`（foreign 时清零）；`same = old.Source=="managed" && old.Digest==e.Digest`；`s` 初始空 settings；若旧 managed 且 ConfigRev>0：`readState(p.ID, old)` → `e.ConfigRev=old.ConfigRev`；same 则沿用 prev 全量状态；否则按 key 迁移**同类型**项：secret 只保留 `Value=""` 的 detached 记录（注释：绝不把明文转移到另一产物），非只读 value 迁移；`EvaluateSettings` → `applyEvaluation(&e, ...)`；`if !same || old.ConfigTrustDigest != e.ConfigTrustDigest || ev.ConfigStatus invalid/incomplete` → 撤销 auto grants；`migrated = !same && old.ConfigRev>0 && len(p.Settings)>0`，migrated 时 `persist`；否则 `!same` 时 `e.ConfigRev=0`；`cfg.SchemaVersion=2; cfg.Parsers[p.ID]=e; SaveMachinePlugins`（migrated 失败回滚删除新 revisions）。
- `installedManifest(id, e)`：`<store>/installs/<e.Instance>/plugin.toml`；Lstat 检查 `StoreDir`、`installs`、`<instance>` 为目录（**未检查 reparse point**，F-PLG-M2 低）；plugin.toml 必须 regular；`DecodeManifest` 且 `p.ID==id`；`MatchTarget` 且 `target.Entry == e.Entry`。

### 7.4.2 安装/卸载/执行（manager.go）
- `Install(ctx, pkgPath, opts)`：ctx 检查 → `BindPluginsStore` → 确保 `staging/installs/leases/runs/trash/data` 目录存在且 Lstat 为普通目录（否则 `unsafe store directory %s`）→ `MkdirTemp(staging,"pkg-")`（defer RemoveAll）→ `readPackage(ctx,pkgPath,stage)` → ExpectedID/ExpectedDigest 校验（`package content changed since preview (digest mismatch)`）→ `stage` Chmod 0755 → 随机 UUIDv4 `Instance="inst_%x"`（`rand.Read` 错误忽略，F-PLG-M3）→ `publish` → `CleanupTrash`（错误忽略）→ 返回结果。
- `publish(ctx, stage, r, opts)`：锁（defer release）→ Load cfg → `r.compare(cfg)` 重新计算 Conflict/Upgrade → 冲突且 !AllowReplace 报 `parser %q already registered, use --replace` → 构造 managed `MachineParserEntry{Source:"managed", Name, Description, Version, Processing, Instance, Digest, Entry, Enabled:&true, Extensions, Capabilities, TimeoutSec}`；若旧 managed 继承 `IsEnabled()` 与 `AllowAuto` → ctx 检查 → `os.Rename(stage, installs/<Instance>)` → `foreign` 判定（旧非 managed；若是 Upgrade 则额外读取旧 installedManifest，作者不同也视为 foreign；读失败删除 dst 返回）→ foreign 时 `detachData(id)`（有活运行则 `parser %q still running`；把 `data/<id>` 改名为 `.detached-<id>-<rand>`，失败路径 rename 回来），`e.AllowAuto=false`；`prepareData(r)`：
  - `data/<id>/.origin.json` 必须存在且为 regular ≤1MB，内容必须等于 `origin{id=r.Manifest.ID, author=r.Manifest.Author, digest}`，其中期望 digest 对 managed 升级取 `r.Existing.Digest`；不符 `data origin mismatch for %s`、缺失 `unknown data origin for %s`；不存在则创建 `data/<id>` 0700 并写 marker；已同 origin 直接无操作；返回 rollback（删除新建目录或恢复旧 marker）；
  - `commitInstall` 失败时 rollback+restore+RemoveAll(dst)；
  - 成功后：foreign 或（upgrade 且无 settings）→ `clearSettings(id, true)`；upgrade 有 settings → `retire(id, r.Existing.ConfigRev, release)`（同样会提前 release 且 defer release → 与 F-PLG-M1 同）；初次安装直接返回。
- `Uninstall(ctx, id, purgeData)`：validateID → 锁 → Load cfg → 非 managed 报 `parser %q is not managed` → purgeData 时：Lstat data 目录并 `os.OpenRoot(data)`，`hasLivePluginRuns` 有活运行报 `parser %q still running` → BindPluginsStore → delete 并撤销 grants → `SaveMachinePlugins` → `clearSettings(id, purgeData)`（失败：`uninstalled but failed to clear settings: %w`）→ purgeData 时在锁内 `data.Rename(id, ".purge-"+rand)`（不存在忽略），释放锁后 `data.RemoveAll`（失败：`uninstalled %s but failed to purge its data: %w`）→ CleanupTrash（忽略错误）。
- `BeginExecution(ctx, id, authorize ...func(entry, *EvaluatedSettings) error)`：锁 → Load cfg → 必须已注册且 enabled → `BindPluginsStore` → `readState`（错误：`parser %q configuration invalid`）→ EvaluateSettings → status incomplete/invalid 拒绝（`configuration %s`）→ entry 自身 ConfigStatus invalid 或 `ConfigTrustDigest != ev.ConfigTrustDigest` → `configuration invalid or changed` → `EffectiveProcessing`/`ActiveEndpoints` 与 entry 不一致 → `endpoint or processing metadata changed` → `len(authorize)>1` 或（manifest_version==2 必须提供非 nil authorize）→ `requires execution authorization`；调用 `authorize[0](e, ev)`（ev.Registry=&cfg，授权回调可校验 grants）；构造 `ExecSession{Command:e.Command, DataDir:<store>/data/<id>, Instance, RuntimeSettingsJSON: ev.RuntimeSettingsJSON, SecretValues: ev.SecretValues, HasSecrets, ConfigRev, ConfigTrustDigest}`；非 managed（manual）直接返回（close 空操作）；managed：validatePackagePath(e.Entry)、`AcquireSharedLease(ctx, absStore, e.Instance)`、Lstat entry 必须 regular（否则 `missing or invalid parser entry %s`）、`writeRun(store, instance, id)`（Pending run），session.Command=cmd，`session.close = sync.OnceValue(关闭 run 文件 + 释放租约)`。
- `CleanupTrash(ctx)`：`detach(ctx)` 持锁收集待删名单：要求 ConfigPath 存在且 size>0（`empty plugin registry` 保护），Load 后二次 Stat 同一 inode 且 size 未变（`plugin registry changed during GC`）；active = managed 实例小写；扫描 trash/installs：跳过非目录/active/非法名；`TryAcquireExclusiveLease`（busy 跳过）；`hasLiveRuns`；installs 且无 live → 在锁内 Rename 到 trash（Windows busy 时跳过）；无 live 则加入 pending；释放锁后对每个 pending `RemoveAll(trash/<name>)` + 删除 `leases/<name>.lock`（Windows busy 错误容忍）。
- 候选问题：
  - F-PLG-M1（已复核排除，同上）：双重 `release()` 由 `sync.Once` 兜底。
  - F-PLG-M2：`installedManifest` 只 Lstat 目录存在未拒 reparse point/junction（Windows 下 store 内目录被替换可重定向读取 plugin.toml）；`StoreDir` 由 `checkStoreRoot` 在 privateDir 校验但 `installedManifest` 未调用 `checkPrivate`。
  - F-PLG-M3：`rand.Read(uuid[:])` 忽略错误；若失败 Instance 固定为 `inst_0000000000000000...` 导致路径冲突及可预测性（极低概率但应处理）。
  - F-PLG-M4：`Install` 先写 staging 并复制完整包，再锁 `publish`：并发安装同一 ID 时后到者在冲突检查处失败并 defer 清理 stage（正确）；但 `prepareData`/`commitInstall` 在拿到锁后基于 `r.Existing`（锁外 compare 的旧值）重新 compare 更新，OK；`publish` 中 `r.Existing` 来自锁内重新 compare（覆盖），消息参数不变。
  - F-PLG-M5：`publish` 中 `os.Rename(stage, dst)` 在 Windows 若 dst 已存在会失败（Instance 随机 UUID，冲突概率极低）；若 rename 成功但后续错误路径仅 `os.RemoveAll(dst)`，没有恢复旧 cfg 的必要（cfg 尚未保存）。
  - F-PLG-M6：`Uninstall` 的 `clearSettings(id, purgeData)` 失败时返回错误但 registry 已删除、数据可能残留；purgeData 的 `data.RemoveAll` 在锁释放后执行，若期间同 ID 重新安装创建新的 `data/<id>`（旧数据已 rename 为 `.purge-*`，不冲突）；OK。
  - F-PLG-M7：`BeginExecution` 授权回调仅在 license/grant 检查通过时放行，MCP/service 调用必须传入；`manifest_version==2` 且无 authorize 一律拒绝（安全）；但 `authorize` 返回后到 session 使用之间 cfg 可能被卸载（租约只防删实例，不防配置变更；卸载时清除 settings 但 cmd 路径仍存在直到 GC 因 shared lease 无法独占获取 → 受租约保护，OK）。
  - F-PLG-M8：`CleanupTrash` 删除 `leases/<name>.lock` 时实例可能刚被重新注册同名（Instance 随机 UUID，不会同名）；trash 条目若 `RemoveAll` 失败仅 Windows busy 容忍，其他错误返回。
  - F-PLG-M9：`GetSettingsView` 对 readState 错误不返回 err（设计），但 `SaveSettings` 对同样错误直接返回 err → API 行为不一致（调用方 View 可能显示 invalid 而非错误）。
  - F-PLG-M10：`detach` 的 `active` 只按 `e.Source=="managed"` 收集 Instance；manual 条目没有 Instance，不影响 GC。

## 7.5 评测（internal/eval）

### 7.5.1 检索/回填基准（eval.go）
- `retrieve(ctx, s, expand, fused, c, lexicalBook)`：构造 `storage.SearchQuery{Query, Expand, Limit, MaxPerBook:1, RRFK:60}`；fused 时 Limit=20，断言每个 book 只出现一次（`book cap exceeded for %s`）、前两名分数 ≥ `1.0/61` 与 `0.45/61`（权重 RRF 1.0/0.45）、rank1 必须来自 lexicalBook 且 Source=="lexical"，rank2 Source=="lexical_expanded"；非 fused 时 expand 期望 source "lexical_expanded" 否则 "lexical"；校验 BookTitle 与 Section title 匹配（`want %s/%s, got %v`）。
- `exactQuote(ctx, s, id, bookID, title, want)`：验证 `{{quote}}` + 伪造脚注定义输入经 `anchor.BackfillMarkdown` 输出为 `“quote”[^id]\n\n[^id]: 《title》(page): "quote"\n` 且 ids==[id]；**重点**：backfill 必须覆盖已存在的伪造 `[^id]: altered` 定义（安全：防止保留伪造定义）。

### 7.5.2 盲测配对准入（blind_eval.go）
- 常量 `ExpectedBlindSuiteSize=60`、`bootstrapSeed=20261118`、`bootstrapResamples=2000`（确定性）。
- `ClassifyFirstFailure(l0,l1,l2,l3)` → L0_parse_attribution / L1_candidate_pool / L2_visible_context / L3_final_grounding / none（按最早失败层）。
- `SevereDefect{CitationError, OutOfScope, AttributionInversion}`（`Any()`）。
- `BlindEvalCase{CaseID, Question, GroupID, WorkID, TargetGroup, Domain, StoryWorld, StoryTime, PairKind}`；`BlindEvalArmOutput`（无 arm 身份字段，盲评用；含 Passed/Answer/CitedBlockIDs/FirstFailureLayer/SevereDefects/DomainScore/StoryWorldScore/StoryTimeScore/Incomplete/Reason）；`PairedEvalResult{CaseID, GroupID, WorkID, TargetGroup, Baseline, Candidate}`。
- `BuildPairedCaseGroups`：按 GroupID（空则 `"case:"+CaseID`）保留首见顺序聚合；`ValidatePairedCaseGroups`：CaseID 非空唯一；同 group 必须同 WorkID/TargetGroup/PairKind，否则报 `group %q mixes ...`。
- `EvaluatePairedAdmission(results, targetGroup, candidateThresholdPP, minClusterCount)`：
  - 对所有 paired case（不限 target group）扫描 severe defect：仅当 candidate 出现且 baseline 没有 → `Vetoed=true`、计数、`VetoReasons "caseID: new citation_error"` 等；
  - 任一 arm Incomplete → `Incomplete=true`、`IncompleteReasons "caseID: reason"`（默认 "incomplete case"）；
  - 仅 `TargetGroup==targetGroup` 计入 `TotalPairedInTargetGroup`（**含 incomplete**）；incomplete case 在胜/负/平与 cluster 统计中被 continue 跳过；
  - Wins/Losses/Rescued/Regressed（base !pass && cand pass → rescued/win；反向 → regressed/loss；否则 tie）；`NetChangePP=(rescued-regressed)/TotalPairedInTargetGroup*100`（分母含 incomplete）；
  - cluster 按 `WorkID`（空则 `"case:"+r.CaseID`）聚合 `net`/`n`；`workIDClusterCIImpl` 对 cluster 有放回重采样 2000 次，按 `totalNet/totalN*100` 取 2.5%/97.5% 分位线性插值；
  - `InsufficientClusters = ClusterCount < minClusterCount`；`InsufficientEvidence = TotalPaired==0 || InsufficientClusters`；`MeetsCandidateThreshold = TotalPaired>0 && NetChangePP>=threshold`；`Approved = !Vetoed && !Incomplete && !InsufficientEvidence && MeetsCandidateThreshold && ClusterLowerBound>0`；`ApprovedForDefault=Approved`。
- `RandomizeBlindOrder`/`UnshuffleBlindOrder`：xorshift64（seed 0 替换为常量）+ Fisher-Yates 记录 ops，反序恢复；不修改输入。
- `ValidateWorkIDHoldoutIsolation`/`ValidateCasesHoldoutIsolation`：dev 与 holdout 的 work_id 不得交集，否则 `holdout isolation violated: work_id(s) leak across dev and holdout: ...`。
- 预算辅助：`ReserveSharedBudget`（StrictPricing 用 `EstimateCostStrict`，未知价 MarkIncomplete("unknown model pricing: "+model) 返回 ErrUnknownModelPricing；`RecordEstimated` 后 `Reserve`，失败 MarkIncomplete("budget exceeded")）、`SettleSharedBudget`（RecordReservation 失败 MarkIncomplete("budget exceeded")）、`ReleaseSharedBudget`、`RecordSharedOverhead`（失败加 `"<phase>: budget exceeded"`）、`CheckBudgetReady`（incomplete 报 `eval budget incomplete: %s`）、`PairedSuiteBudgetSummary`（Breakdown）。
- 候选问题：
  - F-EVAL-1：cluster 键在 `r.WorkID` 空时用 `"case:"+r.CaseID`，但 `r.CaseID` 可能为空而 `r.Candidate.CaseID` 有值 → 所有此类案例聚成同一 cluster `"case:"`，CI 失真；应复用上方 caseID 回退（`if caseID=="" { caseID=r.Candidate.CaseID }`）。
  - F-EVAL-2：`NetChangePP` 分母 `TotalPairedInTargetGroup` 包含 incomplete 案例，而分子不含（incomplete 跳过）→ incomplete 存在时 NetChangePP 偏低（虽被 Approved 的 !Incomplete 阻断，但报告数值误导）。
  - F-EVAL-3：`EvaluatePairedAdmission` 未校验 `BlindEvalArmOutput.CaseID` 与 `PairedEvalResult.CaseID` 一致性/重复案例，重复 CaseID 会重复计入。
  - F-EVAL-4：`ReserveSharedBudget` 在 `Reserve` 失败时已 `RecordEstimated(est)`（估算计入报告），OK；`SettleSharedBudget` 传 `actualUSD` 若为 0 不释放？RecordReservation 会删除预留并累加 0，OK。`ReleaseSharedBudget` 未标记 incomplete，正确。
  - F-EVAL-5：xorshift 非密码学但用于可复现盲序，非安全用途。
  - F-EVAL-6：bootstrap CI 按 cluster 重采样时 `totalN` 可能为 0（所有抽中的 cluster n 都 >0 不会，OK）；若 `NetChangePP` 分母与 cluster 内 n 总和不一致（因 incomplete 不计入 cluster.n 但计入 TotalPaired）→ CI 与点估计口径不一致（关联 F-EVAL-2）。

## 7.6 MCP 服务（internal/mcp/server.go）

- 无状态、基于 stdio 的换行 JSON-RPC 2.0 服务；`Server{svc *service.Service}`；`engine()` 每次从 svc 字段构造 `pipeline.NewEngine(v.Lib, v.Meta, v.Lexical, v.Provider, v.Budget)`。**只读优先**声明但 `query_library` 支持 `save/slug` 写 Wiki。
- 工具（5 个，`tools` 静态定义）：`search_library`（query 必填，expand/explain/limit=10/tags_all/tags_any/exclude_tags/profiles → `svc.Search(SearchQuery{Query, Expand, Explain, Limit, Scope})`，无 BookIDs）；`get_knowledge_map`（depth 默认 2，范围 1..3，`trimMap` 裁剪 Subtopics/Concepts/Edges）；`read_wiki_page`（slug → `pipeline.ReadWikiPage`，返回 slug/rel_path/frontmatter/body/anchor_ids/wiki_links）；`read_anchor_window`（ref 必填，window 缺省 -1 → `svc.Read`）；`query_library`（question 必填，save/slug/scope → `engine().Query(QueryOptions{Question, Scope, Save: a.Save||slug!="", SaveSlug: slug})`）。
- 传输：`Serve` 用 `bufio.Scanner` 最大 4MB 行、`json.Encoder`；空行跳过；每请求 `handle`：
  - JSON 解析失败 → `-32700 parse error`（ID null）；
  - `notification = len(ID)==0 || ID=="null"`；通知也执行 dispatch 但不返回响应；
  - 缺 method：通知返回 nil；否则 `-32600 invalid request`；
  - `dispatch`：`initialize` 返回 protocolVersion "2024-11-05"、capabilities.tools、serverInfo{ardea,1.0.0}；`notifications/initialized`/`ping` → `{}`；`tools/list` → tools；`tools/call` 解析 name/arguments（缺失/name 空 → `-32602 invalid params`）→ `callTool` 返回 `{content:[{type:text,text}], isError}`；未知 method → `-32601 method not found`。
  - `decodeArgs`：raw 空/null → `{}`；`DisallowUnknownFields`；`stringList` 自定义 Unmarshal 支持单字符串或数组（空/null → nil）。
  - `jsonText`：marshal 失败返回 `(err.Error(), true)`。
- 候选问题：
  - F-MCP-1（中）：`query_library` 的 `save=true`/`slug` 可直接写 Wiki 页（`engine().Query` Save 路径），MCP 服务未要求任何确认/授权，也未受只读开关限制；任何能连 stdio 的客户端可修改书库页面。
  - F-MCP-2（低）：`search_library` 只支持 tags/profiles 过滤，不支持 `book_ids`；工具描述未提示；与 CLI/HTTP SearchQuery 能力不一致。
  - F-MCP-3（低）：工具返回结果无大小上限（read_wiki_page/read_anchor_window/query_library 可能返回超大 JSON，单行响应无分片/截断）；Scanner 请求行上限 4MB，客户端超大参数会直接断开。
  - F-MCP-4（低）：无审计日志/耗时记录；`query_library` 消耗 LLM token 但 MCP 层无预算前置检查（走 service/pipeline budget）。
  - F-MCP-5（低）：`initialize` 忽略客户端请求的 protocolVersion 与 capabilities；tools 列表无 `outputSchema`；`tools/list` 结果未经 `ToolsListJSON`（后者是导出辅助）——`dispatch` 返回 `tools` 原始 slice 结构 `{"tools":[...]}` 与 JSON schema 结构略有差异（toolDef 字段名驼峰 `inputSchema` 已带 tag，OK）。
  - F-MCP-6（观察）：`handle` 对通知也执行可能昂贵的工具调用（JSON-RPC 规范允许但常见实现会忽略通知的 tools/call）；`ping` 等通知执行无副作用。

## 7.7 候选问题汇总（07）

| ID | 位置 | 严重度 | 摘要 |
| --- | --- | --- | --- |
| F-PLG-A1 | plugins/archive.go:readPackage | 低 | Inspect 也完整副本进 digest，大包 IO 高 |
| F-PLG-L1 | plugins/lease.go:writeRun/checkRuns | 高 | Pending run 记录永不转非 pending，异常退出后永久阻塞卸载/GC（直到重启） |
| F-PLG-L2 | plugins/lease.go:TryAcquireExclusiveLease | 低 | 使用 context.Background，不可取消 |
| F-PLG-L4 | plugins/lease.go:checkRuns | 低 | 损坏 run 记录永久阻止卸载且无告警/修复 |
| F-PLG-L5 | plugins/acl_unix.go:checkPrivate | 低 | 权限位精确匹配 0600/0700，外部 chmod 即拒绝运行 |
| F-PLG-L6 | plugins/acl_windows.go:tokenOwnerInfo | 低 | ownerSID 指针指向临时缓冲，依赖逃逸分析保活（脆弱） |
| F-PLG-L7 | plugins/acl_windows.go:checkStoreRoot | 中 | store 根仅校验 owner，不校验 DACL 是否其他用户可写 |
| F-PLG-S1 | plugins/settings_schema.go:EvaluateSettings | 中 | 明文 secret 进入 RuntimeSettingsJSON/SecretValues，注入路径需防泄漏 |
| F-PLG-S4 | plugins/settings_schema.go:NormalizeSettingURL | 低 | local_service 分支未去尾点，"localhost." 被拒 |
| F-PLG-M1 | plugins/settings_store.go:SaveSettings+retire | 排除 | defer release() 与 retire 内 release() 双重释放；已核实 `acquireLockPath` 的 release 为 `sync.Once` 幂等，无缺陷（原判 panic/重复解锁） |
| F-PLG-M2 | plugins/settings_store.go:installedManifest | 低 | 仅 Lstat 目录，未拒 junction/重定向 |
| F-PLG-M3 | plugins/manager.go:Install | 低 | rand.Read 错误忽略，失败时 Instance 固定可预测 |
| F-PLG-M9 | plugins/settings_store.go:GetSettingsView | 低 | readState 错误被吞为 invalid 视图（err=nil），与 SaveSettings 行为不一致 |
| F-EVAL-1 | eval/blind_eval.go:EvaluatePairedAdmission | 中 | r.CaseID 空时 cluster 键退化为 "case:"，空 CaseID 案例聚为同一 cluster |
| F-EVAL-2 | eval/blind_eval.go:EvaluatePairedAdmission | 中 | NetChangePP 分母含 incomplete 案例而分子不含，报告数值偏低 |
| F-EVAL-3 | eval/blind_eval.go:EvaluatePairedAdmission | 低 | 不校验 CaseID 一致性/重复，重复案例被重复统计 |
| F-EVAL-6 | eval/blind_eval.go | 低 | bootstrap CI 口径（cluster.n 不含 incomplete）与点估计分母不一致 |
| F-MCP-1 | mcp/server.go:query_library | 中 | MCP 可无确认写 Wiki 页（save/slug），无授权/只读限制 |
| F-MCP-2 | mcp/server.go:search_library | 低 | 不支持 book_ids 过滤，能力与 CLI 不一致 |
| F-MCP-3 | mcp/server.go | 低 | 响应无大小上限/分片；请求行上限 4MB 超限即断 |
| F-MCP-4 | mcp/server.go | 低 | 无审计日志；query_library 无 MCP 层预算前置检查 |
| F-MCP-6 | mcp/server.go:handle | 观察 | 通知也执行 tools/call（昂贵工具可被通知触发） |
