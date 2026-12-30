# DVM 命令参考（COMMANDS.md）

DVM（Developer Version Manager）是一个开发环境版本管理工具，内置支持 11 种工具：
**jdk / maven / node / go / python / rust / php / pip / uv / yarn / pnpm**，
每个工具可安装、切换、卸载多个独立版本。

本文件与 README.md 同步维护，打包时由 package.ps1 放入 zip 根目录（COMMANDS.md）。

---

## 支持的工具（完整清单）

| 工具名 | 管理内容 / 主要命令 | 版本来源（默认） | 内置下载源（官方 + 国内镜像） |
| --- | --- | --- | --- |
| jdk | Java JDK（java / javac / jar 等） | Adoptium Temurin 实时 API；可选 Oracle CDN | 官方 Adoptium；清华 TUNA、Oracle CDN |
| maven | Apache Maven（mvn / mvnDebug） | Apache dlcdn 目录动态发现版本 | 官方 dlcdn；阿里云、清华 TUNA、华为云（保留全部历史版本） |
| node | Node.js（node / npm / npx） | nodejs.org 实时索引 | 官方 nodejs.org；清华 TUNA、阿里云 |
| go | Go 工具链（go / gofmt） | go.dev/dl 实时索引 | 官方 go.dev；阿里云、中科大 USTC |
| python | CPython（python / pip 等） | python.org 实时索引 | 官方 python.org；清华 TUNA |
| rust | Rust 工具链（rustc / cargo 等） | static.rust-lang.org 实时索引 | 官方；中科大 USTC |
| php | PHP | windows.php.net 实时索引 | 官方源（可自定义镜像） |
| pip | Python 包管理器 pip | PyPI JSON API 实时索引 | 官方 PyPI；阿里云、清华 TUNA |
| uv | uv（Python 包 / 环境管理器） | GitHub Releases 实时索引 | 官方 GitHub；默认 gh-proxy 加速（可切 official） |
| yarn | Yarn 包管理器（依赖 node） | npm registry 实时索引 | 官方 npm registry；npmmirror |
| pnpm | pnpm 包管理器（依赖 node） | npm registry 实时索引 | 官方 npm registry；npmmirror |

说明：npm / npx 随 node 版本自带不单独管理；mvn 使用当前激活的 jdk；下载源指工具安装包下载源，不含 Maven settings.xml 等依赖仓库镜像。

## 一、基础命令

| 命令 | 说明 |
| --- | --- |
| dvm | 显示帮助信息（命令列表） |
| dvm help | 同 dvm，显示帮助 |
| dvm version | 显示 DVM 版本信息（带 git commit 与构建时间，便于确认当前 dvm.exe 是哪一次构建） |
| dvm self-update [--check\|-c] [--force\|-f] [--url <manifest>] | 更新 DVM 自身：拉取 dist/latest.json 发布清单 → 下载 zip 并 SHA256 校验 → 原子替换 dvm.exe（旧版保留为 dvm.exe.old，失败回滚）→ 重链 ~/.dvm/shims 硬链接；--check 只检查，--force 强制重装，--url 临时指定清单（默认可在 config.toml 的 registry.self_update_url 覆盖） |
| dvm doctor | 检查 DVM 环境健康状态（目录/配置是否就绪） |
| dvm init | 初始化 ~/.dvm 工作目录（幂等，可重复执行） |
| dvm list | 列出已安装的运行时 |
| dvm current [tool] | 显示当前激活版本，如 dvm current jdk（适合脚本解析） |
| dvm env [--shell bash|zsh|powershell] | 输出将 ~/.dvm/shims 加入 PATH 的片段 |
| dvm ui [--addr 127.0.0.1:port] [--no-open] | 启动本地 Web 界面（只监听回环地址，启动链接自带 token）：查看已安装版本、一键切换、移除版本、搜索并安装（SSE 实时进度，可随时「取消安装」中断下载）、按工具选择下载源（下拉框写入 config.toml，等同 `dvm <tool> download`；镜像下载失败会自动回退官方源）；页面下半部分「维护中心」等价提供 doctor 环境诊断、update 检查可升级 / 升级 / 强制重装、prune 清理旧版本与 clean 清理缓存/文件（清理类操作先预览、确认后才真正删除）；各工具卡片头部下方显示真实版本（页面直接执行 java -version / mvn -v / go version 等并展示实际输出，点「检查版本」可重跑） |

