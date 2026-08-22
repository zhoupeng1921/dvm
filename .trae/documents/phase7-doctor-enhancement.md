# DVM Phase 7 实现计划：`dvm doctor` 健康检查增强

## Context

Phase 6 交付后，DVM 命令链完整：`init → install → use → shim → list → update → uninstall → clean → prune`。当用户日常出现"命令找不到 / PATH 不对 / registry 连不上 / 激活版本目录消失 / shim 丢了"等问题时，当前 `dvm doctor` 只能检查 **5 项文件系统存在性**（root/runtimes/shims/cache 目录 + config.toml 文件），深度不足：

- **PATH/shims 集成**：`~/.dvm/shims` 不在 shell PATH 中时，所有 shim 都会"安装成功但命令找不到"。现有 doctor 不验证 PATH 含 shims。
- **注册表连通性**：`config.Registry.URL` 为空或 URL 无法访问，`install/update` 会报错，但用户不会第一时间归因到 registry。现有 doctor 不做任何网络级诊断。
- **State 一致性**：`state.json` 中 `active[tool]=version` 对应的 `runtimes/<tool>/<version>` 目录可能已被手动删除（此时 `dvm current jdk`、`dvm use jdk 21`、shim 路由都会错）。现有 doctor 不校验 state ↔ runtimes 交叉引用。
- **Binmap 一致性**：`binmap.json[executable]=tool` 条目中的 executable 可能不在 runtimes 真实可执行路径中（或对应 tool@version 已卸载），`shim refresh` / `dvm use` 可能失效。现有 doctor 不校验 binmap ↔ runtimes/shims 交叉。
- **Shim 可执行性**：`shims/java.exe` 是否真指向（或等价硬链接到）`dvm.exe`（Windows）/ 可执行位（Linux/macOS），`shim.Manager` 是否能 `List` 出合理数目。
- **Config 语法合法性**：`config.toml` 文件存在但 TOML 损坏时，`viperLoader.Load` 会报错但现有 doctor 只检查 `os.Stat` 文件存在，无法发现。

### 驱动需求

> 目标：让"常见排错 30 秒"。`dvm doctor` 输出 **OK / WARN / FAIL** 三级，每 FAIL 项给出"建议修复命令"（例如 `Run: dvm init`、`Run: dvm registry set <url>`、`Run: dvm clean shims -f`、`Run: dvm install jdk@<ver>`）。

### 核心约束（AI_RULES.md）

- 规则 1：检查只读，不修改 `~/.dvm`。doctor 必须是 **纯诊断**（除非未来加 `--fix`，本 Phase **不实现 `--fix`**，只输出修复命令文本）。
- 规则 3：不触碰 runtimes 内容，只校验路径/引用。
- 规则 6：100% 功能带 `*_test.go`，所有联网类检查用 fake registry client（URL = `http://127.0.0.1:0/` 时返回错误），不打真实外网。
- 规则 7/8：不硬编码 URL；registry 连通性读取 `config.Registry.URL`；不引入默认下载源。

### 已对齐决策（若有冲突按本文档实现）

1. **检查分类**：拆为 6 组：`Workdir`（原 5 项，已实现）、`Config`、`State`、`Binmap`、`Shims`、`Registry`。
2. **严重级别**：`OK`（green）/ `WARN`（可降级继续用，例如 binmap 孤立条目）/ `FAIL`（必须修复，例如 state 指向不存在版本、registry URL 不可达）。原 `DoctorResult.OK bool` 扩展为 `Severity` 枚举。
3. **退出码**：
   - 全 OK → exit 0，打印 `Everything is healthy.`
   - 仅 WARN + 任意 OK → exit 0，但底部打印 `N warnings.`
   - 有 ≥1 FAIL → exit 1，并列出建议修复命令清单，便于 CI/脚本集成（与 `update --check` 退出码=1 同风格）。
4. **非破坏性**：不写任何文件。不 `dvm clean`、不 `dvm use`、不修改 config。

---

## 目标结构

```
internal/
├── system/
│   ├── doctor.go                 # 重构：扩展 DoctorResult.Severity，新增 6 组 Checker；保留原 NewDoctor() 签名兼容
│   └── doctor_test.go            # 新增：Severity 等级/退出码/state 交叉/binmap 孤立/registry 连通性测试
├── cli/
│   ├── doctor.go                 # 重写：遍历 []DoctorResult → 分组输出 OK/WARN/FAIL 色块（ASCII text 无颜色）；生成"修复建议"区；
│   │                             #         有 FAIL 时返回哨兵 ErrDoctorHasFailures（exitcode=1，不打印错误冗余）
│   └── cli_test.go               # 新增：dvm doctor 存在 + 哨兵断言 + 无参执行后输出含 Registry/State/Shims/Binmap/Config 分组
└── <各内部包>                    # 仅复用现有导出（Store.Load/Manager.List/registry.Client.Fetch），不新增接口
```

