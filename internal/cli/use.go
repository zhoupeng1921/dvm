package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	"gitee.com/zhoushouyi/dvm/internal/runtime"
	"gitee.com/zhoushouyi/dvm/internal/state"
	"gitee.com/zhoushouyi/dvm/internal/system"
)

// useCmd 实现 `dvm use tool@version`。
//
// 流程：
//  1. 解析 tool@version 规格
//  2. 检查 ~/.dvm/runtimes/<tool>/<version> 是否存在
//  3. 将激活版本写入 ~/.dvm/state.json
//  4. 打印 "Now using:\n<tool> <version>"
var useCmd = &cobra.Command{
	Use:   "use tool@version",
	Short: "切换到指定运行时版本",
	Long: `将指定工具的激活版本切换为给定版本。

例如：
  dvm use jdk@21

激活版本持久化到 ~/.dvm/state.json。`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		spec := args[0]
		selector := runtime.NewSelector()
		tool, version, err := selector.Parse(spec)
		if err != nil {
			return fmt.Errorf("解析版本规格失败: %w", err)
		}

		paths := system.NewPathsResolver(system.NewOSHomeResolver())
		manager := runtime.NewManager(paths)
		exists, err := manager.Exists(tool, version)
		if err != nil {
			return fmt.Errorf("检查运行时失败: %w", err)
		}
		if !exists {
			return fmt.Errorf("运行时未安装: %s@%s", tool, version)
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
		newState := state.SetActive(st, tool, version)
		if err := store.Save(newState); err != nil {
			return fmt.Errorf("保存状态失败: %w", err)
		}

		fmt.Fprintf(cmd.OutOrStdout(), "Now using:\n%s %s\n", tool, version)
		return nil
	},
}

func init() {
	rootCmd.AddCommand(useCmd)
}
