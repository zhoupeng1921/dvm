package cli

import (
	"fmt"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	"gitee.com/zhoushouyi/dvm/internal/app"
)

// currentCmd 实现 `dvm current [tool]`。
// 无参数时：读取 ~/.dvm/state.json，按 tool 名排序输出所有激活版本。
//
//	jdk 21.0.2
//	python 3.12
//
// 有参数时：仅输出指定 tool 的激活版本（便于脚本解析）。
//
//	dvm current jdk  → "jdk 21.0.2" 或 "No active version for jdk."
//
// 未激活（Active 不存在条目或版本为空）一律输出明确的 "No active ..." 提示，
// 不会再输出残缺的 "jdk" 单行。
var currentCmd = &cobra.Command{
	Use:   "current [tool]",
	Short: "显示当前激活的运行时",
	Long: `读取 ~/.dvm/state.json，列出所有工具或指定工具的激活版本。

例如：
  dvm current           # 列出所有已激活工具及版本
  dvm current jdk       # 仅显示 jdk 的激活版本（适合脚本解析）`,
	Args: cobra.MaximumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		svc := app.NewDefault()
		eff, proj, err := svc.EffectiveVersions()
		if err != nil {
			return err
		}
		if proj != nil {
			for _, w := range proj.Warnings {
				fmt.Fprintf(cmd.ErrOrStderr(), "Warning: 项目配置 %s: %s\n", proj.File, w)
			}
		}

		out := cmd.OutOrStdout()

		// 单工具查询模式（输出保持 "tool version" 便于脚本解析，不附加来源后缀）
		if len(args) == 1 {
			target := strings.TrimSpace(args[0])
			ev, ok := eff[target]
			if !ok || ev.Version == "" {
				fmt.Fprintf(out, "No active version for %s.\n", target)
				return nil
			}
			fmt.Fprintf(out, "%s %s\n", target, ev.Version)
			return nil
		}

		// 全量输出模式：跳过空版本条目；项目覆盖的工具在行尾标注来源
		if len(eff) == 0 {
			fmt.Fprintln(out, "No active runtime.")
			return nil
		}
		tools := make([]string, 0, len(eff))
		for t, ev := range eff {
			if ev.Version == "" {
				continue
			}
			tools = append(tools, t)
		}
		if len(tools) == 0 {
			fmt.Fprintln(out, "No active runtime.")
			return nil
		}
		sort.Strings(tools)
		for _, t := range tools {
			ev := eff[t]
			line := fmt.Sprintf("%s %s", t, ev.Version)
			if ev.Source != "global" {
				line += fmt.Sprintf("  (%s)", ev.Source)
			}
			fmt.Fprintln(out, line)
		}
		return nil
	},
}

func init() {
	rootCmd.AddCommand(currentCmd)
}
