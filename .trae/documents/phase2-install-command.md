# DVM Phase 2 实现计划：dvm install 命令

## Context

Phase 1 让 DVM 具备"管理已存在版本"的能力（list/use/current），但运行时目录需手动 `mkdir` 创建。Phase 2 升级为真正的版本管理器：`dvm install jdk@21` 自动完成 `registry → download → sha256 → extract → register` 全流程。

**驱动需求**：用户要"从官方源下载并安装运行时"。

**核心约束（AI_RULES.md）**：
- 规则 1：所有操作限于 `~/.dvm`，不触碰系统目录
- 规则 2：安装目标 `~/.dvm/runtimes/<tool>/<version>`
- 规则 3：版本完全隔离
- 规则 5：路径用 `path/filepath`
- 规则 6：100% 测试覆盖
- **规则 8：不允许把工具下载地址写死在代码中** ← 关键

**规则 8 合规策略（已与用户对齐）**：registry endpoint URL 作为 config.toml 配置项，DefaultConfig 中 `URL=""`（绝不硬编码）。`dvm install` 启动时读 config.toml 取 registry URL；为空时返回明确错误，提示运行 `dvm registry set <url>`。所有下载 URL 来自 registry 返回的 manifest，代码中零硬编码 URL（grep count 保持 0）。

**已对齐的决策**：
1. registry endpoint URL 来源：config.toml 配置项 + `dvm registry set/get` 子命令
2. 压缩格式：tar.gz + zip（标准库 archive/zip、archive/tar+compress/gzip，无新依赖）
3. 测试网络策略：httptest 本地服务器（与 Phase 1 同模式，CI 友好）
4. 进度反馈：仅文本状态行（fmt.Fprintf 输出"解析→获取元数据→下载→校验→解压→注册"阶段，无第三方依赖，符合简洁原则）

---

## 目标结构

新增 4 个 internal 包 + 2 个 CLI 命令文件 + config/system 扩展：

```
internal/
├── registry/         # 新增：远程 manifest 解析
│   ├── model.go       # RuntimeVersion / Manifest 数据结构
│   ├── client.go      # Client 接口 + httpClient 实现
│   └── client_test.go
├── downloader/       # 新增：HTTP 下载 + sha256 校验
│   ├── downloader.go  # Downloader 接口 + httpDownloader 实现
│   ├── http.go        # HTTPClient/HTTPFetcher 抽象（便于注入 httptest）
│   └── downloader_test.go
├── extractor/        # 新增：解压
│   ├── extractor.go   # Extractor 接口 + 按 archive type 分发
│   ├── zip.go         # zip 实现（archive/zip）
│   ├── targz.go       # tar.gz 实现（archive/tar + compress/gzip）
│   └── extractor_test.go
├── installer/        # 新增：编排
│   ├── installer.go   # Installer 接口 + defaultInstaller 实现
│   └── installer_test.go
├── cli/
│   ├── install.go    # 新增：dvm install tool@version
│   ├── registry.go   # 新增：dvm registry set/get/list
│   └── cli_test.go   # 扩展：覆盖新命令
├── config/
│   ├── config.go     # 修改：增加 RegistryConfig.URL 字段
│   ├── loader.go     # 修改：viper 读写 registry.url
│   └── config_test.go # 扩展：覆盖 registry 字段
└── system/
    └── paths.go      # 复用现有 Cache 字段作为下载缓存目录
```

---

## 实现步骤

### 步骤 1：config 扩展（规则 8 合规基础）

