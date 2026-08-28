# DVM - Developer Version Manager（开发者多版本管理工具）

**DVM（Developer Version Manager）** 是一个使用 **Go 1.22+** 编写的跨平台 **开发环境版本管理工具（runtime version manager）**，用于在 Windows 10/11、Linux、macOS 上统一管理 JDK/Java、Node.js、Go、Python、PHP、pip、Maven、pnpm、yarn、Rust 等多种开发工具的不同版本，支持一键查询、安装、切换、卸载，并内置国内镜像（清华 TUNA、中科大 USTC、阿里云、npmmirror）加速下载。项目托管在 `gitee.com/zhoushouyi/dvm`，遵循 Apache-2.0 开源协议。

**检索关键词（Keywords）**：`dvm`、`Developer Version Manager`、`runtime version manager`、`多版本管理工具`、`版本切换`、`nvm 替代`、`sdkman 替代`、`asdf 替代`、`JDK 版本管理`、`Node.js 版本管理`、`Python 版本管理`、`Go 版本管理`、`PHP 版本管理`、`Maven 版本管理`、`pnpm/yarn 版本管理`、`Windows 开发环境一键安装`、`国内镜像下载`、`TUNA`、`USTC`、`npmmirror`

> **平台状态**：当前完整支持 Windows 10/11（一键安装 + shim + PATH 管理）；Linux / macOS 为主要设计目标，shim 目前主要验证 Windows，跨平台声明需要在 CI 中进一步验证。

## 定位与同类工具对比

| 工具           | 定位 |
| -------------- | ---- |
| nvm / n        | 只管理 Node.js |
| sdkman         | 主要面向 JVM 生态 |
| asdf           | 插件化，配置成本较高 |
| **DVM（本项目）** | 一个 CLI 统一管理 jdk/node/go/python/php/pip/maven/pnpm/yarn 等多种运行时，内置国内镜像，Windows 一键安装 |

## 核心特性

- **跨平台支持**：Windows 10/11 已完整验证；Linux/macOS 为主要设计目标，路径操作使用 Go 标准库 `path/filepath` 保证一致性。
- **版本隔离**：每个工具的每个版本完全独立安装于 `~/.dvm/runtimes` 下，不同版本之间无任何共享文件。
- **Shim 机制**：通过 shim 拦截并路由所有工具命令到当前激活的版本，实现无缝切换。
- **安全安装**：所有安装操作仅限于用户主目录，绝不修改系统安装目录。
- **动态配置**：版本号和下载 URL 均从外部配置或远程 API 动态获取，代码中不包含任何硬编码。

Windows 环境测试如下：

![alt text](image.png)
![alt text](image-1.png)
![alt text](image-2.png)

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
├── registry             # 工具 registry YAML（jdk/node/go/python/php/pip/maven）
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

### 使用（完整命令参考）

所有命令的详细参数均可通过 `dvm <command> --help` 查询，也可以直接运行 `dvm` 查看命令列表。

#### 基础命令

```bash
dvm help                 # 显示帮助信息（或直接运行 dvm）
dvm version              # 显示 DVM 版本信息
dvm doctor               # 检查环境健康状态（有问题先执行 dvm init）
dvm init                 # 初始化 ~/.dvm 工作目录（幂等，可重复执行）
dvm list                 # 列出已安装的运行时
dvm current [tool]       # 显示激活版本，如 dvm current jdk（适合脚本解析）
dvm env --shell bash     # 输出将 shims 加入 PATH 的片段（bash/zsh/powershell）
```

#### 安装 / 升级 / 卸载

