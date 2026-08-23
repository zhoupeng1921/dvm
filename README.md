# DVM - Developer Version Manager

DVM（Developer Version Manager）是一个开发环境版本管理工具，使用 Go 1.22+ 编写，用于统一管理多种开发工具的不同版本。

> **平台状态**：当前完整支持 **Windows 10/11**（一键安装 + shim + PATH 管理）；**Linux / macOS 为主要设计目标**，shim 目前主要验证 Windows，跨平台声明需要在 CI 中进一步验证。

## 核心特性

- **跨平台支持**：Windows 10/11 已完整验证；Linux/macOS 为主要设计目标，路径操作使用 Go 标准库 `path/filepath` 保证一致性。
- **版本隔离**：每个工具的每个版本完全独立安装于 `~/.dvm/runtimes` 下，不同版本之间无任何共享文件。
- **Shim 机制**：通过 shim 拦截并路由所有工具命令到当前激活的版本，实现无缝切换。
- **安全安装**：所有安装操作仅限于用户主目录，绝不修改系统安装目录。
- **动态配置**：版本号和下载 URL 均从外部配置或远程 API 动态获取，代码中不包含任何硬编码。

## 项目结构

```
dvm
│
├── README.md            # 项目说明文档
├── AI_RULES.md          # AI 开发规则（强制执行）
├── docs
│   └── architecture.md # 架构设计文档
├── cmd                  # CLI 入口点
│   └── dvm
│       └── main.go
├── internal             # 核心业务逻辑（私有包）
├── registry             # 工具 registry YAML（jdk/node/go/python/maven）
├── artifacts            # 一键安装/卸载脚本（install.bat 等）
├── verify.ps1           # 一键验证（go vet + URL 审计 + go test）
└── go.mod               # Go 模块定义
```

## 快速开始

### 验证（提交前建议执行）

```powershell
.\verify.ps1          # go vet + 硬编码 URL 审计 + go test ./...
.\verify.ps1 -NoTest  # 只跑 vet 与审计
```

### 构建

```bash
go build -o dvm ./cmd/dvm
```

### 使用

```bash
dvm help          # 显示帮助信息
dvm version       # 显示版本信息
dvm doctor        # 检查环境健康状态
dvm init          # 初始化 ~/.dvm 工作目录
dvm list          # 列出已安装的运行时

dvm search jdk    # 查询可用版本
dvm install jdk@21
dvm use jdk@21    # 激活（新开终端生效）
```

### Node.js 工具链（node / npm / pnpm / yarn）

npm 随 Node 官方发行包自带（安装 `node` 后 `npm` / `npx` 直接可用），无需单独安装。

pnpm / yarn 作为独立工具由 DVM 管理：

```bash
# 先选择下载镜像（内置 npmmirror / official 等国内源预设）
dvm pnpm download npmmirror    # 或用 dvm pnpm mirror list 查看全部镜像
dvm yarn download npmmirror

# 查询实时版本（从 npm registry / npmmirror 拉取）
dvm search pnpm
dvm search yarn

# 安装并激活指定版本（前缀匹配）
dvm install pnpm@10
dvm install yarn@4
dvm use pnpm@10

# 每个工具独立版本隔离，可自由组合
#   node@22 + pnpm@10 + yarn@4
```

全部命令：`dvm pnpm api|download|mirror`、`dvm yarn api|download|mirror`（与 `dvm node/go/python/rust` 同构）。

## 设计原则

1. **简洁性**：代码力求简洁，避免不必要的复杂性。
2. **可测试性**：采用依赖注入，避免全局状态，所有核心业务逻辑基于接口优先设计。
3. **模块化**：组件之间职责清晰分离，接口定义与具体实现分离。
4. **可验证性**：新增功能必须带对应测试；提交前建议运行 .\\verify.ps1。

## 提交规范

提交信息必须遵循格式：`type: description`

- `feat`：新功能
- `fix`：缺陷修复
- `refactor`：代码重构
- `test`：测试相关变更

## 许可证

详见项目根目录 LICENSE 文件。
