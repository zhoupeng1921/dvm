# DVM Phase 2.1 — Registry YAML 多工具源 + 下载管线补强 产品需求文档 (PRD)

## Overview
- **Summary**: 在 DVM 现有 registry / downloader / extractor / installer 骨架之上，新增"按工具拆分的 YAML Registry Provider"能力，并补齐"平台感知、可空 checksum、可覆盖 home/bin、多 hash 算法、安装流程人类可读状态输出、cache/downloads 归档落盘"五项下载管线关键能力，使 `dvm install jdk@21 | maven@3.9 | go@1.24 | python@3.12` 在 Windows/Linux/macOS 下均可按统一管道执行，而不必把任何下载 URL 写进 Go 源代码。
- **Purpose**: 呼应需求方提出的 10 点下载设计："URL 不落代码 + YAML 每工具一文件 + 多平台 + SHA256/SHA512 校验 + zip/tar.gz 解压 + cache 复用 + 人类可读进度"。
- **Target Users**: 使用 DVM 管理多工具、多版本开发环境的工程师；期望 `dvm install x@y` 一键拉取官方包、可跨项目复用缓存的最终用户。

## Goals
- **G-1**: Registry 从"单 URL 单一 TOML 清单"升级为"多层级后端 + 多格式"：至少支持 (a) 现有远端 TOML manifest 保持兼容；(b) 远端/本地按工具拆分的 YAML provider 目录 (`jdk.yaml, maven.yaml, ...`)；(c) `file:///` 本地目录 provider。
- **G-2**: 每个 runtime 版本支持多平台条目 (`windows-x64 / linux-x64 / linux-arm64 / darwin-x64 / darwin-arm64`)，install 时按当前 GOOS+GOARCH 自动选择匹配条目；条目内可覆盖 `archive`、`home`(SDK 根相对于解压根的偏移)、`bin`(期望的 bin 入口，用于安装后 self-check)、hash 算法。
- **G-3**: Checksum 支持 `sha256` 与 `sha512` 两种算法；未提供时跳过校验但输出 WARN；校验失败删除临时文件并报错（与现有行为对齐）。
- **G-4**: 下载结果落盘到 `~/.dvm/cache/downloads/<tool>-<version>[.ext]`，安装命中缓存（文件存在且 checksum 通过）时跳过下载，直接进入解压，满足"可复用 / 可清理 / 可断点续传（已有相同文件即复用）"。
- **G-5**: `dvm install` 的终端输出严格匹配需求方定义的 human pipeline（Tool/Version/Platform 头部 → Downloading 进度 → Verify → Extract → Installed / cache hit），进度条为单行无 ANSI 回退的 ASCII 百分比（兼容 PowerShell 5.1 / CMD 无虚拟终端）。
- **G-6**: 内置 5 个首发 provider YAML：jdk、maven、go、python、node；每文件至少 2 个 windows-x64 版本（优先使用用户推荐的官方下载地址：Oracle / Eclipse Temurin 都允许，但不硬编码成单源）+ 1 个 linux-x64 对照条目，保证平台分支走通。
- **G-7**: 所有新增能力的 Go 单元测试覆盖 ≥ 95%；smoke 至少新增 1 段本地 HTTP fake registry + fake YAML provider 的端到端断言（覆盖 4 层解析 + checksum + cache reuse）；E2E 至少新增 1 个真实 fake registry 跑 `dvm install jdk/maven/go/python/node` 的可执行断言集合。

## Non-Goals
- **NG-1**: 不实现断点续传（Range HTTP）。仅实现"目标缓存文件已存在且 checksum 通过即 skip download；不完整 / 校验失败即删除重下"。
- **NG-2**: 不实现真正的官方线上 registry 托管服务；仅提供 provider 机制 + 本地/远端 YAML 加载 + 仓库内示例 provider 集。用户先跑 `dvm registry set file:///...` 或 `dvm provider add <dir>` 即用。
- **NG-3**: 不引入 Windows Registry / `setx` 写入系统 PATH（这是 dvm env / PATH 管理问题，本阶段不覆盖）。
- **NG-4**: 不处理 Python embeddable zip 的 `_pth`、`pip` 初始化等额外后处理；解压出 `python.exe` 即视为成功，后续 pip/get-pip 交给用户或未来子命令。
- **NG-5**: 不变更 `<tool>-` 前缀归一化、冲突检测、use 优先级、shim 路由等已完成 Phase 7 行为；禁止回归。

