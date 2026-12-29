package cli

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"
)

// GitCommit / BuildTime 由 build.ps1 通过 ldflags 注入：
// commit 为构建时的 git 短 hash，BuildTime 为 UTC 构建时间。
// 两者用于 `dvm version` 判断当前部署的 dvm.exe 究竟是哪一次构建（版本号相同时也能区分）。
var (
	GitCommit = ""
	BuildTime = ""
)

// versionCmd 实现 `dvm version`。
var versionCmd = &cobra.Command{
	Use:   "version",
	Short: "显示 DVM 版本信息",
	Long:  `打印 DVM 当前版本号；如构建时注入了 commit 与构建时间，会一并显示，便于确认是否为最新构建。`,
	RunE: func(cmd *cobra.Command, args []string) error {
		// 使用 cmd.OutOrStdout() 便于测试捕获输出。
		line := "DVM " + Version
		var extra []string
		if c := strings.TrimSpace(GitCommit); c != "" {
			extra = append(extra, "commit "+c)
		}
		if t := strings.TrimSpace(BuildTime); t != "" {
			extra = append(extra, "built "+t)
		}
		if len(extra) > 0 {
			line += " (" + strings.Join(extra, ", ") + ")"
		}
		fmt.Fprintln(cmd.OutOrStdout(), line)
		return nil
	},
}

func init() {
	rootCmd.AddCommand(versionCmd)
}
