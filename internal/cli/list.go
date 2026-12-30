package cli

import (
	"fmt"
	"io"
	"sort"

	"github.com/spf13/cobra"

	"gitee.com/zhoushouyi/dvm/internal/app"
	"gitee.com/zhoushouyi/dvm/internal/runtime"
	"gitee.com/zhoushouyi/dvm/internal/state"
	"gitee.com/zhoushouyi/dvm/internal/system"
)

// listCmd 实现 `dvm list`。
//
// 扫描 ~/.dvm/runtimes 下所有已安装工具的版本，按工具分组打印树状结构，
// 并以 `*` 标记 state.json 中当前激活的版本（dvm use）：
//
//	Installed:
//
//	jdk
//	 ├──17
//	 └──21 *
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
		p, err := paths.Paths()
		if err != nil {
			return fmt.Errorf("解析路径失败: %w", err)
		}
		active := map[string]string{}
		legend := "* = currently in use (dvm use)"
		if eff, proj, eerr := app.NewDefault().EffectiveVersions(); eerr == nil {
			overridden := false
			for tool, ev := range eff {
				active[tool] = ev.Version
				if ev.Source != "global" {
					overridden = true
				}
			}
			if proj != nil {
				for _, w := range proj.Warnings {
					fmt.Fprintf(cmd.ErrOrStderr(), "Warning: 项目配置 %s: %s\n", proj.File, w)
				}
				if overridden {
					legend = fmt.Sprintf("* = currently in use (project %s)", proj.File)
				}
			}
		} else if st, serr := state.NewStore(p.StateFile).Load(); serr == nil && st != nil {
			// 回退：项目配置读取失败时仍展示全局激活版本
			active = st.Active
		}
		printRuntimesWithLegend(cmd.OutOrStdout(), items, active, legend)
		return nil
	},
}

// printRuntimes 将运行时列表以树状格式写入 w。
// 提取为函数便于单元测试。
func printRuntimes(w io.Writer, items []runtime.Runtime, active map[string]string) {
	printRuntimesWithLegend(w, items, active, "* = currently in use (dvm use)")
}

// printRuntimesWithLegend 与 printRuntimes 相同，但可自定义末尾图例
// （例如项目 .dvm.toml 覆盖时标注项目文件路径）。
func printRuntimesWithLegend(w io.Writer, items []runtime.Runtime, active map[string]string, legend string) {
	if len(items) == 0 {
		fmt.Fprintln(w, "No runtimes installed.")
		return
	}
	fmt.Fprintln(w, "Installed:")
	fmt.Fprintln(w)

	// 按 tool 分组并排序，保证输出可重现。
	byTool := map[string][]runtime.Runtime{}
	tools := map[string]bool{}
	for _, r := range items {
		if !tools[r.Tool] {
			tools[r.Tool] = true
		}
		byTool[r.Tool] = append(byTool[r.Tool], r)
	}
	sortedTools := make([]string, 0, len(tools))
	for t := range tools {
		sortedTools = append(sortedTools, t)
	}
	sort.Strings(sortedTools)

	marked := false
	for _, tool := range sortedTools {
		fmt.Fprintln(w, tool)
		rs := byTool[tool]
		sort.Slice(rs, func(i, j int) bool { return rs[i].Version < rs[j].Version })
		for i, r := range rs {
			line := r.Version
			if activeV, ok := active[r.Tool]; ok && activeV != "" &&
				(activeV == r.Version || activeV == r.DirName) {
				line += " *"
				marked = true
			}
			if i == len(rs)-1 {
				fmt.Fprintf(w, " └──%s\n", line)
			} else {
				fmt.Fprintf(w, " ├──%s\n", line)
			}
		}
	}
	if marked {
		fmt.Fprintln(w)
		fmt.Fprintln(w, legend)
	}
}

func init() {
	rootCmd.AddCommand(listCmd)
}
