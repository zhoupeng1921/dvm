package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"

	"github.com/spf13/cobra"

	"gitee.com/zhoushouyi/dvm/internal/app"
	"gitee.com/zhoushouyi/dvm/internal/group"
)

// projectCmd 实现 `dvm project <add|list|use|remove|bind|init|show>`：
// 项目 = 一组工具版本（如 node@22 + jdk@21），可一键切换（use），
// 也可绑定到目录（bind 写入 .dvm.toml），之后 shim 从当前目录向上查找 .dvm.toml 自动生效。
var projectCmd = &cobra.Command{
	Use:   "project",
	Short: "项目管理：把工具版本组合成项目，一键切换或绑定目录自动生效",
	Long: `项目 = 一组工具版本（如 node@22 + jdk@21），存于 ~/.dvm/groups.json。

最简用法（新增项目 → 切换 / 绑定目录）：
  dvm project add my-web node@22 jdk@21    # 新增项目：选工具、指定版本
  dvm project list                         # 查看所有项目
  dvm project use my-web                   # 切换到该项目（全部工具一次性切换）
  dvm project bind my-web                  # 绑定当前目录（写入 .dvm.toml），进入目录自动生效
  dvm project bind my-web --dir D:\code\web # 绑定到指定目录
  dvm project unbind                       # 取消当前目录的项目绑定（可重新选择其他项目）
  dvm project remove my-web                # 删除项目

项目级自动切换（dvm project init / show）：
  dvm project init --group modern          # 在当前目录 .dvm.toml 引用项目 modern
  dvm project init node@18 jdk@21          # 直接在当前目录 .dvm.toml 指定版本
  dvm project init                         # 把当前已激活的整套版本写入 .dvm.toml
  dvm project show                         # 查看当前目录生效的项目配置

优先级（逐工具）：项目 [tools] > 项目引用的项目/分组 > 全局 state.json；
项目指定的版本未安装时会回退全局激活版本并给出提示。`,
}

var projectInitCmd = &cobra.Command{
	Use:   "init [--group <name>] [--force] [<tool@version>...]",
	Short: "在当前目录创建 .dvm.toml 项目配置",
	RunE: func(cmd *cobra.Command, args []string) error {
		groupName, _ := cmd.Flags().GetString("group")
		force, _ := cmd.Flags().GetBool("force")

		wd, err := os.Getwd()
		if err != nil {
			return fmt.Errorf("获取当前目录失败: %w", err)
		}
		target := filepath.Join(wd, group.ProjectFileName)
		if _, serr := os.Stat(target); serr == nil && !force {
			return fmt.Errorf("%s 已存在（使用 --force 覆盖）", target)
		}

		proj := &group.Project{Group: groupName, Tools: map[string]string{}}
		if len(args) > 0 {
			tools, perr := parseToolSpecs(args)
			if perr != nil {
				return perr
			}
			proj.Tools = tools
		} else if groupName == "" {
			// 未指定 group / tools：把当前全局激活版本写入 [tools]
			eff, _, eerr := app.NewDefault().EffectiveVersions()
			if eerr != nil {
				return eerr
			}
			for tool, ev := range eff {
				if ev.Source == "global" {
					proj.Tools[tool] = ev.Version
				}
			}
			if len(proj.Tools) == 0 {
				return fmt.Errorf("当前没有已激活的运行时：请用 --group <分组>、<tool@version> 参数指定，或先 dvm use")
			}
		}
		if err := group.SaveProject(target, proj); err != nil {
			return err
		}

		out := cmd.OutOrStdout()
		fmt.Fprintf(out, "Created %s\n", target)
		if proj.Group != "" {
			fmt.Fprintf(out, "  group : %s\n", proj.Group)
			// 分组不存在时给出提醒（不阻止创建）
			if svc := app.NewDefault(); svc != nil {
				if groups, gerr := svc.Groups(); gerr == nil {
					found := false
					for _, g := range groups {
						if g.Name == proj.Group {
							found = true
							break
						}
					}
					if !found {
						fmt.Fprintf(cmd.ErrOrStderr(), "Warning: 分组 %q 尚未创建（可用 dvm group create %s ... 创建）\n", proj.Group, proj.Group)
					}
				}
			}
		}
		if len(proj.Tools) > 0 {
			fmt.Fprintf(out, "  tools : %s\n", formatToolSpecs(proj.Tools))
		}
		fmt.Fprintln(out, "在该目录（或其子目录）执行命令时，shim 会自动按此配置切换版本。")
		return nil
	},
}

