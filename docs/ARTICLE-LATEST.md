# DVM 最新玩法：一条命令打开本地 Web 控制台，JDK / Node / Go / Python / Maven 多版本全鼠标管理

> 本文是 DVM 的**最新用法（2026.12 更新）**，重点介绍全新加入的**本地 Web 控制台 `dvm ui`** 与「维护中心」。
> 想先了解 DVM 的基础定位与 CLI 全量命令，可先读旧版介绍：《DVM - Developer Version Manager（开发者多版本管理工具）》：
> <https://blog.csdn.net/qq_23975117/article/details/164629257?spm=1011.2124.3001.6209>

**DVM（Developer Version Manager）** 是一个 Go 编写的跨平台开发环境版本管理工具，内置支持 **11 种工具**：`jdk`、`maven`、`node`、`go`、`python`、`rust`、`php`、`pip`、`uv`、`yarn`、`pnpm`，每个工具可安装多个独立版本到 `~/.dvm/runtimes`，通过 shim 路由命令，不污染系统目录、不修改系统环境变量之外的任何东西。

项目地址：<https://gitee.com/zhoushouyi/dvm>（主仓库，Apache-2.0）；GitHub 镜像：<https://github.com/zhoupeng1921/dvm>

---

## 一、直接下载，解压即用

不想自己编译：直接下载仓库里已经打包好的 Windows 包（约 7.4 MB）：

- 打开 <https://gitee.com/zhoushouyi/dvm> → `dist/dvm-v0.2.0-windows-amd64.zip` → 点「下载」

![Gitee 直接下载](../gitee-download.png)

解压后**双击 `install.bat`** 即可：它会自动校验 `dvm.exe` 的 SHA256（不匹配会中止）、把安装目录和 `~/.dvm/shims` 写入用户 PATH（无需管理员权限），并自动执行 `dvm init`、复制内置 registry；装完**新开一个终端**就能直接敲 `dvm`（若提示找不到命令，重新打开终端或注销重登一次即可）。

想核对下载的 zip 是否完整：`Get-FileHash .\dvm-v0.2.0-windows-amd64.zip -Algorithm SHA256`，与仓库里的 `dist/SHA256SUMS.txt` 对比即可。以后升级 DVM 自身也不用重新解压：执行 `dvm self-update`，它会拉取 `dist/latest.json` 发布清单、下载新 zip 并做 SHA256 校验，通过后原子替换 `dvm.exe`（旧版保留为 `dvm.exe.old` 可回退），再自动把 shim 重链到新二进制。

> 只有**不经过 install.bat、直接运行解压目录里的 `dvm.exe`** 时，才需要手动把 `%USERPROFILE%\.dvm\shims` 和安装目录加入 PATH（可用 `dvm env --shell powershell` 查看片段）。包里已带：

- `dvm.exe`
- `install.bat` / `uninstall.bat`
- `registry/*.yaml`（各工具内置版本清单）
- `COMMANDS.md`（全部命令速查）

---

## 二、最新主角：本地 Web 控制台 `dvm ui`

### 1. 一条命令启动

```bash
dvm ui                        # 启动本地控制台（随机端口 + 自动打开浏览器）
dvm ui --no-open              # 只打印访问链接，不自动打开浏览器
dvm ui --addr 127.0.0.1:7878  # 指定监听地址
```

![启动 dvm ui](../ui-start.png)

![DVM 控制台演示：项目、切换、绑定目录、搜索安装、维护中心](../docs/demo.gif)

**安全说明**：页面只监听本机回环地址（`127.0.0.1` 随机端口），启动链接自带一次性 token；未带 token 访问页面返回 403、调 API 返回 401。页面与 CLI 读写同一套 `~/.dvm` 数据（`config.toml` / `state.json` / `binmap.json` / `runtimes/`），按 `Ctrl+C` 或关闭终端即停止服务。

### 2. 控制台主界面

![DVM 控制台主界面（含项目卡片、已安装运行时、安装新版本）](../ui-console.jpg)