## Background & Context
- DVM 现有骨架已具备：`registry.Client(Fetch/Resolve/LatestVersions)`、`Manifest([]RuntimeVersion{Tool,Version,URL,SHA256,Archive})`（TOML 单清单）、`downloader.Downloader(url,sha256Hex,dest)`（HTTP GET → 流式写入 tmp → 校验 → 原子 rename）、`extractor.NewByArchiveType("zip"/"tar.gz")`、`installer.Installer.Install(tool,version,progress)`（Resolve→Download→Extract→liftSingleDirWrapper→scanExecutables→binmap+shim）。E2E smoke 已用 fake registry 验证 TOML 单清单链路 10/10 通过。
- **缺口**：现有 `registry.RuntimeVersion` 只有单 URL、单 SHA256、单 Archive，**没有平台/ home 偏移/ bin 入口/多 hash**；用户提出的 `registry/jdk.yaml` 多工具 YAML 模式完全未实现；下载未使用 `~/.dvm/cache/downloads` 作为原子缓存；install 输出目前仅有 "Installing / Installed" 两行，缺少进度 & 阶段头。
- 项目硬约束（来自 project_memory.md）：**URL 不能在 Go 源码出现**；路径一律 `path/filepath`；版本完全隔离；`EnsureBinmapAndShims` 必须幂等；`dvm use` 必须调用 EnsureBinmapAndShims；版本归一化（strip `<tool>-`）必须一致；binmap 不能有悬空映射。
- 之前 build 阶段的教训：PowerShell 5.1 中文 GBK → 必须强制 UTF8 解码、finally 不要用 `chcp.com` 污染 `$LASTEXITCODE`；zip 单顶层包装目录需要 `liftSingleDirWrapper`。这些约束在本阶段持续生效。

## Functional Requirements
- **FR-1 Registry Backend 抽象**：新增 `registry.Backend` 接口，返回 `(*Manifest, error)`；至少提供 3 个实现：`TOMLRemoteBackend(url)`（现有）、`YAMLEntrypointBackend(url_or_path)`（单个 YAML 索引，按 tool 名发散到相邻 `<tool>.yaml`）、`LocalProviderDirBackend(dir)`（扫描目录内每个 `<tool>.yaml`）。
- **FR-2 平台识别**：在 `installer.Install` 与 registry 解析中，根据 `runtime.GOOS + runtime.GOARCH` 生产平台 key `{os}-{arch}` 映射表：windows/amd64 → `windows-x64`、linux/amd64 → `linux-x64`、linux/arm64 → `linux-arm64`、darwin/amd64 → `darwin-x64`、darwin/arm64 → `darwin-arm64`。Resolve(tool,version) 优先返回匹配本地平台的条目；若版本条目只有单 URL 无平台字段，则视为 legacy 通用条目（对应当前 RuntimeVersion 的 flat 形态，保持兼容）。
- **FR-3 RuntimeVersion 模型扩展**：`RuntimeVersion` 增加 `Platform string`、`HashAlgo string`（"sha256" 或 "sha512"，空默认 sha256）、`Home string`（解压后 SDK 根偏移，空=".")、`Bin []string`（期望 bin 入口列表，install 完成后用于自检）、`ProviderFile string`（诊断用：哪个 YAML 引入）。YAML schema 采用：`name + versions.<ver>.<platform>.<url|sha256|sha512|archive|home|bin[]>`。
- **FR-4 Downloader Checksum 算法切换**：`downloader.Download(ctx, url, checksumHex, algo, dest)`；algo 为空或 "sha256" 用 SHA256，"sha512" 用 SHA512；checksumHex 为空时**跳过校验**但输出 WARN（通过新增 progress callback 暴露），否则写入 dest；保持流式 hasher 与 tmp→rename 原子落盘。
- **FR-5 Installer Cache 复用**：`installer.Install` 在下载前计算 `<cacheDir>/downloads/<tool>-<version>.<archive>` 路径并判断：
  - 存在且 manifest 有 hash → 走校验；通过 → 返回 cache hit，进入解压；不通过 → 删除重下。
  - 存在且 manifest 无 hash → 按文件大小 >0 视为 cache hit（输出 WARN）。
  - 不存在 → 下载到 `.dvm-dl-*` 临时文件 → 校验 → rename 到 cache 路径 → 解压。
