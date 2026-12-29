// Package installer 编排 DVM 运行时安装与卸载全流程：
//
//	Install:   registry.Resolve → downloader.Download → extractor.Extract → 扫描可执行文件 → 更新 binmap + 生成 shim
//	Uninstall: 检查激活状态 → 取消激活 → 删除目录 → 清理 binmap + shim（若该 tool 无其他版本）
//
// 所有依赖通过接口注入，便于测试用 fake 替身完全离线。
// 所有操作限于 ~/.dvm（规则 1），安装目标 runtimes/<tool>/<version>，
// 版本完全隔离（规则 3）。所有路径用 path/filepath 跨平台（规则 5）。
package installer

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	goruntime "runtime"
	"sort"
	"strconv"
	"strings"

	"gitee.com/zhoushouyi/dvm/internal/binmap"
	"gitee.com/zhoushouyi/dvm/internal/downloader"
	"gitee.com/zhoushouyi/dvm/internal/extractor"
	"gitee.com/zhoushouyi/dvm/internal/registry"
	runtimelib "gitee.com/zhoushouyi/dvm/internal/runtime"
	"gitee.com/zhoushouyi/dvm/internal/shim"
	"gitee.com/zhoushouyi/dvm/internal/state"
	"gitee.com/zhoushouyi/dvm/internal/system"
)

// ProgressFunc 是进度回调，用于输出阶段性文本状态行。
// 不返回错误，避免影响安装流程；调用方注入的 writer 决定输出位置。
type ProgressFunc func(format string, args ...any)

// UpdateCheckRow 描述单一 tool 的升级检查结果（仅 CLI --check 输出，安装逻辑只读不写）。
type UpdateCheckRow struct {
	// Tool 名称，如 jdk。
	Tool string
	// Installed 本地已安装版本列表，按"最新在前"降序，已用逗号连接，供直接展示。
	Installed string
	// Active 是当前激活的版本（如 21），若未激活则空串。
	Active string
	// Latest 是 registry 中该 tool 的最新版本号；若 registry 未收录则为空串。
	Latest string
	// Upgradable 为 true 时表示：最新版本 > 所有本地已安装的最大版本。
	// CLI 仅展示 Upgradable=true 的结果行。
	Upgradable bool
}

// Installer 编排安装与卸载流程。
type Installer interface {
	// Install 解析、下载、校验、解压并注册指定 tool@version。
	// 若该版本已安装，返回错误。
	// 任何步骤失败均回滚已创建的临时文件/目录。
	Install(ctx context.Context, tool, version string, progress ProgressFunc) error

	// Uninstall 删除指定 tool@version 的运行时。
	// 若该版本是当前激活版本，自动取消激活。
	// 若该 tool 无其他版本，清理对应的 binmap 映射与 shim。
	Uninstall(tool, version string, progress ProgressFunc) error

	// Update 升级（或降级/重装）tool 版本。
	//
	// spec 形式：
	//   - "tool"        → 从 registry 取该 tool 的最新版本为目标
	//   - "tool@version" → 升级到指定精确版本
	//
	// force 为 true 时，若目标版本已安装，先 Uninstall 再重新 Install（用于修正版/修复损坏）。
	//
	// 返回值 installedVersion 是最终安装/跳过的目标版本号，便于调用方输出。
	//
	// 激活策略：若 state 中该 tool 已存在激活版本且与目标版本不同，安装成功后自动切激活到新版本。
	// 若 state 中该 tool 未激活，则保持未激活（不强制切激活）。
	//
	// 失败回滚：
	//   - 非 force 模式：安装失败绝不触碰旧版本目录与激活状态。
	//   - force 模式：Uninstall 删除旧版本后，安装失败时仅回滚新版本目录/缓存（旧版本确实删除，符合 force 语义）。
	Update(ctx context.Context, spec string, force bool, progress ProgressFunc) (installedVersion string, err error)

	// CheckUpdates 读取所有本地已安装（或指定单一 tool）的运行时，对比 registry 最新版本，
	// 返回"可升级"的行列表。
	//
	// 当 toolFilter=="" 时扫描全部已安装 tool；否则仅处理指定 tool。
	// 若某个已安装 tool 在 registry 中无条目（LatestVersions 返回空），视为"无法判定"，
	// 不输出错误，直接跳过该行。
	// 若某个 tool 的 LatestVersions 因网络/解析失败返回错误：
	//   - 指定单一 tool 场景：返回错误，便于调用方区分"无最新"与"获取失败"；
	//   - 多 tool 场景：该 tool 跳过，不中断其他 tool 的检查。
	CheckUpdates(ctx context.Context, toolFilter string) ([]UpdateCheckRow, error)

	// Prune 删除旧版本运行时。
	//
	// 参数：
	//   - spec：空串（结合 all=true 表示所有 tool）、"<tool>"（对指定 tool 按 keep 策略）、"<tool>@<version>"（只删单个指定版本）。
	//   - all：当 spec=="" 时必须为 true，表示批量处理所有 tool。
	//   - keep：tool-level 时保留最新 N 个版本（含 active protected），必须 ≥1；spec=@v 场景该参数忽略。
	//   - force：true 时真调用 Uninstall 删除；false 时仅返回 plan（dry-run）。
	//
	// 激活版本保护：
	//   - spec=<tool>@<activeV> 时直接返回错误（不允许强删激活）。
	//   - spec=<tool>/all 按 keep 分类时，若 active 版本不在 keep 窗口，自动追加保留，确保不删激活版本。
	//
	// 返回 PrunePlan 中 Removed/Kept 用于 CLI dry-run 与 force 摘要输出。
	Prune(ctx context.Context, spec string, all bool, keep int, force bool, progress ProgressFunc) (*PrunePlan, error)

	// EnsureBinmapAndShims 对一个已安装的 tool@version 补齐 "扫描可执行 → binmap.Add → shim.Generate"
	// 三步动作。专门用于手动解压场景（非 dvm install 流程）的用户，在 `dvm use` 后同步 shim/binmap。
	// 复用与 Install 完全相同的 scanExecutables 实现，避免维护第二份逻辑。
	//
	// changed == true 表示本次调用实际新增了 binmap 映射或生成了新 shim 文件；
	// changed == false 表示调用前 binmap + shims 就已经与该版本的可执行清单一致（幂等）。
	// 错误时返回 changed=false。
	EnsureBinmapAndShims(ctx context.Context, tool, version string) (changed bool, err error)
}

// defaultInstaller 是 Installer 的默认实现。
type defaultInstaller struct {
	registry         registry.Client
	downloader       downloader.Downloader
	extractorFactory func(archiveType string) (extractor.Extractor, error)
	paths            system.PathsResolver
	stateStore       state.Store
	binmapStore      binmap.Store
	shimManager      shim.Manager
	scanner          runtimelib.Scanner
}

// NewInstaller 创建 Installer。
// 依赖注入所有组件，便于测试用 fake 替身。
// shimManager/binmapStore 可为 nil（跳过对应步骤）。
// scanner 若为 nil，会在首次需要时基于 paths 构造 runtime.Manager。
func NewInstaller(
	reg registry.Client,
	dl downloader.Downloader,
	extractorFactory func(archiveType string) (extractor.Extractor, error),
	paths system.PathsResolver,
	stateStore state.Store,
	binmapStore binmap.Store,
	shimManager shim.Manager,
) Installer {
	return &defaultInstaller{
		registry:         reg,
		downloader:       dl,
		extractorFactory: extractorFactory,
		paths:            paths,
		stateStore:       stateStore,
		binmapStore:      binmapStore,
		shimManager:      shimManager,
	}
}