## 设计说明

### A. 数据结构与 Doctor 接口

```go
// system/doctor.go（扩展）

type Severity string
const (
    SevOK   Severity = "OK"
    SevWARN Severity = "WARN"
    SevFAIL Severity = "FAIL"
)

type DoctorResult struct {
    Group  string   // Workdir / Config / State / Binmap / Shims / Registry（CLI 分组展示）
    Name   string   // 检查项名，如 "state: active jdk=21"
    Severity
    Detail   string // 路径或错误描述
    Suggest  string // 修复建议命令（多行），FAIL 必须填写
}

type Doctor interface {
    // Check 执行全部检查。
    // 任何"环境致命错误"（如 pathsResolver 本身 err、state 存储读失败）
    // 通过返回 error 向上冒泡；普通问题收敛到 FAIL/WARN 结果项。
    Check(ctx context.Context) ([]DoctorResult, error)
}

func NewDoctor(paths PathsResolver,
               reg registry.Client,     // 若 cfg.Registry.URL 空，传 nil 客户端也可 → doctor 直接返回 "未配置 registry" WARN
               shimMgr shim.Manager,
               stateStore state.Store,
               binmapStore binmap.Store,
               configLoader config.Loader) Doctor
```

> **兼容策略**：保留 `NewDoctor(paths)` 作为 legacy 构造（仅跑 Workdir 组，WARN 提示其他组未启用），CLI 层使用新构造器注入全部 5 个依赖。

### B. 各组检查项细节（共 20+ 项）

#### 1. Workdir（沿用旧 5 项 + 1 新项）

| # | Name | 判定 | Severity FAIL 条件 | Suggest |
|---|------|------|--------------------|---------|
| 1 | root directory | `~/.dvm` 是目录 | 不存在或非目录 | `dvm init` |
| 2 | runtimes directory | `runtimes/` 是目录 | 同上 | `dvm init` |
| 3 | shims directory | `shims/` 是目录 | 同上 | `dvm init` |
| 4 | cache directory | `cache/` 是目录 | 同上 | `dvm init` |
| 5 | config file | `config.toml` 是文件 | 不存在或非文件 | `dvm init` |
| **6** | **state file** | `state.json` 是文件（不存在则视为空 OK） | 存在但非文件 | `dvm use <tool> <v>` 首次写入会创建，或 `dvm clean state`（**未实现 → doctor 仅建议手动删 state.json 或重跑 use**，本 Phase 不引入 clean state） |
| **7** | **binmap file** | `binmap.json` 是文件（不存在=空 OK） | 存在但非文件 | `dvm clean binmap -f` |

> 新项 6/7 属于 Workdir 组，保证即使后续组依赖 store 也能先报告"文件物理损坏"。

#### 2. Config（2 项）

| # | Name | 判定 | Severity | Suggest |
|---|------|------|----------|---------|
| 1 | config syntax | `loader.Load(configFile)` 无错误 | FAIL：load err 非空 | "检查 config.toml TOML 语法" + 打印 err 片段（首行 ≤120 字） |
| 2 | registry URL 配置 | `cfg.Registry.URL != ""` | **WARN**：空 URL（install/update 不可用） | `dvm registry set <url>` |

#### 3. State（3 项）

| # | Name | 判定 | Severity | Suggest |
|---|------|------|----------|---------|
| 1 | state syntax valid | `stateStore.Load()` 无错误 | FAIL：JSON decode / I/O 错误 | "建议重新生成：手动备份后删除 state.json，然后 `dvm use <tool> <ver>` 重建" |
| 2 | active versions 存在 | 对 `State.Active[tool]=v` 逐条调 `runtime.Manager.Exists(tool, v)` | **FAIL：激活 tool@v 对应目录不存在** | `dvm install <tool>@<v>` 重装，或 `dvm use <tool> <其他已安装版本>` |
| 3 | unknown tools（可选） | active.tool 若在 `ScanAll` 中完全不存在该 tool（0 版本） | **WARN** | 同 FAIL 弱化版；仅提示不阻塞 |

#### 4. Binmap（2 项）

