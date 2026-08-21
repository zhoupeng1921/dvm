package cli

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"gitee.com/zhoushouyi/dvm/internal/binmap"
	"gitee.com/zhoushouyi/dvm/internal/config"
	"gitee.com/zhoushouyi/dvm/internal/downloader"
	"gitee.com/zhoushouyi/dvm/internal/extractor"
	"gitee.com/zhoushouyi/dvm/internal/installer"
	"gitee.com/zhoushouyi/dvm/internal/registry"
	"gitee.com/zhoushouyi/dvm/internal/runtime"
	"gitee.com/zhoushouyi/dvm/internal/shim"
	"gitee.com/zhoushouyi/dvm/internal/state"
	"gitee.com/zhoushouyi/dvm/internal/system"
)

// ErrHasUpgrades 是 `dvm update --check` 在有可升级项时返回的哨兵错误。
// 目的是让程序以退出码 1 结束（便于 CI 判断），但 Execute 不会把它打印到 stderr。
// Error() 返回空串（不打印），且可通过 errors.Is 识别（支持 %w 包装）。
var ErrHasUpgrades = errors.New("")

// updateCmd 实现 `dvm update [--force|-f] [--check] [<tool>[@<version>]]`。
//
// 行为：
//
// 升级模式（默认）：需要 1 个参数 `<tool>[@<version>]`
//
//	dvm update jdk                  # 升级到 registry 中 jdk 的最新版本；若原激活旧版本，自动切换
//	dvm update jdk@21.0.2           # 升级（或降级）到指定精确版本
//	dvm update --force jdk@21       # 强制重装 jdk@21（先卸载再安装）
//
// 检查模式（--check）：可 0 或 1 个参数
//
//	dvm update --check              # 扫描所有已安装 tool，输出可升级列表（仅打印，不做任何修改）
//	dvm update --check jdk          # 只检查 jdk
var updateCmd = &cobra.Command{
	Use:   "update [--force] [--check] [<tool>[@<version>]]",
	Short: "升级运行时到最新版本或指定版本；或检查可用升级",
	Long: `升级指定运行时，或检查可升级项。

升级模式示例（需指定 tool 或 tool@version）：
  dvm update jdk                  # 升级到 registry 中 jdk 的最新版本；若原激活旧版本，自动切换
  dvm update jdk@21.0.2           # 升级（或降级）到指定精确版本
  dvm update --force jdk@21       # 强制重新安装 jdk@21（先卸载再安装，用于修正版或损坏修复）

检查模式示例（--check）：
  dvm update --check              # 扫描所有已安装运行时，输出可升级项
  dvm update --check jdk          # 仅检查指定 tool 的可升级性`,
	Args: func(cmd *cobra.Command, args []string) error {
		check, _ := cmd.Flags().GetBool("check")
		if check {
			// --check：允许 0 或 1 个参数。
			if len(args) > 1 {
				return fmt.Errorf("`dvm update --check` 最多接受 1 个参数（<tool>），收到 %d 个", len(args))
			}
			return nil
		}
		// 非 check：必须 1 个参数。
		if len(args) != 1 {
			return fmt.Errorf("需要 `<tool>[@<version>]` 参数，或加上 `--check` 仅检查可升级项")
		}
		return nil
	},
	RunE: func(cmd *cobra.Command, args []string) error {
		check, _ := cmd.Flags().GetBool("check")
		if check {
			return runUpdateCheck(cmd, args)
		}
		return runUpdateUpgrade(cmd, args)
	},
}

// runUpdateUpgrade 执行升级模式。
func runUpdateUpgrade(cmd *cobra.Command, args []string) error {
	spec := args[0]
	force, _ := cmd.Flags().GetBool("force")

	paths := system.NewPathsResolver(system.NewOSHomeResolver())
	p, err := paths.Paths()
	if err != nil {
		return fmt.Errorf("解析路径失败: %w", err)
	}

	// 读 config.toml 获取 registry URL（规则 8 合规：URL 来自配置）。
	loader := config.NewLoader()
	cfg, err := loader.Load(p.ConfigFile)
	if err != nil {
		return fmt.Errorf("加载配置失败: %w", err)
	}
	if cfg.Registry.URL == "" {
		return fmt.Errorf("registry endpoint 未配置，请先运行: dvm registry set <url>")
	}

	// 组装依赖（与 install.go 完全一致的生产实现）。
	fetcher := newStdHTTPFetcher()
	regClient := registry.NewClient(cfg.Registry.URL, fetcher)
	dl := downloader.NewDownloader(downloader.NewHTTPClient())
	stateStore := state.NewStore(p.StateFile)
	binmapStore := binmap.NewStore(p.BinMapFile)
	shimMgr := shim.NewManager(p.Shims, osExecutable)
	inst := installer.NewInstaller(
		regClient,
		dl,
		extractor.NewByArchiveType,
		paths,
		stateStore,
		binmapStore,
		shimMgr,
	)

	// 解析出 tool 名，便于最终提示。
	selector := runtime.NewSelector()
	var tool string
	if strings.Contains(spec, "@") {
		t, _, pe := selector.Parse(spec)
		if pe != nil {
			return fmt.Errorf("解析规格失败: %w", pe)
		}
		tool = t
	} else {
		tool = spec
	}

	out := cmd.OutOrStdout()
	progress := func(format string, a ...any) {
		fmt.Fprintf(out, format+"\n", a...)
	}

	// 读旧激活版本，用于成功后输出 "from X → Y"。
	var prevActive string
	if st, se := stateStore.Load(); se == nil {
		prevActive = state.GetActive(st, tool)
	}

	fmt.Fprintf(out, "Updating: %s", spec)
	if force {
		fmt.Fprint(out, " (force)")
	}
	fmt.Fprintln(out)

	installed, err := inst.Update(context.Background(), spec, force, progress)
	if err != nil {
		return err
	}

	// 判断结果类型：skip（已安装非 force）、升级、强制重装。
	switch {
	case force:
		fmt.Fprintf(out, "Reinstalled: %s@%s\n", tool, installed)
	default:
		if prevActive == installed {
			fmt.Fprintf(out, "Already up to date: %s@%s\n", tool, installed)
		} else {
			if prevActive != "" {
				fmt.Fprintf(out, "Updated: %s  %s (from %s)\n", tool, installed, prevActive)
			} else {
				fmt.Fprintf(out, "Updated: %s@%s\n", tool, installed)
			}
		}
	}
	return nil
}