// NewInstallerWithScanner 类似 NewInstaller，但可显式注入 Scanner（用于测试注入 fakeScanner）。
// 生产代码仍优先使用 NewInstaller。
func NewInstallerWithScanner(
	reg registry.Client,
	dl downloader.Downloader,
	extractorFactory func(archiveType string) (extractor.Extractor, error),
	paths system.PathsResolver,
	stateStore state.Store,
	binmapStore binmap.Store,
	shimManager shim.Manager,
	scanner runtimelib.Scanner,
) Installer {
	return &defaultInstaller{
		registry:         reg,
		downloader:       dl,
		extractorFactory: extractorFactory,
		paths:            paths,
		stateStore:       stateStore,
		binmapStore:      binmapStore,
		shimManager:      shimManager,
		scanner:          scanner,
	}
}

// getScanner 返回 scanner，未注入时使用 paths 构造 runtime.Manager（按需创建避免 Install 路径热依赖）。
func (i *defaultInstaller) getScanner() (runtimelib.Scanner, error) {
	if i.scanner != nil {
		return i.scanner, nil
	}
	mgr := runtimelib.NewManager(i.paths)
	i.scanner = mgr
	return mgr, nil
}

// resolveRuntimeDir 返回 tool@version 对应的真实安装路径。
//
// 解析顺序（和 runtime.Manager.Exists 保持双通道语义一致）：
//  1. 快速路径：标准目录 p.RuntimePath(tool, version) 若是目录直接返回（dvm install 标准产物）。
//  2. 回退路径：扫描已安装 runtimes，按 规范化 Version == version 或 原始 DirName == version
//     的第一条命中，返回其真实 Path（兼容用户手动解压的 <tool>-<version> 前缀目录名）。
//
// 找不到返回 ("", fmt.Errorf("%s@%s 未安装"))。
func (i *defaultInstaller) resolveRuntimeDir(tool, version string) (string, error) {
	if tool == "" || version == "" {
		return "", fmt.Errorf("tool 与 version 不能为空")
	}
	p, err := i.paths.Paths()
	if err != nil {
		return "", fmt.Errorf("解析路径失败: %w", err)
	}
	// 1) 快速路径：标准产物目录。
	standard := p.RuntimePath(tool, version)
	if ok, derr := isDir(standard); derr != nil {
		return "", fmt.Errorf("检查标准目录失败: %w", derr)
	} else if ok {
		return standard, nil
	}
	// 2) 回退：Scan 后按 Version 或 DirName 匹配。
	sc, serr := i.getScanner()
	if serr != nil {
		return "", fmt.Errorf("创建扫描器失败: %w", serr)
	}
	list, rerr := sc.Scan(tool)
	if rerr != nil {
		return "", fmt.Errorf("扫描运行时失败: %w", rerr)
	}
	for _, r := range list {
		if r.Version == version || r.DirName == version {
			return r.Path, nil
		}
	}
	return "", fmt.Errorf("%s@%s 未安装", tool, version)
}

// progress 调用 progress 回调，若为 nil 则忽略。
func callProgress(p ProgressFunc, format string, args ...any) {
	if p == nil {
		return
	}
	p(format, args...)
}

