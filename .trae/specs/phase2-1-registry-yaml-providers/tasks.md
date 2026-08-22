# DVM Phase 2.1 — Implementation Plan (tasks.md)

本计划覆盖 spec.md 中 12 条 AC。执行顺序按依赖自底向上：config 模型 → registry YAML 解析 → downloader 升级 → installer cache/progress → provider CLI → 示例 YAML + 测试。

## Task 1: config 模型扩展（provider_paths + entrypoint_yaml）+ DefaultConfig 兼容
- **Status**: `pending`
- **Priority**: high
- **Depends On**: None
- **Description**:
  - 在 `config/config.go` 的 `RegistryConfig` 中新增 `ProviderPaths []string` 与 `EntrypointYAML string`。
  - `DefaultConfig()` 返回两字段默认空切片/空串，不改变既有 `URL` 空默认。
  - `loader.Save/Load` 读写后两字段不丢（TOML 序列化兼容）；viper string slice 绑定正确。
- **Acceptance Criteria Addressed**: AC-1, AC-9
- **Test Requirements**:
  - `rule` TR-1.1: `TestDefaultConfig_NewFieldsEmpty`：DefaultConfig 的 ProviderPaths 长度 0、EntrypointYAML 空串。
  - `rule` TR-1.2: `TestLoader_SaveRoundTrip_ProviderPaths`：写入 `["./registry", "/tmp/p"]` 两 provider 再 Load 后完全一致。
  - `rule` TR-1.3: 旧 config.toml（仅有 `registry.url`）Load 不报错，ProviderPaths=[]，保持 NFR-2 兼容。
- **Notes**: 严格遵守 "规则 8"：config 默认 Registry.URL 仍空。

## Task 2: registry 包引入 YAML Schema（模型 + 解析 + 平台 key）
- **Status**: `pending`
- **Priority**: high
- **Depends On**: Task 1
- **Description**:
  - 新增 `internal/registry/schema_yaml.go`（或 `yaml.go`）：
    - Go struct：`ProviderDoc(Name, Versions map[string]map[string]*PlatformArtfact)`，其中 `PlatformArtfact{URL, SHA256, SHA512, Archive, Home, Bin []string}`。
    - 实现 `ParseProviderYAML(r io.Reader) (*ProviderDoc, error)` 使用 `gopkg.in/yaml.v3`。
  - 新增 `internal/registry/platform.go`：纯函数 `PlatformKey(goos, goarch string) string` 覆盖 windows/amd64→windows-x64 等 5 对映射；其他组合走 `fmt.Sprintf("%s-%s", goos, goarch)`。
  - 在 `model.go` 中给 `RuntimeVersion` 追加字段：`Platform`、`HashAlgo`、`HashHex`（从原 SHA256 字段解耦 —— 保留 SHA256 字段仅做 legacy TOML 兼容 alias）、`Home`、`Bin`、`ProviderFile`。
  - 增加"将 ProviderDoc × 平台 key × tool 名"展平成 `[]RuntimeVersion` 的 helper：`FlattenProvider(doc, tool, platformKey, providerFileName)`。
- **Acceptance Criteria Addressed**: AC-1, AC-2, AC-3, AC-7
- **Test Requirements**:
  - `rule` TR-2.1: `TestPlatformKey_AllMappings`：5 个已知映射 + 1 个未知组合（linux/mips → linux-mips）都命中。
  - `rule` TR-2.2: `TestParseProviderYAML_Basic`：对 jdk.yaml 最小样例（2 版本 × 2 平台）解析后 Name="jdk"；windows-x64 条目 archive="zip"；linux-x64 条目 archive="tar.gz"。
  - `rule` TR-2.3: `TestFlattenProvider_PlatformFilter`：本平台 windows/amd64 调用 Flatten，返回 Runtimes 每个 Version 出现一次，Platform 一律等于 `windows-x64`。
  - `rule` TR-2.4: `TestFlattenProvider_HashAlgoInfer`：条目仅 sha256→ HashAlgo=sha256；仅 sha512→sha512；两者都有 → 优先 sha256 并发出警告位字段（或按文档明确：256 优先）；都没有 → HashAlgo 空 + HashHex 空。