- **FR-6 人类可读 install 输出**：`dvm install jdk@21` 输出顺序：`DVM Installer` → `Tool: jdk` → `Version: 21` → `Platform: windows-x64` → `Downloading:` 或 `Cache hit:` → ASCII 进度行 `[======>     ] 54%  128.4/235.0 MB`（下载完成后替换为 `[============] 100%  235.0/235.0 MB`），非 TTY / 无 Content-Length 时退化为阶段消息；→ `Verify: SHA256 OK / skipped (no hash provided)` → `Extract: C:\Users\x\.dvm\runtimes\jdk\21` → `Binmap + shims ensured` → `Installed successfully (jdk@21.0.8)`。
- **FR-7 home 偏移 & bin 自检**：解压后 installer 以 `Home` 相对目录（默认 `.`）作为真正的 runtime 根写入 `~/.dvm/runtimes/<tool>/<version>/`（或等价于：解压完成后按 `Home` 重新解析版本根）。随后对 `Bin` 中每个路径判断在 runtime 根是否存在；任一缺失时**删除该 runtime 目录**并返回带 provider/file/line 的结构化错误，避免半安装状态。
- **FR-8 CLI 扩展**：新增 `dvm provider add <dir_or_url>` 写入 config.toml 的 `registry.provider_paths[]`；`dvm provider list`；`dvm registry list` 聚合所有 backend（legacy toml + providers）后按 tool 分组输出，并标注"来源"。`dvm install` 保持用法不变，但当 resolve 命中来自 provider YAML 时在头部输出 `Provider: <provider_path>.jdk.yaml`。
- **FR-9 首发 5 provider YAML**：在仓库根新建 `registry/jdk.yaml、maven.yaml、go.yaml、python.yaml、node.yaml`。每文件至少 2 个 windows-x64 条目 + 1 个 linux-x64 条目。URL 必须来自官方可稳定下载源（如 oracle、dlcdn.apache.org、go.dev、python.org embeddable、nodejs.org dist），但具体版本号/Hash由实现时现场计算，不能伪造。
- **FR-10 `dvm update` 复用新版 registry**：当多个 backend 时，`update`（Phase 5 既有）也应能看到所有 backend 的版本，保持 sort/compareVersion 现有语义。

## Non-Functional Requirements
- **NFR-1 100% 新代码单元测试覆盖**（按 AI_RULES）：每个 registry backend、platform 映射、扩展后的 RuntimeVersion.Resolve 兼容、downloader hash 算法切换、installer cache reuse、install progress render 都需 *_test.go 覆盖。
- **NFR-2 兼容性**：现有只配置了 `registry.url`（legacy TOML）用户无感升级；所有 smoke 89+ 条旧断言 0 回归；E2E 16 条原断言 0 回归。
- **NFR-3 性能**: `dvm install jdk@21` 在 cache hit 路径（cache/downloads 中已存在完整 zip 且校验通过）从开始到输出 `Installed` 耗时 ≤ 10s（Windows x64，机械硬盘也应满足），实际时间主要耗在 zip 解压而不是 I/O wait。
- **NFR-4 安全**：extractor 拒绝 zip slip / tar slip；downloader 通过 HTTPClient 抽象走 `net/http` 默认 TLS；cache 中文件仅被 installer 消费，权限保持默认 0o644；URL 永不从 Go 常量读（符合 hard constraint）。
- **NFR-5 跨平台**：`file:///` provider path、~/.dvm 内任何路径都用 `filepath.FromSlash/Join`。YAML 解析一律区分 Linux/Windows 换行。

## Constraints
- **Technical**:
  - Go 1.23 / cobra / viper 技术栈保持不变。YAML 库使用 `gopkg.in/yaml.v3`（已在 go.sum 中若无则新引入，不得引入其他 YAML 库）。
  - 必须与现有 `config.toml` 兼容：新增字段 `registry.provider_paths = []`（Provider 目录列表）、`registry.entrypoint_yaml`（单入口 YAML URL）；缺省为空以保证 `config.DefaultConfig()` 不破坏 NFR-2。
  - E2E fake registry 必须复用原 `run-e2e-fake-registry.ps1`，不能要求真实外网可达；必要时新增 `run-e2e-fake-providers.ps1` 作为第二套 E2E（验证 YAML provider 后端），两套并行。
