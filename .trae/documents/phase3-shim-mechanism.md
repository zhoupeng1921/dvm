# DVM Phase 3 实现计划：Shim 机制

## Context

Phase 0-2 让 DVM 具备 init/list/use/current/install/registry 命令，但 `dvm use jdk@21` 后用户在命令行输入 `java -version` 仍不识别——因为 ~/.dvm/shims 目录是空的，没有路由机制把 `java` 命令转发到激活版本。

**驱动需求**：AI_RULES 规则 4 明确要求"使用 shim 机制"拦截并路由所有工具命令到当前激活版本。这是 DVM 作为版本管理器的核心闭环。

**核心约束（AI_RULES.md）**：
- 规则 1：所有操作限于 `~/.dvm`
- 规则 2：运行时在 `~/.dvm/runtimes/<tool>/<version>`
- 规则 3：版本完全隔离
- **规则 4：使用 shim 机制** ← 本 Phase 核心
- 规则 5：路径用 `path/filepath`
- 规则 6：100% 测试覆盖

**已对齐决策**：
1. **Shim 实现方式**：DVM 主二进制副本作为 shim。启动时检测 `os.Args[0]` basename：若为 `dvm` 走 CLI 模式；若为其他（`java`/`python`）走 shim 路由模式。跨平台一致、自包含、无需 Go 工具链。
2. **生成时机**：`dvm install` 成功后自动为该 tool 生成 shim。
3. **PATH 注入**：Phase 3 同时实现 `dvm env` 命令输出 shell init 片段（不自动改写用户配置文件，只输出供用户添加）。

---

## 目标结构

新增 1 个 internal 包 + 3 个 CLI 命令文件 + main.go 扩展 + installer 集成：

```
internal/
├── shim/                 # 新增：shim 生成与路由
│   ├── manager.go        # Manager 接口 + 实现：Generate(tool)、List()、Remove(tool)
│   ├── router.go         # Router：解析 tool 名 → 读 state → 找 runtime binary → exec
│   ├── manager_test.go
│   └── router_test.go
├── installer/
│   └── installer.go      # 修改：Install 成功后调用 ShimManager.Generate(tool)
├── cli/
│   ├── shim.go           # 新增：dvm shim list/remove <tool>（手动管理）
│   ├── env.go            # 新增：dvm env --shell bash|powershell 输出 PATH 片段
│   └── cli_test.go       # 扩展：覆盖新命令
└── cmd/dvm/
    └── main.go           # 修改：启动时检测 shim 模式
```

---

## 实现步骤

### 步骤 1：shim 包 — Manager（生成/列出/删除）