- **Notes**: 保留 `RuntimeVersion.SHA256` 旧字段 getter（`func (v RuntimeVersion) LegacySHA256() string`）不删，保证 TOML flat 旧条目继续 resolve。

## Task 3: 引入 registry Backend 抽象 + 多 Backend 聚合 Client
- **Status**: `pending`
- **Priority**: high
- **Depends On**: Task 2
- **Description**:
  - 新增 `type Backend interface { Load(ctx) (*Manifest, error) }`；3 个实现：
    - `TOMLRemoteBackend(endpoint string, fetcher Fetcher)`：包裹现有 `httpClient.Fetch()` 逻辑。
    - `YAMLRemoteEntrypointBackend(entrypointURL string, fetcher Fetcher)`：先拉单 YAML 索引（列出每 tool YAML URL 或相对路径），再发散并合并。
    - `LocalProviderDirBackend(dir string)`：扫描目录下所有 `*.yaml` 解析为 ProviderDoc 并按文件名（去 `.yaml`）作 tool 名；每个 YAML 使用当前平台 FlattenProvider。
  - 新增 `AggregatorClient`：持有 `[]Backend`；`Fetch()` 汇总各 backend manifest 后按 (Tool, Version, Platform) 三元组冲突检测并报错（后加载的同三元组视为冲突，提供双方来源 ProviderFile）；`Resolve(tool,version)` 命中后返回"当前平台优先、无平台 legacy fallback"；`LatestVersions` 沿用已有 compareVersion。
  - `registry.NewClientFromConfig(cfg *config.Config, fetcher Fetcher)`：组装顺序：先 TOMLRemoteBackend（若 cfg.Registry.URL 非空）→ 再每个 `provider_paths[i]`：若为 `http(s)://` 则 YAMLRemoteEntrypointBackend，若为本地路径（含 `file://` 前缀）则 `LocalProviderDirBackend(Abs(file))`。
- **Acceptance Criteria Addressed**: AC-1, AC-2, AC-8, AC-10
- **Test Requirements**:
  - `rule` TR-3.1: `TestAggregatorClient_LegacyOnly`：仅 TOML 时行为与旧 NewClient 一致（跑 `client_test.go` 全部原用例 PASS，不作任何删除）。
  - `rule` TR-3.2: `TestAggregatorClient_Merge_NoConflict`：TOML 有 jdk@17，YAML provider 有 jdk@21 + maven@3.9，聚合后两者都存在，LatestVersions(jdk) 排序 21 > 17。
  - `rule` TR-3.3: `TestAggregatorClient_TripleConflictDetected`：两 backend 提供相同 (jdk, 21, windows-x64) 但 URL 不同 → Fetch 返回错误，列出冲突条目来源文件。
  - `rule` TR-3.4: `TestNewClientFromConfig_AllPaths`：cfg.Registry.URL + provider_paths 配混合路径（file、http、相对）→ 对应 backend 数目正确。
- **Notes**: 冲突检测与 phase7 runtime 归一化冲突同风格，错误信息关键词保持一致（"请保留其中一个版本后重试" 风格）。