- **Business**:
  - 所有首发 provider YAML 的 URL 必须指向官方渠道（Oracle/Apache/Go.dev/Python.org/Node.js.org），不得使用第三方镜像或 CDN 中间件；SHA/SHA512 必须真实，写进 YAML 前用命令现场校验并在 task completion evidence 里贴出核对输出。
- **Dependencies**:
  - provider 链接的可获得性依赖 Oracle/Apache 等 CDN 不返回 403（参考失败经验：需提供 UA 与跟随重定向；downloader 的 HTTPClient 必须允许跟随 301/302 且默认 User-Agent 为 `dvm/<version>` 或等效中性 UA）。

## Assumptions
- **A-1**: 用户本机能解析外网 DNS 并 TLS 握手到 Oracle CDN / apache / go.dev / python.org / nodejs.org；在离线环境下，本阶段功能仅回退到 `file:///` + 本地 provider。
- **A-2**: Oracle 下载的 JDK zip 仍然带单顶层包装目录（如 `jdk-21.0.8/`），现有 `liftSingleDirWrapper` 已能处理；若某发行版 zip 包装目录名变化但仍为单顶层目录即已覆盖。
- **A-3**: Python embeddable zip 的 `python.exe` 位于 zip 根（而非 `bin/python.exe`），需要 installer `bin/ 扫描 + 根扫描` 才能登记 shim；现有 scanExecutables 同时扫根与 `bin/`（installer.go 第 1004-1043 行），因此兼容，不需新增代码。

## Open Questions
- [ ] **OQ-1**: jdk 仅选 Oracle 还是同时支持 Eclipse Temurin? 本 PRD 要求"不绑定一家"，建议 jdk.yaml 里用带 `provider: oracle-jdk` 与 `provider: eclipse-temurin` 两个条目并列，但版本号不同（避免冲突）；实际 resolve 时如同时存在相同版本号则报冲突（与运行时归一化冲突策略一致）。需用户确认是否采用"同版本多源冲突报错 + 由 user 选择源"的策略。
- [ ] **OQ-2**: `archive` 字段是否必须与文件名后缀严格一致？建议保持 `archive` 为 source of truth（与当前 extractor 按 archive 分发逻辑一致），文件名后缀仅用于可读性，不参与分发选择。
- [ ] **OQ-3**: 首次用户体验中，用户未配置任何 backend，`dvm install` 的错误提示应推荐使用仓库内示例 providers（`dvm provider add <repo>/registry`）并打印一段引导性代码。需要保留中文/英文双语还是仅中文？建议中/英双语，但以中文为主（匹配现有 UI）。
- [ ] **OQ-4**: 下载进度条是否要处理 CI 非 TTY？建议：检测 stdout 不是终端/内容长度未知时 → 退化为 "Downloading … 已收 12.3 MB / 128 MB" 的周期刷新日志，不绘制游标。

---

## Acceptance Criteria

### AC-1: Registry Backend 兼容 & 多格式解析
- **Type**: `rule`
- **Given**: 仓库根已创建 `registry/jdk.yaml` 至 `node.yaml` 5 个 YAML；`config.toml` 中 `registry.provider_paths` 指向该目录
- **When**: 执行 `dvm registry list`
- **Then**: 输出按 tool 分组至少包含 jdk / maven / go / python / node；每 tool 至少 2 个 windows-x64 版本号；同一命令当同时配置 `registry.url`（legacy TOML）与 `provider_paths` 时输出是两者聚合去重；legacy TOML 中无 platform 字段的条目能正常被 list / resolve 使用，且在本平台可装
- **Pass Condition**: `dvm registry list` 文本中同时出现 "jdk"、"maven"、"go"、"python"、"node" 五个 tool 组，且无 panic / error 返回；unit test `TestRegistry_MultiBackendMerge` 通过。
- **Evidence**: `go test ./internal/registry/... -run TestBackend` 全通过；人工执行 `dvm registry list` 截图 / 命令输出。

