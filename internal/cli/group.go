package cli

import (
	"fmt"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	"gitee.com/zhoushouyi/dvm/internal/app"
	"gitee.com/zhoushouyi/dvm/internal/runtime"
)

// groupCmd 实现 `dvm group <list|create|save|use|remove>`：
// 把多个工具的版本组合成一个命名分组（~/.dvm/groups.json），
// 之后可一键按组切换全局激活版本（dvm group use <name>）。
var groupCmd = &cobra.Command{
	Use:   "group",
	Short: "管理命名分组（多工具版本组合），按组一键切换",
	Long: `把多个工具的版本组合保存为一个命名分组（存于 ~/.dvm/groups.json），
之后用 dvm group use <组名> 一次性切换组内所有工具。

示例：
  dvm group save web                      # 把当前已激活的一整套版本保存为分组 web
  dvm group create modern node@22 jdk@21  # 显式创建分组（版本可写前缀）
  dvm group list                          # 查看所有分组
  dvm group use modern                    # 按组切换全局激活版本
  dvm group remove legacy                 # 删除分组

项目级自动切换见 dvm project --help（项目根目录 .dvm.toml 可引用分组名）。`,
}

var groupListCmd = &cobra.Command{
	Use:     "list",
	Aliases: []string{"ls"},
	Short:   "列出所有分组",
	Args:    cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		groups, err := app.NewDefault().Groups()
		if err != nil {
			return err
		}
		out := cmd.OutOrStdout()
		if len(groups) == 0 {
			fmt.Fprintln(out, "No groups. 可用 dvm group save <name> 保存当前激活版本，或 dvm group create <name> <tool@version> ... 创建。")
			return nil
		}
		fmt.Fprintf(out, "Groups (%d):\n", len(groups))
		for _, g := range groups {
			line := fmt.Sprintf("  %-16s", g.Name)
			for _, tool := range sortedKeys(g.Tools) {
				line += fmt.Sprintf(" %s@%s", tool, g.Tools[tool])
			}
			if g.Matched {
				line += "  [当前]"
			}
			fmt.Fprintln(out, line)
		}
		return nil
	},
}

var groupCreateCmd = &cobra.Command{
	Use:   "create <name> <tool@version> [<tool@version>...]",
	Short: "新建或覆盖分组（如 dvm group create web node@22 jdk@21）",
	Args:  cobra.MinimumNArgs(2),
	RunE: func(cmd *cobra.Command, args []string) error {
		name := args[0]
		tools, err := parseToolSpecs(args[1:])
		if err != nil {
			return err
		}
		if _, err := app.NewDefault().GroupCreate(name, tools); err != nil {
			return err
		}
		fmt.Fprintf(cmd.OutOrStdout(), "Created group: %s (%s)\n", name, formatToolSpecs(tools))
		return nil
	},
}

var groupSaveCmd = &cobra.Command{
	Use:   "save <name>",
	Short: "把当前已激活的全部工具版本保存为分组",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		gv, err := app.NewDefault().GroupSave(args[0])
		if err != nil {
			return err
		}
		fmt.Fprintf(cmd.OutOrStdout(), "Saved group: %s (%s)\n", gv.Name, formatToolSpecs(gv.Tools))
		return nil
	},
}

var groupUseCmd = &cobra.Command{
	Use:   "use <name>",
	Short: "按分组切换全局激活版本（组内所有工具一次性切换）",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		name := args[0]
		results, err := app.NewDefault().GroupUse(cmd.Context(), name)
		if err != nil {
			return err
		}
		out := cmd.OutOrStdout()
		for _, r := range results {
			fmt.Fprintf(out, "Now using: %s %s\n", r.Tool, r.Resolved)
			if r.Warning != "" {
				fmt.Fprintf(cmd.ErrOrStderr(), "Warning: failed to ensure shims for %s@%s: %s.\n", r.Tool, r.Resolved, r.Warning)
			}
		}
		fmt.Fprintf(out, "Switched to group %q.\n", name)
		return nil
	},
}

var groupRemoveCmd = &cobra.Command{
	Use:     "remove <name>",
	Aliases: []string{"rm", "delete"},
	Short:   "删除分组",
	Args:    cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		if err := app.NewDefault().GroupRemove(args[0]); err != nil {
			return err
		}
		fmt.Fprintf(cmd.OutOrStdout(), "Removed group: %s\n", args[0])
		return nil
	},
}

// parseToolSpecs 把 ["node@22", "jdk@21"] 解析为 tool -> version。
// 同一工具重复指定时后者覆盖前者。
func parseToolSpecs(specs []string) (map[string]string, error) {
	if len(specs) == 0 {
		return nil, fmt.Errorf("至少需要一个 <tool@version> 参数")
	}
	sel := runtime.NewSelector()
	out := make(map[string]string, len(specs))
	for _, s := range specs {
		tool, ver, err := sel.Parse(s)
		if err != nil {
			return nil, fmt.Errorf("解析 %q 失败: %w", s, err)
		}
		out[tool] = ver
	}
	return out, nil
}

// formatToolSpecs 把 tool -> version 格式化为 "jdk@21 node@22"（按工具名排序）。
func formatToolSpecs(tools map[string]string) string {
	keys := sortedKeys(tools)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, k+"@"+tools[k])
	}
	return strings.Join(parts, " ")
}

func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func init() {
	groupCmd.AddCommand(groupListCmd, groupCreateCmd, groupSaveCmd, groupUseCmd, groupRemoveCmd)
	rootCmd.AddCommand(groupCmd)
}