// Install 执行安装全流程（Phase 2.1 强化版）。
//
// 流程：
//  1. Header：输出 DVM Installer + Tool/Version/Platform + Provider（如有）。
//  2. Resolve：通过 registry 找到 RuntimeVersion（含平台优先/通配 fallback）。
//  3. Cache：已知 hash 且 cache 命中（VerifyFile OK）→ 跳过下载；hash 已知但 cache 校验失败 → 删除 cache 重下；
//     hash 未知 → 始终重新下载（无法复用 cache）。
//  4. Download：调用 downloader（带 ProgressCallback 驱动 ASCII 进度渲染）。
//  5. Verify：显式告知 OK / skipped 状态行。
//  6. Extract：解压到 runtimes/<tool>/<version>-installing.tmp/；解压完成后按 Home 偏移提升内容；
//     Bin 自检：RV.Bin 中声明的每个路径必须存在，失败则删除 tmp 目录（不落地正式目录）。
//  7. 原子 rename：tmp → 正式目录（若正式目录已存在且非空 → 拒绝覆盖，先提示 uninstall）。
//  8. registerExecutables → 最终 "Installed successfully"。
func (i *defaultInstaller) Install(ctx context.Context, tool, version string, progress ProgressFunc) error {
	p, err := i.paths.Paths()
	if err != nil {
		return fmt.Errorf("解析路径失败: %w", err)
	}

	// 1) Header（先显示用户输入，便于知道是谁触发的）
	callProgress(progress, "DVM Installer")
	callProgress(progress, "Tool: %s", tool)
	callProgress(progress, "Request: %s@%s", tool, version)

	// 2) Resolve（在确定 targetDir 之前先拿到"真正解析到的精确版本号 rv.Version"）
	//    支持前缀匹配：如 maven@3 → registry 中匹配到最高的 3.9.16，则最终以 3.9.16
	//    作为版本目录名，避免 runtimes/maven/3 这种歧义命名。
	callProgress(progress, "解析元数据: %s@%s", tool, version)
	rv, err := i.registry.Resolve(ctx, tool, version)
	if err != nil {
		return fmt.Errorf("解析元数据失败: %w", err)
	}
	resolvedVersion := rv.Version
	if resolvedVersion == "" {
		resolvedVersion = version
	}
	if resolvedVersion != version {
		callProgress(progress, "解析到精确版本: %s (由 %s 前缀匹配)", resolvedVersion, version)
	}
	// 后续"版本号"语义一律使用 resolvedVersion（含 targetDir、输出、已安装检查等）。
	platformKey := rv.Platform
	if platformKey == "" {
		platformKey = strings.ToLower(fmt.Sprintf("%s-%s", goruntime.GOOS, goruntime.GOARCH))
	}
	callProgress(progress, "Version: %s", resolvedVersion)
	callProgress(progress, "Platform: %s", platformKey)
	if s := strings.TrimSpace(rv.ProviderFile); s != "" {
		callProgress(progress, "Provider: %s", s)
	}

	// 规则 2/3：目标目录 runtimes/<tool>/<resolvedVersion>，版本完全隔离。
	targetDir := p.RuntimePath(tool, resolvedVersion)

	// 已安装则报错（避免覆盖既有版本）。
	if exists, err := isDir(targetDir); err != nil {
		return fmt.Errorf("检查已安装失败: %w", err)
	} else if exists {
		return fmt.Errorf("%s@%s 已安装", tool, resolvedVersion)
	}

	// 3) Cache 路径（~/.dvm/cache/downloads/<tool>-<version>.<ext>）。
	downloadsDir := filepath.Join(p.Cache, "downloads")
	if err := os.MkdirAll(downloadsDir, 0755); err != nil {
		return fmt.Errorf("创建 cache/downloads 目录失败: %w", err)
	}
	cacheFile := filepath.Join(downloadsDir, fmt.Sprintf("%s-%s.%s", tool, resolvedVersion, archiveExt(rv.Archive)))

	// 兼容老 TOML 条目的 SHA256 字段；当 RuntimeVersion 新字段 HashHex/HashAlgo
	// 已填则优先（来自 YAML provider），否则回退到老字段 SHA256 + 默认 sha256。
	hashHex := strings.TrimSpace(rv.HashHex)
	hashAlgo := strings.ToLower(strings.TrimSpace(rv.HashAlgo))
	if hashHex == "" && strings.TrimSpace(rv.SHA256) != "" {
		hashHex = strings.TrimSpace(rv.SHA256)
		hashAlgo = "sha256"
	}

	// Cache hit 尝试：仅当 hash 已知（能判断 cache 是否有效）。
	cacheHit := false
	if hashHex != "" {
		if st, serr := os.Stat(cacheFile); serr == nil && !st.IsDir() && st.Size() > 0 {
			skipped, verr := downloader.VerifyFile(cacheFile, hashHex, hashAlgo)
			switch {
			case verr == nil && !skipped:
				cacheHit = true
				callProgress(progress, "Cache hit: %s", cacheFile)
			case verr != nil:
				callProgress(progress, "Cache corrupted, removing: %v", verr)
				_ = os.Remove(cacheFile)
			default:
				// skipped（理论不会出现，因 hashHex != ""）：当作 miss。
			}
		}
	}

	// 4) Download（仅 cache miss 时）。
	if !cacheHit {
		// 初始化 ASCII 进度渲染状态（百分比跳变刷新，避免刷屏）。
		prevPct := -1
		dlcb := func(ev downloader.ProgressEvent) {
			prevPct = renderProgress(progress, ev, prevPct)
		}
		callProgress(progress, "Downloading: %s", rv.URL)
		if err := i.downloader.Download(ctx, rv.URL, hashHex, hashAlgo, cacheFile, dlcb); err != nil {
			_ = os.Remove(cacheFile)
			// downloader 的错误本身已带 "下载失败: ..." 前缀，这里直接返回避免重复包裹
			return err
		}
	}

	// 5) Verify 行（从 cache 命中也需要显式告知）。
	switch {
	case hashHex == "":
		callProgress(progress, "Verify: skipped (no hash provided, insecure)")
	default:
		skipped, verr := downloader.VerifyFile(cacheFile, hashHex, hashAlgo)
		if verr != nil {
			_ = os.Remove(cacheFile)
			return fmt.Errorf("最终校验失败: %w", verr)
		}
		if skipped {
			callProgress(progress, "Verify: skipped (no hash provided, insecure)")
		} else {
			algoName := hashAlgo
			if algoName == "" {
				algoName = "sha256"
			}
			callProgress(progress, "Verify: %s OK", strings.ToUpper(algoName))
		}
	}

	// 6) Extract 到 <targetDir>-installing.tmp，再原子 rename 到 targetDir。
	tmpDir := targetDir + "-installing.tmp"
	// 残留的 tmp 目录（上次中断）先清理：
	if _, serr := os.Stat(tmpDir); serr == nil {
		_ = os.RemoveAll(tmpDir)
	}
	if err := os.MkdirAll(tmpDir, 0755); err != nil {
		return fmt.Errorf("创建 tmp 安装目录失败: %w", err)
	}
	// rollbackCache 在解包阶段任何失败后，删除无效的 cache 归档。
	rollbackCache := func() {
		_ = os.Remove(cacheFile)
	}
	rollbackTmp := func() {
		_ = os.RemoveAll(tmpDir)
		rollbackCache()
	}

	ext, err := i.extractorFactory(rv.Archive)
	if err != nil {
		rollbackTmp()
		return fmt.Errorf("选择解压器失败: %w", err)
	}
	callProgress(progress, "Extract: %s", targetDir)
	if err := ext.Extract(cacheFile, tmpDir); err != nil {
		rollbackTmp()
		return fmt.Errorf("解压失败: %w", err)
	}

	// Home 偏移：若 rv.Home 非空，先把 tmpDir/<Home> 的内容提升为 tmpDir 真正根。
	// 显式 Home 优先于自动 liftSingleDirWrapper，避免自动抬升把 YAML 声明的包装子目录
	// 提前挪走、随后 Home 检查找不到对应子目录。
	homeApplied := false
	if h := normalizeHomeDir(rv.Home); h != "" {
		src := filepath.Join(tmpDir, h)
		if ok, derr := isDir(src); derr != nil {
			rollbackTmp()
			return fmt.Errorf("检查 home 偏移目录失败: %w", derr)
		} else if !ok {
			rollbackTmp()
			return fmt.Errorf("home %q 不存在于归档内（路径检查: %s）", rv.Home, src)
		}
		homeApplied = true
		// 把 src 下的所有内容移动到 tmpDir 的兄弟临时位置，再覆盖回 tmpDir：
		// 新建 tmpDir + ".lift.tmp" 作为 staging；然后原子 swap。
		staging := tmpDir + ".lift.tmp"
		_ = os.RemoveAll(staging)
		if err := os.Rename(src, staging); err != nil {
			// 跨文件系统时 rename 失败 → 递归 copy。
			if cerr := copyRecursive(src, staging); cerr != nil {
				_ = os.RemoveAll(staging)
				rollbackTmp()
				return fmt.Errorf("home 提升失败 rename:%v copy:%w", err, cerr)
			}
			_ = os.RemoveAll(src)
		}
		// 删除旧 tmpDir（此时仅余 lifting 后的空壳：除了 home 子目录可能还有其他残余目录），
		// 再把 staging rename 到 tmpDir。
		_ = os.RemoveAll(tmpDir)
		if err := os.Rename(staging, tmpDir); err != nil {
			if cerr := copyRecursive(staging, tmpDir); cerr != nil {
				_ = os.RemoveAll(staging)
				rollbackTmp()
				return fmt.Errorf("home 提升 finalize rename:%v copy:%w", err, cerr)
			}
			_ = os.RemoveAll(staging)
		}
	}

	// 单顶层包装目录提升（fallback：仅当 YAML 未显式声明 home 时才自动执行，
	// 兼容传统 TOML manifest + 归档内天然带一层 "tool-version/" 的发布形态）。
	if !homeApplied {
		if err := liftSingleDirWrapper(tmpDir); err != nil {
			rollbackTmp()
			return fmt.Errorf("展开归档失败: %w", err)
		}
	}

	// Bin 自检：rv.Bin 非空时，每个条目必须在 tmpDir 下存在（文件或目录都可，按"可执行/存在"语义）。
	if len(rv.Bin) > 0 {
		var missing []string
		for _, rel := range rv.Bin {
			rel = filepath.FromSlash(strings.TrimSpace(rel))
			if rel == "" {
				continue
			}
			full := filepath.Join(tmpDir, rel)
			if _, err := os.Stat(full); err != nil {
				missing = append(missing, rel)
			}
		}
		if len(missing) > 0 {
			rollbackTmp()
			return fmt.Errorf("bin 自检失败: %s@%s 缺少预期可执行文件 %v（请核对归档 home/bin 配置）",
				tool, version, missing)
		}
	}

	// 7) 原子 rename：tmpDir → targetDir（同文件系统下原子）。
	if err := os.Rename(tmpDir, targetDir); err != nil {
		// 跨文件系统回退到 copy + delete。
		if cerr := copyRecursive(tmpDir, targetDir); cerr != nil {
			_ = os.RemoveAll(targetDir)
			rollbackTmp()
			return fmt.Errorf("原子重命名失败 rename:%v copy:%w", err, cerr)
		}
		_ = os.RemoveAll(tmpDir)
	}

	callProgress(progress, "完成: %s@%s 安装于 %s", tool, resolvedVersion, targetDir)

	// 8) 扫描可执行 → binmap.Add → shim.Generate（失败仅 warn）。
	i.registerExecutables(p, tool, resolvedVersion, targetDir, progress)

	callProgress(progress, "Installed: %s@%s", tool, resolvedVersion)
	return nil
}