## Task 4: downloader 升级 — 可选 hash 算法 + 进度回调 + 原子缓存落盘
- **Status**: `pending`
- **Priority**: high
- **Depends On**: None（与 Task 1-3 并行）
- **Description**:
  - `downloader.Downloader` 接口改为：`Download(ctx, url, checksumHex, algo, dest string, onProgress func(written, total int64)) error`。在 CLI 侧 installer 调用处默认传 `nil` 也合法（保持兼容性）。
  - 增加 `Hash(algo string) (hash.Hash, error)` helper，algo 空等价 "sha256"，"sha512" 返回 sha512.New；不支持时报错。
  - 当 `checksumHex == ""`：hasher 用 noop（不写），下载完成后 onProgress 输出特殊回调 "verify: skipped"，**不删除 dest**。
  - 保持 `tmp → rename` 原子；文件从 hasher 写入改为 io.TeeReader 写 hasher + 文件：与当前 io.MultiWriter 等价，避免大文件两次读。
  - 进度通过 resp.ContentLength（为 0 时 unknown）按 `written / total` 百分比暴露；onProgress 在每次 1 MiB 倍数或 500ms 触发一次即可（不强制，但至少保证 start / finish 各一次）。
- **Acceptance Criteria Addressed**: AC-3, AC-5, AC-11
- **Test Requirements**:
  - `rule` TR-4.1: `TestDownload_SHA512OK`：fake server 提供 4KB body + 正确 sha512 → 返回 nil。
  - `rule` TR-4.2: `TestDownload_SHA512Fail_RemovesTmp`：sha512 错误 → 返回错误；dest 路径不存在。
  - `rule` TR-4.3: `TestDownload_NoHash_SkipsAndWarns`：checksumHex 空 → 返回 nil；onProgress 收到 "verify-skip" 事件。
  - `rule` TR-4.4: `TestDownload_ProgressEvents`：Content-Length = N KB body → onProgress 至少收到 `total=N` 与 `written=N final` 两次；进度百分比末尾达 100。
  - `rule` TR-4.5: `TestDownload_TruncatedBody_CleansTmp`：fake server 响应体写到一半断开 → 报错；tmp 不残留。
- **Notes**: 不实现 Range 断点续传（NG-1）。Content-Length 缺失时 total = -1，进度渲染退化为 written 字节数。

## Task 5: installer 强化 — Cache 路径 + home 偏移 + bin 自检 + 人类可读输出
- **Status**: `pending`
- **Priority**: high
- **Depends On**: Task 2, Task 4
- **Description**:
  - `defaultInstaller.Install` 新流程：
    1. Header：打印 `DVM Installer` + Tool/Version/Platform + Provider（如存在）。
    2. Resolve：调用 AggregatorClient.Resolve(tool,version)，拿到扩展 RuntimeVersion。
    3. Cache path：`filepath.Join(p.Cache, "downloads", fmt.Sprintf("%s-%s.%s", tool, version, archiveExt(version.Archive)))`。存在且 hash 已知 → 用 VerifyOnly 路径（Task 4 暴露 helper），通过 → cache hit 分支；失败 → 删除 + 重新下载。
    4. Download：调用 Task 4 新 Downloader.Download，传入 onProgress → ASCII progress renderer（installer 内部新增私有 renderProgress(written,total,prevPct int) int，输出 `[=====>   ] X%`，非 TTY 时只在整数百分比跳变刷新，避免刷屏；PowerShell 5.1 下用 `\r` 回退但 fallback 到多行日志以免乱码）。
    5. Verify：hash 存在 → `Verify: SHA256 OK`；不存在 → `Verify: skipped (no hash provided, insecure)` 作为 WARN 行。
    6. Extract：解压到 `runtimes/<tool>/<version>-installing.tmp/` 目录。
    7. Home 偏移：若 `runtimeVersion.Home != "" && "." != Home` → 将 tmp 目录中的子路径 `Home` 作为真正 SDK 根，提升到 tmp 目录同级新位置；最终用原子 rename 覆盖 `runtimes/<tool>/<version>/`（若版本已存在且非空 → 先返回错误"版本已安装，可先 uninstall 或 use"）。
    8. Bin 自检：遍历 `runtimeVersion.Bin`（空则 skip，默认靠 scanExecutables 兜底）。每个 Bin 路径必须存在；缺失则**删除已落地的 runtime 目录**（或不 rename，保留在 installing.tmp 下自动清理）并返回错误。
    9. scanExecutables + binmap.Add + shim.Generate：沿用现有 registerExecutables。
    10. 最终 `Installed successfully (<tool>@<version>)`。
  - 保持 `EnsureBinmapAndShims`、`Uninstall`、`Prune` 原行为不变（仅 Install 新流程使用 tmp→rename 原子化）。
