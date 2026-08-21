package cli

import (
	"errors"
	"fmt"

	"github.com/spf13/cobra"

	"gitee.com/zhoushouyi/dvm/internal/cleaner"
	"gitee.com/zhoushouyi/dvm/internal/system"
)

// ErrNothingCleaned 哨兵错误（当前不影响退出码，保留未来扩展）。
var ErrNothingCleaned = errors.New("")

// cleanCmd  `dvm clean` 命令组。
var cleanCmd = &cobra.Command{
	Use:   "clean",
	Short: "清理 DVM 内部目录（cache/shims/binmap/all），默认 dry-run，需 --force 才真正删除",
	Long: `清理 DVM 在 ~/.dvm 下的内部资源。所有子命令默认仅预览 (dry-run)，
需要显式加 --force / -f 才会实际删除。

示例:
  dvm clean cache            # 预览 cache 目录将清理什么
  dvm clean cache --force    # 真正清空 cache/
  dvm clean shims -f         # 真正清空 shims/
  dvm clean binmap -f        # 真正把 binmap.json 重置为空映射
  dvm clean all -f           # 真正执行 cache + shims + binmap`,
	RunE: func(cmd *cobra.Command, args []string) error {
		return cmd.Help()
	},
}

var cleanCacheCmd = &cobra.Command{
	Use:   "cache [--force]",
	Short: "预览/清理缓存目录 cache/",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		return runClean(cmd, cleaner.TargetCache)
	},
}

var cleanShimsCmd = &cobra.Command{
	Use:   "shims [--force]",
	Short: "预览/清理 shim 目录 shims/",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		return runClean(cmd, cleaner.TargetShims)
	},
}

var cleanBinmapCmd = &cobra.Command{
	Use:   "binmap [--force]",
	Short: "预览/清理 binmap.json（把映射重置为空）",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		return runClean(cmd, cleaner.TargetBinmap)
	},
}

var cleanAllCmd = &cobra.Command{
	Use:   "all [--force]",
	Short: "预览/清理 cache + shims + binmap",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		return runClean(cmd, cleaner.TargetAll)
	},
}

// runClean 负责 Plan（+ force 时 Apply）+ 渲染报告。
func runClean(cmd *cobra.Command, target cleaner.Target) error {
	force, _ := cmd.Flags().GetBool("force")
	paths := system.NewPathsResolver(system.NewOSHomeResolver())
	c := cleaner.NewCleaner(paths)
	plan, err := c.Plan(target)
	if err != nil {
		return err
	}
	out := cmd.OutOrStdout()
	mode := "DRY-RUN (add --force to apply)"
	if force {
		mode = "APPLIED (force)"
	}
	fmt.Fprintf(out, "[%s] dvm clean %s\n", mode, target)
	if len(plan.Items) == 0 {
		fmt.Fprintln(out, "  (nothing to do)")
		if !force {
			return ErrNothingCleaned
		}
		return nil
	}
	applyErr := error(nil)
	if force {
		applyErr = c.Apply(plan)
	}
	// 输出每行。
	statusLabel := "would remove"
	if force {
		statusLabel = "removed"
	}
	// 逐条渲染：对于 binmap 用 "reset" 语义而非删除。
	appliedMap := map[string]bool{}
	if force && applyErr == nil {
		for _, it := range plan.Items {
			appliedMap[it.Path+"|"+it.Kind] = true
		}
	}
	for _, it := range plan.Items {
		status := statusLabel
		if it.Kind == "binmap" {
			if force {
				status = "reset"
			} else {
				status = "would reset"
			}
		}
		fmt.Fprintf(out, "  %-14s  %s   (%s)\n", status, it.Path, it.Display)
	}
	if force && applyErr != nil {
		fmt.Fprintf(out, "Errors during apply: %v\n", applyErr)
		return applyErr
	}
	fmt.Fprintf(out, "Summary: %d item(s)\n", len(plan.Items))
	return nil
}

func init() {
	cleanCacheCmd.Flags().BoolP("force", "f", false, "真正执行删除（默认仅 dry-run 预览）")
	cleanShimsCmd.Flags().BoolP("force", "f", false, "真正执行删除（默认仅 dry-run 预览）")
	cleanBinmapCmd.Flags().BoolP("force", "f", false, "真正执行删除（默认仅 dry-run 预览）")
	cleanAllCmd.Flags().BoolP("force", "f", false, "真正执行删除（默认仅 dry-run 预览）")

	cleanCmd.AddCommand(cleanCacheCmd)
	cleanCmd.AddCommand(cleanShimsCmd)
	cleanCmd.AddCommand(cleanBinmapCmd)
	cleanCmd.AddCommand(cleanAllCmd)
	rootCmd.AddCommand(cleanCmd)
}
