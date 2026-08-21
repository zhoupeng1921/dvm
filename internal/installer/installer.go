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

// progress 调用 progress 回调，若为 nil 则忽略。
func callProgress(p ProgressFunc, format string, args ...any) {
	if p == nil {
		return
	}
	p(format, args...)
}

// Install 执行安装全流程。
func (i *defaultInstaller) Install(ctx context.Context, tool, version string, progress ProgressFunc) error {
	p, err := i.paths.Paths()
	if err != nil {
		return fmt.Errorf("解析路径失败: %w", err)
	}

	// 规则 2/3：目标目录 runtimes/<tool>/<version>，版本完全隔离。
	targetDir := p.RuntimePath(tool, version)

	// 已安装则报错（避免覆盖既有版本）。
	if exists, err := isDir(targetDir); err != nil {
		return fmt.Errorf("检查已安装失败: %w", err)
	} else if exists {
		return fmt.Errorf("%s@%s 已安装", tool, version)
	}

	callProgress(progress, "解析元数据: %s@%s", tool, version)
	rv, err := i.registry.Resolve(ctx, tool, version)
	if err != nil {
		return fmt.Errorf("解析元数据失败: %w", err)
	}

	// 下载到 cache 目录。文件名形如 <tool>-<version>.<ext>。
	cacheFile := filepath.Join(p.Cache, fmt.Sprintf("%s-%s.%s", tool, version, archiveExt(rv.Archive)))
	if err := os.MkdirAll(p.Cache, 0755); err != nil {
		return fmt.Errorf("创建 cache 目录失败: %w", err)
	}

	callProgress(progress, "下载: %s", rv.URL)
	if err := i.downloader.Download(ctx, rv.URL, rv.SHA256, cacheFile); err != nil {
		_ = os.Remove(cacheFile)
		return fmt.Errorf("下载失败: %w", err)
	}

	// 选择 extractor。
	ext, err := i.extractorFactory(rv.Archive)
	if err != nil {
		_ = os.Remove(cacheFile)
		return fmt.Errorf("选择解压器失败: %w", err)
	}

	// 创建目标目录（解压前确保存在）。
	if err := os.MkdirAll(targetDir, 0755); err != nil {
		_ = os.Remove(cacheFile)
		return fmt.Errorf("创建目标目录失败: %w", err)
	}

	callProgress(progress, "解压到: %s", targetDir)
	if err := ext.Extract(cacheFile, targetDir); err != nil {
		// 回滚：删除目标目录与 cache 文件。
		_ = os.RemoveAll(targetDir)
		_ = os.Remove(cacheFile)
		return fmt.Errorf("解压失败: %w", err)
	}

	callProgress(progress, "完成: %s@%s 安装于 %s", tool, version, targetDir)

	// 安装成功后：扫描可执行文件 → 更新 binmap → 生成 shim（AI_RULES 规则 4）。
	// 失败仅 warn 不阻断安装（降级处理）。
	i.registerExecutables(p, tool, version, targetDir, progress)
	return nil
}

// Uninstall 删除指定 tool@version 的运行时。
func (i *defaultInstaller) Uninstall(tool, version string, progress ProgressFunc) error {
	p, err := i.paths.Paths()
	if err != nil {
		return fmt.Errorf("解析路径失败: %w", err)
	}
	targetDir := p.RuntimePath(tool, version)

	// 检查是否安装。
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
	sc, err := i.getScanner()
	if err != nil {
		return nil, err
	}
	exists, err := sc.Exists(tool, version)
	if err != nil {
		return nil, fmt.Errorf("检查 %s@%s 是否存在失败: %w", tool, version, err)
	}
	plan := &PrunePlan{}
	if !exists {
		// 不存在：Removed 空，Kept 空，直接返回（不报错，符合 dry-run 安全）。
		return plan, nil
	}
	// 激活保护。
	if i.stateStore != nil {
		if st, se := i.stateStore.Load(); se == nil {
			if state.GetActive(st, tool) == version {
				return nil, fmt.Errorf("无法 prune %s: %s@%s 是当前激活版本，请先 `dvm use %s <其他版本>` 后重试",
					tool, tool, version, tool)
			}
		}
	}
	plan.Removed = append(plan.Removed, PruneVersion{Tool: tool, Version: version, Reason: "removed"})
	if force {
		if err := i.Uninstall(tool, version, progress); err != nil {
			return nil, fmt.Errorf("删除 %s@%s 失败: %w", tool, version, err)
		}
		progress("已删除: %s@%s", tool, version)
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

// scanExecutables 扫描目录下的可执行文件，返回可执行文件名列表（去扩展名）。
// 扫描范围：根目录直接子文件 + bin/ 子目录文件。
// 跨平台：Unix 校验可执行位；Windows 取 .exe/.bat/.cmd 后缀。
// 特殊处理：bin/ 目录下的文件直接视为可执行文件（bin/ 的语义就是存放可执行文件，
// 避免 zip 解压丢失权限位导致 Unix 上漏识别）。
func scanExecutables(dir string) ([]string, error) {
	var result []string
	seen := make(map[string]struct{})

	add := func(name string, skipExecCheck bool, mode os.FileMode) {
		execName := stripExecExt(name)
		if execName == "" || execName == "." {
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

	// 扫描 bin/ 子目录（直接视为可执行文件）。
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

// isExecutable 判断文件是否为可执行文件。
// Unix：校验可执行位。Windows：校验 .exe/.bat/.cmd 后缀。
func isExecutable(name string, mode os.FileMode) bool {
	if goruntime.GOOS == "windows" {
		lower := strings.ToLower(name)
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
		for _, ext := range []string{".exe", ".bat", ".cmd"} {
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
