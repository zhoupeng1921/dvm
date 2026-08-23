package cli

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	"gitee.com/zhoushouyi/dvm/internal/binmap"
	"gitee.com/zhoushouyi/dvm/internal/config"
	"gitee.com/zhoushouyi/dvm/internal/downloader"
	"gitee.com/zhoushouyi/dvm/internal/installer"
	"gitee.com/zhoushouyi/dvm/internal/registry"
	"gitee.com/zhoushouyi/dvm/internal/runtime"
	"gitee.com/zhoushouyi/dvm/internal/shim"
	"gitee.com/zhoushouyi/dvm/internal/state"
	"gitee.com/zhoushouyi/dvm/internal/system"
)

// useCmd 实现 `dvm use tool@version` 或 `dvm use tool version`。
//
// 流程：
//  1. 解析规格：支持 1 参数 tool@version 或 2 参数 tool version
//  2. 精确匹配已安装版本；若不匹配则尝试"版本前缀"解析（如 21 → 21.0.10）
//  3. 检查 ~/.dvm/runtimes/<tool>/<resolved_version> 是否存在
//  4. 将激活版本写入 ~/.dvm/state.json
//  5. 打印 "Now using: <tool> <resolved_version>"
var useCmd = &cobra.Command{
	Use:   "use tool@version | use tool version",
	Short: "切换到指定运行时版本",
	Long: `将指定工具的激活版本切换为给定版本。

支持两种参数形式：
  dvm use jdk@21        # 单参数，@ 分隔
  dvm use jdk 21        # 双参数，空格分隔（等价写法）
  dvm use jdk 21.0.10   # 双参数，指定完整版本

当给出的是短版本前缀（如 21）时，会自动在已安装版本中解析到唯一匹配；
若有多个匹配（21.0.10 和 21.0.11 同时存在），则报错并列出候选。

激活版本持久化到 ~/.dvm/state.json。`,
	Args: cobra.RangeArgs(1, 2),
	RunE: func(cmd *cobra.Command, args []string) error {
		tool, version, err := parseUseArgs(args)
		if err != nil {
			return err
		}

		paths := system.NewPathsResolver(system.NewOSHomeResolver())
		manager := runtime.NewManager(paths)

		// 1) 扫描 tool，一次性解决：
		//    - 规范化冲突检测（T6）
		//    - 用户既可以输规范化 Version，也可以输原始 DirName
		//    - 短前缀匹配同时对 Version 与 DirName 生效
		candidates, err := manager.Scan(tool)
		if err != nil {
			return fmt.Errorf("扫描运行时失败: %w", err)
		}
		resolved, err := resolveUseTarget(candidates, tool, version)
		if err != nil {
			return err
		}

		p, err := paths.Paths()
		if err != nil {
			return fmt.Errorf("解析路径失败: %w", err)
		}
		store := state.NewStore(p.StateFile)
		st, err := store.Load()
		if err != nil {
			return fmt.Errorf("加载状态失败: %w", err)
		}
		newState := state.SetActive(st, tool, resolved)
		if err := store.Save(newState); err != nil {
			return fmt.Errorf("保存状态失败: %w", err)
		}

		out := cmd.OutOrStdout()
		fmt.Fprintf(out, "Now using: %s %s\n", tool, resolved)

		// 写激活成功后，补齐该版本对应的 binmap 映射与 shim 文件。
		// 对于 dvm install 标准安装的版本，registerExecutables 已经保证映射齐全；
		// 对于手动解压的 runtime（目录名常见 jdk-21.0.10 这种形式），这里是
		// 唯一能把 shim/binmap 建起来的地方。出错仅 stderr 告警，不影响主流程 exit 0。
		if err := ensureShimsAfterUse(cmd.Context(), tool, resolved); err != nil {
			fmt.Fprintf(cmd.ErrOrStderr(), "Warning: failed to ensure shims for %s@%s: %v.\n", tool, resolved, err)
			return nil
		}
		return nil
	},
}

