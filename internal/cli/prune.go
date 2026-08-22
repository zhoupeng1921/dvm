package cli

import (
	"context"
	"fmt"
	"io"
	"sort"

	"github.com/spf13/cobra"

	"gitee.com/zhoushouyi/dvm/internal/binmap"
	"gitee.com/zhoushouyi/dvm/internal/config"
	"gitee.com/zhoushouyi/dvm/internal/downloader"
	"gitee.com/zhoushouyi/dvm/internal/installer"
	"gitee.com/zhoushouyi/dvm/internal/registry"
	"gitee.com/zhoushouyi/dvm/internal/shim"
	"gitee.com/zhoushouyi/dvm/internal/state"
	"gitee.com/zhoushouyi/dvm/internal/system"
)

// pruneCmd 实现 `dvm prune [--all|-a] [--keep N] [--force|-f] [<tool>[@<version>]]`。
//
// 用法：
//
//	dvm prune --all                 # 所有 tool 默认 keep=2，dry-run
//	dvm prune -a -f                 # 真正按 keep=2 清理（跨 tool）
//	dvm prune jdk                   # jdk 下 keep=2，dry-run
//	dvm prune jdk --keep 1 -f       # jdk 下只保留最新 1 个（激活版本仍受保护），真正执行
//	dvm prune jdk@11 -f             # 删除指定 jdk@11（非激活才可删）
var pruneCmd = &cobra.Command{
	Use:   "prune [--all|-a] [--keep N] [--force|-f] [<tool>[@<version>]]",
	Short: "清理旧版本运行时；默认 keep=2 且保护激活版本，默认 dry-run 需 --force 执行",
	Long: `按策略清理旧版本运行时。
所有操作默认 dry-run（仅输出将要删除的版本）。加 --force / -f 真正卸载。

安全契约:
  1. 激活版本永远被保护，不会被 prune。
  2. 精确指定 <tool>@<version> 时，如果该版本正是激活版本，直接拒绝。
  3. 默认保留每个 tool 的最新 2 个版本（可通过 --keep 修改）。

示例:
  dvm prune -a                   # 所有 tool：keep=2 + 激活保留；dry-run
  dvm prune -a --keep 1 --force  # 每个 tool 仅留最新 1 个（激活仍受保护），真正执行
  dvm prune jdk                  # 仅 jdk：默认 keep=2 dry-run
  dvm prune jdk --keep 3 -f      # jdk 保留最新 3 个（激活保留），真正执行
  dvm prune jdk@11 -f            # 删除精确版本 jdk@11（不是激活版本才可删）`,
	Args: func(cmd *cobra.Command, args []string) error {
		all, _ := cmd.Flags().GetBool("all")
		switch len(args) {
		case 0:
			if !all {
				return fmt.Errorf("未指定 <tool> 时必须用 --all 表示清理所有工具")
			}
			return nil
		case 1:
			if all {
				return fmt.Errorf("同时指定 <tool> 和 --all 冲突，请二选一")
			}
			return nil
		default:
			return fmt.Errorf("参数过多：最多 1 个 <tool>[@<version>]；多工具场景使用 `--all`")
		}
	},
	RunE: func(cmd *cobra.Command, args []string) error {
		all, _ := cmd.Flags().GetBool("all")
		keep, _ := cmd.Flags().GetInt("keep")
		force, _ := cmd.Flags().GetBool("force")
		spec := ""
		if len(args) == 1 {
			spec = args[0]
		}
		inst, err := buildPruneInstaller()
		if err != nil {
			return err
		}
		var out io.Writer = cmd.OutOrStdout()
		progress := func(format string, a ...any) {
			fmt.Fprintf(out, "  * "+format+"\n", a...)
		}
		plan, err := inst.Prune(context.Background(), spec, all, keep, force, progress)
		if err != nil {
			return err
		}
		renderPrunePlan(out, plan, force)
		return nil
	},
}

