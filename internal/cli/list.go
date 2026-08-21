package cli

import (
	"fmt"
	"io"
	"sort"

	"github.com/spf13/cobra"

	"gitee.com/zhoushouyi/dvm/internal/runtime"
	"gitee.com/zhoushouyi/dvm/internal/system"
)

// listCmd 实现 `dvm list`。
//
// 扫描 ~/.dvm/runtimes 下所有已安装工具的版本，按工具分组打印树状结构：
//
//	Installed:
//
//	jdk
//	 ├──17
//	 └──21
var listCmd = &cobra.Command{
	Use:   "list",
	Short: "列出已安装的运行时",
	Long: `扫描 ~/.dvm/runtimes 下所有已安装工具的版本，按工具分组打印。

例如：
  dvm list`,
	RunE: func(cmd *cobra.Command, args []string) error {
		paths := system.NewPathsResolver(system.NewOSHomeResolver())
		manager := runtime.NewManager(paths)
		items, err := manager.ScanAll()
		if err != nil {
			return fmt.Errorf("扫描运行时失败: %w", err)
		}
		printRuntimes(cmd.OutOrStdout(), items)
		return nil
	},
}

// printRuntimes 将运行时列表以树状格式写入 w。
// 提取为函数便于单元测试。
func printRuntimes(w io.Writer, items []runtime.Runtime) {
	if len(items) == 0 {
		fmt.Fprintln(w, "No runtimes installed.")
		return
	}
	fmt.Fprintln(w, "Installed:")
	fmt.Fprintln(w)

	// 按 tool 分组并排序，保证输出可重现。
	byTool := map[string][]string{}
	tools := map[string]bool{}
	for _, r := range items {
		if !tools[r.Tool] {
			tools[r.Tool] = true
		}
		byTool[r.Tool] = append(byTool[r.Tool], r.Version)
	}
	sortedTools := make([]string, 0, len(tools))
	for t := range tools {
		sortedTools = append(sortedTools, t)
	}
	sort.Strings(sortedTools)
	for _, tool := range sortedTools {
		fmt.Fprintln(w, tool)
		versions := byTool[tool]
		sort.Strings(versions)
		for i, v := range versions {
			if i == len(versions)-1 {
				fmt.Fprintf(w, " └──%s\n", v)
			} else {
				fmt.Fprintf(w, " ├──%s\n", v)
			}
		}
	}
}

func init() {
	rootCmd.AddCommand(listCmd)
}
