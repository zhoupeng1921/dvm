package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	"gitee.com/zhoushouyi/dvm/internal/binmap"
	"gitee.com/zhoushouyi/dvm/internal/installer"
	"gitee.com/zhoushouyi/dvm/internal/runtime"
	"gitee.com/zhoushouyi/dvm/internal/shim"
	"gitee.com/zhoushouyi/dvm/internal/state"
	"gitee.com/zhoushouyi/dvm/internal/system"
)

// uninstallCmd 实现 `dvm uninstall <tool>@<version>`。
var uninstallCmd = &cobra.Command{
	Use:   "uninstall <tool>@<version>",
	Short: "卸载指定版本的运行时",
	Long: `卸载指定 tool@version 的运行时。

若该版本是当前激活版本，自动取消激活。
若该 tool 无其他版本，清理对应的 binmap 映射与 shim。

例如：
  dvm uninstall jdk@21
  dvm uninstall python@3.12`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		tool, version, err := runtime.NewSelector().Parse(args[0])
		if err != nil {
			return fmt.Errorf("解析参数失败: %w", err)
		}

		paths := system.NewPathsResolver(system.NewOSHomeResolver())
		p, err := paths.Paths()
		if err != nil {
			return fmt.Errorf("解析路径失败: %w", err)
		}

		stateStore := state.NewStore(p.StateFile)
		binmapStore := binmap.NewStore(p.BinMapFile)
		shimMgr := shim.NewManager(p.Shims, osExecutable)

		// uninstall 不需要 registry/downloader/extractor，传入 nil。
		// Uninstall 方法不使用这些依赖。
		inst := installer.NewInstaller(
			nil, nil, nil,
			paths, stateStore, binmapStore, shimMgr,
		)

		progress := func(format string, a ...any) {
			fmt.Fprintf(cmd.OutOrStdout(), format+"\n", a...)
		}
		if err := inst.Uninstall(tool, version, progress); err != nil {
			return err
		}
		fmt.Fprintf(cmd.OutOrStdout(), "Uninstalled: %s@%s\n", tool, version)
		return nil
	},
}

func init() {
	rootCmd.AddCommand(uninstallCmd)
}