| # | Name | 判定 | Severity | Suggest |
|---|------|------|----------|---------|
| 1 | binmap syntax valid | `binmapStore.Load()` 无错误 | FAIL | `dvm clean binmap -f`（重置为空） |
| 2 | binmap entries 对齐真实 runtimes | 对每条 `binmap[exec] = tool`：若 `{runtimes}/<tool>/<active 或任意版本>/bin/<exec>(.exe)` 都不存在 → 孤立条目 | **WARN**：孤立条目 ≥1 | "孤立项 N 条，建议：`dvm clean binmap -f` 后再 `dvm install` 或 `dvm use <tool> <v>` 重生成；若无影响可忽略" |

> 注：binmap 的值是 **tool 名**，不是 tool@version（通过 Phase 4 设计确认），因此"对齐"检查需要：binmap[exec]=T → 扫描 T 的所有已安装版本，只要任何版本下 `bin/<exec>`（或 Windows `.exe`）存在就算对齐。

#### 5. Shims（4 项）

| # | Name | 判定 | Severity | Suggest |
|---|------|------|----------|---------|
| 1 | shims listable | `shimMgr.List()` 无错误 | FAIL | `dvm clean shims -f` 清空；之后 `dvm use <tool> <v>` 重建 |
| 2 | PATH contains shims | 当前 shell 的 `os.Getenv("PATH")` 包含 `p.Shims`（Windows 使用 `Path`/`PATH` 都查） | **FAIL**（不致命但 shim 全失效） | Shell init：输出 `dvm env <shell>` 的建议，例："bash: eval \"$(dvm env bash)\""，"powershell: dvm env powershell | Invoke-Expression" |
| 3 | shim 可执行（类 Unix） | 每个 `List()` 返回文件 `os.Stat` 的 `Mode()&0111 != 0` | **WARN**：任一 shim 无执行位 | `chmod +x <file>` 提示，或 `dvm clean shims -f` + `dvm use` 重建 |
| 4 | shim ↔ binmap 双向覆盖 | 对所有 binmap entries：binmap[exec]=T → `shims/<exec>(.exe)` 必须存在（List 中能查到）；反之 List 中多余 shim 无 binmap 对应视为 **orphan** | **WARN**：orphan 或缺失 shim ≥1 | "缺少 shim：重新 `dvm use <tool> <v>` / 多余 shim：`dvm shim remove <name>` 或 `dvm clean shims -f`" |

> Windows 下 shim 通常是 `dvm.exe` 的副本或硬链接，不需 +x，项 3 自动跳过（用 `goruntime.GOOS != "windows"` 判定）。

#### 6. Registry（2 项）

| # | Name | 判定 | Severity | Suggest |
|---|------|------|----------|---------|
| 1 | registry reachable（可选，默认启用；传 `--no-network` 跳过） | **在 ctx 加 5s 超时** 下 `reg.List("")` 或 `reg.Fetch()` 能成功返回 manifest（不关心内容，不解析） | **FAIL**：超时 / DNS err / HTTP 非 2xx 且非 404（404 视为配置错误） | "检查 URL：`dvm registry get`；检查网络；如内网代理请设置 HTTP_PROXY" |
| 2 | registry TLS 或 URL scheme | URL scheme 是 `https://`（生产友好）；`http://` 允许但 WARN | **WARN**：http:// | "建议改为 https:// 加密 registry（内网 HTTP 可忽略）" |

> **规则 6 网络隔离**：测试用 fake registry.Client（实现 `Fetcher` 接口）注入成功 / 超时 / scheme=http 三种情景，**不触达任何真实网络**。

### C. CLI 设计

#### 命令形态

```
dvm doctor [--no-network] [--json]
```

- **Flags**：
  - `--no-network`：跳过 Registry 组（用于离线环境或 CI 环境变量 `DVM_OFFLINE=1` 时自动开启）。
  - `--json`：输出机器可读 JSON（用于 IDE/脚本集成），文本模式保留默认。本 Phase **不实现 JSON**，仅在设计文档中保留扩展位（避免 Scope 过大）。