### AC-2: 平台感知 Resolve 正确
- **Type**: `rule`
- **Given**: jdk.yaml 中 `21.0.8` 版本分别为 `windows-x64`（zip URL）与 `linux-x64`（tar.gz URL）
- **When**: 在 Windows amd64 上 `dvm install jdk@21.0.8` 与在 Linux amd64 CI 上（通过 unit test fake platform）执行同等 Resolve
- **Then**: Windows 命中 zip + Windows URL；Linux 命中 tar.gz + Linux URL；不匹配平台不会被误命中。当版本同时有 legacy flat 条目时，legacy 与平台特定条目同时存在报错冲突（或按 rule：平台特定优先，需在 Spec 阶段明确 —— 本 AC 按"平台特定优先，无警告"实现，避免重复）。
- **Pass Condition**: `TestRegistry_ResolvePlatformPriority` Windows / Linux subtest 都 pass；未命中平台 subtest 返回错误。
- **Evidence**: Go 单元测试输出。

### AC-3: Hash 算法切换 + 未提供 hash 的 WARN
- **Type**: `rule`
- **Given**: go.yaml `1.24.6` 提供 sha256；maven.yaml `3.9.16` 提供 sha512；fake runtime 版本没有提供 hash
- **When**: installer 走三条路径
- **Then**: go 条目使用 sha256 hasher；maven 使用 sha512 hasher；无 hash 条目：写入 cache 后输出 `Verify: skipped (no hash provided, insecure)`，**退出码仍为 0**。
- **Pass Condition**: `downloader_test.go:TestDownload_SHA512`、`TestDownload_NoHash_SkipsVerify` 都通过；fake 安装输出包含 `skipped (no hash`。
- **Evidence**: `go test ./internal/downloader/... -count=1` PASS。

### AC-4: Cache 复用 / 跳过下载
- **Type**: `rule`
- **Given**: `~/.dvm/cache/downloads/jdk-21.0.8.zip` 已存在且 sha256 与 jdk.yaml 匹配；`config.toml` provider 已配置
- **When**: 连续执行 2 次 `dvm install jdk@21.0.8`（第一次会把缓存写好）
- **Then**: 第 2 次 install 输出包含 `Cache hit:` 且 fake registry 端 HTTP 计数器**没+1**（未发起第二次下载请求）。
- **Pass Condition**: E2E 用 fake registry：第 1 次 install → registry URL 命中 1 次；第 2 次 install → registry 仍只有 1 次命中；两次 install 都成功。
- **Evidence**: `run-e2e-fake-providers.ps1` 新增断言通过。

### AC-5: 安装输出满足 human pipeline 格式
- **Type**: `rule`
- **Given**: Windows x64，`dvm install jdk@21.0.8`，内容长度已知
- **When**: 执行命令
- **Then**: 输出依次出现且匹配顺序：`DVM Installer`、`Tool: jdk`、`Version: 21.0.8`、`Platform: windows-x64`、`Downloading:` / `Cache hit:`、进度行（`[... ] X%` 或 非 TTY 回退日志）、`Verify: SHA256 OK`（或 `skipped`）、`Extract:`、`Installed successfully`。
- **Pass Condition**: smoke 或 E2E 脚本中顺序断言全部按出现顺序通过（用递增 cursor 匹配，不是独立包含）。
- **Evidence**: smoke / E2E 日志片段贴在 tasks.md completion evidence。

### AC-6: home 偏移 + bin 自检生效
- **Type**: `rule`
- **Given**: Python embeddable zip 的 home="."（默认）且 bin=["python.exe"]；Oracle JDK zip 的 home="jdk-21.0.8"（包装目录名）但现有 `liftSingleDirWrapper` 会搬平，因此 home 可保留为 "."，但若 liftSingleDirWrapper 被禁用，home 应正确指向包装目录；本 AC 以 fake zip（故意将 bin/java.exe 放在单顶层目录 nested/nested/jdk/ 下）验证 home="nested/nested/jdk" 能正确被提取。
- **When**: installer 解压 fake zip 后按 Home 解析 runtime 根，再做 Bin 自检
- **Then**: `nested/nested/jdk/bin/java.exe` 被登记为 execName=java，binmap/java=tool，shim 生成；若故意把 Home 填错，则 `bin/java.exe` 不存在 → 安装失败且 runtime 目录被清理（不残留）。
- **Pass Condition**: `installer_test.go:TestInstall_HomeOffsetAndBinCheck` 两个子用例（正确 offset vs 错误 offset）都 pass。
- **Evidence**: 单元测试输出。

