# Spec: dvm use 激活后补齐 shim/binmap + 版本目录名前缀归一化

- 语言：中文
- 工作目录：`g:/AI-agent/workspace/DVM`
- 相关文档：`.trae/documents/phase3-shim-mechanism.md`, `.trae/documents/phase4-binmap-uninstall.md`

---

## 1. 问题

用户在 `artifacts/` 下手动验证 DVM 时，发现 **3 个紧密耦合的功能性缺陷**：

1. **`dvm use` 激活后，`java -version` 仍然命中系统 JDK 17**，而不是被 dvm 激活的 JDK 21。
   - 根因：用户的 JDK 是从外部解压放进 `~/.dvm/runtimes/jdk/jdk-21.0.10/` 的（非 `dvm install` 流程安装）。`registerExecutables`（扫描可执行→写 binmap→生成 shim）这个动作**只有在 `Installer.Install` 成功后才会调用**。`dvm use` 命令只写 `state.json`，不做 binmap/shim 补齐。于是：
     - `~/.dvm/binmap.json` 里没有 `"java": "jdk"` 映射；
     - `~/.dvm/shims/java.exe` 根本没生成；
     - 用户 PATH 里 `.dvm/shims` 即使在最前面，也不存在 `java.exe`；实际命中 `C:\Program Files\Eclipse Adoptium\jdk-17.x.x\bin\java.exe`。

2. **版本目录名是 "jdk-21.0.10"（手动解压默认名）时，`current` 输出 `jdk jdk-21.0.10`——"jdk jdk-" 前缀重复**，语义不专业。
   - 根因：`runtime.Manager.Scan()` 把子目录名 **原样** 作为 `Runtime.Version`。这在"目录名是纯版本号（如 `21.0.10`）"时正确（也是 `dvm install` 产物的默认命名），但主流发行版解压目录通常是 `<tool>-<version>`（Adoptium/Eclipse Temurin/OpenJDK/Oracle JDK/maven/python 全都是这约定），手动解压用户直接复制进来就会触发。

3. **输入语法奇怪也能误过：`dvm use jdk@jdk-21` → 解析成功，前缀匹配到 `jdk-21.0.10`**，用户输入时其实根本没想到 "@ 后面的 version 部分又自带 tool 前缀"。
   - 虽然语法上不违规，但配合问题 2 的输出，整个闭环看起来就像 bug。

> 注：问题 1 是阻塞级缺陷——"版本切换了，但命令还在跑旧版本"，任何用 `PATH + shim` 路由方案做版本管理的工具都不能接受。

---

## 2. 目标用户 & 核心目标

**用户**：
- A：手动解压 JDK/Node/Maven 的 DVM 用户（真实用户场景：公司内部离线机器、有 Oracle 账号下载私有 JDK、从 tar/zip 本地装开发工具）。
- B：通过 `dvm install` 标准安装的用户（保证回归，不能破坏现有行为）。

**核心目标**：
1. **G1（主要）**：手动解压的 runtime，跑完一次 `dvm use <tool>@<version>` 后：
   - `~/.dvm/binmap.json` 登记该 runtime 下所有可执行（`java.exe`→`jdk` 等）；
   - `~/.dvm/shims/` 下对每个可执行生成对应的 shim；
   - 因而 `where java` / `which java` **最先命中** `~/.dvm/shims/java[.exe]`（前提是用户已将 `.dvm/shims` 加入 PATH；这是 phase3 既定约定，由 `dvm doctor` 检查，不在本 spec 再额外改变）；
   - 最终：`java -version` 返回被激活 JDK 的版本号（或者因为 shim 本身成功执行 dvm-route，命中激活版本；用户环境里未设置 PATH 时 `dvm doctor` 仍然会正确告警）。

2. **G2（语义一致性）**：Scanner 把 `<tool>-<version>` 形式目录名**归一化为纯版本号**，保证 `list / current / use` 输出一致、干净，不出现 `jdk jdk-21.0.10` 这种重复。

3. **G3（回归零风险）**：`dvm install` 安装的目录（`<tool>/<纯版本>` 形式）保持完全兼容，所有现存单元/集成测试不变。

---

## 3. 非目标