func buildPruneInstaller() (installer.Installer, error) {
	paths := system.NewPathsResolver(system.NewOSHomeResolver())
	p, err := paths.Paths()
	if err != nil {
		return nil, fmt.Errorf("解析路径失败: %w", err)
	}
	stateStore := state.NewStore(p.StateFile)
	binmapStore := binmap.NewStore(p.BinMapFile)
	shimMgr := shim.NewManager(p.Shims, osExecutable)
	loader := config.NewLoader()
	cfg, loadErr := loader.Load(p.ConfigFile)
	if cfg == nil {
		// Prune 只需要本地扫描（不需要 registry），但必须保证 cfg 非空避免
		// 后续访问 cfg.Registry.URL 发生 nil deref；Load 失败（比如用户还没 init 或
		// config.toml 丢失）时退化为默认零值配置即可。
		cfg = config.DefaultConfig()
	}
	var reg registry.Client
	_ = loadErr
	reg = buildRegistryClient(cfg, p, newStdHTTPFetcher())
	dl := downloader.NewDownloader(downloader.NewHTTPClient())
	return installer.NewInstaller(reg, dl, nil, paths, stateStore, binmapStore, shimMgr), nil
}

// renderPrunePlan 以 human-readable 形式输出 dry-run 或 applied 报告。
func renderPrunePlan(out io.Writer, plan *installer.PrunePlan, force bool) {
	mode := "DRY-RUN (add --force to apply)"
	if force {
		mode = "APPLIED (force)"
	}
	fmt.Fprintf(out, "[%s] Prune report\n", mode)

	if len(plan.Removed) == 0 && len(plan.Kept) == 0 {
		fmt.Fprintln(out, "  (no installed runtimes found)")
		return
	}

	// 按 tool→version 聚合输出。
	type kv struct{ tool, version, reason string }
	rm := make([]kv, 0, len(plan.Removed))
	for _, r := range plan.Removed {
		rm = append(rm, kv{r.Tool, r.Version, ""})
	}
	sort.Slice(rm, func(i, j int) bool {
		if rm[i].tool != rm[j].tool {
			return rm[i].tool < rm[j].tool
		}
		return versionLess(rm[i].version, rm[j].version)
	})
	kept := make([]kv, 0, len(plan.Kept))
	for _, k := range plan.Kept {
		kept = append(kept, kv{k.Tool, k.Version, k.Reason})
	}
	sort.Slice(kept, func(i, j int) bool {
		if kept[i].tool != kept[j].tool {
			return kept[i].tool < kept[j].tool
		}
		return versionLess(kept[i].version, kept[j].version)
	})

	if len(rm) > 0 {
		label := "WOULD REMOVE"
		if force {
			label = "REMOVED"
		}
		fmt.Fprintf(out, "%s:\n", label)
		for _, r := range rm {
			fmt.Fprintf(out, "  - %s@%s\n", r.tool, r.version)
		}
	} else {
		fmt.Fprintln(out, "  Nothing to remove (all versions kept).")
	}
	if len(kept) > 0 {
		fmt.Fprintln(out, "KEPT:")
		for _, k := range kept {
			fmt.Fprintf(out, "  + %s@%s  (%s)\n", k.tool, k.version, k.reason)
		}
	}
	fmt.Fprintf(out, "Summary: removed=%d  kept=%d\n", len(rm), len(kept))
}

// versionLess 简单版本比较：纯数字段按数值比，其余按字典序（足够用于列表显示排序）。
func versionLess(a, b string) bool {
	ap := splitVersion(a)
	bp := splitVersion(b)
	for i := 0; i < len(ap) && i < len(bp); i++ {
		if ap[i] != bp[i] {
			return ap[i] < bp[i]
		}
	}
	return len(ap) < len(bp)
}

// splitVersion 把版本切为"段"：连续数字 0-pad 到 8 字，非数字段保持原样。
// 这样字典序排序即得到合理的 versionLess。
func splitVersion(s string) []string {
	const width = 8
	const zeros = "00000000"
	parts := make([]string, 0, 4)
	numBuf := make([]rune, 0, width)
	flushNum := func() {
		if len(numBuf) == 0 {
			return
		}
		n := string(numBuf)
		if pad := width - len(n); pad > 0 {
			n = zeros[:pad] + n
		}
		parts = append(parts, n)
		numBuf = numBuf[:0]
	}
	for _, ch := range s {
		if ch >= '0' && ch <= '9' {
			numBuf = append(numBuf, ch)
		} else {
			flushNum()
			parts = append(parts, string(ch))
		}
	}
	flushNum()
	return parts
}

func init() {
	pruneCmd.Flags().BoolP("all", "a", false, "清理所有已安装工具（未指定 <tool> 时必须）")
	pruneCmd.Flags().IntP("keep", "k", 2, "每个 tool 保留的最新版本数量（激活版本额外保留，不受 keep 限制）")
	pruneCmd.Flags().BoolP("force", "f", false, "真正执行卸载（默认 dry-run 仅预览）")
	rootCmd.AddCommand(pruneCmd)
}
