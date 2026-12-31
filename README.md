# DVM — 开发环境多版本管理工具

[![CI](https://github.com/zhoupeng1921/dvm/actions/workflows/ci.yml/badge.svg)](https://github.com/zhoupeng1921/dvm/actions/workflows/ci.yml)
[![Go](https://img.shields.io/badge/Go-1.23%2B-00ADD8?logo=go&logoColor=white)](https://go.dev/)
[![License](https://img.shields.io/badge/license-Apache--2.0-blue.svg)](LICENSE)
[![Platform](https://img.shields.io/badge/platform-Windows%2010%2F11-0078D4?logo=windows&logoColor=white)](#平台状态)

**简体中文** | [English](README.en.md)

主仓库：[Gitee](https://gitee.com/zhoushouyi/dvm) · GitHub 镜像：[zhoupeng1921/dvm](https://github.com/zhoupeng1921/dvm)（每 30 分钟自动同步）

## 支持的工具（完整清单）

DVM 开箱即用支持以下 **11 种工具**。表中「工具名」就是命令里使用的名字（如 `dvm install jdk@21`、`dvm current maven`）：

| 工具名 | 管理内容 / 主要命令 | 版本来源（默认） | 内置下载源（官方 + 国内镜像） |
| --- | --- | --- | --- |
| `jdk` | Java 开发工具包（`java`、`javac`、`jar` 等） | Adoptium Temurin 实时 API；可选 Oracle JDK CDN | 官方 Adoptium；清华 TUNA、Oracle CDN |
| `maven` | Apache Maven（`mvn`、`mvnDebug`），运行时使用当前激活的 `jdk` | Apache 官方 dlcdn 目录动态发现版本 | 官方 dlcdn；阿里云、清华 TUNA、华为云（华为云保留全部历史版本） |
| `node` | Node.js（`node`、`npm`、`npx`） | nodejs.org 实时索引 | 官方 nodejs.org；清华 TUNA、阿里云 |
| `go` | Go 工具链（`go`、`gofmt`） | go.dev/dl 实时索引 | 官方 go.dev；阿里云、中科大 USTC |
| `python` | CPython（`python`、`pip` 等） | python.org/ftp/python 实时索引 | 官方 python.org；清华 TUNA |
| `rust` | Rust 工具链（`rustc`、`cargo` 等） | static.rust-lang.org/dist 实时索引 | 官方 static.rust-lang.org；中科大 USTC |
| `php` | PHP（`php` 等） | windows.php.net 实时索引 | 官方源（可自定义镜像） |
| `pip` | Python 包管理器 `pip` | PyPI JSON API 实时索引 | 官方 PyPI；阿里云、清华 TUNA |
| `uv` | uv（Python 包 / 环境管理器） | GitHub Releases 实时索引 | 官方 GitHub；默认走 gh-proxy 加速（可切回 official） |
| `yarn` | Yarn 包管理器（JS 脚本，依赖 `node`） | npm registry 实时索引 | 官方 npm registry；npmmirror（淘宝） |
| `pnpm` | pnpm 包管理器（JS 脚本，依赖 `node`） | npm registry 实时索引 | 官方 npm registry；npmmirror（淘宝） |

说明：

- **工具名规则**：Java 用 `jdk`（不是 `java`）；Maven 用 `maven`。`npm` / `npx` 随 `node` 版本自带，不单独管理；`mvn` 使用当前激活的 `jdk`。
- **下载源含义**：这里管理的是「工具自身的安装包从哪下载」，不是依赖仓库镜像（例如 Maven 的 `settings.xml` 仓库镜像、npm/pip 的依赖源不在 DVM 管理范围）。
- **切换下载源**：Web 控制台的「下载源」下拉框，或 CLI 的 `dvm <tool> download <official|镜像名|URL>`、`dvm <tool> mirror list`（`jdk` 用 `dvm jdk ...`；其余工具均同构支持）。
- **未列出的工具**：没有内置实时源 / 镜像预设（例如 .NET、Ruby、Deno 等），可用 `dvm provider add` 接入自定义 YAML provider，但不在开箱即用范围内。
- **平台**：Windows 10/11 已完整验证（一键安装 + shim + PATH）；Linux/macOS 为主要设计目标，shim 目前主要在 Windows 验证。

## 最简单的用法（3 步）

1. **下载安装包**：[dist/dvm-v0.2.0-windows-amd64.zip](dist/dvm-v0.2.0-windows-amd64.zip)（Gitee 打开后点「下载」，约 7.4 MB）
2. **解压后双击 `install.bat`**
3. **新开一个终端，执行 `dvm ui`**，浏览器里点鼠标即可完成安装 / 切换 / 移除 / 下载源 / 更新 / 清理 / 诊断

> `install.bat` 会自动完成 PATH 写入、registry 复制与 `dvm init`（无需管理员权限，无需手动做其他操作），安装前还会自动校验 `dvm.exe` 的 SHA256（不匹配会中止）。  
> 装完可执行 `dvm version` 确认版本与 commit（版本号相同也能区分新包与旧包）；以后更新 DVM 自身只需 `dvm self-update`。

![启动 dvm ui](ui-start.png)

![DVM 控制台主界面（含项目卡片、已安装运行时、安装新版本）](ui-console.jpg)

### 演示

![DVM 演示：启动控制台、新增项目、切换、绑定目录、安装新版本](docs/demo.gif)

右栏「安装新版本」支持**版本搜索**（输入版本号 / 前缀即时过滤，如 python 输入 `3.1`）：

![版本搜索](ui-search.jpg)

---

## 这是什么

**DVM（Developer Version Manager）** 是一个使用 **Go 1.22+** 编写的跨平台 **开发环境版本管理工具（runtime version manager）**，用于在 Windows 10/11、Linux、macOS 上统一管理开发工具的不同版本，支持一键查询、安装、切换、卸载，并内置国内镜像（清华 TUNA、中科大 USTC、阿里云、华为云、npmmirror 等）加速下载。项目托管在 `gitee.com/zhoushouyi/dvm`，遵循 Apache-2.0 开源协议。

**内置支持 11 种工具**：`jdk`、`maven`、`node`、`go`、`python`、`rust`、`php`、`pip`、`uv`、`yarn`、`pnpm`（完整清单见文首「支持的工具」）。

**检索关键词（Keywords）**：`dvm`、`Developer Version Manager`、`runtime version manager`、`多版本管理工具`、`版本切换`、`nvm 替代`、`sdkman 替代`、`asdf 替代`、`JDK 版本管理`、`Node.js 版本管理`、`Python 版本管理`、`Go 版本管理`、`PHP 版本管理`、`Maven 版本管理`、`pnpm/yarn 版本管理`、`Windows 开发环境一键安装`、`国内镜像下载`、`TUNA`、`USTC`、`npmmirror`

> **平台状态**：当前完整支持 Windows 10/11（一键安装 + shim + PATH 管理）；Linux / macOS 为主要设计目标，shim 目前主要验证 Windows，跨平台声明需要在 CI 中进一步验证。

> **最新玩法（推荐先读）**：《[DVM 最新玩法：一条命令打开本地 Web 控制台，多版本全鼠标管理](docs/ARTICLE-LATEST.md)》——从直接下载到 Web 控制台、维护中心、CLI 速查一篇文章看完。旧版 CLI 介绍（CSDN）见：<https://blog.csdn.net/qq_23975117/article/details/164629257?spm=1011.2124.3001.6209>

## 本地 Web 控制台（dvm ui）

```bash
dvm ui                        # 启动本地控制台（随机端口 + 自动打开浏览器）
dvm ui --no-open              # 只打印访问链接，不自动打开浏览器
dvm ui --addr 127.0.0.1:7878  # 指定监听地址
```

界面只监听本机回环地址（默认 `127.0.0.1` 随机端口），启动链接自带一次性 token：
未带 token 访问页面会返回 403，调用 API 会返回 401，请复制命令行输出的完整链接打开。
页面与 CLI 读写同一套 `~/.dvm` 数据（`config.toml` / `state.json` / `binmap.json` / `runtimes/`），
按 `Ctrl+C` 或关闭终端即停止服务。

维护中心（页面底部，默认折叠，点标题行「展开 ▾」打开）——环境诊断 doctor / 更新 update / 清理旧版本 prune / 清理缓存 clean（清理类先预览再确认）：

![DVM 维护中心](ui-maintenance.jpg)

**页面操作指南**

1. **顶栏与统计卡**
   - 顶栏显示 `DVM_HOME` 根目录；统计卡展示已安装工具数、版本数、已激活数、可安装工具数。
   - 启动或刷新时若发现"幽灵激活项"（`state.json` 激活的版本目录已不存在），会自动清除该激活项并弹出提示。

   **项目（页面顶部卡片）**
   - 每个项目 = 一组工具版本（如 `my-web = node@22.20.0 jdk@21.0.10`），存于 `~/.dvm/groups.json`。
   - **新增项目**：点右上「＋ 新增项目」→ 填项目名 → 选「工具 + 版本」后点「＋ 添加到项目」，逐个加入需要的工具（已添加的显示为标签，可点 × 移除）→ 保存项目。不会一次把所有工具全部铺开。
   - **切换**：点项目卡片上的「切换」，项目内所有工具一次性生效，**全局生效**（等价 `dvm project use <项目名>`）；垃圾桶删除项目。
   - **按目录自动切换**：点项目卡片「绑定到目录…」，在弹出的路径框中填/选项目文件夹（默认填入 `dvm ui` 启动目录，可改成任意已存在的目录），会在该目录写入 `.dvm.toml`（`group = 项目名`）；之后进入该目录（或子目录）执行 node / java 等命令自动使用该项目的版本，不影响其他目录。若绑定的是当前目录，卡片显示「已绑定当前目录」和「取消绑定」按钮，上方蓝色「项目配置」横幅展示当前目录绑定及解析结果。

2. **左栏「已安装的运行时」**
   - 顶部输入框按工具 / 版本过滤；「刷新」重新扫描 `~/.dvm/runtimes`。
   - 每个版本右侧：「切换」= 激活该版本（等价 `dvm use`）；垃圾桶按钮 = 移除该版本（先弹确认框）。
   - 移除当前激活版本会自动取消激活；该工具已无其他版本时连带清理 binmap 与 shim。
   - **真实版本**：页面会自动执行 `java -version` / `mvn -v` / `go version` / `node -v` / `python --version` / `php -v`，把实际输出直接显示在对应工具卡片头部下方（如 `go version · go version go1.27.5 windows/amd64`，失败标红并给出原因）；右上角「检查版本」可重新执行，切换 / 安装 / 移除后会自动刷新。

3. **右栏「安装新版本」**
   - 选择工具（记住上次选择；工具列表仅本地 provider 扫描 + 已配置实时源，不联网不卡顿）；**默认展示最新的 10 个版本**，输入版本信息即实时搜索：`11` 列出 11.x、`3.9` 列出 3.9.x、`>=11` 筛选不低于 11、只记得片段（如 `29`）按包含匹配，清空恢复最新 10 个；点击下方版本标签可快速填入。
   - 「下载源」下拉按工具列出官方源与内置国内镜像（如 jdk 的 TUNA / Oracle CDN、maven 的阿里云 / 清华 / 华为云、go 的阿里云 / 中科大、python 的 TUNA、uv 的 gh-proxy 等），选择后立即写入 `~/.dvm/config.toml`（与 `dvm <tool> download` 等价）。maven 的版本列表会按当前下载源动态发现（官方源为当前版本，华为云包含历史版本）。
   - 点「安装」后日志区实时输出进度与百分比；进行中可点「取消安装」中断下载；镜像安装失败会自动改回官方源重试一次；完成后自动刷新左侧列表。

4. **维护中心（页面底部，默认折叠，点标题行「展开 ▾」打开；4 张卡片）**
   - **环境诊断 doctor**：点「运行诊断」检查 `~/.dvm` 根目录、runtimes / shims / cache 目录与 `config.toml`，逐项显示 `[OK]` / `[FAIL]`（等价 `dvm doctor`）。
   - **更新 update**：
     - 点「检查可升级」扫描已安装工具并对比 registry 最新版本，列出 `工具 · 已安装 → 最新`，每行点「升级」即可（等价 `dvm update <tool>`）；
     - 也可手动输入 `工具`（升到最新）或 `工具@版本`（升级 / 降级到指定版本），勾选「强制重装」等价于 `dvm update --force`；
     - 任务日志在卡片下方的 `update log` 终端实时输出（SSE），完成后自动刷新列表并重新检查更新。
   - **清理旧版本 prune**：选择范围（全部工具或单个工具）与保留数量（默认 2），先点「预览」查看"将被清理 / 保留"清单（激活版本始终保留），确认无误后点「确认清理」才真正卸载；改动范围或数量后预览自动失效，需要重新预览（等价 `dvm prune` 的 dry-run → `--force`）。
   - **清理缓存 / 文件 clean**：目标可选 `cache`（下载缓存）、`shims`（全部 shim）、`binmap`（重置命令映射）、`all`（三者合并）；同样先「预览」再「确认清理」。清空 shim / binmap 后执行一次 `dvm use <tool>@<版本>` 即可重新生成（等价 `dvm clean <target>` 的 dry-run → `--force`）。

> 提示：页面上的所有写操作都与对应 CLI 命令完全等价（doctor / install / use / uninstall / update / prune / clean），可随时在 CLI 与页面之间混合使用。

## 定位与同类工具对比

| 工具           | 定位 |
| -------------- | ---- |
| nvm / n        | 只管理 Node.js |
| sdkman         | 主要面向 JVM 生态 |
| asdf           | 插件化，配置成本较高 |
| **DVM（本项目）** | 一个 CLI / Web 控制台统一管理 jdk/maven/node/go/python/rust/php/pip/uv/yarn/pnpm 共 11 种工具，内置国内镜像，Windows 一键安装 |

## 核心特性

- **跨平台支持**：Windows 10/11 已完整验证；Linux/macOS 为主要设计目标，路径操作使用 Go 标准库 `path/filepath` 保证一致性。
- **版本隔离**：每个工具的每个版本完全独立安装于 `~/.dvm/runtimes` 下，不同版本之间无任何共享文件。
- **Shim 机制**：通过 shim 拦截并路由所有工具命令到当前激活的版本，实现无缝切换。
- **安全安装**：所有安装操作仅限于用户主目录，绝不修改系统安装目录。
- **动态配置**：版本号和下载 URL 均从外部配置或远程 API 动态获取，代码中不包含任何硬编码。
- **本地 Web 控制台**：`dvm ui` 启动的浏览器页面覆盖安装 / 切换 / 移除 / 下载源 / 更新 / 清理 / 诊断等常用操作，安装与更新实时输出进度、可取消。
- **Shim 硬链接瘦身**：同卷 shim 默认硬链接到 `dvm.exe`（N 个 shim 只占一份体积），旧的整份副本会在下次 `use` / `install` 时自动迁移为硬链接。
- **分组与按项目切换**：把 node / jdk 等多个工具版本存为命名分组（`~/.dvm/groups.json`），`dvm group use <组名>` 一键切换；项目根目录放 `.dvm.toml`（引用 group 和/或直接写 `[tools]`），shim 执行命令时自动从当前目录向上查找并优先使用项目版本，进入项目即自动切换，`dvm current` / `dvm list` 同样显示项目生效版本与来源。
- **状态自愈**：`state.json` 中指向已不存在目录的"幽灵激活项"会在 `dvm ui` 启动或刷新时自动清除并给出提示。
- **下载稳健性**：下载自动重试（瞬态网络错误 / 5xx，最多 3 次），页面可随时取消；选了国内镜像失败时会自动回退官方源重试一次。
- **校验与自更新**：发布包附带 `SHA256SUMS.txt` 与 `latest.json`；`install.bat` 安装前校验 `dvm.exe` 的 SHA256；`dvm self-update` 拉取最新发布清单、SHA256 校验后原子替换 `dvm.exe`（旧版保留为 `.old` 便于回退，失败自动回滚）并重链 shim 硬链接。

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
│   ├── app              # 应用服务层（CLI 与 Web UI 共用同一套业务动作）
│   ├── ui               # dvm ui 本地 Web 服务 + 内嵌单页控制台
│   └── ...
├── registry             # 工具 registry YAML（jdk/maven/node/go/python/php/pip/uv；其余走实时源）
├── tests                # 离线冒烟 / 本地假 registry E2E 脚本与说明
├── artifacts            # 一键安装/卸载脚本（install.bat 等）
├── verify.ps1           # 一键验证（go vet + URL 审计 + go test）
└── go.mod               # Go 模块定义
```

## 安装与构建

### 直接下载（免构建）

- [dist/dvm-v0.2.0-windows-amd64.zip](dist/dvm-v0.2.0-windows-amd64.zip) — 约 7.4 MB，内含 `dvm.exe`、`install.bat` / `uninstall.bat`、`registry/*.yaml`、`COMMANDS.md`
- 校验 zip 完整性：把 `Get-FileHash .\dvm-v0.2.0-windows-amd64.zip -Algorithm SHA256`（或 `certutil -hashfile dvm-v0.2.0-windows-amd64.zip SHA256`）的输出与 [dist/SHA256SUMS.txt](dist/SHA256SUMS.txt) 对比；`install.bat` 安装时还会自动校验包内 `dvm.exe` 的 SHA256，不匹配直接中止
- 绕过 `install.bat` 直接运行 `dvm.exe` 时，才需要手动把安装目录和 `%USERPROFILE%\.dvm\shims` 加入 PATH（`install.bat` 会自动写入）
- 卸载：运行包里的 `uninstall.bat`

Gitee 上打开 `dist/dvm-v0.2.0-windows-amd64.zip` 后点「下载」即可：

![Gitee 直接下载发布包](gitee-download.png)

### 验证（提交前建议执行）

```powershell
.\verify.ps1          # go vet + 硬编码 URL 审计 + go test ./...
.\verify.ps1 -NoTest  # 只跑 vet 与审计
.\build.ps1 -Smoke -E2E   # 构建并运行离线冒烟 + 本地假 registry E2E（脚本位于 tests/，说明见 tests/README-TEST.md）
```

### 构建

```bash
go build -o dvm ./cmd/dvm
```

### 使用（完整命令参考）

所有命令的详细参数均可通过 `dvm <command> --help` 查询，也可以直接运行 `dvm` 查看命令列表。

Windows 命令行实测截图（`dvm list` / `dvm use` / `dvm search`）：

![dvm list](image.png)
![dvm use + dvm current](image-1.png)
![dvm search](image-2.png)

#### 基础命令

```bash
dvm help                 # 显示帮助信息（或直接运行 dvm）
dvm version              # 显示 DVM 版本号 + git commit + 构建时间（确认当前 dvm.exe 是哪次构建，替换新包后可先跑它）
dvm doctor               # 检查环境健康状态（有问题先执行 dvm init）
dvm init                 # 初始化 ~/.dvm 工作目录（幂等，可重复执行）
dvm list                 # 列出已安装的运行时
dvm current [tool]       # 显示激活版本，如 dvm current jdk（适合脚本解析）
dvm env --shell bash     # 输出将 shims 加入 PATH 的片段（bash/zsh/powershell）
```

#### 检查当前各工具真实版本（jdk / maven / go 等）

分两层核对：先看 DVM 记录的已安装 / 激活版本，再看经由 shim 实际生效的版本（建议两步都跑一遍）：

```bash
# 1) DVM 层面：已安装了什么、当前激活哪个
dvm list                 # 所有已安装版本（* 标记当前激活）
dvm current jdk          # 当前激活的 jdk 版本（可换成 maven / go / node / python / php / pnpm / yarn）
dvm shim list            # 已生成 shim 的工具

# 2) 实际生效版本：通过 ~/.dvm/shims 路由到的真实程序
java -version            # jdk（javac -version 一并确认）
mvn -v                   # maven（首行同时显示所用的 Java 版本，可顺手确认 JAVA_HOME 是否走了 shim）
go version               # go
node -v                  # node（npm -v 一并确认）
python --version         # python
php -v                   # php
pnpm -v                  # pnpm
yarn -v                  # yarn
```

> 若 `java -version` / `mvn -v` / `go version` 显示的还是系统旧版本，说明 `~/.dvm/shims` 没有排在 PATH 最前面：
> 用 `dvm env --shell powershell`（或 bash / zsh）查看应加入的 PATH 片段；
> Windows 下可用 `where java`（PowerShell：`Get-Command java`）确认实际命中的是 `~/.dvm\shims\java.exe`。
> 若 `dvm current jdk` 显示已激活但命令找不到目录，启动一次 `dvm ui` 或重新 `dvm use jdk@<版本>` 即可自愈/重建 shim。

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

#### 项目 = 工具版本组合，按项目切换（project）

最直观的用法：**新增项目（选工具 + 指定版本）→ 切换 / 绑定目录**。

```bash
dvm project add my-web node@22 jdk@21   # 新增项目：选择工具并指定版本（版本可写前缀，解析为已安装最高匹配）
dvm project list                        # 查看所有项目（匹配当前全局激活的标 [当前]）
dvm project use my-web                  # 切换到该项目：项目内所有工具一次性切换
dvm project bind my-web                 # 绑定当前目录：写入 .dvm.toml，进入目录自动使用该项目
dvm project bind my-web --dir D:\code\web  # 绑定到指定项目目录
dvm project unbind                      # 取消当前目录的项目绑定（无 [tools] 时删除 .dvm.toml）
dvm project remove my-web               # 删除项目
```

也可以直接在当前目录生成/查看配置文件：

```bash
dvm project init --group my-web         # 在当前目录 .dvm.toml 引用项目 my-web
dvm project init node@18 jdk@21         # 直接指定工具版本
dvm project init                        # 把当前已激活的整套版本写入 .dvm.toml
dvm project show                        # 查看当前目录向上找到的 .dvm.toml 与生效版本
```

等价别名：`dvm group create/list/use/remove/save`（与 `project add/list/use/remove` 共享 `~/.dvm/groups.json`；`dvm group save <name>` 可把当前已激活的整套版本保存为项目）。

`.dvm.toml` 示例（放在项目根目录，提交进仓库即可团队共享）：

```toml
group = "my-web"      # 可选：引用 ~/.dvm/groups.json 中的项目

[tools]               # 可选：直接指定版本，优先级高于 group 同名工具
node = "18"
jdk = "21"
```

生效优先级（逐工具）：项目 `[tools]` > 项目引用的 group > 全局 `state.json`。  
shim 每次执行命令时从当前目录逐级向上查找最近的 `.dvm.toml`，命中即优先使用项目版本；  
项目指定的版本未安装时回退全局激活版本并在 stderr 提示；项目文件损坏时忽略并回退全局。`dvm current` / `dvm list` 会显示项目生效版本及来源（`project` / `group:<名>`）。

#### 更新 DVM 自身（self-update）

```bash
dvm self-update              # 检查并更新到最新发布版本（SHA256 校验 + 原子替换 + 重链 shim）
dvm self-update --check      # 只检查是否有新版本，不下载不替换
dvm self-update --force      # 即使已是同一构建也强制重新下载替换
dvm self-update --url <清单地址>   # 临时指定发布清单（默认见 config.toml 的 registry.self_update_url）
```

> 默认清单地址为 `https://gitee.com/zhoushouyi/dvm/raw/master/dist/latest.json`（记录 version / commit / buildTime / zip 地址 / sha256），可在 `~/.dvm/config.toml` 的 `[registry]` 下用 `self_update_url` 覆盖。  
> 更新前后可用 `dvm version` 对照 commit；旧二进制保留在 `dvm.exe.old`（仍被旧进程占用时保留到退出后，可手动删除）。

#### 本地 Web 界面（dvm ui）

```bash
dvm ui                        # 启动本地控制台（随机端口 + 自动打开浏览器）
dvm ui --no-open              # 只打印访问链接，不自动打开浏览器
dvm ui --addr 127.0.0.1:7878  # 指定监听地址
```

页面能做什么、怎么点，见 **[本地 Web 控制台（dvm ui）](#本地-web-控制台dvm-ui)**。

#### 环境 / shim 管理

```bash
dvm shim list              # 列出已生成 shim 的 tool
dvm shim remove <tool>     # 删除指定 tool 的 shim
dvm clean cache            # 预览清理 cache（dry-run，需 --force 才真正删除）
dvm clean shims -f         # 真正清空 shims
dvm clean binmap -f        # 重置 binmap.json
dvm clean all -f           # 清理 cache + shims + binmap
```

#### 下载源配置（全部 11 种工具同构：jdk 用 `dvm jdk ...`，其余用各自工具名）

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
- **pip**：官方 PyPI 提供跨平台 wheel（`pypi.org/pypi/pip/json`，并带 `digests.sha256` 校验）。wheel 解压后只有 `pip/` 包、没有可执行入口（不存在 `Scripts/pip.exe`），安装后请配合 Python 使用 `python -m pip -V`，或将安装目录（`~/.dvm/runtimes/pip/<版本>`）加入 `PYTHONPATH` 后运行 `python -m pip`。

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

## 仓库同步（Gitee → GitHub）

Gitee 是主仓库，GitHub 只作为镜像：`.github/workflows/sync-from-gitee.yml` 每 30 分钟运行一次，抓取 Gitee 的 `master` 和所有 tag，仅做 fast-forward 推送到 GitHub 默认分支；也可以在 GitHub Actions 页面手动点 **Run workflow** 立即同步。若 GitHub 分支上存在 Gitee 没有的提交，任务会停止并报错，不会强行覆盖。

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

详见项目根目录 LICENSE 文件（Apache-2.0）。变更记录见 [CHANGELOG.md](CHANGELOG.md)，英文文档见 [README.en.md](README.en.md)。