- **顶栏 / 统计卡**：显示 `~/.dvm` 根目录，以及已安装工具数、版本数、已激活数、可安装工具数。
- **左栏「已安装的运行时」**：
  - 顶部可按工具 / 版本过滤；
  - 每个版本右侧「切换」= 激活该版本（等价 `dvm use`）；
  - 垃圾桶按钮 = 移除该版本（先弹确认框；移除激活版本会自动取消激活，工具没有其他版本时连带清理 binmap 与 shim）；
  - 每个工具卡片头部下方会显示**真实版本**：页面直接执行 `java -version` / `mvn -v` / `go version` / `node -v` / `python --version` / `php -v`，把激活版本的实际输出显示在对应工具下面（不用自己开终端敲命令）；左上角「检查版本」可重跑，切换版本后自动更新。
- **右栏「安装新版本」**：
  - 选择工具（会记住上次选择），输入版本或前缀（如 `3` / `3.9`）即实时搜索过滤版本标签（如 python 输入 `3.1` 列出 3.1x 全部版本，也支持 `>=11` 与片段包含匹配），也可以直接点下方版本标签；
  - 「下载源」下拉按工具列出官方源与内置国内镜像（jdk：TUNA / Oracle CDN，maven：阿里云 / 清华 / 华为云，go：阿里云 / 中科大，python：TUNA，uv：gh-proxy……），选完立即写入 `~/.dvm/config.toml`，等价 `dvm <tool> download`；maven 版本列表按当前下载源动态发现（华为云包含全部历史版本）；
  - 点「安装」后下方日志区实时输出进度与百分比（SSE），**进行中可随时点「取消安装」**中断下载；
  - 选了国内镜像失败时，会自动改回官方源再试一次；安装完成自动刷新左侧列表。

版本搜索示例（选 python，输入 `3.1`）：

![版本搜索](../ui-search.jpg)

---

## 三、维护中心：诊断 / 更新 / 清理旧版本 / 清理缓存

> 维护中心默认折叠在页面底部，点标题行「展开 ▾」即展开（再点「收起 ▴」收起），不占首屏空间。

页面下半部分的「维护中心」把 CLI 里的维护类命令全部搬上了页面，清理类操作统一是**先预览、再确认**两步，避免误删：

![DVM 维护中心](../ui-maintenance.jpg)

| 卡片 | 能做什么 | 等价 CLI |
| --- | --- | --- |
| 环境诊断 doctor | 点「运行诊断」，逐项检查 `~/.dvm` 根目录、runtimes / shims / cache 目录与 `config.toml`，显示 `[OK]` / `[FAIL]` | `dvm doctor` |
| 更新 update | 「检查可升级」对比 registry 最新版本，每行点「升级」；也可手动输入 `工具`（升到最新）或 `工具@版本`（升级/降级），勾选「强制重装」；日志实时输出（SSE） | `dvm update [--check] [--force] tool[@ver]` |
| 清理旧版本 prune | 选择范围（全部工具/单个工具）+ 保留数量（默认 2），先「预览」看"将被清理 / 保留"清单（激活版本始终保留），再「确认清理」 | `dvm prune`（dry-run → `--force`） |
| 清理缓存 / 文件 clean | 目标可选 `cache` / `shims` / `binmap` / `all`，同样先「预览」再「确认清理」；清空 shim 后执行一次 `dvm use` 即可重新生成 | `dvm clean <target>` |

---

## 四、顺手补齐的几个底层能力

- **Shim 硬链接瘦身**：同一磁盘卷下，shim 直接硬链接到 `dvm.exe`，N 个 shim 只占一份体积；以前整份复制出来的旧 shim 会在下一次 `use` / `install` 时自动迁移成硬链接。
- **幽灵激活自愈**：如果 `state.json` 里激活的版本目录已经被手动删掉，`dvm ui` 启动或刷新时会自动清除该激活项并提示，不再出现"激活了却找不到目录"的怪异状态。
- **下载更稳**：瞬态网络错误 / 5xx 自动重试（最多 3 次），提示里会给出代理建议；页面可随时取消安装。
- **JDK 下载源补全**：除 Adoptium 官方与 TUNA 外新增 Oracle CDN 选项（支持 JDK 27 等新 major，自动走 `/archive/`），国内网络也能装新版 JDK。
- **校验与自更新**：发布包带 `SHA256SUMS.txt`（zip 校验和）与 `latest.json`（self-update 清单）；`install.bat` 安装前校验 `dvm.exe` 的 SHA256；`dvm self-update`（`--check` 只检查、`--force` 强制、`--url` 指定清单）负责后续升级自身。
- **项目 = 工具版本组合，按项目切换**：`dvm project add my-web node@22 jdk@21` 新增项目（选工具 + 指定版本），`dvm project use my-web` 一键切换，`dvm project bind my-web` 写入当前目录 `.dvm.toml` 后进入目录自动切换；shim 执行命令时自动从当前目录向上查找 `.dvm.toml` 并优先用项目版本，`dvm current` / `dvm list` 也会标出项目生效版本与来源；Web 控制台顶部「项目」卡片支持「＋ 新增项目」（选工具 / 选版本）、切换、设为当前目录、删除与项目配置横幅。