### 检查当前各工具真实版本（jdk / maven / go 等）

先看 DVM 记录的激活版本，再看 shim 实际路由到的真实程序：

    dvm list                 # 所有已安装版本（* 标记当前激活）
    dvm current jdk          # 当前激活版本（可换成 maven / node / go / python / rust / php / pip / uv / yarn / pnpm）
    dvm shim list            # 已生成 shim 的工具
    java -version            # jdk（javac -version）
    mvn -v                   # maven（首行同时显示所用 Java 版本）
    go version               # go
    node -v                  # node（npm -v）
    python --version         # python
    php -v                   # php
    pnpm -v                  # pnpm（yarn -v 同理）

如显示系统旧版本：用 `dvm env --shell powershell`（或 bash/zsh）确认 ~/.dvm/shims 在 PATH 最前；
Windows 下 `where java` / `Get-Command java` 应命中的是 `~/.dvm\shims\java.exe`。

## 二、安装 / 升级 / 卸载

| 命令 | 说明 |
| --- | --- |
| dvm search [tool] [query] | 查询可用版本；支持前缀过滤与 >= 下限过滤（见下） |
| dvm search [tool] [query] -i | 交互选择并安装（唯一匹配时直接安装） |
| dvm install tool@version | 安装指定版本，如 dvm install jdk@21 |
| dvm update [tool[@ver]] | 升级到最新（原激活版本自动切换） |
| dvm update --check [tool] | 仅检查可升级项，不执行安装 |
| dvm update --force tool@ver | 强制重新安装（先卸载再安装，用于修复） |
| dvm use tool@version | 激活指定版本（也可写 dvm use tool version） |
| dvm use tool <short-prefix> | 短前缀自动解析为唯一匹配，如 dvm use jdk 21 |
| dvm uninstall tool@version | 卸载指定版本（激活版本自动取消激活） |
| dvm prune [--all|-a] [--keep N] [--force|-f] [tool[@ver]] | 清理旧版本：默认 keep=2、dry-run |

## 三、search 版本过滤与截断

dvm search node --limit 30  最多显示 30 条（-n/--limit，0=全部）
dvm search node >=20        只显示 >=20 的版本（版本下限过滤）
dvm search jdk 21           只看 21.x（版本前缀过滤）

## 三·五、项目 = 工具版本组合（project / group）

把多个工具版本组合成一个项目（如 my-web = node@22 + jdk@21），一键切换；绑定目录后在项目根目录写入 .dvm.toml，进入项目即自动按项目切换（shim 每次执行命令时从当前目录向上查找最近的 .dvm.toml）。

    dvm project add <name> <tool@ver>...     # 新增项目：选择工具并指定版本（版本可写前缀，如 dvm project add my-web node@22 jdk@21）
    dvm project list                         # 列出所有项目（与当前全局激活匹配的标 [当前]）
    dvm project use <name>                   # 切换到该项目（项目内工具先全部解析成功才写入，避免部分切换）
    dvm project bind <name>                  # 绑定当前目录：写入 .dvm.toml（group = name），进入目录自动生效
    dvm project bind <name> --dir <path>     # 绑定到指定目录（该目录必须已存在）
    dvm project unbind                       # 取消当前目录的项目绑定（清除 group；无 tools 时删除 .dvm.toml）
    dvm project remove <name>                # 删除项目
    dvm project save <name>                  # 把当前已激活的整套版本保存为项目

    dvm project init [--group <name>] [--force] [<tool@ver>...]   # 在当前目录创建 .dvm.toml（引用项目或直接写版本）
    dvm project show                         # 查看当前目录向上找到的 .dvm.toml、解析结果与生效版本

等价别名（共享 ~/.dvm/groups.json）：dvm group create/list/use/remove/save。

