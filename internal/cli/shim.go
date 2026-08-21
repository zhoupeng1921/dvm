package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	"gitee.com/zhoushouyi/dvm/internal/shim"
	"gitee.com/zhoushouyi/dvm/internal/system"
)

// shimCmd 是 `dvm shim` 命令组根。
var shimCmd = &cobra.Command{
	Use:   "shim",
	Short: "管理 shim 文件",
	Long: `管理 ~/.dvm/shims 下的 shim 文件（AI_RULES 规则 4 shim 机制）。

子命令：
  list           列出已生成 shim 的 tool
  remove <tool>  删除指定 tool 的 shim

install 命令会在安装成功后自动生成 shim，通常无需手动调用。`,
}

// shimListCmd 实现 `dvm shim list`。
var shimListCmd = &cobra.Command{
	Use:   "list",
	Short: "列出已生成 shim 的 tool",
	RunE: func(cmd *cobra.Command, args []string) error {
		paths := system.NewPathsResolver(system.NewOSHomeResolver())
		p, err := paths.Paths()
		if err != nil {
			return fmt.Errorf("解析路径失败: %w", err)
		}
		mgr := shim.NewManager(p.Shims, osExecutable)
		tools, err := mgr.List()
		if err != nil {
			return fmt.Errorf("列出 shim 失败: %w", err)
		}
		out := cmd.OutOrStdout()
		if len(tools) == 0 {
			fmt.Fprintln(out, "No shims.")
			return nil
		}
		for _, t := range tools {
			fmt.Fprintln(out, t)
		}
		return nil
	},
}

// shimRemoveCmd 实现 `dvm shim remove <tool>`。
var shimRemoveCmd = &cobra.Command{
	Use:   "remove <tool>",
	Short: "删除指定 tool 的 shim",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		tool := args[0]
		paths := system.NewPathsResolver(system.NewOSHomeResolver())
		p, err := paths.Paths()
		if err != nil {
			return fmt.Errorf("解析路径失败: %w", err)
		}
		mgr := shim.NewManager(p.Shims, osExecutable)
		if err := mgr.Remove(tool); err != nil {
			return fmt.Errorf("删除 shim 失败: %w", err)
		}
		fmt.Fprintf(cmd.OutOrStdout(), "Removed shim: %s\n", tool)
		return nil
	},
}

func init() {
	shimCmd.AddCommand(shimListCmd)
	shimCmd.AddCommand(shimRemoveCmd)
	rootCmd.AddCommand(shimCmd)
}