---

## 五、CLI 速查（给喜欢终端的人）

```bash
# 基础
dvm version                 # 查看版本号 + commit + 构建时间（确认部署的是哪一次构建）
dvm init                    # 初始化 ~/.dvm（幂等）
dvm doctor                  # 环境检查
dvm list                    # 已安装版本（* 表示当前激活）
dvm current [tool]          # 当前激活版本，如 dvm current jdk / maven / go
dvm env --shell powershell  # 输出把 shims 加入 PATH 的片段

# 检查各工具真实生效版本（shim 路由后实际跑的程序）
java -version               # jdk
mvn -v                      # maven（首行也会显示所用的 Java 版本）
go version                  # go
node -v                     # node（npm -v）
python --version            # python
php -v                      # php
pnpm -v                     # pnpm（yarn -v 同理）

# 安装 / 切换 / 卸载
dvm search jdk 21           # 查询可用版本
dvm install maven@3         # 前缀安装：自动选 3.x 最高版本
dvm use maven@3             # 激活（前缀解析）
dvm uninstall maven@3.8.9   # 卸载（激活版本自动取消激活）

# 更新 / 清理
dvm update --check          # 只检查可升级项
dvm update jdk              # 升级到最新（原激活旧版本自动切换）
dvm update --force jdk@21   # 强制重装
dvm prune -a                # 清理旧版本（默认保留 2 个，dry-run）
dvm prune -a --force        # 真正执行
dvm clean cache --force     # 清空下载缓存
dvm self-update             # 更新 DVM 自身（--check 只检查）
dvm self-update --check

# 项目（工具版本组合）/ 按项目切换
dvm project add my-web node@22 jdk@21       # 新增项目：选工具 + 指定版本（版本可写前缀）
dvm project list                            # 查看所有项目
dvm project use my-web                      # 一键切换到该项目
dvm project bind my-web                     # 绑定当前目录（写 .dvm.toml），进入项目自动生效
dvm project show                            # 查看项目配置与生效版本

# 下载源
dvm jdk download oracle     # 常用的镜像/官方源预设
dvm go download aliyun
```

---

## 六、常见问题

1. **`dvm ui` 的链接能发给别人吗？** 不能，也不建议：只监听 `127.0.0.1`，且链接里的 token 是本次启动随机生成的，重启即失效。
2. **页面操作和 CLI 会冲突吗？** 不会，两者读写同一份 `~/.dvm` 数据，可以混着用。
3. **清理 shim 之后命令找不到了？** 执行一次 `dvm use <tool>@<版本>`（或在页面点一次「切换」）即可重新生成 shim。
4. **为什么没有绿色免安装的 Linux / macOS 包？** 目前完整验证的是 Windows 10/11；Linux / macOS 是设计目标，后续补齐。

---

**关键词**：`dvm`、`Developer Version Manager`、`runtime version manager`、`多版本管理工具`、`Web 控制台`、`JDK 多版本管理`、`Node.js 版本管理`、`Go 版本管理`、`Python 版本管理`、`Maven 版本管理`、`Windows 开发环境一键安装`、`国内镜像下载`、`TUNA`、`USTC`、`npmmirror`

**旧版介绍（CLI 篇，CSDN）**：<https://blog.csdn.net/qq_23975117/article/details/164629257?spm=1011.2124.3001.6209>
