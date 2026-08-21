# DVM 架构设计文档

## 1. 概述

DVM（Developer Version Manager）是一个跨平台的开发环境版本管理工具，使用 Go 1.22+ 编写。其核心目标是让开发者能够在 Windows 10/11、Linux 和 macOS 上统一管理多种开发工具（如 Node.js、Python、Go 等）的多个版本，并实现版本间的无缝切换。

## 2. 设计目标

| 目标         | 说明                                                                 |
| ------------ | ------------------------------------------------------------------- |
| 跨平台兼容   | 在 Windows 10/11、Linux 和 macOS 上行为一致，路径操作使用 `path/filepath` |
| 版本隔离     | 每个工具的每个版本完全独立，不同版本之间无任何共享文件             |
| 安全安装     | 所有安装仅限用户主目录（`~/.dvm/runtimes`），不触碰系统目录        |
| Shim 路由    | 通过 shim 机制拦截并路由命令到当前激活版本                         |
| 动态配置     | 版本号与下载 URL 从外部配置或远程 API 动态获取，无硬编码            |
| 可测试性     | 接口优先设计，依赖注入，避免全局状态，100% 测试覆盖                |

## 3. 目录结构

```
dvm
│
├── cmd/                  # CLI 入口点
│   └── dvm/
│       └── main.go       # 命令解析与分发，不含业务逻辑
│
├── internal/             # 核心业务逻辑（私有包）
│   ├── config/           # 配置管理（动态版本与 URL 来源）
│   ├── downloader/       # 下载器实现
│   ├── installer/        # 安装器实现
│   ├── shim/             # Shim 机制实现
│   ├── version/          # 版本解析与管理
│   └── home/             # 跨平台主目录解析
│
├── pkg/                  # 可复用公共组件（公开包）
│   ├── pathutil/         # 跨平台路径工具
│   └── shim/             # Shim 公共接口
│
├── tests/                # 集成测试与端到端测试
│
└── docs/                 # 架构与设计文档
```

## 4. 核心组件

### 4.1 主目录解析

跨平台解析用户主目录，作为所有安装路径的根。所有路径拼接使用 `path/filepath`，不硬编码路径分隔符。

### 4.2 配置管理

从外部配置文件或远程 API 动态获取：
- 工具支持的版本列表
- 各版本对应的下载 URL
- 校验信息

**禁止硬编码**任何版本号或下载 URL。

### 4.3 下载器

负责从动态获取的 URL 下载工具发行包，支持校验完整性。

### 4.4 安装器

将下载的工具安装到 `~/.dvm/runtimes/<tool>/<version>/` 下，保证：
- 版本完全隔离，不共享文件
- 仅在用户主目录下操作

### 4.5 Shim 机制

在 PATH 中放置 shim 可执行文件，拦截对被管理工具的调用，路由到当前激活版本对应的实际二进制。

## 5. 接口优先设计

所有核心业务逻辑先定义接口，再提供具体实现：

```
// 示例接口定义（位于 internal 或 pkg 中对应包）
type Downloader interface {
    Download(ctx context.Context, url string) (io.ReadCloser, error)
}

type Installer interface {
    Install(tool, version string) error
}

type VersionResolver interface {
    Resolve(tool string) ([]string, error)
}
```

具体实现通过依赖注入传入使用方，避免全局状态，便于测试时替换为 mock。

## 6. 测试策略

- 单元测试：与实现文件同目录，`*_test.go` 命名，覆盖所有业务逻辑。
- 集成测试：置于 `tests/` 目录，覆盖跨组件交互。
- 覆盖率：所有新增功能必须达到 100% 测试覆盖。

## 7. 提交规范

提交信息格式：`type: description`

| type       | 说明         |
| ---------- | ------------ |
| `feat`     | 新功能       |
| `fix`      | 缺陷修复     |
| `refactor` | 代码重构     |
| `test`     | 测试相关变更 |
