package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"

	"github.com/spf13/cobra"

	"gitee.com/zhoushouyi/dvm/internal/system"
)

// osExecutable 包装 os.Executable，便于 shim.Manager 注入。
// 抽象为包级变量便于测试替换（虽然 cli 测试不直接覆盖此函数，
// 但保持与 shim.Manager.ExecPathFunc 签名一致）。
var osExecutable = os.Executable

// envCmd 实现 `dvm env --shell bash|powershell|zsh`。
//
// 输出将 ~/.dvm/shims 加入 PATH 的 shell init 片段。
// 不自动修改用户配置文件（安全优先），仅输出供用户手动添加。
var envCmd = &cobra.Command{
	Use:   "env",
	Short: "输出将 ~/.dvm/shims 加入 PATH 的 shell init 片段",
	Long: `输出将 ~/.dvm/shims 加入 PATH 的 shell 片段，供用户添加到 shell 配置文件。

例如：
  dvm env --shell bash
  dvm env --shell powershell
  dvm env --shell zsh

输出片段请添加到对应配置文件（~/.bashrc / ~/.zshrc / PowerShell $PROFILE），
然后重启 shell 或 source 配置文件使 PATH 生效。`,
	RunE: func(cmd *cobra.Command, args []string) error {
		shell, _ := cmd.Flags().GetString("shell")
		paths := system.NewPathsResolver(system.NewOSHomeResolver())
		p, err := paths.Paths()
		if err != nil {
			return fmt.Errorf("解析路径失败: %w", err)
		}
		out := cmd.OutOrStdout()
		snippet, err := pathSnippetForShell(shell, p.Shims)
		if err != nil {
			return err
		}
		fmt.Fprintln(out, snippet)
		return nil
	},
}

// pathSnippetForShell 返回指定 shell 的 PATH 注入片段。
// 提取为纯函数便于单元测试。
func pathSnippetForShell(shell, shimsDir string) (string, error) {
	switch shell {
	case "bash", "zsh":
		return fmt.Sprintf(`export PATH="%s:$PATH"`, shimsDir), nil
	case "powershell", "pwsh":
		// PowerShell 用 ; 分隔，且路径用反斜杠（Windows）。
		psPath := filepath.FromSlash(shimsDir)
		return fmt.Sprintf(`$env:PATH = "%s;$env:PATH"`, psPath), nil
	case "":
		return "", fmt.Errorf("请通过 --shell 指定 shell（支持: bash, zsh, powershell）")
	default:
		return "", fmt.Errorf("不支持的 shell: %s（支持: bash, zsh, powershell）", shell)
	}
}

// pathSeparatorForRuntime 仅为跨平台可读性保留（规则 5）。
// 实际 PATH 分隔符由 shell 决定，不依赖 runtime.GOOS。
var _ = runtime.GOOS

func init() {
	envCmd.Flags().StringP("shell", "s", "", "目标 shell（bash, zsh, powershell）")
	rootCmd.AddCommand(envCmd)
}
