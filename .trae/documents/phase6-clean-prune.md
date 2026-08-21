# DVM Phase 6 实现计划：清理命令组（`dvm clean` + `dvm prune`）

## Context

Phase 5 完成了 `dvm update`（含 `--check` 退出码），DVM 现在拥有完整生命周期：`init → install → use → shim → update → uninstall`。但日常维护场景仍存在三个缺口：

1. **下载缓存累积**：多次 `install`（或失败重试）后，`~/.dvm/cache/` 可能保留大量 zip/tar.gz，占据磁盘空间。
2. **shim / binmap 残留**：手动删除 runtimes 目录后，`shims/*.exe` 或 `binmap.json` 的条目可能残留；或者 `uninstall` 过程异常中止时需要手动复位。
3. **旧版本占用**：`jdk 11/17/21` 全部保留但只用 21，历史版本占用数 GB。

**驱动需求**：
- `dvm clean <target>`：快速清理不同类型本地资源（cache/shims/binmap/all），保证默认 dry-run 安全；`-f` 才真删。
- `dvm prune [tool][@version]`：按 keep=N（默认 2）批量清理非激活旧版本；显式支持 `--all` / 指定版本；删除复用 `installer.Uninstall` 以联动刷新 binmap + shim，保持路由一致性。

**核心约束（AI_RULES.md）**：
- 规则 1：所有操作限于 `~/.dvm`（clean/prune 不触碰 PATH/系统目录）
- 规则 3：版本完全隔离，prune 只删 tool@version 子目录，不跨版本共享
- 规则 6：100% 功能带 `*_test.go`（cleaner 包用 fakePath 测试不删真文件；installer.Prune 用 fakeScanner）
- 规则 7/8：不硬编码版本 / URL；clean/prune 不接触 registry（全部本地）

**已对齐决策**：
1. **clean 子命令**：`dvm clean <target>`，target ∈ {cache, shims, binmap, all}；默认 `dry-run`（仅列出），`-f, --force` 真删。
2. **prune 形式**：`prune [tool][@version] [--keep N] [--all] [--force/-f]`。无参等价 `--all`。`--keep` 默认 2（非 @v 场景）。**激活版本必保**：若候选被删是激活版本，强制跳过并在 dry-run 中标注 `(active protected)`；`prune <tool>@<active>` 报错拒绝（除非未来加 `--skip-active` 强删，本 Phase **不实现**）。
3. **prune 联动**：删除时调用 `installer.Uninstall(tool, version, noProgress)`，保证 binmap.json + shims 同步刷新，路由状态一致。
4. **dry-run 输出**：列出目标清单（路径 / 文件数 / 要删除的 tool@version），末尾提示 "Use --force to really remove"。本 Phase 不强制合计大小，留到后续优化。

---

## 目标结构

新增 1 个 internal 包 + 修改 installer 接口 + 新增 2 个 CLI 命令：

```
internal/
├── cleaner/                # 新增：clean 子命令的资源计算 + 执行（dry-run 先行）
│   ├── cleaner.go          # Target=cache/shims/binmap/all；Plan() → Apply(plan)；dry-run 与 force 复用
│   └── cleaner_test.go     # 用 os.MkdirTemp 建假的 ~/.dvm 测 dry-run / force 分支
├── installer/
│   └── installer.go        # 扩展 Installer 接口：新增 Prune()；实现（复用 Uninstall + keep 算法）
│   └── installer_test.go   # 新增 Prune 用例：keep=2、激活保护、指定 @v 单删、指定 @v=激活报错、all 多 tool、force/dry 返回 plan
├── state/
│   └── state.go            # 复用 GetActive（无需改动）
├── runtime/
│   └── manager.go          # 复用 Scan/Exists/ScanAll（无需改动，已满足）
└── cli/
    ├── clean.go            # 新增：dvm clean <target> [--force/-f]；默认 dry-run 清单输出
    └── prune.go            # 新增：dvm prune [tool][@version] [--keep N] [--all] [--force/-f]；默认 dry-run 清单输出
```

---

## 设计说明

### A. `internal/cleaner` 包

```go
package cleaner

// Target 是清理目标，取值 cache/shims/binmap/all
type Target string
const (
    TargetCache Target = "cache"
    TargetShims        = "shims"
    TargetBinmap       = "binmap"
    TargetAll          = "all"
)

// Item 表示一个将要被删除的条目，用于 dry-run 清单展示。
type Item struct {
    Path    string // 绝对路径
    Kind    string // file / dir / binmap
    Display string // 人类可读说明（例如 "cache: jdk-21.zip"）
}

// Plan 描述一次清理的待删集合。
type Plan struct {
    Target Target
    Items  []Item // 空数组 = 无需清理
}

// Cleaner 接口：Plan + Apply。生产实现基于 system.PathsResolver；测试可注入 fakePaths / fakeOS。
type Cleaner interface {
    Plan(target Target) (*Plan, error)
    Apply(plan *Plan) error // 真删；调用前必须 plan，确保 dry-run 与 force 删的东西完全一致
}

// NewCleaner(pathsResolver) Cleaner
```