- **不** 改 `dvm install` 的下载/校验/解压路径。
- **不** 重写 shim 路由逻辑（shim 已经是查表：binmap → tool → state → runtime path）。只保证 shim 在 `use` 后真实存在且查表表项齐全。
- **不** 改变 PATH 环境变量注入方式（这是 phase3 约定，由 shell profile / 手动完成；`dvm init` 会打印提示，`dvm doctor` 已检查）。
- **不** 自动卸载版本；`dvm prune` 逻辑不变。
- **不** 自动移除 `<tool>-` 前缀的真实目录；只做**显示/查找语义上**的映射。

---

## 4. 功能需求（Functional Requirements）

### FR-1 Scanner 返回"规范化 Version + 原始 DirName + 正确 Path"

> 为了不破坏 Installer/Uninstaller 用 `RuntimePath(tool, version)` 找"标准安装产物"的逻辑，同时支持用户手动解压的"目录名带 `<tool>-` 前缀"形式，`Runtime` 模型扩展字段。

**rule**：`runtime.Runtime` 结构体新增一个 `DirName string` 字段。
- 语义：`DirName` = 子目录的**真实名**（文件系统目录名，读入后不得变化）；
- 语义：`Version` = **规范化版本号**（剥去 `<tool>-` 前缀后的剩余部分）；
- 语义：`Path` = `<Runtimes根>/<tool>/<DirName>`，**永远**基于 DirName 拼接，保证能定位到真实目录。

**rule**：`runtime.Manager.Scan(tool)` 和 `ScanAll()` 在构建 `Runtime` 时执行以下版本规范化：
1. `dirName := e.Name()`
2. 候选规范化：若 `strings.EqualFold(strings.TrimSuffix(tool, "s"), ...)`... 等等，更具体：
   - 计算 `prefixExact := tool + "-"`
   - 计算 `prefixLower := strings.ToLower(prefixExact)`
   - 若 `strings.HasPrefix(dirName, prefixExact)`（精确大小写命中）→ `version = dirName[len(prefixExact):]`
   - 否则若 `strings.HasPrefix(strings.ToLower(dirName), prefixLower)`（大小写不敏感命中）→ `version = dirName[len(prefixExact):]`
   - 否则 → `version = dirName`（不变）
3. 规范化后如果 `version == ""`（即目录名恰好等于 `<tool>-`，极端情况）→ 回退为 `version = dirName`，保证 Version 非空。
4. `Path` 始终使用 `filepath.Join(base, dirName)`。
5. `DirName` 始终等于 `dirName`。

**rule**：`Manager.Exists(tool, version)` 做双通道查找：
1. 快速路径：先按标准目录 `p.RuntimePath(tool, version)` 检查存在性；
2. 回退路径：若不存在，则调用 `Scan(tool)`，遍历返回的 Runtimes，**比较规范化的 `Version` 字段**，如果有相等则返回 `true`。
   - 这样 `Exists("jdk", "21.0.10")` 对于目录 `jdk/jdk-21.0.10/` 也返回 true，和 Scan 的结果一致。

**rule**：`list` 命令输出、`current` 命令输出、`use` 命令输出，**全部使用规范化的 `Runtime.Version`**。不再出现"jdk jdk-"重复。

### FR-2 `dvm use` 在写激活后补齐 binmap + shim

**rule**：`use` 子命令在 `store.Save(newState)` 成功后，**额外调用一次** `installer.EnsureBinmapAndShims(tool, resolvedVersion)`。调用失败仅输出告警并继续（因为 state 已经写入，激活语义仍然成立；补齐失败只是 shim 没生成，不影响其它操作），**不返回非零 exitcode**。打印格式：
- 成功且有新增：`Ensured <N> shim(s) and <M> binmap entry(ies) for <tool>@<version>.`
- 成功但原本就齐全：`Binmap and shims already in sync for <tool>@<version>.`
- 失败（warn）：`Warning: failed to ensure shims for <tool>@<version>: <err>.`

**rule**：`Installer` 接口新增 `EnsureBinmapAndShims(ctx context.Context, tool, version string) (changed bool, err error)` 方法。其语义：
1. 通过 Scanner 查找 tool@version 对应的 Runtime；找到后得到 `runtimePath`（用 Runtime.Path，保证兼容两种目录名）。找不到返回 `false, fmt.Errorf("未安装: %s@%s", tool, version)`。
2. 在该 runtimePath 上调用 `scanExecutables`（和 Install 流程中的 scanExecutables **同一套实现**，不许重写第二份），得到 `execNames`。
3. 读 binmap，对每个 execName 执行 `binmap.Add`。如果任意映射有变更（即原本不存在，现在被新增），计 `binmapAdded++`。
4. 对每个 execName 调用 `shimManager.Generate`。如果 shim 文件在磁盘上原本不存在，计 `shimCreated++`。
5. 返回 `changed = (binmapAdded + shimCreated > 0), nil`。
6. 任何步骤出错直接 `return false, err`。