var projectShowCmd = &cobra.Command{
	Use:   "show",
	Short: "查看当前目录向上找到的 .dvm.toml 及生效版本",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		svc := app.NewDefault()
		proj, err := svc.ProjectContext()
		if err != nil {
			return err
		}
		out := cmd.OutOrStdout()
		if proj == nil {
			fmt.Fprintln(out, "当前目录未找到 .dvm.toml（可在项目根目录执行 dvm project init）")
			return nil
		}
		fmt.Fprintf(out, "Project file: %s\n", proj.File)
		if proj.Group != "" {
			fmt.Fprintf(out, "Group       : %s\n", proj.Group)
		}
		if len(proj.Entries) > 0 {
			fmt.Fprintln(out, "Tools:")
			tools := make([]string, 0, len(proj.Entries))
			for t := range proj.Entries {
				tools = append(tools, t)
			}
			sort.Strings(tools)
			for _, t := range tools {
				e := proj.Entries[t]
				line := fmt.Sprintf("  %-10s %-12s [%s]", t, e.Version, e.Source)
				if e.Resolved != "" && e.Resolved != e.Version {
					line += " -> " + e.Resolved
				}
				if e.Warning != "" {
					line += "  (未生效: " + e.Warning + ", 回退全局)"
				}
				fmt.Fprintln(out, line)
			}
		}
		for _, w := range proj.Warnings {
			fmt.Fprintf(cmd.ErrOrStderr(), "Warning: %s\n", w)
		}
		fmt.Fprintln(out, "生效版本:")
		eff, _, err := svc.EffectiveVersions()
		if err != nil {
			return err
		}
		tools := make([]string, 0, len(eff))
		for t := range eff {
			tools = append(tools, t)
		}
		sort.Strings(tools)
		for _, t := range tools {
			ev := eff[t]
			fmt.Fprintf(out, "  %-10s %s  [%s]\n", ev.Tool, ev.Version, ev.Source)
		}
		return nil
	},
}


var projectAddCmd = &cobra.Command{
	Use:     "add <name> <tool@version> [<tool@version>...]",
	Aliases: []string{"create"},
	Short:   "新增项目：选择工具并指定版本（如 dvm project add web node@22 jdk@21）",
	Args:    cobra.MinimumNArgs(2),
	RunE: func(cmd *cobra.Command, args []string) error {
		name := args[0]
		tools, err := parseToolSpecs(args[1:])
		if err != nil {
			return err
		}
		if _, err := app.NewDefault().GroupCreate(name, tools); err != nil {
			return err
		}
		out := cmd.OutOrStdout()
		fmt.Fprintf(out, "Created project: %s (%s)\n", name, formatToolSpecs(tools))
		fmt.Fprintf(out, "  dvm project use %s    # 切换该项目（全部工具一次性生效）\n", name)
		fmt.Fprintf(out, "  dvm project bind %s   # 绑定当前目录（写入 .dvm.toml，进入目录自动生效）\n", name)
		return nil
	},
}

var projectListCmd = &cobra.Command{
	Use:     "list",
	Aliases: []string{"ls"},
	Short:   "列出所有项目及其工具版本",
	Args:    cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		groups, err := app.NewDefault().Groups()
		if err != nil {
			return err
		}
		out := cmd.OutOrStdout()
		if len(groups) == 0 {
			fmt.Fprintln(out, "No projects. 可用 dvm project add <name> <tool@version> ... 新增项目。")
			return nil
		}
		fmt.Fprintf(out, "Projects (%d):\n", len(groups))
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

var projectUseCmd = &cobra.Command{
	Use:   "use <name>",
	Short: "切换到指定项目（按项目内工具版本一次性切换全局激活）",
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
		fmt.Fprintf(out, "Switched to project %q.\n", name)
		return nil
	},
}

var projectRemoveCmd = &cobra.Command{
	Use:     "remove <name>",
	Aliases: []string{"rm", "delete"},
	Short:   "删除项目",
	Args:    cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		if err := app.NewDefault().GroupRemove(args[0]); err != nil {
			return err
		}
		fmt.Fprintf(cmd.OutOrStdout(), "Removed project: %s\n", args[0])
		return nil
	},
}

var projectSaveCmd = &cobra.Command{
	Use:   "save <name>",
	Short: "把当前已激活的全部工具版本保存为项目",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		gv, err := app.NewDefault().GroupSave(args[0])
		if err != nil {
			return err
		}
		fmt.Fprintf(cmd.OutOrStdout(), "Saved project: %s (%s)\n", gv.Name, formatToolSpecs(gv.Tools))
		return nil
	},
}

var projectBindCmd = &cobra.Command{
	Use:   "bind <name> [--dir <path>]",
	Short: "把项目绑定到指定目录（默认当前目录）：写入 .dvm.toml，进入该目录自动生效",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		name := args[0]
		dir, _ := cmd.Flags().GetString("dir")
		pv, err := app.NewDefault().GroupBindDir(name, dir)
		if err != nil {
			return err
		}
		target := ""
		if pv != nil {
			target = pv.File
		}
		fmt.Fprintf(cmd.OutOrStdout(), "Bound project %s -> %s\n在该目录（或其子目录）执行命令时会自动使用项目 %s 的版本。\n", name, target, name)
		return nil
	},
}

var projectUnbindCmd = &cobra.Command{
	Use:   "unbind",
	Short: "取消当前目录的项目绑定（清除 .dvm.toml 的 group；无 tools 时删除文件）",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		if err := app.NewDefault().GroupUnbind(); err != nil {
			return err
		}
		fmt.Fprintln(cmd.OutOrStdout(), "已取消当前目录的项目绑定。")
		return nil
	},
}

func init() {
	projectBindCmd.Flags().String("dir", "", "要绑定到的目录路径（默认当前目录）")
	projectInitCmd.Flags().String("group", "", "引用 ~/.dvm/groups.json 中的项目/分组名")
	projectInitCmd.Flags().BoolP("force", "f", false, "覆盖已存在的 .dvm.toml")
	projectCmd.AddCommand(projectAddCmd, projectSaveCmd, projectListCmd, projectUseCmd, projectRemoveCmd, projectBindCmd, projectUnbindCmd, projectInitCmd, projectShowCmd)
	rootCmd.AddCommand(projectCmd)
}