// normalizeHomeDir 把 manifest 里的 home 字段按本地 filepath 语义规范化：
// "." 与空串返回空；/ 和 \ 统一；仅作为 installer 内部使用，不对外暴露。
func normalizeHomeDir(h string) string {
	h = strings.TrimSpace(h)
	if h == "." || h == "" {
		return ""
	}
	h = filepath.FromSlash(h)
	h = strings.TrimRight(h, string(os.PathSeparator))
	return h
}

// renderProgress 根据进度事件渲染 ASCII 进度行。
// 非 TTY 友好：仅在百分比整数跳变时刷新；未知 total（-1）时刷新 written KB。
// 返回下一次需要传入的 prevPct。progress 为 nil 时直接返回 prevPct。
func renderProgress(p ProgressFunc, ev downloader.ProgressEvent, prevPct int) int {
	if p == nil {
		return prevPct
	}
	switch ev.Kind {
	case "verify-ok":
		algo := strings.ToUpper(ev.Algo)
		if algo == "" {
			algo = "SHA256"
		}
		callProgress(p, "Verify: %s OK", algo)
	case "verify-fail":
		algo := strings.ToUpper(ev.Algo)
		if algo == "" {
			algo = "HASH"
		}
		callProgress(p, "Verify: %s FAIL", algo)
	case "verify-skip":
		callProgress(p, "Verify: skipped (no hash)")
	case "data":
		if ev.Total <= 0 {
			// 未知总长：仅在每次调用时以 KB 展示（避免每 64KiB 刷太多，这里简单每 512KB 跳变，
			// 但 data 事件由 downloader 做了节流，这里直接透传也安全）。
			callProgress(p, "Downloading: %d KiB written", ev.Written/1024)
			return prevPct
		}
		pct := int(ev.Written * 100 / ev.Total)
		if ev.Written >= ev.Total {
			pct = 100
		}
		// 第一次（prevPct=-1）总要刷一下；之后只在百分比跳变或 100% 最终时刷。
		if pct == prevPct && prevPct >= 0 && pct != 100 {
			return prevPct
		}
		const totalBars = 10
		filled := pct * totalBars / 100
		bar := strings.Repeat("=", filled) + strings.Repeat(" ", totalBars-filled)
		callProgress(p, "[%s] %d%%", bar, pct)
		return pct
	}
	return prevPct
}

// Uninstall 删除指定 tool@version 的运行时。
func (i *defaultInstaller) Uninstall(tool, version string, progress ProgressFunc) error {
	p, err := i.paths.Paths()
	if err != nil {
		return fmt.Errorf("解析路径失败: %w", err)
	}

	// 双通道定位真实目录：
	// - 标准 dvm install：version 本身就是目录名（RuntimePath 直达）
	// - 手动解压前缀目录：version 可能是规范化后的 17.0.8（实际目录 jdk-17.0.8），
	//   也可能用户传入的是原始 DirName，这里都能匹配。
	targetDir, resolveErr := i.resolveRuntimeDir(tool, version)
	if resolveErr != nil {
		return resolveErr
	}
	exists, err := isDir(targetDir)
	if err != nil {
		return fmt.Errorf("检查目录失败: %w", err)
	}
	if !exists {
		return fmt.Errorf("%s@%s 未安装", tool, version)
	}

	// 若为当前激活版本，自动取消激活。
	if i.stateStore != nil {
		st, err := i.stateStore.Load()
		if err != nil {
			return fmt.Errorf("加载 state 失败: %w", err)
		}
		if state.GetActive(st, tool) == version {
			callProgress(progress, "取消激活: %s@%s", tool, version)
			newSt := state.SetActive(st, tool, "")
			if err := i.stateStore.Save(newSt); err != nil {
				return fmt.Errorf("保存 state 失败: %w", err)
			}
		}
	}

	// 删除运行时目录。
	callProgress(progress, "删除: %s", targetDir)
	if err := os.RemoveAll(targetDir); err != nil {
		return fmt.Errorf("删除目录失败: %w", err)
	}

	// 检查该 tool 是否还有其他版本安装。
	toolDir := filepath.Join(p.Runtimes, tool)
	hasOther, err := hasSubdirectory(toolDir)
	if err != nil {
		callProgress(progress, "警告: 检查其他版本失败: %v", err)
		hasOther = false
	}

	if !hasOther {
		// 无其他版本：清理 binmap 与 shim。
		i.cleanupTool(tool, p, progress)
	} else {
		callProgress(progress, "保留 shim/binmap: %s 仍有其他版本", tool)
	}

	callProgress(progress, "完成: %s@%s 已卸载", tool, version)
	return nil
}

// Update 实现接口定义的升级/降级/重装逻辑。
func (i *defaultInstaller) Update(ctx context.Context, spec string, force bool, progress ProgressFunc) (string, error) {
	// 1. 解析 spec（tool 或 tool@version）。
	selector := runtimelib.NewSelector()
	tool, targetVersion, err := parseUpdateSpec(selector, spec)
	if err != nil {
		return "", err
	}

	// 2. 无 @version：从 registry 取最新版本。
	if targetVersion == "" {
		versions, lvErr := i.registry.LatestVersions(ctx, tool)
		if lvErr != nil {
			return "", fmt.Errorf("读取 registry 最新版本失败: %w", lvErr)
		}
		if len(versions) == 0 {
			return "", fmt.Errorf("registry 中未找到 tool: %s，请先运行 dvm install 或检查 registry 配置", tool)
		}
		targetVersion = versions[0]
	}

	// 3. 解析路径。
	p, pathsErr := i.paths.Paths()
	if pathsErr != nil {
		return "", fmt.Errorf("解析路径失败: %w", pathsErr)
	}
	targetDir := p.RuntimePath(tool, targetVersion)

	// 4. 检查是否已安装。
	installed, existsErr := isDir(targetDir)
	if existsErr != nil {
		return "", fmt.Errorf("检查已安装状态失败: %w", existsErr)
	}
	switch {
	case installed && !force:
		callProgress(progress, "已安装，跳过: %s@%s", tool, targetVersion)
		return targetVersion, nil
	case installed && force:
		callProgress(progress, "强制重装: 先卸载 %s@%s", tool, targetVersion)
		if uErr := i.Uninstall(tool, targetVersion, progress); uErr != nil {
			return "", fmt.Errorf("force 卸载旧版本失败: %w", uErr)
		}
	}

	// 5. 记录当前激活版本（用于成功后切换以及失败后恢复）。
	var (
		prevActive string
		needSwitch bool
	)
	if i.stateStore != nil {
		st, sErr := i.stateStore.Load()
		if sErr != nil {
			return "", fmt.Errorf("加载 state 失败: %w", sErr)
		}
		prevActive = state.GetActive(st, tool)
		// 策略：原已激活（非空）且不等于目标 → 安装成功后切激活。
		// 原未激活则保持未激活。
		needSwitch = prevActive != "" && prevActive != targetVersion
	}

	// 6. 安装新版本。
	callProgress(progress, "安装新版本: %s@%s", tool, targetVersion)
	if instErr := i.Install(ctx, tool, targetVersion, progress); instErr != nil {
		// 失败处理：
		// - 非 force：旧版本仍在，无需任何恢复，仅返回错误。
		// - force：旧版本被 uninstall 过，但新版本安装失败时 Install 会回滚新目录，
		//   同时 Uninstall 会取消激活，因此这里需要恢复 prevActive 为卸载前的激活（若 prevActive==targetVersion，则 prevActive 仍正确为取消激活）。
		//   注意：force 模式下 Uninstall 时可能已取消激活（当 prevActive == targetVersion），此处 prevActive 保持为原始激活；若 Install 失败，应尽力恢复 prevActive = 原始激活。
		if force && i.stateStore != nil {
			// 尝试恢复 prevActive（失败仅警告，因为主要错误是安装错误，不应覆盖错误信息）。
			_ = i.restoreActive(tool, prevActive, progress)
		}
		return "", fmt.Errorf("安装 %s@%s 失败: %w", tool, targetVersion, instErr)
	}

	// 7. 切激活（原激活了旧版本 → 切新版本；原未激活 → 保持）。
	if needSwitch && i.stateStore != nil {
		st, sErr := i.stateStore.Load()
		if sErr != nil {
			callProgress(progress, "警告: 切换激活版本失败(加载 state): %v", sErr)
		} else {
			newSt := state.SetActive(st, tool, targetVersion)
			if sErr := i.stateStore.Save(newSt); sErr != nil {
				callProgress(progress, "警告: 切换激活版本失败(保存 state): %v", sErr)
			} else {
				callProgress(progress, "已切换激活: %s → %s", prevActive, targetVersion)
			}
		}
	}
	return targetVersion, nil
}

