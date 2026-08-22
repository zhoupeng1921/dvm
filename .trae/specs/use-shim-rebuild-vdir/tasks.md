# Tasks: use-shim-rebuild-vdir

关联 spec: `.trae/specs/use-shim-rebuild-vdir/spec.md`  
父 AC 标记：每条 TR 末尾标注对应的父 AC 号（如 `<AC-1>`）。  
语言：中文。

---

## Task 1：Runtime 模型 + Scanner 版本规范化 + Exists 双通道

**优先级**：high  
**前置**：无  
**输出**：
- `internal/runtime/model.go`：`Runtime` 结构体新增 `DirName string`。
- `internal/runtime/manager.go`：`Scan / ScanAll` 构造 Runtime 时剥 `<tool>-` 前缀（大小写不敏感），结果写在 `Version`；`DirName` 保留原名，`Path` 用 DirName 拼接。
- `internal/runtime/manager.go`：`Exists(tool, version)` 先按 `p.RuntimePath(tool, version)` 查（标准 install 路径），找不到再 `Scan(tool)` 比对规范化 Version。
- 新增/更新单测。

### 本地 TR（子验收条件）

| ID | 类型 | 描述（父 AC） | 通过条件 | 执行方式 |
|---|---|---|---|---|
| T1.1 | rule | Scan 对纯 version 目录（标准 install）Version == DirName，不改变（<AC-6>） | 临时 HOME 建 `runtimes/jdk/21.0.2/`，Scan 返回 `Runtime{Version:"21.0.2", DirName:"21.0.2"}` | unit test `TestManager_Scan_PureVersionDir` |
| T1.2 | rule | Scan 对 `<tool>-<version>` 目录剥前缀（<AC-1>） | 建 `runtimes/jdk/jdk-21.0.10/`，Scan 返回 `Version=="21.0.10"`、`DirName=="jdk-21.0.10"`、`Path` 末尾 `jdk-21.0.10` 正确，`Path` 与 `os.Stat` 命中一致 | 同 T1.1 单元文件新加 case，或 table-driven |
| T1.3 | rule | 前缀大小写不敏感（<AC-1>） | 建 `runtimes/JDK/JDK-17.0.20/` 作为 tool 目录名 —— 注意 tool 名是 `JDK`，规范化时应剥 `JDK-` 得到 `17.0.20` | unit test table-driven |
| T1.4 | rule | 目录名刚好 `<tool>-`（规范化后空串）→ Version 回退为 DirName（<NFR-3>） | 建 `runtimes/jdk/jdk-/` → `Version=="jdk-"` | unit test |
| T1.5 | rule | `Exists` 双通道 —— 对 "jdk/jdk-21.0.10" 场景按 version="21.0.10" 返回 true（<AC-3>） | `Exists("jdk", "21.0.10") == true`，即便 RuntimePath 拼出来的目录不存在 | unit test |
| T1.6 | rule | `Exists` 快速路径优先 —— 标准目录存在时直接 true（<AC-6>） | 纯 21.0.2 目录下 `Exists` 一次命中 | unit test 不依赖 Scan 也能 true（用只存在纯目录时 Scan 不用启动） |

**Blocked By**：无。  
**Completion Evidence**：T1.1–T1.6 单元 `go test ./internal/runtime/...` 全部通过，且 `go test ./...` 整体仍绿（<NFR-1>）。

---

## Task 2：Installer 新增 EnsureBinmapAndShims 接口 + 实现

**优先级**：high  
**前置**：Task 1 完成（因为 Ensure 需要用 Scanner 的规范化 Version 找 Runtime Path，且 Path 必须正确）。  
**输出**：
- `internal/installer/installer.go`：`Installer` 接口加 `EnsureBinmapAndShims(ctx context.Context, tool, version string) (changed bool, err error)`。
- `defaultInstaller` 实现：
  1. 用 scanner 找 tool@version → 拿到 Runtime.Path；
  2. 复用现有 `scanExecutables(runtimePath)` 得到 `execNames`；
  3. 对每个 execName：若 binmap 里不存在或值 != tool → `binmap.Add`，计数 `binmapAdded`；
  4. 对每个 execName：若 shim 磁盘文件不存在 → `shimManager.Generate`，计数 `shimCreated`；
  5. 返回 `changed = (binmapAdded + shimCreated > 0), nil`。
  6. scanner 找不到该版本 → 返回 `false, fmt.Errorf("未安装: %s@%s", tool, version)`。