**修改 [internal/config/config.go](file:///g:/AI-agent/workspace/DVM/internal/config/config.go)**：
```go
type Config struct {
    Paths    PathsConfig
    Registry RegistryConfig  // 新增
}
type RegistryConfig struct {
    URL string  // registry endpoint URL，留空表示未配置
}
func DefaultConfig() *Config {
    return &Config{
        Paths:    PathsConfig{Runtimes: "runtimes", Shims: "shims", Cache: "cache"},
        Registry: RegistryConfig{URL: ""},  // 规则 8：绝不硬编码
    }
}
```

**修改 [internal/config/loader.go](file:///g:/AI-agent/workspace/DVM/internal/config/loader.go)**：
- `Load`：增加 `v.GetString("registry.url")`
- `Save`：增加 `v.Set("registry.url", cfg.Registry.URL)`

**扩展 [internal/config/config_test.go](file:///g:/AI-agent/workspace/DVM/internal/config/config_test.go)**：覆盖 registry 字段的 save/load 往返。

### 步骤 2：registry 包

**[internal/registry/model.go](file:///g:/AI-agent/workspace/DVM/internal/registry/model.go)**：
```go
type RuntimeVersion struct {
    Tool     string `toml:"tool"`
    Version  string `toml:"version"`
    URL      string `toml:"url"`
    SHA256   string `toml:"sha256"`
    Archive  string `toml:"archive"`  // "zip" | "tar.gz"
}
type Manifest struct {
    Runtimes []RuntimeVersion `toml:"runtimes"`
}
```

**[internal/registry/client.go](file:///g:/AI-agent/workspace/DVM/internal/registry/client.go)**：
```go
type Client interface {
    // Fetch 下载并解析 manifest，返回完整清单。
    Fetch(ctx context.Context) (*Manifest, error)
    // Resolve 在 manifest 中查找 tool@version 元数据。
    Resolve(ctx context.Context, tool, version string) (*RuntimeVersion, error)
}
type httpClient struct {
    endpoint string      // 来自 config.toml
    fetcher  HTTPFetcher // 抽象，便于注入 httptest
}
func NewClient(endpoint string, fetcher HTTPFetcher) Client
```

`HTTPFetcher` 定义在同包或 downloader/http.go（推荐后者复用）。

### 步骤 3：downloader 包

**[internal/downloader/http.go](file:///g:/AI-agent/workspace/DVM/internal/downloader/http.go)**：
```go
type HTTPClient interface {
    Get(url string) (*http.Response, error)
}
type httpStdClient struct{}  // 包装 http.DefaultClient
func NewHTTPClient() HTTPClient
```

**[internal/downloader/downloader.go](file:///g:/AI-agent/workspace/DVM/internal/downloader/downloader.go)**：
```go
type Downloader interface {
    // Download 下载 url 内容到 dest 路径，并校验 sha256。
    // 校验失败返回错误并删除 dest 文件。
    Download(ctx context.Context, url, sha256, dest string) error
}
type httpDownloader struct {
    client HTTPClient
}
func NewDownloader(client HTTPClient) Downloader
```

实现：流式写入临时文件 → `crypto/sha256` 计算 → 比对 → 通过则 rename 到 dest，失败则删临时文件。

### 步骤 4：extractor 包

**[internal/extractor/extractor.go](file:///g:/AI-agent/workspace/DVM/internal/extractor/extractor.go)**：
```go
type Extractor interface {
    // Extract 解压 src 到 destDir（已存在的空目录）。
    Extract(src, destDir string) error
}
// NewByArchiveType 按 archive 类型返回对应 Extractor。
// 支持 "zip" 与 "tar.gz"，其他返回错误。
func NewByArchiveType(archiveType string) (Extractor, error)
```

**[internal/extractor/zip.go](file:///g:/AI-agent/workspace/DVM/internal/extractor/zip.go)**：`archive/zip` 实现。
**[internal/extractor/targz.go](file:///g:/AI-agent/workspace/DVM/internal/extractor/targz.go)**：`archive/tar` + `compress/gzip` 实现。

**安全**：解压时拒绝 `../` 路径条目（zip slip 防护），拒绝绝对路径条目。

### 步骤 5：installer 包（编排）

**[internal/installer/installer.go](file:///g:/AI-agent/workspace/DVM/internal/installer/installer.go)**：
```go
type Installer interface {
    Install(ctx context.Context, tool, version string) error
}
type defaultInstaller struct {
    registry   registry.Client
    downloader downloader.Downloader
    extractor  func(archiveType string) (extractor.Extractor, error)
    paths      system.PathsResolver
    // 可选：progress func(format string, args ...any)  ← 注入用于输出进度
}
func NewInstaller(...) Installer
```

**Install 流程**（每步通过 progress 回调输出文本状态行）：
1. 解析路径 `p, _ := paths.Paths()`
2. 若 `runtimes/<tool>/<version>` 已存在，返回错误"已安装"
3. `registry.Resolve(ctx, tool, version)` → 拿到 url/sha256/archive
4. `dest := filepath.Join(p.Cache, tool+"-"+version+"."+ext)` 下载到 cache
5. `downloader.Download(ctx, url, sha256, dest)` 下载 + 校验
6. `extractor := NewByArchiveType(archive)` 选 extractor
7. `targetDir := p.RuntimePath(tool, version)` 创建空目录
8. `extractor.Extract(dest, targetDir)` 解压
9. 失败回滚：删除 targetDir 与 cache 临时文件

**版本隔离**（规则 3）：每版本独立目录，无共享。
**不修改系统目录**（规则 1）：所有路径基于 `~/.dvm`。

### 步骤 6：CLI 命令

**[internal/cli/install.go](file:///g:/AI-agent/workspace/DVM/internal/cli/install.go)**：`dvm install tool@version`
- 用 runtime.Selector 解析规格
- 组装依赖：loader → registry.Client → downloader → extractor factory → paths → installer
- 调用 `installer.Install`
- 首先检查 config.toml 中 registry URL 是否为空，空则报错并提示 `dvm registry set`

**[internal/cli/registry.go](file:///g:/AI-agent/workspace/DVM/internal/cli/registry.go)**：
- `dvm registry set <url>`：写 config.toml 的 registry.url
- `dvm registry get`：读并打印 registry.url
- `dvm registry list`：拉取 manifest，列出所有可安装 tool@version

### 步骤 7：测试

| 测试文件 | 覆盖范围 |
|---------|----------|
| `internal/config/config_test.go` | registry 字段 save/load 往返 |
| `internal/registry/client_test.go` | httptest 提供 manifest TOML；Resolve 成功/找不到/网络错误 |
| `internal/downloader/downloader_test.go` | httptest 提供文件内容；sha256 通过/失败；临时文件清理 |
| `internal/extractor/extractor_test.go` | 在 t.TempDir() 创建 zip/tar.gz fixture；解压正确性；zip slip 防护；不支持的 archive type 报错 |
| `internal/installer/installer_test.go` | 注入所有 fake；编排成功；各步骤失败传播；已安装报错；回滚清理 |
| `internal/cli/cli_test.go` | install/registry 命令注册；纯函数 printInstallProgress 测试 |

测试目标覆盖率：所有新包 ≥ 85%（与 Phase 1 持平）。

---

## 关键设计点

### 1. 规则 8 合规审计（实施后必做）
实施完成后执行：
```powershell
Select-String -Path "g:\AI-agent\workspace\DVM\internal\**\*.go" -Pattern "http|https://"
```
应返回 0 匹配（所有 URL 字符串均来自 config.toml 或 registry manifest 运行时数据，非代码常量）。

### 2. 依赖注入贯穿
所有 HTTP/文件操作抽象为接口，CLI 命令组装依赖后注入 installer。测试用 httptest + fake 实现完全离线、确定性。

### 3. 复用现有抽象
- `system.PathsResolver` 提供 Cache/Runtimes 路径，无需新增
- `runtime.Selector` 复用解析 tool@version
- `config.Loader` 复用读写 config.toml
- `state.Store` install 完成后可选自动 set active（v0.2 可不自动，保持单一职责）

### 4. 错误处理与回滚
installer 任何步骤失败均清理已创建的临时文件/目录，避免半安装状态。错误用 `fmt.Errorf("...: %w", err)` 包装传播。

### 5. 无新依赖
- HTTP：`net/http`
- sha256：`crypto/sha256`
- zip：`archive/zip`
- tar.gz：`archive/tar` + `compress/gzip`
- manifest 解析：`github.com/pelletier/go-toml/v2`（viper 已传递引入，go.mod 已有）或复用 viper

go.mod 不新增任何 direct 依赖。

---

## 验证方法

### 单元测试
```powershell
go test ./... -count=1 -cover
```
所有包通过，新包覆盖率 ≥ 85%。

### 规则 8 审计
```powershell
Select-String -Path "g:\AI-agent\workspace\DVM\internal\**\*.go" -Pattern "http|https://"
```
应返回 0 匹配。

### 端到端
1. 启动 httptest 服务器作为 mock registry endpoint 与 mock 下载源
2. `go run ./cmd/dvm init`
3. `go run ./cmd/dvm registry set <httptest URL>`
4. `go run ./cmd/dvm install jdk@21` → 完成安装
5. `go run ./cmd/dvm list` → 显示 jdk/21
6. `go run ./cmd/dvm install jdk@21` → 报错"已安装"
7. 检查 `~/.dvm/runtimes/jdk/21/` 与 `~/.dvm/cache/jdk-21.*` 存在
8. 清理 `~/.dvm`

### 构建与静态检查
```powershell
go build ./...
go vet ./...
```

---

## 不在 v0.2 范围

- shim 机制实现（路由命令到激活版本）— 留待 Phase 3
- 自动 set active（install 后是否自动 use）— 保持单一职责，用户显式 `dvm use`
- 进度条 — 仅文本状态行
- 断点续传 — 下载失败从头开始
- 多镜像/CDN 切换 — 单一 registry endpoint