// restoreActive 将 tool 的激活版本写回指定值（用于 force 模式失败时尽力恢复）。
func (i *defaultInstaller) restoreActive(tool, version string, progress ProgressFunc) error {
	st, err := i.stateStore.Load()
	if err != nil {
		callProgress(progress, "警告: 恢复激活失败(加载 state): %v", err)
		return err
	}
	st = state.SetActive(st, tool, version)
	if err := i.stateStore.Save(st); err != nil {
		callProgress(progress, "警告: 恢复激活失败(保存 state): %v", err)
		return err
	}
	return nil
}

// parseUpdateSpec 解析 update spec：
//   - 合法的 "tool@version" → 返回 tool, version
//   - 单纯的 "tool" （不含 @）→ 返回 tool, ""
//   - 其他非法形式（空串、@version、tool@、多 @、带路径分隔符）→ 返回错误
func parseUpdateSpec(selector *runtimelib.Selector, spec string) (tool, version string, err error) {
	if spec == "" {
		return "", "", fmt.Errorf("版本规格为空")
	}
	// 不含 @：视为纯 tool。
	if !strings.Contains(spec, "@") {
		tool = spec
		if tool == "" {
			return "", "", fmt.Errorf("tool 为空")
		}
		// 复用 selector 中路径分隔符检查的等价校验（selector.Parse 需要两个字段均非空，这里做轻量等价校验）。
		if strings.ContainsAny(tool, `/\`) {
			return "", "", fmt.Errorf("tool 中不允许包含路径分隔符")
		}
		return tool, "", nil
	}
	// 含 @：使用 selector 完整校验。
	return selector.Parse(spec)
}

// CheckUpdates 实现接口。
func (i *defaultInstaller) CheckUpdates(ctx context.Context, toolFilter string) ([]UpdateCheckRow, error) {
	sc, err := i.getScanner()
	if err != nil {
		return nil, fmt.Errorf("创建扫描器失败: %w", err)
	}

	// 1. 收集待检查的 tool 集合。
	var runtimes []runtimelib.Runtime
	if toolFilter == "" {
		runtimes, err = sc.ScanAll()
		if err != nil {
			return nil, fmt.Errorf("扫描全部运行时失败: %w", err)
		}
	} else {
		runtimes, err = sc.Scan(toolFilter)
		if err != nil {
			return nil, fmt.Errorf("扫描运行时失败: %w", err)
		}
		if len(runtimes) == 0 {
			// 空集返回空行，不视为错误。
			return nil, nil
		}
	}

	// 按 tool 分组，收集版本列表。
	type toolInfo struct {
		versions []string
	}
	grouped := make(map[string]*toolInfo)
	order := make([]string, 0) // 保持稳定输出顺序
	for _, r := range runtimes {
		ti, ok := grouped[r.Tool]
		if !ok {
			ti = &toolInfo{}
			grouped[r.Tool] = ti
			order = append(order, r.Tool)
		}
		ti.versions = append(ti.versions, r.Version)
	}

	// 2. 加载 state（一次性读取避免重复打开）。
	var activeMap map[string]string
	if i.stateStore != nil {
		st, se := i.stateStore.Load()
		if se == nil {
			activeMap = make(map[string]string)
			for _, t := range order {
				activeMap[t] = state.GetActive(st, t)
			}
		}
	}

	// 3. 逐个 tool 对比 registry。
	out := make([]UpdateCheckRow, 0, len(order))
	var firstErr error
	for _, tool := range order {
		ti := grouped[tool]
		// 已安装版本按降序排列。
		sortVersionsDesc(ti.versions)

		latestList, lvErr := i.registry.LatestVersions(ctx, tool)
		switch {
		case lvErr != nil:
			// 单一 tool 场景：直接返回错误。
			if toolFilter != "" {
				return nil, fmt.Errorf("查询 %s 最新版本失败: %w", tool, lvErr)
			}
			// 多 tool 场景：记录首个错误，继续处理其他 tool。
			if firstErr == nil {
				firstErr = fmt.Errorf("查询 %s 最新版本失败: %w", tool, lvErr)
			}
			continue
		case len(latestList) == 0:
			// registry 未收录 → 跳过（对应 STATUS=Not in registry 但不输出行）。
			continue
		}
		latest := latestList[0]
		// 本地最大版本 = 排序后的第一个。
		localMax := ""
		if len(ti.versions) > 0 {
			localMax = ti.versions[0]
		}
		upgradable := localMax == "" || compareVersion(latest, localMax) > 0
		if !upgradable {
			// CLI 仅展示可升级项 → 跳过已最新。
			continue
		}
		out = append(out, UpdateCheckRow{
			Tool:       tool,
			Installed:  strings.Join(ti.versions, ", "),
			Active:     activeMap[tool],
			Latest:     latest,
			Upgradable: true,
		})
	}
	// 多 tool 场景：若有错误但已生成有效行，不返回错误；错误作为静默（CLI 可用日志增强）。
	// 保证调用方总是能拿到部分正确的结果。
	_ = firstErr
	return out, nil
}

// sortVersionsDesc 原地按"新版在前"排序版本号（用 compareVersion）。
func sortVersionsDesc(list []string) {
	sort.Slice(list, func(i, j int) bool {
		return compareVersion(list[i], list[j]) > 0
	})
}

// compareVersion 按语义分段数值比较两个版本字符串，逻辑与 registry/compareVersion 保持一致。
// 返回值：a > b → +1；a < b → -1；相等 → 0。
func compareVersion(a, b string) int {
	aParts := strings.Split(a, ".")
	bParts := strings.Split(b, ".")
	n := len(aParts)
	if len(bParts) > n {
		n = len(bParts)
	}
	for i := 0; i < n; i++ {
		var as, bs string
		if i < len(aParts) {
			as = aParts[i]
		}
		if i < len(bParts) {
			bs = bParts[i]
		}
		ai, aErr := strconv.Atoi(as)
		bi, bErr := strconv.Atoi(bs)
		switch {
		case aErr == nil && bErr == nil:
			if ai != bi {
				if ai > bi {
					return 1
				}
				return -1
			}
		default:
			if as != bs {
				if as > bs {
					return 1
				}
				return -1
			}
		}
	}
	return 0
}

// -------------------------------------------------------------------
// Prune
// -------------------------------------------------------------------

// PruneVersion 是 PrunePlan 中的单行条目（Removed 或 Kept）。
type PruneVersion struct {
	Tool    string
	Version string
	Reason  string // removed / active protected / kept-latest / kept-other
}

// PrunePlan 描述 Prune 的处理结果。
// force=false 时仅包含预测（dry-run），force=true 时 Removed 列表里的条目都已被实际删除。
type PrunePlan struct {
	Removed []PruneVersion
	Kept    []PruneVersion
}

// Prune 实现接口。
func (i *defaultInstaller) Prune(ctx context.Context, spec string, all bool, keep int, force bool, progress ProgressFunc) (*PrunePlan, error) {
	noop := func(format string, a ...any) {}
	if progress == nil {
		progress = noop
	}

	// 1. 解析 spec 形态，得到 (tool, version, mode)。
	if spec == "" {
		if !all {
			return nil, fmt.Errorf("未指定 tool 时必须使用 --all（等价于无参数 `dvm prune`）")
		}
		return i.pruneAll(ctx, keep, force, progress)
	}
	// 非空 spec：tool 或 tool@version。
	if strings.Contains(spec, "@") {
		tool, version, err := runtimelib.NewSelector().Parse(spec)
		if err != nil {
			return nil, fmt.Errorf("解析规格失败: %w", err)
		}
		return i.pruneSpecificVersion(ctx, tool, version, force, progress)
	}
	// 纯 tool 名：keep 策略。
	if keep < 1 {
		return nil, fmt.Errorf("--keep 必须 ≥ 1 (got: %d)", keep)
	}
	if all {
		return nil, fmt.Errorf("同时指定 <tool> 与 --all 存在冲突，请二选一")
	}
	return i.pruneByKeep(ctx, spec, keep, force, progress)
}

// pruneAll 对所有 tool 运行 keep 策略。顺序不影响，错误按 best-effort 聚合。
func (i *defaultInstaller) pruneAll(ctx context.Context, keep int, force bool, progress ProgressFunc) (*PrunePlan, error) {
	sc, err := i.getScanner()
	if err != nil {
		return nil, err
	}
	allR, err := sc.ScanAll()
	if err != nil {
		return nil, fmt.Errorf("扫描全部运行时失败: %w", err)
	}
	tools := map[string]struct{}{}
	for _, r := range allR {
		tools[r.Tool] = struct{}{}
	}
	plan := &PrunePlan{}
	order := make([]string, 0, len(tools))
	for t := range tools {
		order = append(order, t)
	}
	sort.Strings(order)
	var errs []string
	for _, t := range order {
		sub, subErr := i.pruneByKeep(ctx, t, keep, force, progress)
		if subErr != nil {
			errs = append(errs, fmt.Sprintf("tool %s: %v", t, subErr))
			continue
		}
		plan.Removed = append(plan.Removed, sub.Removed...)
		plan.Kept = append(plan.Kept, sub.Kept...)
	}
	if len(errs) > 0 {
		return plan, errors.New(strings.Join(errs, "; "))
	}
	return plan, nil
}

// pruneSpecificVersion 只删 tool@version（若已安装且不是激活版本）。
func (i *defaultInstaller) pruneSpecificVersion(ctx context.Context, tool, version string, force bool, progress ProgressFunc) (*PrunePlan, error) {
	_ = ctx
	sc, err := i.getScanner()
	if err != nil {
		return nil, err
	}
	list, scanErr := sc.Scan(tool)
	if scanErr != nil {
		return nil, fmt.Errorf("扫描 %s 版本失败: %w", tool, scanErr)
	}
	// 找到匹配的 runtime：Version 或 DirName 命中即可（双通道，和 Exists 一致）。
	var matched *runtimelib.Runtime
	for idx := range list {
		r := list[idx]
		if r.Version == version || r.DirName == version {
			matched = &r
			break
		}
	}
	plan := &PrunePlan{}
	if matched == nil {
		// 不存在：Removed 空，Kept 空，直接返回（不报错，符合 dry-run 安全）。
		return plan, nil
	}
	// 激活保护：state 存的是"规范化 Version"，所以用 matched.Version 去比。
	if i.stateStore != nil {
		if st, se := i.stateStore.Load(); se == nil {
			if state.GetActive(st, tool) == matched.Version {
				return nil, fmt.Errorf("无法 prune %s: %s@%s 是当前激活版本，请先 `dvm use %s <其他版本>` 后重试",
					tool, tool, matched.Version, tool)
			}
		}
	}
	// Removed 列表展示"规范化 Version"，与 list/current/use 的展示形态一致。
	plan.Removed = append(plan.Removed, PruneVersion{Tool: tool, Version: matched.Version, Reason: "removed"})
	if force {
		// 卸载时传入原始 version：Uninstall 内部已用 resolveRuntimeDir 做双通道解析，
		// 既能处理规范化 Version 也能处理原始 DirName。
		if err := i.Uninstall(tool, version, progress); err != nil {
			return nil, fmt.Errorf("删除 %s@%s 失败: %w", tool, matched.Version, err)
		}
		progress("已删除: %s@%s", tool, matched.Version)
	}
	return plan, nil
}

// pruneByKeep 按 keep=N 策略处理单个 tool：保留最新 N + (若 active 不在 N 内则额外保留 active)。
func (i *defaultInstaller) pruneByKeep(ctx context.Context, tool string, keep int, force bool, progress ProgressFunc) (*PrunePlan, error) {
	_ = ctx
	sc, err := i.getScanner()
	if err != nil {
		return nil, err
	}
	list, err := sc.Scan(tool)
	if err != nil {
		return nil, fmt.Errorf("扫描 %s 版本失败: %w", tool, err)
	}
	plan := &PrunePlan{}
	if len(list) == 0 {
		return plan, nil
	}
	versions := make([]string, 0, len(list))
	for _, r := range list {
		versions = append(versions, r.Version)
	}
	sortVersionsDesc(versions)

	// state: 当前激活版本。
	var active string
	if i.stateStore != nil {
		if st, se := i.stateStore.Load(); se == nil {
			active = state.GetActive(st, tool)
		}
	}

	// 构造保留集合（按 index）。
	keepSet := map[string]string{} // version → reason
	window := keep
	if window > len(versions) {
		window = len(versions)
	}
	for i := 0; i < window; i++ {
		keepSet[versions[i]] = "kept-latest"
	}
	// active 强制保护。
	if active != "" {
		if _, ok := keepSet[active]; ok {
			keepSet[active] = "active protected" // 覆盖原因更明确
		} else {
			keepSet[active] = "active protected"
		}
	}
	for _, v := range versions {
		if reason, ok := keepSet[v]; ok {
			plan.Kept = append(plan.Kept, PruneVersion{Tool: tool, Version: v, Reason: reason})
		} else {
			plan.Removed = append(plan.Removed, PruneVersion{Tool: tool, Version: v, Reason: "removed"})
		}
	}

	if force {
		// 复制 Removed，然后逐个 Uninstall，错误聚合。
		var errs []string
		for _, r := range plan.Removed {
			if err := i.Uninstall(r.Tool, r.Version, progress); err != nil {
				errs = append(errs, fmt.Sprintf("%s@%s: %v", r.Tool, r.Version, err))
				continue
			}
			progress("已删除: %s@%s", r.Tool, r.Version)
		}
		if len(errs) > 0 {
			return plan, errors.New(strings.Join(errs, "; "))
		}
	}
	return plan, nil
}

// registerExecutables 扫描运行时目录下的可执行文件，更新 binmap 并生成 shim。
// 失败仅 warn 不阻断安装。
func (i *defaultInstaller) registerExecutables(p system.DvmPaths, tool, version, targetDir string, progress ProgressFunc) {
	execNames, err := scanExecutables(targetDir)
	if err != nil {
		callProgress(progress, "警告: 扫描可执行文件失败: %v", err)
		return
	}
	if len(execNames) == 0 {
		callProgress(progress, "警告: 未在 %s 找到可执行文件", targetDir)
		return
	}

	// 更新 binmap。
	if i.binmapStore != nil {
		bm, err := i.binmapStore.Load()
		if err != nil {
			callProgress(progress, "警告: 加载 binmap 失败: %v", err)
		} else {
			for _, execName := range execNames {
				bm = binmap.Add(bm, execName, tool)
			}
			if err := i.binmapStore.Save(bm); err != nil {
				callProgress(progress, "警告: 保存 binmap 失败: %v", err)
			}
		}
	}

	// 生成新 shim 前，先清理历史遗留的垃圾 shim（如 api-ms-*.dll.exe、m2.conf.exe）。
	if i.shimManager != nil {
		if perr := i.shimManager.PruneJunk(); perr != nil {
			callProgress(progress, "警告: 清理历史垃圾 shim 失败: %v", perr)
		}
	}
	// 为每个可执行文件生成 shim。
	if i.shimManager != nil {
		for _, execName := range execNames {
			callProgress(progress, "生成 shim: %s", execName)
			if err := i.shimManager.Generate(execName); err != nil {
				callProgress(progress, "警告: 生成 shim %s 失败: %v", execName, err)
			}
		}
	}
}

// cleanupTool 清理指定 tool 的 binmap 映射与 shim。
// 在清理 binmap 前先获取可执行文件列表，用于删除对应 shim。
func (i *defaultInstaller) cleanupTool(tool string, p system.DvmPaths, progress ProgressFunc) {
	// 先读 binmap 获取该 tool 的可执行文件列表（用于清理 shim）。
	var execNames []string
	if i.binmapStore != nil {
		bm, err := i.binmapStore.Load()
		if err != nil {
			callProgress(progress, "警告: 加载 binmap 失败: %v", err)
		} else {
			execNames = binmap.ExecNames(bm, tool)
			// 清理 binmap：移除该 tool 的所有映射。
			newBm := binmap.RemoveByTool(bm, tool)
			if err := i.binmapStore.Save(newBm); err != nil {
				callProgress(progress, "警告: 保存 binmap 失败: %v", err)
			}
		}
	}
	// 清理 shim：删除该 tool 的所有可执行文件对应 shim。
	if i.shimManager != nil {
		for _, execName := range execNames {
			if err := i.shimManager.Remove(execName); err != nil {
				callProgress(progress, "警告: 删除 shim %s 失败: %v", execName, err)
			}
		}
	}
}

// EnsureBinmapAndShims 实现 Installer 接口的本地补齐方法。
// 典型调用：dvm use 写好激活状态后，把"之前漏掉的 binmap 映射和 shim 文件"一次性补齐，
// 这样手动解压的 runtime（非 dvm install 流程）在 use 后也能通过 shim 路由。
func (i *defaultInstaller) EnsureBinmapAndShims(ctx context.Context, tool, version string) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	// 0. 把历史上"整份复制"出来的 shim 转成指向主二进制的硬链接（瘦身；幂等；失败忽略）。
	relinked := 0
	if i.shimManager != nil {
		if n, rerr := i.shimManager.RelinkAll(); rerr == nil {
			relinked = n
		}
	}
	// 1. 双通道解析真实安装路径（标准路径 或 扫描 Version/DirName）。
	//    这样即使 state/use 传的是规范化 Version，也能命中前缀目录 jdk-21.0.10。
	targetPath, resolveErr := i.resolveRuntimeDir(tool, version)
	if resolveErr != nil {
		return false, resolveErr
	}

	// 2. 扫描可执行（复用现有单份实现）。
	execNames, err := scanExecutables(targetPath)
	if err != nil {
		return false, fmt.Errorf("扫描可执行文件失败: %w", err)
	}
	if len(execNames) == 0 {
		return false, nil
	}

	// 3. 读取 before 快照用于变更计数。
	shimExistedBefore := map[string]struct{}{}
	if i.shimManager != nil {
		if list, lerr := i.shimManager.List(); lerr == nil {
			for _, n := range list {
				shimExistedBefore[n] = struct{}{}
			}
		}
	}
	var bm *binmap.BinMap
	if i.binmapStore != nil {
		if loaded, lerr := i.binmapStore.Load(); lerr == nil {
			bm = loaded
		} else {
			bm = &binmap.BinMap{Entries: map[string]string{}}
		}
	} else {
		bm = &binmap.BinMap{Entries: map[string]string{}}
	}

	binmapAdded := 0
	shimCreated := 0

	// 4. 对每个 execName：登记 binmap + 生成 shim，同时比对 before 快照计数。
	sort.Strings(execNames) // 确定性顺序，便于测试对比日志。
	for _, execName := range execNames {
		// binmap 侧：若原 Lookup != 当前 tool（或空）→ 算新增。Add 幂等（last-write-wins）。
		if i.binmapStore != nil {
			if binmap.Lookup(bm, execName) != tool {
				binmapAdded++
			}
			bm = binmap.Add(bm, execName, tool)
		}
		// shim 侧：若 shim 原不存在（不在 List）→ 算新生成。Generate 会重写（幂等）。
		if i.shimManager != nil {
			_, existed := shimExistedBefore[execName]
			if !existed {
				shimCreated++
			}
			if gerr := i.shimManager.Generate(execName); gerr != nil {
				return false, fmt.Errorf("生成 shim %s 失败: %w", execName, gerr)
			}
		}
	}
	if i.binmapStore != nil {
		if serr := i.binmapStore.Save(bm); serr != nil {
			return false, fmt.Errorf("保存 binmap 失败: %w", serr)
		}
	}
	changed := (binmapAdded+shimCreated) > 0 || relinked > 0
	return changed, nil
}

// scanExecutables 扫描目录下的可执行文件，返回可执行文件名列表（去扩展名）。
// 扫描范围：根目录直接子文件 + bin/ 子目录文件。
// 跨平台：Unix 校验可执行位；Windows 取 .exe/.bat/.cmd 后缀。
//
// 说明：bin/ 目录历史上"一律视为可执行"，目的是规避 zip 解压丢可执行位 /
// 发布包使用裸名脚本（如 Maven 的 `bin/mvn`、JDK 早期的 `bin/java` 无扩展名）
// 带来的漏识别。这个宽松语义要保留，但会把 m2.conf / settings.xml 这类非命令也
// 注册进 binmap，造成 shim 污染。因此现在加了一层"已知非可执行扩展名黑名单"
// 过滤，在不影响旧布局兼容的前提下消除污染。
func scanExecutables(dir string) ([]string, error) {
	var result []string
	seen := make(map[string]struct{})

	add := func(name string, skipExecCheck bool, mode os.FileMode) {
		execName := stripExecExt(name)
		if execName == "" || execName == "." {
			return
		}
		// bin 目录的 skipExecCheck 兜底：仍要拒绝已知非可执行扩展名，
		// 避免把 m2.conf / settings.xml 当成可执行注册进 binmap/shims。
		if skipExecCheck && isLikelyNonExecutableConf(name) {
			return
		}
		if !skipExecCheck && !isExecutable(name, mode) {
			return
		}
		if _, ok := seen[execName]; ok {
			return
		}
		seen[execName] = struct{}{}
		result = append(result, execName)
	}

	// 扫描根目录直接子文件（检查可执行位/后缀）。
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("扫描目录失败: %w", err)
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		add(e.Name(), false, info.Mode())
	}

	// 扫描 bin/ 子目录：保持历史"目录内文件默认可执行"语义（裸名脚本/丢位 zip
	// 兜底），但通过 isLikelyNonExecutableConf 过滤 m2.conf 这类配置文件。
	binDir := filepath.Join(dir, "bin")
	binEntries, err := os.ReadDir(binDir)
	if err == nil {
		for _, e := range binEntries {
			if e.IsDir() {
				continue
			}
			info, err := e.Info()
			if err != nil {
				continue
			}
			add(e.Name(), true, info.Mode())
		}
	}

	return result, nil
}

// isLikelyNonExecutableConf 判定 bin/ 下文件名是否属于"明确不是启动器"的配置/数据文件。
// 用于在 skipExec=true 的宽松模式下做一层过滤，返回 true 时将跳过该文件。
// 注意扩展名匹配要和 stripExecExt / isExecutable 的"真正可执行后缀"互斥：
// .exe / .bat / .cmd 都不在黑名单里，因此照常收录；本列表只放已知的配置/数据后缀。
func isLikelyNonExecutableConf(name string) bool {
	lower := strings.ToLower(name)
	// 黑名单：典型 Maven/JDK/Node/Go/Gradle 等 bin/ 下会出现但不是命令的文件。
	blacklist := []string{
		".conf", ".xml", ".yml", ".yaml", ".json", ".properties", ".cfg",
		".ini", ".txt", ".md", ".policy", ".security", ".java", ".class",
		".jar", ".dll", ".so", ".dylib", ".pdb", ".lib", ".a", ".o", ".obj",
		".log", ".tmp", ".bak", ".zip", ".tar", ".gz", ".tgz", ".7z", ".rar",
		".ps1xml", ".csproj", ".sql", ".gradle", ".kts",
	}
	for _, ext := range blacklist {
		if strings.HasSuffix(lower, ext) {
			return true
		}
	}
	return false
}

// isExecutable 判断文件是否为可执行文件。
// Unix：校验可执行位。Windows：校验 .exe/.bat/.cmd 后缀。
func isExecutable(name string, mode os.FileMode) bool {
	if goruntime.GOOS == "windows" {
		lower := strings.ToLower(name)
		// 根目录只认 .exe/.bat/.cmd 为命令入口：.js/.cjs/.mjs 常是库/安装脚本
		// （如 pnpm 12 包根的 install.js / native-binary.mjs），不应生成同名 shim。
		// bin/ 子目录仍走 skipExec 宽松语义，yarn.js / pnpm.cjs 这类入口照常收录。
		for _, ext := range []string{".exe", ".bat", ".cmd"} {
			if strings.HasSuffix(lower, ext) {
				return true
			}
		}
		return false
	}
	return mode&0o111 != 0
}

// stripExecExt 去掉可执行文件扩展名，返回可执行文件名。
func stripExecExt(name string) string {
	if goruntime.GOOS == "windows" {
		lower := strings.ToLower(name)
		for _, ext := range []string{".exe", ".bat", ".cmd", ".js", ".cjs", ".mjs"} {
			if strings.HasSuffix(lower, ext) {
				return name[:len(name)-len(ext)]
			}
		}
	}
	return name
}

// hasSubdirectory 报告 dir 是否包含至少一个子目录。
func hasSubdirectory(dir string) (bool, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, err
	}
	for _, e := range entries {
		if e.IsDir() {
			return true, nil
		}
	}
	return false, nil
}

// liftSingleDirWrapper 把解压后"单顶层子目录 + 其它都在里面"的常见发布
// 结构展开一层。例如 runtimes/jdk/21.0.2/jdk-21.0.2/{bin,lib,...} 提升为
// runtimes/jdk/21.0.2/{bin,lib,...}。只在目标目录里"有且仅有一个子目录、
// 且没有任何顶层文件"时才执行，幂等安全。
//
// 注意：该单顶层子目录的名字如果本身就是标准发行子目录（如 bin、lib 等），
// 说明归档已经是"扁平展开"的结构（直接把 bin/ 放在根），不应该再往上搬，
// 否则会把 bin/ 下的文件错误地移到 targetDir 根目录。
func liftSingleDirWrapper(targetDir string) error {
	entries, err := os.ReadDir(targetDir)
	if err != nil {
		return fmt.Errorf("读取解压结果目录失败: %w", err)
	}
	var singleChild string
	for _, e := range entries {
		if e.IsDir() {
			if singleChild != "" {
				// 多个子目录，不是单包装结构，不处理。
				return nil
			}
			singleChild = e.Name()
		} else {
			// 顶层出现文件，说明已直接展开或非标准包装，不处理。
			return nil
		}
	}
	if singleChild == "" {
		return nil
	}
	// 若子目录名属于发行版标准子目录集合 → 扁平结构已就位，跳过。
	if isStandardSubdirName(strings.ToLower(singleChild)) {
		return nil
	}
	wrapperDir := filepath.Join(targetDir, singleChild)
	wrapped, err := os.ReadDir(wrapperDir)
	if err != nil {
		return fmt.Errorf("读取包装子目录失败 %s: %w", wrapperDir, err)
	}
	for _, w := range wrapped {
		src := filepath.Join(wrapperDir, w.Name())
		dst := filepath.Join(targetDir, w.Name())
		// 同盘 rename 为原子移动；跨盘（很少见）时回退到 copy+delete。
		if err := os.Rename(src, dst); err != nil {
			// 跨卷 / 不同文件系统导致 rename 失败时走 copy 路径。
			if copyErr := copyRecursive(src, dst); copyErr != nil {
				return fmt.Errorf("提升包装内容失败 %s -> %s (rename: %v, copy: %w)",
					src, dst, err, copyErr)
			}
			if rmErr := os.RemoveAll(src); rmErr != nil {
				return fmt.Errorf("移动后删除源 %s 失败: %w", src, rmErr)
			}
		}
	}
	// wrapperDir 此时应为空
	if err := os.Remove(wrapperDir); err != nil {
		return fmt.Errorf("删除空包装目录失败 %s: %w", wrapperDir, err)
	}
	return nil
}

// isStandardSubdirName 判断单顶层目录名是否为常见发行版子目录。这些目录如果
// 直接作为归档根说明内容已经是扁平结构，不能被 liftSingleDirWrapper 误提升。
func isStandardSubdirName(name string) bool {
	switch name {
	case "bin", "lib", "lib64", "sbin", "share", "include",
		"doc", "man", "info", "libexec", "src", "pkg",
		"etc", "var", "usr", "opt":
		return true
	}
	return false
}

// copyRecursive 复制 src（文件或目录）到 dst。供 liftSingleDirWrapper 在
// os.Rename 跨卷失败时作为兜底。
func copyRecursive(src, dst string) error {
	info, err := os.Stat(src)
	if err != nil {
		return err
	}
	if info.IsDir() {
		entries, rerr := os.ReadDir(src)
		if rerr != nil {
			return rerr
		}
		if merr := os.MkdirAll(dst, 0755); merr != nil {
			return merr
		}
		for _, e := range entries {
			if cerr := copyRecursive(filepath.Join(src, e.Name()), filepath.Join(dst, e.Name())); cerr != nil {
				return cerr
			}
		}
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0755); err != nil {
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, info.Mode().Perm())
	if err != nil {
		return err
	}
	defer out.Close()
	_, err = out.ReadFrom(in)
	return err
}

// archiveExt 将 archive type 映射为文件扩展名。
// 例如 "zip" → "zip"，"tar.gz" → "tar.gz"。
func archiveExt(archive string) string {
	return strings.TrimPrefix(archive, ".")
}

// isDir 报告 path 是否为已存在的目录。
func isDir(path string) (bool, error) {
	info, err := os.Stat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, err
	}
	return info.IsDir(), nil
}