**[internal/shim/manager.go](file:///g:/AI-agent/workspace/DVM/internal/shim/manager.go)**：

```go
// Manager 负责 shim 文件的生成与维护。
type Manager interface {
    // Generate 为指定 tool 创建 shim（复制当前可执行文件到 shims/<tool>[.exe]）。
    // 幂等：已存在则覆盖。
    Generate(tool string) error
    // List 返回已生成 shim 的 tool 名列表。
    List() ([]string, error)
    // Remove 删除指定 tool 的 shim。
    Remove(tool string) error
}
```

**关键实现细节**：
- `Generate(tool)` 用 `os.Executable()` 取当前 DVM 二进制路径，复制到 `shims/<tool>`（Unix）/ `shims/<tool>.exe`（Windows）
- 用 `runtime.GOOS == "windows"` 决定是否加 `.exe` 扩展名（跨平台路径处理，规则 5）
- 复制用 `io.Copy` + `os.Open`/`os.Create`，避免 `os.Link` 跨平台不一致
- 文件权限 0755（Unix 可执行位）

### 步骤 2：shim 包 — Router（命令路由）

**[internal/shim/router.go](file:///g:/AI-agent/workspace/DVM/internal/shim/router.go)**：

```go
// Route 解析 tool 名，查找激活版本的可执行文件并替换当前进程。
// 供 cmd/dvm/main.go 在 shim 模式下调用。
type Router interface {
    // Route 执行路由。progName 是 os.Args[0] 的 basename（去掉扩展名）。
    // args 是原命令行参数（不含 progName）。
    Route(progName string, args []string) error
}
```

**Route 流程**：
1. 从 `progName` 得到 tool 名（如 `java.exe` → `java`；`java` → `java`）
   - Windows 去掉 `.exe` 后缀
2. 读 `~/.dvm/state.json` 找 tool 的激活版本
   - 无激活版本：输出错误 `tool <tool> 未激活，请运行 dvm use <tool>@<version>` 并返回
3. 在 `runtimes/<tool>/<version>/` 下查找可执行文件：
   - Windows: 先 `<tool>.exe`，再 `bin/<tool>.exe`
   - Unix: 先 `<tool>`，再 `bin/<tool>`
   - 找不到：报错 `未在 <path> 找到可执行文件 <tool>`
4. 用 `exec.LookPath` 确认找到的二进制可执行
5. 进程替换：
   - Unix: `syscall.Exec`（同进程替换，信号/退出码透传）
   - Windows: `exec.Command` + `cmd.Stdin/out/err = os.Std*` + `cmd.Run()`，退出码透传

### 步骤 3：main.go 启动检测

**[cmd/dvm/main.go](file:///g:/AI-agent/workspace/DVM/cmd/dvm/main.go)** 修改：

```go
func main() {
    progName := cleanProgName(os.Args[0])
    if progName != "dvm" {
        // shim 模式：路由到激活版本
        router := shim.NewRouter(system.NewPathsResolver(system.NewOSHomeResolver()), state.NewStore(...))
        if err := router.Route(progName, os.Args[1:]); err != nil {
            fmt.Fprintln(os.Stderr, err)
            os.Exit(1)
        }
        return
    }
    cli.Execute()
}
```

**cleanProgName**：
- `filepath.Base(os.Args[0])` 取 basename
- Windows 上去掉 `.exe` 后缀（规则 5 跨平台）
- Unix 保持原样

### 步骤 4：installer 集成

**[internal/installer/installer.go](file:///g:/AI-agent/workspace/DVM/internal/installer/installer.go)** 修改：

- `defaultInstaller` 增加 `shimManager shim.Manager` 字段（依赖注入）
- `NewInstaller` 签名增加 `shimManager shim.Manager` 参数
- `Install` 成功后（解压完成、return nil 前）调用 `shimManager.Generate(tool)`
- shim 生成失败不阻断安装（warn 级别，输出到 progress 但不返回错误——安装本身已成功）

### 步骤 5：CLI 命令

**[internal/cli/shim.go](file:///g:/AI-agent/workspace/DVM/internal/cli/shim.go)**：
- `dvm shim list`：列出已生成 shim 的 tool
- `dvm shim remove <tool>`：删除指定 tool 的 shim
- 复用 `shim.Manager`

**[internal/cli/env.go](file:///g:/AI-agent/workspace/DVM/internal/cli/env.go)**：
- `dvm env --shell bash`：输出 `export PATH="$HOME/.dvm/shims:$PATH"`
- `dvm env --shell powershell`：输出 `$env:PATH = "$env:USERPROFILE\.dvm\shims;$env:PATH"`
- `dvm env --shell zsh`：同 bash
- `dvm env`（无 --shell）：输出通用提示，列出可用 shell
- 用 `system.PathsResolver` 取 shims 路径（跨平台，规则 5）

### 步骤 6：测试

| 测试文件 | 覆盖范围 |
|---------|----------|
| `internal/shim/manager_test.go` | Generate 创建文件、幂等覆盖、List 排序、Remove、不存在的 tool 处理、权限位（Unix） |
| `internal/shim/router_test.go` | Route 成功找到 binary、无激活版本报错、runtime 不存在报错、binary 不在 bin/ 也能找到、progName .exe 去除、路径注入防护 |
| `internal/cli/cli_test.go` | shim/env 命令注册、env 输出格式断言 |
| `internal/installer/installer_test.go` | 扩展：install 成功后 Generate 被调用；Generate 失败不阻断安装 |

**测试策略**：
- Router 用 fake state.Store + fake PathsResolver 注入（与 Phase 1-2 同模式）
- Manager 用 `t.TempDir()` 作为 DVM home，创建假的 DVM 二进制文件作为复制源
- exec 进程替换在测试中用接口抽象（`execFunc`）避免真的替换测试进程

测试目标覆盖率：shim 包 ≥ 85%。

---

## 关键设计点

### 1. 复用现有抽象
- `system.PathsResolver` 提供 Shims/Runtimes/StateFile 路径
- `state.Store` 读取激活版本
- `runtime.Selector` 不直接复用（shim 输入是 progName 不是 spec，但解析逻辑可参考）

### 2. 跨平台（规则 5）
- shim 文件名：Unix `<tool>`，Windows `<tool>.exe`
- progName 解析：Windows 去 `.exe` 后缀
- 进程替换：Unix `syscall.Exec`，Windows `exec.Command`
- 所有路径 `path/filepath.Join`

### 3. 不修改系统目录（规则 1）
- shim 仅写 `~/.dvm/shims/`
- env 命令只**输出**片段，不修改用户配置文件（安全）

### 4. 版本隔离（规则 3）
- shim 不持有版本信息，每次执行都读 state.json 动态路由
- 切换版本（`dvm use`）无需重新生成 shim

### 5. 简洁性
- shim 生成失败不阻断安装（降级处理）
- Router 不缓存 state，每次调用都读（避免陈旧状态）
- env 命令纯输出，无副作用

### 6. 无新依赖
- 进程替换：`os/exec`、`syscall`（标准库）
- 文件复制：`io` + `os`（标准库）
- go.mod 不新增 direct 依赖

---

## 验证方法

### 单元测试
```powershell
go test ./... -count=1 -cover
```
所有包通过，shim 包覆盖率 ≥ 85%。

### 端到端
1. `go build -o dvm.exe ./cmd/dvm`
2. `./dvm.exe init`
3. 创建 mock runtime：在 `~/.dvm/runtimes/jdk/21/bin/` 放一个假的 `java.exe`（打印 "mock java 21"）
4. `./dvm.exe use jdk@21`
5. 手动复制 dvm.exe 到 `~/.dvm/shims/java.exe`（模拟 install 自动生成）
6. `$env:PATH = "$env:USERPROFILE\.dvm\shims;$env:PATH"`
7. `java -version` → 应执行 mock java 21
8. `dvm use jdk@17`（不存在）→ 报错
9. `dvm env --shell powershell` → 输出 PATH 片段
10. `dvm shim list` → 显示 java
11. `dvm shim remove java` → 删除
12. 清理 `~/.dvm`

### 构建与静态检查
```powershell
go build ./...
go vet ./...
```

---

## 不在 v0.3 范围

- 自动修改 shell 配置文件（.bashrc/profile）— 只输出片段，安全优先
- shim 签名（Windows SmartScreen）— 留待正式发布
- 多版本并发（同一 tool 多个版本同时 PATH 可见）— DVM 模型为单激活版本
- shim 自更新（DVM 升级后旧 shim 兼容性）— 后续考虑