- **Args**：`cobra.NoArgs`， doctor 不接受位置参数。
- **输出格式**（ASCII text，无 ANSI 颜色，跨平台终端一致）：
  ```
  = DVM Doctor Report =
  Group: Workdir
    [OK]   root directory         C:\Users\xxx\.dvm
    [OK]   runtimes directory     C:\Users\xxx\.dvm\runtimes
    [FAIL] cache directory        path does not exist
           Suggest: dvm init
  Group: Config
    [OK]   config syntax          parsed 2 sections
    [WARN] registry URL empty     (install/update disabled)
           Suggest: dvm registry set https://your-registry.example/dvm
  Group: State
    [FAIL] active jdk=21          runtime dir missing: ~/.dvm/runtimes/jdk/21
           Suggest: dvm install jdk@21  OR  dvm use jdk 17
  Group: Binmap
    [WARN] binmap orphan (3)      java.exe→jdk, javac.exe→jdk, node.exe→node
           Suggest: dvm clean binmap -f  (然后重新 dvm use <tool> <v>)
  Group: Shims
    [FAIL] PATH missing shims     ~/.dvm/shims not in PATH env
           Suggest: powershell:  dvm env powershell | Invoke-Expression
                    bash/zsh:    eval "$(dvm env bash)"
    [WARN] shim orphans (2)       npx.exe, yarn.exe
           Suggest: dvm shim remove npx / dvm clean shims -f
  Group: Registry (--no-network to skip)
    [FAIL] unreachable            https://example.org/dvm: timeout after 5s
           Suggest: dvm registry set <correct-url>
                    OR check HTTP_PROXY / HTTPS_PROXY

  Summary: 7 OK / 4 WARN / 4 FAIL
  Repair commands:
    1. dvm init
    2. dvm install jdk@21
    3. dvm env powershell | Invoke-Expression
    4. dvm registry set <correct-url>
  ⚠ Run with --no-network for offline mode.
  ```
- **退出码哨兵**（与 Phase 5 ErrHasUpgrades 同模式）：
  - 新增哨兵 `var ErrDoctorHasFailures = errors.New("")`，CLI 在 `len(fails) > 0` 时返回 `ErrDoctorHasFailures`。
  - `root.Execute()` 分支：errors.Is(err, ErrHasUpgrades) → exit 1 不打印；errors.Is(err, ErrDoctorHasFailures) → 也 exit 1 不打印（修复命令清单已在 stdout 打印完毕）；其他 err 照常打印 stderr。

### D. 依赖注入与 Doctor 构造（CLI 层）

`doctor.go` RunE：

```go
paths := system.NewPathsResolver(...)
p, _ := paths.Paths()
stateStore := state.NewStore(p.StateFile)
binmapStore := binmap.NewStore(p.BinMapFile)
shimMgr := shim.NewManager(p.Shims, osExecutable)
cfgLoader := config.NewLoader()
cfg, _ := cfgLoader.Load(p.ConfigFile)
var reg registry.Client
if cfg.Registry.URL != "" && !noNetwork {
    reg = registry.NewClient(cfg.Registry.URL, newStdHTTPFetcher())
} else {
    reg = nil // 或不连通的占位客户端；doctor 据此决定 WARN/FAIL
}
doc := system.NewDoctor(paths, reg, shimMgr, stateStore, binmapStore, cfgLoader)
results, err := doc.Check(ctx)
...
```

### E. 离线模式 / CI 友好

- 当 flag `--no-network=true` OR env `DVM_OFFLINE=1`（`os.Getenv("DVM_OFFLINE") != ""`）：
  - Registry 组改为 1 条 `[WARN] registry check skipped (offline mode)`。
  - 全局不触发任何真实 HTTP，不阻塞。
- 默认超时 5s：`ctx, cancel := context.WithTimeout(ctx, 5*time.Second)`；超时后 Registry.Reachable = FAIL，Detail = "timeout after 5s"。

---

## 实现步骤（TDD 顺序）

### 步骤 1：扩展 system.doctor（类型 + 构造器 + Check）
- **先写测试**（`system/doctor_test.go` 追加）：
  1. `TestSeverity_StringEnum`：SevOK/WARN/FAIL 取值符合预期；
  2. `TestDoctorNew_HasAllGroupChecks_ConfigOK`：构造假 home + 写合法 config.toml + 空 state.json + 空 binmap.json → Check → 至少 14 条结果（Workdir 7+Config 2+State 3+Binmap 2+Shims 4 不含 registry=13~18 条均可），每个 Group 存在；
  3. `TestDoctor_StateActiveMissing`：state.active[jdk]=21，但 runtimes/jdk/21 **不存在** → Check 后找 Group=State 的 FAIL；Suggest 非空含 "dvm install jdk@21"；
  4. `TestDoctor_BinmapOrphan`：binmap["java.exe"] = "jdk"，但 runtimes 里完全没 jdk → Binmap 组至少 1 WARN；
  5. `TestDoctor_ShimsNotInPATH`：t.Setenv("PATH", "")（或清空不含 shims 的值）→ Shims 组 FAIL，Suggest 包含 "dvm env" 关键字；
  6. `TestDoctor_RegistryReachableOK_WARN_Fail`：
     - fake Fetcher 返回 manifest 文本 → OK；
     - URL = `http://x` → scheme WARN；
     - fake Fetcher 返回错误 → FAIL；
     - `--no-network` 模式：Registry 组 WARN "skipped"；
  7. `TestDoctor_NoSideEffects`：在 `Check()` 调用前后对 `~/.dvm` 做目录快照（文件数 + 修改时间或大小），保证完全无写入；