- **Acceptance Criteria Addressed**: AC-4, AC-5, AC-6, AC-11
- **Test Requirements**:
  - `rule` TR-5.1: `TestInstall_CacheHit_SkipsDownload`：cache 中已存在 zip + 校验通过；fake downloader 计数 0；install 返回 nil。
  - `rule` TR-5.2: `TestInstall_CacheCorrupted_Redownloads`：cache zip 大小对但 hash 错 → 删除 cache → 重新下载成功且新 zip 通过校验。
  - `rule` TR-5.3: `TestInstall_HomeOffset_LiftsBin`：fake zip：`pkg/jdk/bin/java.exe`，Home="pkg/jdk" → install 后 runtime 根下直接 `bin/java.exe`，scanExecutables 命中 binmap/java=jdk。
  - `rule` TR-5.4: `TestInstall_BinSelfCheck_FailCleans`：fake zip 没有 bin/mvn.cmd，manifest Bin=["bin/mvn.cmd"] → install 报错，最终 `runtimes/maven/3.9/` 不存在。
  - `rule` TR-5.5: `TestInstall_HeaderAndStageOrder`：install 输出顺序断言 "DVM Installer" → "Tool:" → "Version:" → "Platform:" → "Downloading/Cache hit" → "Verify:" → "Extract:" → "Installed successfully"（用递增索引匹配字符串出现位置）。
  - `rule` TR-5.6: `TestInstall_AtomicRename_NoPartial`：解压中途（可在 extractor fake 中 panic）panic recover 后，不存在 runtime 正式目录。
- **Notes**: installer_test.go 已有较完整的 fake 链，可直接沿用。注意保持与 EnsureBinmapAndShims 的幂等语义（在 install 最后 registerExecutables 前先调用 EnsureBinmapAndShims 等同链以避免重复）。