.dvm.toml 示例：

    group = "modern"        # 可选：引用 ~/.dvm/groups.json 中的分组

    [tools]                 # 可选：直接指定版本，优先级高于 group 同名工具
    node = "18"
    jdk = "21"

生效优先级（逐工具）：项目 [tools] > 项目引用的 group > 全局 state.json；
项目指定版本未安装时回退全局激活版本并提示；dvm current / dvm list 显示项目生效版本与来源。
（dvm ui 页面顶部「项目」卡片可新增项目（逐个选工具+版本）、切换、绑定到任意目录/取消绑定、删除项目，并展示当前目录的项目配置。）

## 四、环境 / shim / 清理

| 命令 | 说明 |
| --- | --- |
| dvm shim list | 列出已生成 shim 的 tool |
| dvm shim remove <tool> | 删除指定 tool 的 shim |
| dvm clean cache [--force] | 预览/清理 cache（需 --force 才真正删除） |
| dvm clean shims [--force] | 预览/清理 shims |
| dvm clean binmap [--force] | 预览/重置 binmap.json |
| dvm clean all [--force] | 预览/清理 cache + shims + binmap |

## 五、下载源 / 镜像配置（全部 11 种工具）

每个工具同构（`jdk` 使用 `dvm jdk ...`，其余工具使用各自的工具名）：

    dvm <tool> api <url>              设置官方元数据 API 基地址
    dvm <tool> download <sel>         设置下载源：official / 镜像名 / 完整 URL
    dvm <tool> mirror list            列出内置预设 + 自定义镜像
    dvm <tool> mirror add <n> <url>   添加/覆盖自定义镜像
    dvm <tool> mirror remove <name>   移除自定义镜像

支持的工具名：`jdk`、`maven`、`node`、`go`、`python`、`rust`、`php`、`pip`、`uv`、`yarn`、`pnpm`。示例：

    dvm jdk mirror list                # JDK（Adoptium API / Oracle CDN / TUNA）
    dvm maven mirror list              # maven 内置镜像：aliyun / tuna / huaweicloud
    dvm maven download huaweicloud     # 华为云保留全部历史版本；official 只保留当前版本
    dvm node download tuna             # node 切清华 TUNA
    dvm uv download official           # uv 默认 gh-proxy，可切回 official

maven 版本列表按当前下载源动态发现；非官方镜像不提供 `.sha512` 校验文件的历史版本安装时会跳过校验并告警。

## 六、provider / registry 配置

dvm provider list [-f]        列出当前 provider（-f 额外拉取并聚合展示）
dvm provider add <path|url>   追加 provider（本地目录或远程 entrypoint URL）
dvm provider remove <path|url> 删除精确匹配的 provider

dvm registry set <url>        设置 TOML manifest endpoint（legacy）
dvm registry get              显示当前 legacy endpoint URL
dvm registry list             聚合列出所有可安装 tool@version

## 七、数据源说明

- dvm init 会默认创建 ~/.dvm/registry 目录，并把 provider_paths 默认设为 ["registry"]。
- 便携包自带 registry/*.yaml，install.bat 安装时自动复制到 ~/.dvm/registry，
  因此不需要源码即可直接 dvm search jdk / dvm install jdk@21。
- 每个工具的下载地址来自配置（mirror / api / provider），代码不硬编码任意下载 URL。
- 发布包完整性：dist/SHA256SUMS.txt 记录 zip 的 SHA256（可用 certutil -hashfile <zip> SHA256 或 Get-FileHash 对比）；
  install.bat 安装前会校验 dvm.exe 的 SHA256，不匹配即中止；dist/latest.json 为 dvm self-update 的发布清单。

## 八、快速开始（Windows 便携包）

1. 解压 zip 到任意目录（如 D:\dvm），双击 install.bat（或 .\install.bat）。
2. 打开新终端（PATH 已更新）。
3. 开始使用：
   dvm search jdk
   dvm install jdk@21
   dvm use jdk@21

卸载：运行 uninstall.bat（只移除 PATH 条目，保留 ~/.dvm 下的运行时与配置）。