// Package cli 实现 DVM 的 CLI 命令树。
// 使用 spf13/cobra 构建根命令及 version/init/doctor 子命令。
// cmd/dvm/main.go 仅负责调用 cli.Execute()，业务逻辑全部位于 internal。
package cli

import (
	"errors"
	"fmt"
	"os"

	"github.com/spf13/cobra"
)

// Version 是 DVM 版本号，通过构建时 ldflags 注入：
//
//	go build -ldflags "-X gitee.com/zhoushouyi/dvm/internal/cli.Version=v0.2.0" ./cmd/dvm
//
// 默认值 "v0.2.0" 仅在未注入时使用，不构成"硬编码版本"（规则 7）。
var Version = "v0.2.0"

// rootCmd 是 dvm 顶层命令。
var rootCmd = &cobra.Command{
	Use:   "dvm",
	Short: "DVM - Developer Version Manager",
	Long: `DVM (Developer Version Manager) 跨平台管理开发工具的多个版本。

所有工具安装于 ~/.dvm/runtimes 下，版本之间完全隔离，
通过 shim 机制路由命令到当前激活的版本。`,
	// 不带子命令时打印帮助。
	RunE: func(cmd *cobra.Command, args []string) error {
		return cmd.Help()
	},
}

// Execute 执行根命令，出错时输出到 stderr 并以非零状态退出。
// 若 err 是 ErrHasUpgrades（有可升级项）：仅退出码=1，不额外打印错误（表格已经在 stdout 打印过）。
// 若 err 是空哨兵（如 ErrNothingCleaned）：静默退出 0，不打印任何东西。
func Execute() {
	err := rootCmd.Execute()
	if err == nil {
		return
	}
	if errors.Is(err, ErrHasUpgrades) {
		// 哨兵：有可升级项 → exitcode=1，但不打印错误文本（CI 可通过退出码判定）。
		os.Exit(1)
	}
	if err.Error() == "" {
		// 其它空消息哨兵（如 clean 后 nothing to clean 的 DRY-RUN 哨兵）。
		// 不打印任何东西（输出里已经告诉用户 "nothing to do"）。
		return
	}
	fmt.Fprintln(os.Stderr, err)
	os.Exit(1)
}