## Task 6: CLI provider 子命令 + install/update/registry list 接入 AggregatorClient
- **Status**: `pending`
- **Priority**: medium
- **Depends On**: Task 1, Task 3, Task 5
- **Description**:
  - 新增 `internal/cli/provider.go`：`providerCmd`（group）+ `provider add <path_or_url>`（写入 `config.Registry.ProviderPaths`，幂等）+ `provider list`（输出列表与每路径解析的 backend 类型）+ `provider remove <path>`（从列表移除）。
  - 抽一个公共 helper `buildDefaultAggregatorRegistry() (registry.Client, error)`，在 `install.go / uninstall.go（不需要 registry）/ registry.go（list, set, get）/ update.go 中替换旧 `registry.NewClient`；use/current/prune/clean 不涉及 registry，不触碰。
  - `installCmd` 输出当命中 provider 来源时，追加一行 `Provider: <provider.yaml>`（在 Platform 之后）。
  - `updateCmd`（Phase 5 已有）：比较本地已安装 vs Aggregator 中的 LatestVersions，输出逻辑保持不变。
- **Acceptance Criteria Addressed**: AC-1, AC-8, AC-10
- **Test Requirements**:
  - `rule` TR-6.1: `TestCLI_ProviderAddIdempotent`：`provider add ./x` 执行两次，list 只出现 1 次。
  - `rule` TR-6.2: `TestCLI_ProviderRemove`：add → remove → list 空。
  - `rule` TR-6.3: `TestCLI_RegistryList_Merged`：配置 legacy TOML + 本地 provider 后，dvm registry list 同时输出两者工具名。
  - `rule` TR-6.4: `TestCLI_Install_ProviderLine`：fake provider 安装输出中出现 `Provider:` 字样。
- **Notes**: `dvm registry set/get` 对 legacy TOML URL 的操作完全保留，不改变帮助文案的语义。

## Task 7: 示例 provider YAML（jdk/maven/go/python/node）+ URL HEAD 校验
- **Status**: `pending`
- **Priority**: medium
- **Depends On**: Task 2（仅 schema 确定）
- **Description**:
  - 在仓库根创建 `registry/` 目录与 5 个文件（严格按用户命名偏好）：`jdk.yaml、maven.yaml、go.yaml、python.yaml、node.yaml`。
  - 每个文件：
    - `name: <tool>`。
    - `versions:` 下至少 2 个 windows-x64、至少 1 个 linux-x64；字段齐全 `url/sha256/archive/home/bin[]` 或 `sha512` 按官方提供的那个（maven 只给 sha512，填 sha512 即可）。
    - **JDK**：至少 1 个 Oracle（`download.oracle.com`）+ 1 个 Eclipse Temurin（无冲突版本号，如 21.0.8 vs 21.0.10_9）。
    - **Maven**：3.9.16 + 3.9.8（从 dlcdn.apache.org；sha512 从 `.sha512` 对照复制）。
    - **Go**：1.22.6 + 1.24.0（从 go.dev/dl；使用官方 zip 和 sha256）。
    - **Python**：3.12.7 embeddable + 3.13.0 embeddable（`home: .`；`bin: [python.exe, pythonw.exe]`）。
    - **Node**：v20.17.0 + v22.9.0（nodejs.org/dist/win-x64 zip；`bin: [node.exe, npm.cmd]` 注意 zip 实际根结构）。
  - 新增 `artifacts/verify-provider-urls.ps1`：对每个 URL 执行 `curl.exe -I -L` 2xx/3xx；对提供的 hash 用 `certutil -hashfile <sample-download> sha256/sha512`（或 PowerShell `Get-FileHash`）验证至少 1 个代表性版本，写 `artifacts/provider-url-head-check.log` 作为 AC-7 证据。
- **Acceptance Criteria Addressed**: AC-7, AC-10
- **Test Requirements**:
  - `rule` TR-7.1: `TestParseProviderYAML_AllFive`：用 schema_yaml 的 parser 解析 5 个文件无错误，每个 tool 返回的 (version, platform) 对数量 ≥ 3。
  - `rule` TR-7.2: 所有 windows-x64 URL（共 10 条左右）HTTP HEAD 2xx/3xx 都记录在 provider-url-head-check.log。
  - `rule` TR-7.3: 至少 1 个版本（推荐 jdk@21.0.8）从 YAML 复制的 sha256 / sha512 在本地对官方文件实测一致，日志中包含。
- **Notes**: 真实 URL 仅存在于 `registry/*.yaml` 与 `artifacts/verify-provider-urls.ps1` / `provider-url-head-check.log`；`internal/**/*.go` 中不得出现（AC-10）。

## Task 8: 构建新 E2E（fake providers）与 smoke 新段 + 原 91/16 回归
- **Status**: `pending`
- **Priority**: high
- **Depends On**: Task 3, Task 5, Task 6, Task 7
- **Description**:
  - 新建 `artifacts/run-e2e-fake-providers.ps1`：
    1. `HttpListener` 起本地 fake registry，返回 5 个 YAML 文件（可直接从仓库 registry/*.yaml 转码返回或通过 file server 暴露）。
    2. `dvm provider add <本地目录>`。
    3. 顺序执行：`dvm install jdk@<win64 v1>` → cache hit → `dvm install maven@<v>` → `dvm install go@<v>` → `dvm install python@<v>` → `dvm install node@<v>`。
    4. 每步断言：
       - 安装退出码 0；
       - 包含 human pipeline 各段标题；
       - `~/.dvm/runtimes/<tool>/<v>/bin/<exe>` 实际存在；
       - `dvm use <tool> <v>` OK；
       - shim 通过绝对路径执行（绕 PATH）会输出该工具版本号；
       - 第二次 `dvm install` 同版本会显示 `Cache hit:` 且 fake 下载服务未再触发 URL 请求（通过请求计数断言）。
  - 在 `artifacts/run-smoke-local.ps1` 末尾追加"SECTION 9 registry + provider install（fake HTTP）"：用 2-3 条（jdk/go/maven 各 1 条）轻量 fake registry ZIP 资源覆盖 cache hit + bin self-check fail 清理两条路径。
  - 原 `run-smoke-local.ps1` 前 8 段（91 条）不能改；原 `run-e2e-fake-registry.ps1`（16 条 TOML backend）不能改；保证 NFR-2 兼容。
- **Acceptance Criteria Addressed**: AC-4, AC-5, AC-7, AC-9
- **Test Requirements**:
  - `rule` TR-8.1: 原 smoke 91 PASS；新 SECTION 9 新增 ≥ 10 条断言 100% PASS。
  - `rule` TR-8.2: 原 fake registry E2E（legacy TOML）16 PASS；新 fake providers E2E 新增 ≥ 12 条 100% PASS。
  - `rule` TR-8.3: `build.ps1 -Version v0.7.0-phase2.1 -Test -Smoke -E2E` 全程 0 exit code，日志末尾 BUILD SUCCESS。
- **Notes**: 新 smoke 段不能真正访问外网；zip 资源必须由 fake registry 在本地动态生成（与现有 E2E fake registry 风格一致）。

## Task 9: AC-10 硬编码 URL 审计 + build 前检查
- **Status**: `pending`
- **Priority**: medium
- **Depends On**: Task 7（YAML 写完）
- **Description**:
  - 在 build.ps1 中新增 `Check-HardcodedDownloadUrls` Pre-flight step：
    - 扫描 `internal/**/*.go`、`cmd/**/*.go` 的 `https?://`；
    - 白名单：`gitee.com` import path、`http://127.0.0.1` / `http://localhost` / httptest server 模板、错误模板占位 `http://<`、import 注释中 go module path；
    - 命中不在白名单且非注释位置 → build 失败，输出"疑似硬编码下载 URL：<line>"。
  - 手工输出报告保存到 `artifacts/hardcoded-url-audit.log`，作为 AC-10 Evidence。
