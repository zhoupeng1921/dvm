package cli

import (
	"fmt"

	"github.com/spf13/cobra"
)

// versionCmd 实现 `dvm version`。
var versionCmd = &cobra.Command{
	Use:   "version",
	Short: "显示 DVM 版本信息",
	Long:  `打印 DVM 当前版本号，版本号在构建时通过 ldflags 注入。`,
	RunE: func(cmd *cobra.Command, args []string) error {
		// 使用 cmd.OutOrStdout() 便于测试捕获输出。
		fmt.Fprintf(cmd.OutOrStdout(), "DVM %s\n", Version)
		return nil
	},
}

func init() {
	rootCmd.AddCommand(versionCmd)
}