// parseUseArgs 把 1 或 2 个 CLI 参数解析为 (tool, version)。
// 1 arg: 走 selector.Parse（tool@version）。
// 2 args: args[0]=tool, args[1]=version；各自不允许含 @，防止歧义。
// len != 1 且 != 2 时返回错误，避免调用方误用导致数组越界。
func parseUseArgs(args []string) (tool, version string, err error) {
	if len(args) == 0 {
		return "", "", fmt.Errorf("缺少参数: 需要 tool@version 或 tool version")
	}
	if len(args) > 2 {
		return "", "", fmt.Errorf("参数过多: 期望 1 或 2 个参数，实际 %d 个", len(args))
	}
	if len(args) == 1 {
		s := runtime.NewSelector()
		return s.Parse(args[0])
	}
	tool = args[0]
	version = args[1]
	if tool == "" || version == "" {
		return "", "", fmt.Errorf("参数不合法: tool 和 version 均不可为空")
	}
	if strings.Contains(tool, "@") {
		return "", "", fmt.Errorf("两参数形式中 tool 不能包含 '@'（请改用单参数形式: dvm use %s）", args[0]+"@"+args[1])
	}
	if strings.Contains(version, "@") {
		return "", "", fmt.Errorf("两参数形式中 version 不能包含 '@'")
	}
	if strings.ContainsAny(tool, `/\`) || strings.ContainsAny(version, `/\`) {
		return "", "", fmt.Errorf("参数中不允许包含路径分隔符")
	}
	return tool, version, nil
}

// resolveUseTarget 在 scan 结果里把用户输入的 version 解析为唯一的规范化 Version。
// 匹配优先级（按命中类型）：
//  1. Version 精确命中（"21.0.10"）
//  2. DirName 精确命中（"jdk-21.0.10"）
//  3. Version 前缀命中（"21"→"21.0.10"，前缀 + "." 或完全相等，此处已在 exact 判过精确所以剩前缀）
//  4. DirName 前缀命中（"jdk-21"→"jdk-21.0.10"）
//
// 同级别命中多个时视为冲突，提示用户换更完整前缀。
// 所有命中（无论通过哪种类型）最终都返回候选的规范化 Version，
// 保证 state/current/binmap 存储的都是不带 tool- 前缀的干净版本号。
func resolveUseTarget(candidates []runtime.Runtime, tool, version string) (string, error) {
	if len(candidates) == 0 {
		return "", fmt.Errorf("运行时未安装: %s@%s", tool, version)
	}

	byPriority := make([][]string, 4) // 4 个优先级桶，存规范化 Version（可能重复）
	collect := func(bucketIdx int, r runtime.Runtime) {
		// 去重：同 Version 在一个桶里只记一次。
		for _, existing := range byPriority[bucketIdx] {
			if existing == r.Version {
				return
			}
		}
		byPriority[bucketIdx] = append(byPriority[bucketIdx], r.Version)
	}

	prefixDot := version + "."
	for _, r := range candidates {
		vHitExact := r.Version == version
		dHitExact := r.DirName == version
		vHitPrefix := !vHitExact && strings.HasPrefix(r.Version, prefixDot)
		dHitPrefix := !dHitExact && strings.HasPrefix(r.DirName, prefixDot)

		switch {
		case vHitExact:
			collect(0, r)
		case dHitExact:
			collect(1, r)
		case vHitPrefix:
			collect(2, r)
		case dHitPrefix:
			collect(3, r)
		}
	}

	var finalMatches []string
	var isPrefixTier bool
	for i := 0; i < len(byPriority); i++ {
		if len(byPriority[i]) > 0 {
			finalMatches = byPriority[i]
			sort.Strings(finalMatches)
			isPrefixTier = (i == 2 || i == 3)
			break
		}
	}

	if len(finalMatches) == 0 {
		return "", fmt.Errorf("运行时未安装: %s@%s", tool, version)
	}
	if len(finalMatches) == 1 {
		return finalMatches[0], nil
	}
	// 前缀匹配多命中时，与 registry.Resolve 保持一致：选择版本号最高的候选。
	// 只有非前缀的精确/DirName 命中冲突时才报错（如 21.0.10 vs jdk-21.0.10 的规范化冲突）。
	if isPrefixTier {
		best := finalMatches[0]
		for _, v := range finalMatches[1:] {
			if registry.CompareVersion(v, best) > 0 {
				best = v
			}
		}
		return best, nil
	}
	return "", fmt.Errorf("版本 %q 有多个已安装版本匹配，请使用完整版本号或目录名: %s", version, strings.Join(finalMatches, ", "))
}

// prefixMatch 在运行时列表中找到 Version 等于 versionPrefix 或
// 以 versionPrefix + "." 开头的项，返回匹配的完整 version 列表。
//
// Deprecated: resolveUseTarget 已统一"按 Version + DirName 双列匹配 + 优先级分桶"逻辑。
// 本函数留空壳供现有单测覆盖，生产代码已不再调用。
func prefixMatch(runtimes []runtime.Runtime, versionPrefix string) []string {
	if versionPrefix == "" {
		return nil
	}
	prefixDot := versionPrefix + "."
	var out []string
	for _, r := range runtimes {
		verMatch := r.Version == versionPrefix || strings.HasPrefix(r.Version, prefixDot)
		dirMatch := r.DirName != "" && (r.DirName == versionPrefix || strings.HasPrefix(r.DirName, prefixDot))
		if verMatch || dirMatch {
			out = append(out, r.Version)
		}
	}
	return out
}

// ensureShimsAfterUse 为手动解压的 runtime 补齐 binmap 映射与 shim 文件。
// 返回 nil 时会在 stdout 打印两种状态文案之一（Ensured / already in sync）。
// 返回 error 时由调用方打印 warning 且不影响主流程 exitcode。
func ensureShimsAfterUse(ctx context.Context, tool, version string) error {
	paths := system.NewPathsResolver(system.NewOSHomeResolver())
	p, err := paths.Paths()
	if err != nil {
		return fmt.Errorf("解析路径失败: %w", err)
	}
	stateStore := state.NewStore(p.StateFile)
	binmapStore := binmap.NewStore(p.BinMapFile)
	shimMgr := shim.NewManager(p.Shims, osExecutable)
	shimMgr.PruneJunk() // 清理历史遗留的垃圾 shim（幂等，失败忽略）

	loader := config.NewLoader()
	cfg, loadErr := loader.Load(p.ConfigFile)
	if cfg == nil {
		cfg = config.DefaultConfig()
	}
	var reg registry.Client
	_ = loadErr
	reg = buildRegistryClient(cfg, p, newStdHTTPFetcher())
	// EnsureBinmapAndShims 本身不用 registry 和 downloader；
	// 这里传零值只是为了复用 NewInstaller 统一构造入口。
	dl := downloader.NewDownloader(downloader.NewHTTPClient())
	inst := installer.NewInstaller(reg, dl, nil, paths, stateStore, binmapStore, shimMgr)
	changed, err := inst.EnsureBinmapAndShims(ctx, tool, version)
	if err != nil {
		return err
	}
	// 计算具体新增条数（用于日志）：如果 changed，我们重新读 binmap + shim 列表做差给出 N/M。
	// 实现更简单：EnsureBinmapAndShims 返回 changed 只告诉布尔，但我们需要在 stdout 区分两种文本。
	// 由于 Ensure 内部已经计数 changed，这里通过再次对比 binmap + shim 存在与否会得到 0（因为幂等），
	// 所以只基于 changed 打印两种形态即可。为了和 spec 一致显示 "Ensured X shim(s) and Y binmap entry(ies)"，
	// 我们可以在 Ensure 中只计数，但目前接口只回传 changed bool。
	// ---
	// 折中：保持 Ensured / already-in-sync 两种文案作为主区分；若将来确实需要 X/Y，
	// 可把 Ensure 返回值改为 (changed, addedBinmap, addedShim, err) 四元组。
	// 当前实现改为"凑"显示 N/M 无意义（没有真实统计数字会误导用户），所以：
	//   changed=true  → "Ensured binmap entries and shims for <tool>@<v>."
	//   changed=false → "Binmap and shims already in sync for <tool>@<v>."
	fmt.Printf("%s for %s@%s.\n", pickEnsureLine(changed), tool, version)
	return nil
}

// pickEnsureLine 返回 ensureShimsAfterUse 的第二行文案。
func pickEnsureLine(changed bool) string {
	if changed {
		return "Ensured binmap entries and shims"
	}
	return "Binmap and shims already in sync"
}

func init() {
	rootCmd.AddCommand(useCmd)
}