- **Acceptance Criteria Addressed**: AC-10, NFR-4
- **Test Requirements**:
  - `rule` TR-9.1: 在 `internal/sandbox_test_hardcode_url.go`（临时放个假文件测试，测完立即删除，仅用于测试 audit 功能）写一个假 `var _ = "https://evil.example.com/a.zip"` 触发 build 失败；移除后 build 通过。
  - `rule` TR-9.2: 真实仓库经 audit 后 0 违规；日志贴到完成证据。
- **Notes**: 本 task 与 Task 8 并行无依赖；只在 Task 7 完成后确保 registry YAML 的 URL 不在 go 代码里。

## Task 10: CLI Help / README-TEST.md 升级（AC-12 rubric）
- **Status**: `pending`
- **Priority**: low
- **Depends On**: Task 6, Task 7
- **Description**:
  - `dvm provider -h`、`dvm install -h`、`dvm registry -h` 增加：
    - 指向仓库内 `./registry/` 示例 YAML 的本地路径；
    - 3 步快速上手：① `dvm init` ② `dvm provider add ./registry` ③ `dvm install jdk@21`（可复制粘贴）。
  - artifacts/README-TEST.md（缺失状态，按项目根缺啥补啥但不在此阶段强制写完整）补充 Phase 2.1 smoke / E2E 新脚本使用说明。
- **Acceptance Criteria Addressed**: AC-12
- **Test Requirements**:
  - `rubric` TR-10.1: 可执行帮助可读性；scale 1-5；anchors 1=没写 help；3=help 只讲参数；5=help 列出完整 3 步且能无改动复现；threshold ≥ 4；证据：`dvm provider -h ; dvm install -h ; dvm registry -h` 三份输出。