- 新增 installer_test.go 单测（或扩展现有）。

### 本地 TR

| ID | 类型 | 描述（父 AC） | 通过条件 |
|---|---|---|---|
| T2.1 | rule | 对于"手动解压 jdk-21.0.10 + bin/java.exe"，Ensure 返回 `changed=true, err=nil`（<AC-4><AC-5>） | binmap.json 有 `"java": "jdk"`；shims/java.exe 非空。 |
| T2.2 | rule | 对于"dvm install 正常路径"（binmap + shim 已齐全），第二次调用 Ensure 返回 `changed=false, nil`（<AC-8>） | changed == false；binmap/shim 内容不变（用文件 hash 或字节比较确认）。 |
| T2.3 | rule | runtime 目录存在但**无 bin/**或无可执行 → Ensure 成功但 changed=false（<NFR-3>） | 返回 nil error，changed==false。 |
| T2.4 | rule | tool@version 完全没安装 → 返回 `未安装: xxx@yyy` error，changed=false（<AC-3>） | error.Error() 包含 `未安装` 或 `not installed`。 |
| T2.5 | rule | 性能：已全齐全的 Ensure 调用 ≤ 120 ms（<NFR-4>） | testing.Benchmark 或 for 循环多次平均取 max；CI 环境允许放宽到 500 ms。 |

**Blocked By**：无（Task 1 先做但 Ensure 只用了 Scanner.Exists + Scan 的现有接口，不需要新 DirName 字段——只要 Runtime.Path 对就行）。  
**Completion Evidence**：T2.1–T2.5 测试通过。

---

## Task 3：`dvm use` 调用 Ensure + 新的两行文案

**优先级**：high  
**前置**：Task 1 + Task 2 完成。  
**输出**：
- `internal/cli/use.go`：在 `store.Save(newState)` 成功后，构造 Installer（复用 `buildPruneInstaller` 同款模式 —— 无需 registry、无需 downloader，只要 paths/stateStore/binmapStore/shimManager + scanner。实际上现在我们有 `buildInstaller` 在 install.go，复用它）。
  - Wait，更精确：现在需要和 Installer 同款构造。把 Installer 构造封装一个轻量 helper（只用于本地 shim/binmap 同步），别重复写。
  - 然后调 `installer.EnsureBinmapAndShims(ctx, tool, resolved)`。
  - 按返回值打印两种文案之一；出错只 `cmd.ErrOrStderr()` 打 warning，不影响主流程 exitcode。
- 更新 use_test.go（如果有），或新增 use_test.go 覆盖。

### 本地 TR

| ID | 类型 | 描述（父 AC） | 通过条件 |
|---|---|---|---|
| T3.1 | rule | `use jdk 21` 在手动解压场景下 exitcode=0，输出包含 `Now using: jdk 21.0.10` 与 `Ensured ... shim(s) ... for jdk@21.0.10.`（<AC-3>） | 执行命令 + 字符串匹配。 |
| T3.2 | rule | 重复 `use jdk 21`（第二次）exitcode=0，输出第二行是 `Binmap and shims already in sync for jdk@21.0.10.`（<AC-8>） | grep 该字符串。 |
| T3.3 | rule | 若 EnsureBinmapAndShims 返回错误（例如构造权限受限的 HOME），主流程 exitcode 仍为 0，stderr 打印 `Warning: failed to ensure shims for jdk@21.0.10: <err>.`（<FR-2> 第一条） | exit 0 + stderr 含关键词。 |
| T3.4 | rule | use 后实际看结果：`shims/java.exe` 非空（<AC-4>），`binmap.json` 有 `"java": "jdk"`（<AC-5>） | 隔离 HOME 跑 + Get-Item + JSON 解析。 |

**Completion Evidence**：T3.1–T3.4 全通过。

---

## Task 4：list / current 输出正确性回归（主要是 Scanner 的副作用验证）

**优先级**：medium  
**前置**：Task 1。  
**说明**：list/current 都是读取 Runtime.Version（规范化后），所以 Task1 完成后**理论上**自动正确。但仍需加两个聚焦断言作为"明确证据"。

### 本地 TR

| ID | 类型 | 描述（父 AC） | 通过条件 |
|---|---|---|---|
| T4.1 | rule | `dvm list` 输出包含 `21.0.10`，**不包含**子串 `jdk-21.0.10`（<AC-1>） | 运行 list 后 Select-String/Select 双重检查。 |
| T4.2 | rule | `dvm current jdk`（激活后）输出**严格一行** `jdk 21.0.10`（<AC-2>） | 输出 `Trim()` 后等于该字符串。 |

**Completion Evidence**：两断言在 smoke.ps1 里作为明确检查通过。

---

## Task 5：smoke.ps1 + README-TEST 同步更新断言

**优先级**：medium  
**前置**：Tasks 1–4 全部实现。

### 本地 TR

| ID | 类型 | 描述（父 AC） | 通过条件 |
|---|---|---|---|
| T5.1 | rule | smoke.ps1 新增长断言段：**手动解压 `jdk-21.0.10` 格式的目录（带前缀）** → use（双参 `jdk 21`） → 验证 shim/java.exe、binmap "java→jdk"、list/current 输出（<AC-1><AC-2><AC-3><AC-4><AC-5><AC-7>）。 | smoke.ps1 全脚本 PASS 数自洽，exitcode=0。 |
| T5.2 | rule | smoke.ps1 的原 44 条断言仍然保留且通过（<NFR-1>）。 | 总计数 +新增断言 >= 44 + 新增条数，且 PASS == TOTAL。 |
| T5.3 | rule | README-TEST.md "涵盖断言点"表 + "§3 use + shim + binmap" 段同步更新为新语义（含 Ensured 输出说明）。 | 文字对齐新版本。 |
| T5.4 | rule | E2E fake-registry 10/10 仍然通过（<AC-6>）。 | 重跑 `run-e2e-fake-registry.ps1`。 |

**Completion Evidence**：T5.1–T5.4 全通过。

---

## Task 6：边缘 & 冲突场景测试（NFR-3）

**优先级**：medium（但不得破坏主流程）。  
**聚焦**：spec NFR-3 列出的 4 个边缘场景。

### 本地 TR

| ID | 类型 | 描述（父 AC） | 通过条件 |
|---|---|---|---|
| T6.1 | rule | version 规范化结果为空（目录名 == `<tool>-`）：回退 DirName，不 panic，不 error（<NFR-3>）。 | Scan 返回 Version==DirName，list 正常打印。 |
| T6.2 | rule | runtime 目录无 bin/ 且根目录无可执行：EnsureBinmapAndShims changed=false，err=nil（<NFR-3>）。 | 调用返回。 |
| T6.3 | rule | 权限受限（例如 shims 目录只读属性）：Ensure 返回 err，use 主流程 exit 0、stderr warn（<FR-2><NFR-3>）。 | 用 ACL 拒绝写入做手工测试或 mock binmapStore/shimManager 返回 error。 |
| T6.4 | rule | **规范化冲突**：同时存在 `jdk/21.0.10` 与 `jdk/jdk-21.0.10`，`dvm use jdk 21` 触发前缀多匹配 → 报错列出候选（按 DirName），不静默（<NFR-3>，Spec 开放问题 Q1 选 A）。 | error 包含 `有多个已安装版本匹配`、候选字符串包含 `21.0.10` 和 `jdk-21.0.10`。 |

**Completion Evidence**：T6.1–T6.4 全通过 → NFR-3 分 2/2。任缺 1 条 → 1/2（仍通过阈值）。

---

## 任务依赖图

```
Task1(Runtime/Scanner/Exists) ─┬─→ Task3(use) ───→ Task4 → Task5
                               └─→ Task2(Installer.Ensure) ──┘
Task6 (edge cases) 依赖 Task1+Task2，可和 Task3/4 并行跑独立分支。
```

## 独立 Review 前检查（Implementer 自检）

- [ ] `go test ./... -count=1` 全部 `ok`（NFR-1）
- [ ] smoke 全通过（exit 0，TOTAL == PASS）
- [ ] E2E fake 10/10 通过
- [ ] T1.6 没有把纯 version 场景的 Installer.RuntimePath 查找破坏（E2E 能覆盖）
- [ ] 所有 Completed task 均附 Completion Evidence（命令输出路径或测试名）