> 约束：scanExecutables 现在在 `installer` 包里是未导出函数。**保持其位置不变**；Installer.EnsureBinmapAndShims 的实现直接调用它。use 命令通过 Installer 接口间接调用。

### FR-3 CLI 命令输出的最终形态（可直接观察验证）

**rule**：`dvm current jdk` 对"有激活版本"的情况输出严格形如：
```
jdk 21.0.10
```
- 即：`<tool> <单个空格> <version>\n`。
- `<version>` 是规范化后版本号（绝不带 tool 前缀重复）。
- 不打印 `@`。

**rule**：`dvm use jdk@21.0.10`、`dvm use jdk 21` 成功后输出严格形如：
```
Now using: jdk 21.0.10
Ensured 2 shim(s) and 2 binmap entry(ies) for jdk@21.0.10.
```
- 若手动安装前其实 `binmap/shim` 已全齐全（dvm install 的正常路径）→ 第二行改为 `Binmap and shims already in sync for jdk@21.0.10.`。

**rule**：`dvm list` 对单个 runtime 的树输出（` └──21.0.10`）部分为规范化 version，不再是 `jdk-21.0.10`。

---

## 5. 非功能需求（Non-Functional Requirements）

### NFR-1 回归兼容（rule）

**rule**：`go test ./... -count=1` 全部通过（当前 14 个包）。不得引入新的测试失败。

### NFR-2 隔离 E2E（rule）

**rule**：新 smoke 必须新增长 1 个"手动解压 JDK + use 后 shim/java.exe 存在且非空 + binmap 有 java→jdk 映射"的断言点（对应当前 `artifacts/run-smoke-local.ps1` 的补充 section）。更新 README-TEST.md 的 smoke 断言列表。

### NFR-3 健壮性（rubric, 阈值 1/2）

**rubric（评分维度：错误容忍度 / 边界情况）**：
- scale 0-2：
  - `2`：对以下边缘场景有良好处理（不 panic、返回可读错误、不破坏数据）：
    - version 规范化结果为空（目录名等于 `<tool>-`）；
    - runtime 目录为空或无 `bin/`、无可执行文件；
    - user 没写权限导致 shim 生成失败；
    - 同时存在 `jdk/jdk-21.0.10/` 和 `jdk/21.0.10/`（两个不同目录名、规范化后 version 完全相同 → 触发 `dvm use jdk 21` 前缀匹配时候选冲突，应报错并列出两个真实 DirName）。
  - `1`：上述边缘场景至少 3/4 满足；
  - `0`：边缘场景有 panic 或破坏数据。

### NFR-4 性能（rule）

**rule**：`EnsureBinmapAndShims` 对于已有 binmap+shim 齐全的标准安装路径，执行时间应 **≤ 120 ms**（典型 JDK 21 安装：1 个 bin 目录 ≈ 30 个 .exe 文件，主要开销是 os.Stat 30 次 + JSON 读 1 次 + 文件存在检查 30 次）。不得超过 1 秒。

---

## 6. 约束 / 依赖 / 假设

**约束**：
1. 不引入新的 Go 依赖（当前 go.mod 只有 `spf13/cobra`, `spf13/viper`, `pelletier/go-toml/v2`, `hashicorp/go-multierror` 等标准组合）。
2. 跨平台（Windows/Linux/macOS）继续保持。新逻辑不得依赖平台专有 API。

**依赖**：
- 已有 `internal/installer.scanExecutables` 实现 —— EnsureBinmapAndShims 复用。
- 已有 `runtime.Manager.Exists/Scan` —— 改造版本规范化后兼容调用。
- 已有 `binmap.Add/Load/Save`、`shim.Manager.Generate` —— 复用。

**假设**：
- 用户已按 `dvm init` 提示把 `~/.dvm/shims` 加入 PATH（这是 shim 方案生效的前提；`dvm doctor` 会验证）。本 spec 只保证 `.dvm/shims/java.exe` **存在且有效**。
- 主流发行版的目录名是 `<tool>-<version>`（例如 `jdk-21.0.10`）。本 spec 只处理这一种前缀形式，对于其它自定义前缀（如 `temurin-21`、`openjdk-21-ea`）不强行剥离（用户也可以 `dvm use jdk@temurin-21` 直接用完整 dirName），只需保证"规范化失败时回退原状（FR-1 第二步第 3 条）"。

