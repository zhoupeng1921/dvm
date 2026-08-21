# DVM Phase 4 实现计划：多可执行文件映射 + uninstall

## Context

Phase 3 的 shim 机制用 progName 直接查 state.json 的 tool 字段，要求"可执行文件名 = tool 名"。这对 Python（tool=python, exe=python）有效，但 JDK（tool=jdk, exe=java/javac/jar）失败：用户输入 `java` 时，shim 查 state 找不到 `java` 这个 tool。

**驱动需求**：建立"可执行文件→tool"映射，让 shim 能从 `java` 反查到 `jdk`，再查 state 得到版本 21，最终路由到 `runtimes/jdk/21/bin/java`。同时补全版本生命周期管理（uninstall）。

**核心约束（AI_RULES.md）**：
- 规则 1：所有操作限于 `~/.dvm`
- 规则 3：版本完全隔离
- 规则 4：shim 机制
- 规则 5：路径用 `path/filepath`
- 规则 6：100% 测试覆盖
- 规则 8：不硬编码下载地址（映射数据来自运行时扫描，非硬编码）

**已对齐决策**：
1. **映射存储**：独立 `~/.dvm/binmap.json`，格式 `{"java":"jdk","javac":"jdk","python":"python"}`
2. **uninstall 激活处理**：自动取消激活（从 state.json 移除该 tool 的激活记录），然后删除目录
3. **shim 生成粒度**：install 时扫描 bin/ 下所有可执行文件，为每个生成 shim 副本（java.exe/javac.exe 都是 dvm.exe 副本）

---

## 目标结构

新增 1 个 internal 包 + 修改 4 个包 + 1 个 CLI 命令：

```
internal/
├── binmap/                 # 新增：可执行文件→tool 映射
│   ├── binmap.go           # BinMap 数据结构 + Store 接口 + jsonStore 实现
│   └── binmap_test.go
├── shim/
│   ├── manager.go          # 修改：Generate 改为按可执行文件名生成
│   └── router.go           # 修改：Route 先查 binmap 得 tool，再查 state 得版本
├── installer/
│   └── installer.go        # 修改：install 后扫描 bin/ 更新 binmap + 多 shim；新增 Uninstall
├── system/
│   └── paths.go            # 修改：DvmPaths 增加 BinMapFile 字段
└── cli/
    └── uninstall.go        # 新增：dvm uninstall <tool>@<version>
```

---

## 实现步骤

### 步骤 1：binmap 包 — 数据结构与 Store