- **TargetCache**：递归枚举 `p.Cache` 下所有文件，不删目录自身（空目录也保留，避免后续创建报错）；`Plan.Items` 每文件一条。
- **TargetShims**：递归枚举 `p.Shims` 下所有非目录（通常就是一堆 `.exe` 副本），shims 目录本身保留。
- **TargetBinmap**：不枚举文件，只在 Plan 中加一条 `{Kind:"binmap", Path: p.BinMapFile, Display:"binmap.json → reset to {}\"}`。Apply 时写 `{"entries":{}}` 并原子写，**不是删除文件**（保持 Store 的加载逻辑一致）。
- **TargetAll**：顺序合并 cache + shims + binmap 的 Plan；Apply 顺序相同。
- **错误策略**：Plan 阶段遇到 `ENOENT`（目录不存在）不报错，只返回空 Items；Apply 阶段若单个条目删失败，累积后整体返回错误（剩余条目继续删除，符合 Unix rm 的 best-effort 语义）。

### B. installer.Prune 扩展

```go
// installer.Installer 接口新增：

type PrunePlan struct {
    // Removed 是最终要删除的版本列表，按 tool 顺序。
    Removed []PruneVersion
    // Kept 是保留版本（含 active protected），用于 dry-run 输出原因。
    Kept []PruneVersion
}

type PruneVersion struct {
    Tool    string
    Version string
    Reason  string // removed / kept-active / kept-latest
}

// Prune 根据 spec 生成删除计划，force=true 时执行删除（调用 Uninstall），否则仅返回计划。
//
// spec 形式：
//   - ""（空串）+ all=true           → 对所有 tool 按 keep=N 运行 prune
//   - "<tool>" + all=false           → 对该 tool 按 keep=N 运行
//   - "<tool>@<version>" + all=false → 只删指定 tool@version（若激活则报错）。keep 参数被忽略。
//
// keep 仅对 tool-level 生效（不含 @v）。必须 ≥1，否则返回错误。
// 算法（tool-level）：
//   1. Scan(tool) → versions；按版本号降序（用 installer.compareVersion）
//   2. activeV = state.GetActive(tool)
//   3. 设置保留集合：保留排序前 keep 个版本；此外若 activeV 不在保留集合则强制保留（即实际保留数可能为 keep 或 keep+1）
//   4. 其余版本进入 Removed；Removed 内若含 activeV 直接拒绝（不应进入，步骤 3 已保）
Prune(ctx context.Context, spec string, all bool, keep int, force bool) (*PrunePlan, error)
```

- **spec 非法**：直接返回错误，和 Update/Install 同一规范。
- **@v 指定为激活版本**：返回错误 `"版本 %s 为 %s 当前激活版本，若强制删请手动 dvm use 其他版本后重试"`（Phase 6 不提供 `--skip-active`）。
- **force=false**：只组装 plan 返回，**不调用** Uninstall。

### C. CLI 命令

#### `dvm clean <target> [-f|--force]`

- Args：必须 1 个；target ∈ {cache, shims, binmap, all}，否则返回错误 `未知 target: %q (有效值: cache|shims|binmap|all)`。
- 默认（无 --force）：`Cleaner.Plan(target)` 后打印清单，结尾 `Would remove N items. Use --force to really remove.`
- --force：先 Plan（保证输出一致），再 `Apply(plan)`，打印 "Removed N items."。
- 进度文本按 `install.go / update.go` 的 `progress(fmt.Fprintf(cmd.OutOrStdout(), ...))` 风格。

#### `dvm prune [tool][@version] [-k N|--keep N] [-a|--all] [-f|--force]`

- Args：0 或 1 个；`len(args)==0 ⇔ all=true`；不能同时 `args==1 且含 @v 且 --all=true`（冲突报错）。
- `--keep`：默认 2；若 `<1` 返回错误 `--keep 必须 ≥ 1 (got: N)`；仅在无 `@v` 时使用。
- 默认 dry-run：调用 `Prune(spec, all, keep, false)`，打印：
  ```
  Would prune (dry-run):
    REMOVE  jdk@11
    KEEP    jdk@17   (active protected)
    KEEP    jdk@21   (latest)
  Use --force to really remove. Removed: X, Kept: Y.
  ```
- --force：调用 `Prune(spec, all, keep, true)`，Uninstall 产生的进度按 ProgressFunc 回写到 stdout，最后输出 `Pruned: X removed, Y kept.`。
- 当 @v=激活版本：打印明确错误提示 `Cannot prune jdk@17: it is the active version of jdk.`