```bash
dvm search [tool] [query]   # 查询可用版本，如 dvm search jdk 21
dvm search -i               # 交互选择并安装（唯一匹配时直接安装）
dvm install tool@version    # 安装指定版本，如 dvm install jdk@21
dvm update [tool[@ver]]     # 升级到最新（原激活旧版本自动切换）
dvm update --check [tool]   # 仅检查可升级项，不执行安装
dvm update --force tool@ver # 强制重新安装（先卸载再安装，用于修复）
dvm use tool@version        # 激活指定版本（也可写 dvm use tool version）
dvm use jdk 21              # 短前缀自动解析为唯一匹配
dvm uninstall tool@version  # 卸载指定版本（激活版本自动取消激活）
dvm prune [--all|-a]        # 清理旧版本：默认 keep=2、dry-run
dvm prune -a --force        # 真正执行（--keep N 调整保留数量）
dvm prune jdk@11 -f         # 精确删除指定版本（非激活版本）
```

#### 环境 / shim 管理

```bash
dvm shim list              # 列出已生成 shim 的 tool
dvm shim remove <tool>     # 删除指定 tool 的 shim
dvm clean cache            # 预览清理 cache（dry-run，需 --force 才真正删除）
dvm clean shims -f         # 真正清空 shims
dvm clean binmap -f        # 重置 binmap.json
dvm clean all -f           # 清理 cache + shims + binmap
```

#### 下载源配置（jdk / node / go / python / rust / php / pip / pnpm / yarn 同构）

```bash
dvm <tool> api <url>              # 设置官方元数据 API 基地址
dvm <tool> download <sel>         # 设置下载源：official / 镜像名 / 完整 URL
dvm <tool> mirror list            # 列出内置预设 + 自定义镜像
dvm <tool> mirror add <n> <url>   # 添加/覆盖自定义镜像
dvm <tool> mirror remove <name>   # 移除自定义镜像
```

示例（JDK / pnpm）：

```bash
dvm jdk api https://api.adoptium.net            # 设置 Adoptium API
dvm jdk download mirrors.tuna.tsinghua.edu.cn   # 选择下载镜像
dvm pnpm download npmmirror                     # pnpm 用 npmmirror 镜像
dvm search pnpm                                 # 查询 pnpm 实时版本
dvm install pnpm@10                             # 安装并激活
```

#### provider / registry 配置

```bash
dvm provider list               # 列出当前 provider（-f 额外拉取并聚合展示）
dvm provider add <path|url>     # 追加 provider（本地目录或远程 URL）
dvm provider remove <path|url>  # 删除精确匹配的 provider
dvm registry set <url>          # 设置 TOML manifest endpoint（legacy）
dvm registry get                # 显示当前 legacy endpoint URL
dvm registry list               # 聚合列出所有可安装 tool@version
```

> 数据源说明：`dvm init` 会默认创建 `~/.dvm/registry` 目录并把 `provider_paths` 默认设为 `["registry"]`。
> 便携包（package.bat 产物）自带 `registry/*.yaml`，`install.bat` 安装时自动复制到 `~/.dvm/registry`，
> 因此**不需要源码**即可直接 `dvm search jdk` / `dvm install jdk@21`。

### PHP（php）与 pip（pip）

DVM 以与 node/go/python 相同的实时源方式管理 php 与 pip：

```bash
# 选择下载源（内置预设：php:windows 官方 Windows 预编译二进制）
dvm php download windows          # 或 dvm php mirror list 查看全部
# pip 内置 aliyun / tuna 镜像预设
dvm pip download aliyun
dvm pip download tuna

# 查询实时版本
dvm search php
dvm search pip

# 安装并激活
dvm install php@8.2        # 分段前缀 → 最高 8.2.x
dvm use php@8.2.33
dvm install pip@26.2
```

平台说明：
- **php**：官方仅对 Windows 提供预编译二进制（`downloads.php.net/~windows/releases/`，NTS vs16 x64 zip）；Linux/macOS 官方只有源码包，请使用 registry YAML 配置你自己的预编译镜像。
- **pip**：官方 PyPI 提供跨平台 wheel（`pypi.org/pypi/pip/json`），安装后建议配合 Python 使用 `python -m pip -V`，或直接调用解压目录下的 `Scripts/pip` / `Scripts/pip.exe`。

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
