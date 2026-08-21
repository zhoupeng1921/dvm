package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	"gitee.com/zhoushouyi/dvm/internal/config"
	"gitee.com/zhoushouyi/dvm/internal/system"
)

// initCmd 实现 `dvm init`。
//
// 在 ~/.dvm 下创建：
//
//	.dvm/
//	├── runtimes/
//	├── shims/
//	├── cache/
//	└── config.toml
//
// 依赖通过依赖注入构造，便于测试。
var initCmd = &cobra.Command{
	Use:   "init",
	Short: "初始化 DVM 工作目录",
	Long: `在用户主目录下创建 ~/.dvm 工作目录结构与默认配置文件：

  ~/.dvm/
  ├── runtimes/
  ├── shims/
  ├── cache/
  └── config.toml

操作幂等，可重复执行。仅修改用户主目录，不触碰系统目录。`,
	RunE: func(cmd *cobra.Command, args []string) error {
		// 通过依赖注入组装组件。
		home := system.NewOSHomeResolver()
		paths := system.NewPathsResolver(home)
		loader := config.NewLoader()
		initializer := system.NewInitializer(paths, loader)

		if err := initializer.Init(); err != nil {
			return fmt.Errorf("初始化失败: %w", err)
		}

		p, err := paths.Paths()
		if err != nil {
			return fmt.Errorf("解析路径失败: %w", err)
		}
		fmt.Printf("DVM initialized:\n%s\n", p.Root)
		return nil
	},
}

func init() {
	rootCmd.AddCommand(initCmd)
}
