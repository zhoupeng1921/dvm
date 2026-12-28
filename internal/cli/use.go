package cli

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"gitee.com/zhoushouyi/dvm/internal/app"
	"gitee.com/zhoushouyi/dvm/internal/runtime"
)

// useCmd 实现 `dvm use tool@version` 或 `dvm use tool version`。
//
// 业务流程已下沉到 app.Service.Use（供 dvm ui 复用），此处只负责
// 解析 CLI 参数与输出文案：
//  1. 解析规格：支持 1 参数 tool@version 或 2 参数 tool version
//  2. 精确匹配已安装版本；若不匹配则按"版本前缀"解析（如 21 → 21.0.10，多候选取最高）
//  3. 校验 ~/.dvm/runtimes/<tool>/<resolved> 存在后写入 state.json
//  4. 打印 "Now using: <tool> <resolved_version>"，并补齐该版本的 binmap 与 shim
var useCmd = &cobra.Command{
	Use:   "use tool@version | use tool version",
	Short: "切换到指定运行时版本",
	Long: `将指定工具的激活版本切换为给定版本。

支持两种参数形式：
  dvm use jdk@21        # 单参数，@ 分隔
  dvm use jdk 21        # 双参数，空格分隔（等价写法）
  dvm use jdk 21.0.10   # 双参数，指定完整版本

当给出的是短版本前缀（如 21）时，会自动在已安装版本中解析；
若有多个前缀匹配（21.0.10 和 21.0.11 同时存在），取版本号最高的一个。

激活版本持久化到 ~/.dvm/state.json。`,
	Args: cobra.RangeArgs(1, 2),
	RunE: func(cmd *cobra.Command, args []string) error {
		tool, version, err := parseUseArgs(args)
		if err != nil {
			return err
		}

		res, err := app.NewDefault().Use(cmd.Context(), tool, version)
		if err != nil {
			return err
		}

		out := cmd.OutOrStdout()
		fmt.Fprintf(out, "Now using: %s %s\n", res.Tool, res.Resolved)

		// 写激活成功后补齐 binmap 与 shim。对于 dvm install 标准安装的版本，
		// registerExecutables 已经保证映射齐全；对手动解压的 runtime（目录名常见
		// jdk-21.0.10 这种形式），这里是唯一能把 shim/binmap 建起来的地方。
		// 出错仅 stderr 告警，不影响主流程 exit 0。
		if res.Warning != "" {
			fmt.Fprintf(cmd.ErrOrStderr(), "Warning: failed to ensure shims for %s@%s: %s.\n", res.Tool, res.Resolved, res.Warning)
			return nil
		}
		fmt.Fprintf(out, "%s for %s@%s.\n", pickEnsureLine(res.ShimsChanged), res.Tool, res.Resolved)
		return nil
	},
}

// parseUseArgs 把 1 或 2 个 CLI 参数解析为 (tool, version)。
// 1 arg: 走 selector.Parse（tool@version）。
// 2 args: args[0]=tool, args[1]=version；各自不允许含 @，防止歧义。
// len != 1 且 != 2 时返回错误，避免调用方误用导致数组越界。
func parseUseArgs(args []string) (tool, version string, err error) {
	if len(args) == 0 {
		return "", "", fmt.Errorf("缺少参数: 需要 tool@version 或 tool version")
	}
	if len(args) > 2 {
		return "", "", fmt.Errorf("参数过多: 期望 1 或 2 个参数，实际 %d 个", len(args))
	}
	if len(args) == 1 {
		s := runtime.NewSelector()
		return s.Parse(args[0])
	}
	tool = args[0]
	version = args[1]
	if tool == "" || version == "" {
		return "", "", fmt.Errorf("参数不合法: tool 和 version 均不可为空")
	}
	if strings.Contains(tool, "@") {
		return "", "", fmt.Errorf("两参数形式中 tool 不能包含 '@'（请改用单参数形式: dvm use %s）", args[0]+"@"+args[1])
	}
	if strings.Contains(version, "@") {
		return "", "", fmt.Errorf("两参数形式中 version 不能包含 '@'")
	}
	if strings.ContainsAny(tool, `/\`) || strings.ContainsAny(version, `/\`) {
		return "", "", fmt.Errorf("参数中不允许包含路径分隔符")
	}
	return tool, version, nil
}

// pickEnsureLine 返回 use 命令的第二行文案。
func pickEnsureLine(changed bool) string {
	if changed {
		return "Ensured binmap entries and shims"
	}
	return "Binmap and shims already in sync"
}

// prefixMatch 在运行时列表中找到 Version 等于 versionPrefix 或
// 以 versionPrefix + "." 开头的项，返回匹配的完整 version 列表。
//
// Deprecated: 生产代码已改用 app.ResolveInstalledVersion（Version + DirName 双列匹配 +
// 优先级分桶 + 前缀多候选取最高）。本函数留作既有单测的兼容空壳。
func prefixMatch(runtimes []runtime.Runtime, versionPrefix string) []string {
	if versionPrefix == "" {
		return nil
	}
	prefixDot := versionPrefix + "."
	var out []string
	for _, r := range runtimes {
		verMatch := r.Version == versionPrefix || strings.HasPrefix(r.Version, prefixDot)
		dirMatch := r.DirName != "" && (r.DirName == versionPrefix || strings.HasPrefix(r.DirName, prefixDot))
		if verMatch || dirMatch {
			out = append(out, r.Version)
		}
	}
	return out
}

func init() {
	rootCmd.AddCommand(useCmd)
}