// runUpdateCheck 执行 --check 模式，只读扫描+报告，不改任何数据。
func runUpdateCheck(cmd *cobra.Command, args []string) error {
	paths := system.NewPathsResolver(system.NewOSHomeResolver())
	p, err := paths.Paths()
	if err != nil {
		return fmt.Errorf("解析路径失败: %w", err)
	}

	loader := config.NewLoader()
	cfg, err := loader.Load(p.ConfigFile)
	if err != nil {
		return fmt.Errorf("加载配置失败: %w", err)
	}
	if cfg.Registry.URL == "" {
		return fmt.Errorf("registry endpoint 未配置，请先运行: dvm registry set <url>")
	}

	fetcher := newStdHTTPFetcher()
	regClient := registry.NewClient(cfg.Registry.URL, fetcher)
	stateStore := state.NewStore(p.StateFile)
	inst := installer.NewInstaller(
		regClient,
		nil, // --check 不需要下载/解压/binmap/shim
		nil,
		paths,
		stateStore,
		nil,
		nil,
	)

	toolFilter := ""
	if len(args) == 1 {
		toolFilter = args[0]
	}

	rows, err := inst.CheckUpdates(context.Background(), toolFilter)
	if err != nil {
		return err
	}
	out := cmd.OutOrStdout()
	if len(rows) == 0 {
		fmt.Fprintln(out, "All runtimes are up to date.")
		return nil
	}
	// 输出表格：TOOL / INSTALLED / ACTIVE / LATEST / STATUS
	const (
		colTool       = "TOOL"
		colInstalled  = "INSTALLED"
		colActive     = "ACTIVE"
		colLatest     = "LATEST"
		colStatus     = "STATUS"
	)
	// 计算列宽。
	wTool, wInst, wAct, wLate := len(colTool), len(colInstalled), len(colActive), len(colLatest)
	for _, r := range rows {
		if n := len(r.Tool); n > wTool {
			wTool = n
		}
		if n := len(r.Installed); n > wInst {
			wInst = n
		}
		if n := len(r.Active); n > wAct {
			wAct = n
		}
		if n := len(r.Latest); n > wLate {
			wLate = n
		}
	}
	rowFmt := fmt.Sprintf("%%-%ds  %%-%ds  %%-%ds  %%-%ds  %%s\n", wTool, wInst, wAct, wLate)
	fmt.Fprintf(out, rowFmt, colTool, colInstalled, colActive, colLatest, colStatus)
	sep := fmt.Sprintf("%s  %s  %s  %s  %s",
		strings.Repeat("-", wTool),
		strings.Repeat("-", wInst),
		strings.Repeat("-", wAct),
		strings.Repeat("-", wLate),
		strings.Repeat("-", 12),
	)
	fmt.Fprintln(out, sep)
	for _, r := range rows {
		status := fmt.Sprintf("Upgradable → %s", r.Latest)
		fmt.Fprintf(out, rowFmt, r.Tool, r.Installed, r.Active, r.Latest, status)
	}
	// 退出码契约：有可升级项时通过 ErrHasUpgrades 让 Execute 以 exitcode=1 结束，但不打印错误信息。
	return ErrHasUpgrades
}

func init() {
	updateCmd.Flags().BoolP("force", "f", false, "强制重新安装（先卸载再安装）")
	updateCmd.Flags().BoolP("check", "c", false, "仅检查可升级项，不执行安装；可指定 <tool> 或扫描所有已安装")
	rootCmd.AddCommand(updateCmd)
}
