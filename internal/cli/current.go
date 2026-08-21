package cli

import (
	"fmt"
	"sort"

	"github.com/spf13/cobra"

	"gitee.com/zhoushouyi/dvm/internal/state"
	"gitee.com/zhoushouyi/dvm/internal/system"
)

// currentCmd 实现 `dvm current`。
// 读取 ~/.dvm/state.json，按 tool 名排序输出所有激活版本：
//
//	jdk 21
//	python 3.12
//
// 若无激活版本，输出 "No active runtime."
var currentCmd = &cobra.Command{
	Use:   "current",
	Short: "显示当前激活的运行时",
	Long: `读取 ~/.dvm/state.json，列出所有工具的激活版本。

例如：
  dvm current`,
	RunE: func(cmd *cobra.Command, args []string) error {
		paths := system.NewPathsResolver(system.NewOSHomeResolver())
		p, err := paths.Paths()
		if err != nil {
			return fmt.Errorf("解析路径失败: %w", err)
		}
		store := state.NewStore(p.StateFile)
		st, err := store.Load()
		if err != nil {
			return fmt.Errorf("加载状态失败: %w", err)
		}

		out := cmd.OutOrStdout()
		if len(st.Active) == 0 {
			fmt.Fprintln(out, "No active runtime.")
			return nil
		}
		// 按 tool 名排序输出，保证可重现。
		tools := make([]string, 0, len(st.Active))
		for t := range st.Active {
			tools = append(tools, t)
		}
		sort.Strings(tools)
		for _, t := range tools {
			fmt.Fprintf(out, "%s %s\n", t, st.Active[t])
		}
		return nil
	},
}

func init() {
	rootCmd.AddCommand(currentCmd)
}