- **再写实现**（`system/doctor.go`）：
  - 引入 Severity 枚举，DoctorResult 新增 Group/Severity/Suggest；
  - `pathDoctor` 改名为 `defaultDoctor`，新增 5 个依赖字段；
  - `Check(ctx)` 顺序调用：`checkWorkdir() → checkConfig() → checkState() → checkBinmap() → checkShims() → checkRegistry(ctx)`；每函数返回 `[]DoctorResult`；
  - `NewDoctorLegacy(paths)` 别名用于向后兼容；旧的 `NewDoctor(paths)` 签名保留但打 deprecate 注释，CLI 层走新签名。

### 步骤 2：重写 CLI doctor.go + 哨兵
- **先在 cli_test.go 加断言**：
  1. `findCmd("doctor")` 有 `--no-network` 旗标；
  2. `ErrDoctorHasFailures` 哨兵 errors.Is 可匹配，Error()==""；
  3. 构造 t.Setenv HOME/USERPROFILE 到空 TempDir，run `doctor`（dry-run 诊断，不写文件），输出文本含分组 "Group: Workdir / Config / State / Binmap / Shims / Registry"；
  4. fake 出 state 缺失 + binmap 孤儿场景，stdout 末尾输出含 "Repair commands:" 区。
- **再实现**：
  - doctor.go RunE 按"分组+状态展示+Suggest 缩进+Summary+Repair commands去重编号"格式输出；
  - 有 FAIL 返回 ErrDoctorHasFailures；
  - 扩展 `root.Execute()` 的哨兵分支（`errors.Is(err, ErrDoctorHasFailures) => os.Exit(1)`）。

### 步骤 3：回归门禁
- `go test ./... -count=1 -cover`；
- `go vet ./... && go build ./...`；
- 命令 smoke：
  ```
  dvm doctor               # 输出 6 组 + Summary；如无 FAIL → exit 0
  dvm doctor --no-network  # Registry WARN skipped
  DVM_OFFLINE=1 dvm doctor # 同上
  ```
- 规则 8 审计：doctor 内不出现任何字面量 http(s):// 下载 / registry URL（registry URL 一律来自 cfg.Registry.URL）。

---

## 交付清单

- [ ] `.trae/documents/phase7-doctor-enhancement.md`（本文件）
- [ ] `internal/system/doctor.go`：Severity / 新 Doctor 接口签名 / defaultDoctor 实现 20+ 细项检查
- [ ] `internal/system/doctor_test.go`：新增用例（state 交叉/binmap 孤儿/shims-PATH/registry 三类情景/无副作用断言）
- [ ] `internal/cli/doctor.go`：新 UI 输出格式 + Repair commands 区 + `--no-network` 旗标 + `ErrDoctorHasFailures` 哨兵
- [ ] `internal/cli/root.go`：Execute 新增 `ErrDoctorHasFailures` 退出码分支
- [ ] `internal/cli/cli_test.go`：命令注册/哨兵/输出分组/Repair commands 断言
- [ ] ✅ 门禁：`go test` 全过 / vet / build / 规则 8 审计 0 字面量 URL

---

## 风险与非目标

- **Scope 过限风险**：20+ 细项检查一次性实现会膨胀，建议分两组 commit：第一组完成 Workdir/Config/State/Binmap（14 项）+ UI 升级；第二组加 Shims + Registry + No-network。
- **网络 flakes**：`go test ./...` 绝对不能触发真实网络，所有 registry 相关测试必须注入 fake Fetcher，并在 CI 里用 `-count=1` 可重复。
- **非目标（本 Phase 不做）**：
  - `--fix` 自动修复；
  - `--json` 机器可读输出；
  - `dvm clean state` 子命令（仅在 Suggest 中提示手动重建 state）。
- **Windows PATH 大小写**：Windows PATH 大小写不敏感，doctor 比较 `strings.Contains(strings.ToLower(pathEnv), strings.ToLower(shimsDir))`。
