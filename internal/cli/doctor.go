package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	"gitee.com/zhoushouyi/dvm/internal/system"
)

// doctorCmd 实现 `dvm doctor`。
// 检查 DVM 工作目录结构与配置文件是否完整，输出诊断结果。
var doctorCmd = &cobra.Command{
	Use:   "doctor",
	Short: "检查 DVM 环境健康状态",
	Long: `检查 ~/.dvm 工作目录结构与配置文件是否存在且正确。

若存在问题，建议先执行 dvm init。`,
	RunE: func(cmd *cobra.Command, args []string) error {
		home := system.NewOSHomeResolver()
		paths := system.NewPathsResolver(home)
		doctor := system.NewDoctor(paths)

		results, err := doctor.Check()
		if err != nil {
			return fmt.Errorf("诊断失败: %w", err)
		}

		allOK := true
		for _, r := range results {
			status := "OK"
			if !r.OK {
				status = "FAIL"
				allOK = false
			}
			fmt.Printf("  [%s] %s: %s\n", status, r.Name, r.Detail)
		}

		if !allOK {
			return fmt.Errorf("环境存在问题，请执行 dvm init 初始化")
		}
		fmt.Println("DVM 环境正常。")
		return nil
	},
}

func init() {
	rootCmd.AddCommand(doctorCmd)
}