---

## 7. 开放问题（待回答）

1. **Q1**：对于规范化后 version 完全相同但 DirName 不同的两个目录（`jdk/21.0.10` 和 `jdk/jdk-21.0.10` 并存），期望的 `dvm use jdk 21` 行为是什么？
   - 选项 A（推荐）：报错"多个已安装版本匹配，请用完整目录名"，列出两个候选（和前缀多匹配时的策略一致）。
   - 选项 B：优先级选择"纯 version 形式"的那个（即 `21.0.10` 优先于 `jdk-21.0.10`），自动选它。
   - **当前 spec 选 A（显式冲突 > 隐式选择）**；如用户需要 B，再改。

2. **Q2**：EnsureBinmapAndShims 的告警 —— 当同一个 execName（例如 `"java"`）已经在 binmap 里映射给了旧的 tool（例如 `"graalvm"`），现在安装的 jdk 也有 `java.exe`，`binmap.Add(bm, "java", "jdk")` 会不会覆盖？
   - 查看 `binmap.Add` —— 如果覆盖语义是"last write wins"，那 `use jdk@21` 就会"抢"映射；如果语义是"存在就保持原映射"，那 `java` 会继续指向 graalvm，和刚激活的 jdk 不一致。
   - **需要先查看 binmap.Add 的实现再定策略**。期望：对于 use → EnsureBinmapAndShims 场景，**Add 语义应为 last-write-wins**（当前激活的 tool 的可执行优先），或单独提供 `Set`/`Upsert` 接口。这个在 Plan 阶段落实到任务。

---

## 8. 验收标准（Acceptance Criteria）

### 核心 AC（rule，必须全部满足）

| ID | 类型 | 描述 | 观测方式 |
|---|---|---|---|
| AC-1 | rule | **用户手动在 `~/.dvm/runtimes/jdk/jdk-21.0.10/bin/java.exe` 放入 JDK 后**，`dvm list` 的 version 显示为 `21.0.10`（不带头上的 `jdk-`）。 | 跑 `dvm list`，字符串匹配 `21.0.10` 且 **不含** `jdk-21.0.10`。 |
| AC-2 | rule | **`dvm current jdk`（激活后）严格输出 `jdk 21.0.10\n`**，没有重复前缀。 | 隔离 HOME 跑 use → current → grep `^jdk 21\.0\.10$`。 |
| AC-3 | rule | **`dvm use jdk 21`（双参）在手动解压 jdk-21.0.10 的场景下成功**，exitcode=0，输出包含 `Now using: jdk 21.0.10`。 | 运行命令 + $LASTEXITCODE=0。 |
| AC-4 | rule | `use` 完成后，**`~/.dvm/shims/java.exe` 存在且大小 > 0**。 | `Test-Path` + `(Get-Item).Length > 0`。 |
| AC-5 | rule | `use` 完成后，**`~/.dvm/binmap.json` 包含 `"java"` 键且值为 `"jdk"`**。 | `Get-Content binmap.json` 用 JSON 解析验证。 |
| AC-6 | rule | E2E fake-registry（dvm install 路径）的 10 条断言仍然全部通过。 | `run-e2e-fake-registry.ps1` 结果 `10/10 PASSED`，EXIT=0。 |
| AC-7 | rule | 新版 smoke（`run-smoke-local.ps1`）新增对应断言后仍然通过。 | `run-smoke-local.ps1` 结果 `XX/XX PASSED`，EXIT=0。 |
| AC-8 | rule | 重复调用 `dvm use jdk 21` 两次，第二次不报错，exitcode=0；输出第二行是 "already in sync"（不重做 binmap/shim 的幂等证明）。 | 跑两遍观察日志文案。 |
| AC-9 | rule | 如果用户没加 `.dvm/shims` 到 PATH（典型疏漏），`dvm doctor` 继续能正确报告不健康。 | 本 spec 不改 doctor，但回归验证 doctor 的 [OK]/[FAIL] 不变。 |

### 质量 AC（rubric）

| ID | 类型 | 评分项 | 阈值 |
|---|---|---|---|
| AC-Q1 | rubric | 重复错误处理（NFR-3）得分 | ≥ 1/2 |
| AC-Q2 | rubric | EnsureBinmapAndShims 对"标准 install 产物已全齐全"场景耗时 | ≤ 120 ms 或 score 2/2 |