**[internal/binmap/binmap.go](file:///g:/AI-agent/workspace/DVM/internal/binmap/binmap.go)**：

```go
// BinMap 是可执行文件名→tool 名的映射。
// 例：{"java":"jdk","javac":"jdk","python":"python"}
// shim 启动时用自身 basename 查此映射得到 tool，再查 state 得版本。
type BinMap struct {
    Entries map[string]string `json:"entries"`
}

// Store 管理 BinMap 的持久化。
type Store interface {
    Load() (*BinMap, error)
    Save(*BinMap) error
}

// jsonStore 实现 Store，读写 JSON 文件。
type jsonStore struct{ path string }

func NewStore(path string) Store { return &jsonStore{path: path} }

// Lookup 返回可执行文件对应的 tool 名，未找到返回空串。
func Lookup(bm *BinMap, execName string) string

// Add 添加映射。幂等。
func Add(bm *BinMap, execName, tool string) *BinMap  // 返回新实例（不可变）

// RemoveByTool 删除指定 tool 的所有映射条目。
func RemoveByTool(bm *BinMap, tool string) *BinMap

// Tools 返回映射中涉及的所有 tool 名（去重排序）。
func Tools(bm *BinMap) []string
```

**关键设计**：
- `Add`/`RemoveByTool` 返回新实例（不可变，与 state.SetActive 一致）
- `Load` 文件不存在返回空 BinMap（首次使用常态，不报错）
- 与 state.go 模式完全一致，降低认知负担

### 步骤 2：system/paths 增加 BinMapFile

**[internal/system/paths.go](file:///g:/AI-agent/workspace/DVM/internal/system/paths.go)** 修改：

DvmPaths 增加字段：
```go
type DvmPaths struct {
    // ... 既有字段
    BinMapFile string  // ~/.dvm/binmap.json
}
```

Paths() 方法填充 `filepath.Join(root, "binmap.json")`。

### 步骤 3：shim/manager 调整生成接口

**[internal/shim/manager.go](file:///g:/AI-agent/workspace/DVM/internal/shim/manager.go)** 修改：

```go
type Manager interface {
    // Generate 为指定可执行文件名创建 shim（复制到 shims/<execName>[.exe]）。
    Generate(execName string) error
    // List 返回已生成 shim 的可执行文件名列表。
    List() ([]string, error)
    // Remove 删除指定可执行文件的 shim。
    Remove(execName string) error
}
```

**变更说明**：参数语义从 `tool` 改为 `execName`（可执行文件名）。因为现在为每个可执行文件生成独立 shim，shim 名=可执行文件名。Manager 本身逻辑不变（复制二进制到 shims/<name>），只是参数语义更准确。

### 步骤 4：shim/router 集成 binmap

**[internal/shim/router.go](file:///g:/AI-agent/workspace/DVM/internal/shim/router.go)** 修改：

```go
type defaultRouter struct {
    paths    system.PathsResolver
    state    state.Store
    binmap   binmap.Store  // 新增依赖
    exec     ExecFunc
}

func NewRouter(paths system.PathsResolver, state state.Store, binmap binmap.Store, exec ExecFunc) Router
```

**Route 流程更新**：
1. progName → stripExeExt → execName（如 `java.exe`→`java`）
2. **查 binmap**：`tool := binmap.Lookup(bm, execName)`；未找到则 fallback 用 execName 作为 tool（兼容旧版无 binmap 的情况，如 python）
3. 查 state 得 tool 的激活版本
4. 在 `runtimes/<tool>/<version>/` 下查找名为 `execName` 的可执行文件（先 root 后 bin/）
5. exec 进程替换

**Fallback 设计理由**：若用户未运行 `dvm init` 重建 binmap，或映射文件丢失，对 tool=exe 的情况（python）仍能工作，提升健壮性。

### 步骤 5：installer 集成 binmap + 多 shim + Uninstall

**[internal/installer/installer.go](file:///g:/AI-agent/workspace/DVM/internal/installer.go)** 修改：

**install 流程增加（解压成功后）**：
1. 扫描 `runtimes/<tool>/<version>/` 下的可执行文件：
   - 扫描根目录直接子文件
   - 扫描 `bin/` 子目录文件
   - 过滤：仅可执行文件（Unix 有 x 位；Windows 取 .exe/.bat/.cmd）
   - 去掉扩展名得 execName
2. 更新 binmap：为每个 execName 添加 `execName→tool` 映射
3. 为每个 execName 生成 shim（调用 `shimManager.Generate(execName)`）

**新增 Uninstall 方法**：
```go
func (i *defaultInstaller) Uninstall(tool, version string) error
```

流程：
1. 检查 `runtimes/<tool>/<version>/` 是否存在，不存在返回错误
2. 读 state，若该 tool 激活版本==version：
   - 调用 `state.SetActive(nil, tool)` 取消激活
   - 保存 state
3. 删除 `runtimes/<tool>/<version>/` 目录
4. 检查该 tool 是否还有其他版本安装（扫描 `runtimes/<tool>/` 下是否还有子目录）：
   - **无其他版本**：从 binmap 移除该 tool 的所有映射；删除该 tool 的所有 shim
   - **有其他版本**：保留 binmap 和 shim（切换版本即可用）
5. 完成

**依赖注入**：NewInstaller 增加 `binmapStore binmap.Store` 参数。

### 步骤 6：CLI uninstall 命令

**[internal/cli/uninstall.go](file:///g:/AI-agent/workspace/DVM/internal/cli/uninstall.go)**：

```go
var uninstallCmd = &cobra.Command{
    Use:   "uninstall <tool>@<version>",
    Args:  cobra.ExactArgs(1),
    RunE: func(cmd *cobra.Command, args []string) error {
        // 解析 tool@version（复用 runtime.Selector）
        // 组装依赖
        // 调用 installer.Uninstall(tool, version)
        // 输出：Uninstalled: jdk@21
    },
}
```

### 步骤 7：main.go 注入 binmap

**[cmd/dvm/main.go](file:///g:/AI-agent/workspace/DVM/cmd/dvm/main.go)** 修改：

`runShim` 函数组装 router 时注入 binmap.Store：
```go
binmapStore := binmap.NewStore(p.BinMapFile)
router := shim.NewRouter(paths, store, binmapStore, nil)
```

### 步骤 8：测试

| 测试文件 | 覆盖范围 |
|---------|----------|
| `internal/binmap/binmap_test.go` | Load 缺失/损坏/正常、Save 创建父目录、Add 幂等/不可变、RemoveByTool、Lookup、Tools 去重排序 |
| `internal/shim/manager_test.go` | 适配参数语义（execName），既有测试逻辑不变 |
| `internal/shim/router_test.go` | 新增：binmap 命中路由、binmap 未命中 fallback、binmap Store 错误传播 |
| `internal/installer/installer_test.go` | install 后 binmap 更新 + 多 shim 生成；Uninstall 成功/未安装/取消激活/清理 binmap+shim/保留其他版本 |
| `internal/cli/cli_test.go` | uninstall 命令注册 |
| `internal/system/home_paths_test.go` | BinMapFile 路径断言 |

**测试策略**：binmap 与 state 同模式（fakeStore + t.TempDir），fakeShimManager 已有 List/Remove 方法。installer Uninstall 测试用 fake binmap.Store。

---

## 关键设计点

### 1. 复用现有抽象
- `state.Store` 模式直接复用到 `binmap.Store`（接口 + jsonStore + Load/Save）
- `state.SetActive`/`state.GetActive` 纯函数模式复用到 `binmap.Add`/`binmap.Lookup`
- `runtime.Selector.Parse` 复用于 uninstall 参数解析
- `shim.Manager` 接口不变，仅参数语义从 tool 改为 execName

### 2. 跨平台（规则 5）
- 扫描可执行文件：Unix 校验 `info.Mode()&0o111 != 0`；Windows 取 `.exe`/`.bat`/`.cmd` 后缀
- execName 提取：Windows 去 `.exe` 后缀
- 所有路径 `path/filepath.Join`

### 3. 版本隔离（规则 3）
- binmap 仅存 `execName→tool`，不存版本
- 切换版本无需更新 binmap 或重新生成 shim
- uninstall 仅在该 tool 无其他版本时清理 binmap+shim

### 4. 不硬编码（规则 7、8）
- binmap 数据来自运行时扫描 bin/ 目录，非硬编码
- 不预设工具清单或可执行文件清单
- 无版本号常量

### 5. 健壮性
- binmap 文件丢失时 fallback 用 execName 作为 tool（兼容 python）
- uninstall 不存在的版本返回明确错误
- shim 生成/binmap 更新失败不阻断 install（warn 降级）

### 6. 无新依赖
- binmap 用 `encoding/json`（标准库）
- 文件扫描用 `os.ReadDir`（标准库）
- go.mod 不新增 direct 依赖

---

## 验证方法

### 单元测试
```powershell
go test ./... -count=1 -cover
```
binmap 包覆盖率目标 ≥ 90%。

### 端到端（模拟 JDK 多可执行文件）
1. `go build -o dvm.exe ./cmd/dvm`
2. `.\dvm.exe init`
3. 创建 mock JDK 21 runtime：
   ```powershell
   $jdkBin = "$env:USERPROFILE\.dvm\runtimes\jdk\21\bin"
   New-Item -ItemType Directory -Force -Path $jdkBin
   Copy-Item "C:\Windows\System32\where.exe" "$jdkBin\java.exe"
   Copy-Item "C:\Windows\System32\where.exe" "$jdkBin\javac.exe"
   ```
4. 手动调用 install 逻辑或复制 shim：
   ```powershell
   .\dvm.exe use jdk@21
   Copy-Item ".\dvm.exe" "$env:USERPROFILE\.dvm\shims\java.exe"
   Copy-Item ".\dvm.exe" "$env:USERPROFILE\.dvm\shims\javac.exe"
   # 写 binmap.json：{"entries":{"java":"jdk","javac":"jdk"}}
   ```
5. `$env:PATH = "$env:USERPROFILE\.dvm\shims;$env:PATH"`
6. `java notepad.exe` → shim 查 binmap 得 jdk → 查 state 得 21 → 路由到 runtimes/jdk/21/bin/java.exe
7. `javac notepad.exe` → 同样路由成功
8. `.\dvm.exe uninstall jdk@21` → 删除目录、取消激活、清理 binmap+shim
9. 验证 `java` 命令失效（shim 已删或 state 无激活）
10. 清理 `~/.dvm`

### 构建与静态检查
```powershell
go build ./...
go vet ./...
```

---

## 不在 v0.4 范围

- binmap 自动修复（文件损坏时从 runtimes 重建映射）— 后续考虑
- uninstall 清理 cache 中的下载包 — 留待后续
- `dvm shim refresh <tool>` 命令（重新扫描并生成 shim）— 后续考虑
- binmap 冲突检测（两个 tool 提供同名 exe）— 当前策略：后安装覆盖，先到先得