### AC-7: Provider YAML 首发 5 工具均真实可下载（unit test + smoke）
- **Type**: `rule`
- **Given**: 仓库根 `registry/*.yaml` 中每文件条目至少 2 个 windows-x64 + 1 个 linux-x64
- **When**: `curl.exe -I <url>`（或 unit test 中仅 HEAD）命中 HTTP 2xx / 3xx；fake registry E2E 提供相同 YAML schema 的 payload，install 整个 5 工具都能跑通。
- **Pass Condition**: 每 yaml URL HTTP HEAD 返回 2xx/3xx 记录在 provider YAML 验证日志；fake E2E 5 条 install 都 OK 且 binmap + shim 对应正确。
- **Evidence**: provider verify log（由自动化脚本生成存在 artifacts/provider-url-head-check.log）；fake providers E2E 通过。

### AC-8: CLI provider 子命令可用且写入配置
- **Type**: `rule`
- **Given**: 空 config.toml
- **When**: `dvm provider add ./registry` 再 `dvm provider list`
- **Then**: config.toml 中出现 `registry.provider_paths = ["...绝对路径.../registry"]` 且 list 输出包含该绝对路径；重复 `add ./registry` 不重复追加（幂等）。
- **Pass Condition**: `TestCLI_ProviderAddListIdempotent` 通过。
- **Evidence**: 单元测试输出 + 实际命令输出。

### AC-9: 零回归（Smoke 原 91/91 + E2E 原 16/16 全部通过）
- **Type**: `rule`
- **Given**: 本阶段所有改动后重跑原 smoke 与原 e2e fake registry
- **When**: `.\build.ps1 -Version v0.7.0-phase2.1 -Test -Smoke -E2E`
- **Then**: 原 91 条 smoke 全 PASS（含冲突 / 负路径）；原 16 条 E2E 断言全 PASS（legacy TOML backend 仍可用）
- **Pass Condition**: smoke summary PASSED ≥ 91，FAILED = 0；E2E summary PASSED = 16，FAILED = 0；`go test ./... -count=1` 13+ packages 全 PASS。
- **Evidence**: build 日志片段。

### AC-10: 代码中不存在任何硬编码下载 URL
- **Type**: `rule`
- **Given**: 整个 `internal/**/*.go` 源码 + `cmd/**/*.go`
- **When**: 用 grep 扫描 `https?://`
- **Then**: 仅 `go.mod`、`import path` 注释、测试代码中的 httptest URL (`http://127.0.0.1`)、以及错误信息模板中不应包含真实下载地址；`internal/` 中不应出现 oracle / apache / go.dev / python.org / nodejs.org 的真实 URL 字面量。真实 URL 只能出现在 `registry/*.yaml` 与 E2E / smoke 测试数据中。
- **Pass Condition**: `rg 'https?://' internal cmd` 结果逐一白名单化后 0 可疑项。
- **Evidence**: grep 输出 + 白名单注释（写在 tasks.md 的 evidence 中）。

### AC-11: 下载/安装失败不会残留半安装版本
- **Type**: `rule`
- **Given**: fake registry 返回的 zip 在第 50% 截断（服务端提前关闭连接），或 sha256 故意写错
- **When**: `dvm install jdk@21`
- **Then**: 退出非 0；`runtimes/jdk/21` 目录不存在（或为空但在 init 阶段未创建 —— 严格要求：install 目录直到解压 + bin 自检通过后才 rename 原子落地）；cache/downloads 下临时 `.dvm-dl-*` 被清理。
- **Pass Condition**: `installer_test.go:TestInstall_NoPartialOnFailure` 通过；manual run 验证目录不存在。
- **Evidence**: 单元测试 + smoke 片段。

### AC-12: 开发者与最终用户文档一致性（质量标尺）
- **Type**: `rubric`
- **Dimension**: 新特性可读性与上手成本
- **Scale**: 1-5
- **Anchors**: 1 = 无法理解如何启用 YAML provider；3 = 有代码但 CLI 帮助不完整；5 = `dvm install -h`、`dvm provider -h`、README-TEST.md 升级说明三者一致，给出 3 步内跑通示例
- **Pass Threshold**: >= 4
- **Evidence**: CLI help 文本、示例命令跑通记录。