---

## 实现步骤（TDD 顺序）

### 步骤 1：internal/cleaner 包 + 测试
- 先写 `cleaner_test.go`：`t.TempDir()` 构造 fake home，写 `cache/a.zip`、`shims/java.exe`、预设 binmap.json；分别验证：
  - Plan(cache) Items 数量 = cache 下文件数；Apply(force) 后文件不存在；
  - Plan(shims) Items 数量 = shims 下文件数；Apply 后 shims 目录仍存在但内容为空；
  - Plan(binmap) → 仅 1 条 binmap 条目；Apply 后 binmap.json 读回 = `{"entries":{}}`；
  - Plan(all) 合并三者数量；
  - 空目录 Plan 返回 0 item 不报错。
- 再写 `cleaner.go`，保证全部测试通过。

### 步骤 2：installer.Prune + 测试
- 先在 `installer_test.go` 追加 5+ Prune 用例：
  1. keep=2，激活=21，jdk 有 11/17/21 → plan.Remove=jdk@11，Kept=17+21，其中 21=(active protected)，17=(latest keep)
  2. keep=1，激活=17，jdk 有 11/17/21 → Remove={21,11}，Kept=17（keep+active 合并）
  3. `spec=jdk@11`（单个指定版本）→ Remove=jdk@11，其他不变；force 调用 Uninstall 删除 marker
  4. `spec=jdk@17` 且 active=17 → 返回错误（含 Cannot prune: active 字样）
  5. `all=true`，jdk={8,11,17,21} 激活=17，python={3.10,3.11,3.12} 未激活 keep=2 → 两 tool 均正确分类
  6. `keep=0` → 参数错误
- 在 `installer.go` 扩展接口 + defaultInstaller 实现 Prune：
  - 先 spec 解析分支（""/tool/tool@v）；
  - 使用现有 `getScanner()`、`stateStore.Load`、`compareVersion`、`sortVersionsDesc`（已存在）；
  - force=true 时逐个 `Removed` 调用 `i.Uninstall(tool, v, progress)`，把错误聚合为 `multierror`（实现用 `strings.Join` 或 `errors.Join`，Go 1.23 原生支持）。

### 步骤 3：CLI `clean.go` + `prune.go`
- 新增 `internal/cli/clean.go`：
  - cobra 命令：`Use: "clean <target>", Short: "清理本地资源（下载缓存 / shims / binmap）"`
  - `ValidArgs: []string{"cache","shims","binmap","all"}`（shell 补全友好）
  - flag：`-f, --force`
  - RunE：`pathsResolver` → `cleaner.NewCleaner(paths)` → Plan → force ? Apply : just print。
- 新增 `internal/cli/prune.go`：
  - cobra 命令：`Use: "prune [tool[@version]] [-k N] [--all] [-f]", Short: "清理旧版本运行时"`
  - flag：`-k, --keep 2`；`-a, --all`；`-f, --force`
  - Args 冲突检测：`args` 有且含 @v + `--all` 同时设置 → 错误
  - RunE：组装 `Installer`（共享 registry 吗？prune 不需要 registry，但 NewInstaller 仍需 registry 参数 → 传 `nil` OK：prune 不调用 registry 方法；或加个 Prune 时传 `registry.NewClient("")` 但内部不用 — 传 nil 最简洁，在 defaultInstaller 内保证 Prune 不触碰 registry 字段）
  - 输出：按 dry-run / force 两套文案。
- 在 `cli_test.go` 增加 2 条断言：
  - `findCmd("clean")` 有 ValidArgs，含 `cache/shims/binmap/all`；有 `--force/-f`
  - `findCmd("prune")` 有 `--keep/-k`（默认 2）+ `--all/-a` + `--force/-f`

### 步骤 4：回归与门禁
- `go test ./... -count=1 -cover`
- `go vet ./...` + `go build ./...`
- 命令级 smoke：`dvm help clean`、`dvm help prune`、`dvm clean`（无参报错缺 target）、`dvm prune jdk`（空环境 → 0 版本 → Nothing to prune）
- 规则 8 审计：clean/prune 全本地，不引入任何 URL。

---

## 交付清单

- [x] `.trae/documents/phase6-clean-prune.md`（本文件）
- [ ] `internal/cleaner/cleaner.go` + `cleaner_test.go`
- [ ] `internal/installer/installer.go` 新增 `Prune` + `installer_test.go` Prune 用例
- [ ] `internal/cli/clean.go` + `internal/cli/prune.go`
- [ ] `internal/cli/cli_test.go` 命令注册/flag 断言
- [ ] ✅ 所有门禁通过（test/vet/build/规则8）
