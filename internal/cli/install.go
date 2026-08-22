package cli

import (
	"context"
	"fmt"
	"io"

	"github.com/spf13/cobra"

	"gitee.com/zhoushouyi/dvm/internal/binmap"
	"gitee.com/zhoushouyi/dvm/internal/config"
	"gitee.com/zhoushouyi/dvm/internal/downloader"
	"gitee.com/zhoushouyi/dvm/internal/extractor"
	"gitee.com/zhoushouyi/dvm/internal/installer"
	"gitee.com/zhoushouyi/dvm/internal/runtime"
	"gitee.com/zhoushouyi/dvm/internal/shim"
	"gitee.com/zhoushouyi/dvm/internal/state"
	"gitee.com/zhoushouyi/dvm/internal/system"
)

// installCmd 实现 `dvm install tool@version`。
//
// 流程：
//  1. 解析 tool@version 规格
//  2. 读 config.toml 获取 registry endpoint URL（规则 8：URL 来自配置，非代码）
//  3. 组装依赖：registry.Client → downloader → extractor factory → installer
//  4. 调用 installer.Install，输出阶段性文本状态行
//
// 不实现下载源硬编码；registry URL 为空时返回明确错误。
var installCmd = &cobra.Command{
	Use:   "install tool@version",
	Short: "从 registry 下载并安装运行时",
	Long: `从配置的 registry endpoint 下载并安装指定运行时版本。

例如：
  dvm install jdk@21

下载源支持三种（规则 8：URL 全部来自配置，不硬编码）：
  - YAML/TOML provider：先 dvm provider add <dir|url> 或 dvm registry set <url>
  - 实时 JDK 源（Adoptium API）：在 ~/.dvm/config.toml 配置

    [registry]
    jdk_api = "https://api.adoptium.net"
    # 可选：jdk_download = "https://mirrors.tuna.tsinghua.edu.cn/Adoptium"

  然后即可：dvm install jdk@21`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		spec := args[0]
		selector := runtime.NewSelector()
		tool, version, err := selector.Parse(spec)
		if err != nil {
			return fmt.Errorf("解析版本规格失败: %w", err)
		}

		paths := system.NewPathsResolver(system.NewOSHomeResolver())
		p, err := paths.Paths()
		if err != nil {
			return fmt.Errorf("解析路径失败: %w", err)
		}

		// 读 config.toml 获取 registry URL（规则 8 合规：URL 来自配置）。
		loader := config.NewLoader()
		cfg, err := loader.Load(p.ConfigFile)
		if err != nil {
			cfg = config.DefaultConfig()
		}

		// 组装依赖（生产实现）。
		fetcher := newStdHTTPFetcher()
		regClient := buildRegistryClient(cfg, p, fetcher)
		dl := downloader.NewDownloader(downloader.NewHTTPClient())
		stateStore := state.NewStore(p.StateFile)
		binmapStore := binmap.NewStore(p.BinMapFile)
		shimMgr := shim.NewManager(p.Shims, osExecutable)
		inst := installer.NewInstaller(
			regClient,
			dl,
			extractor.NewByArchiveType,
			paths,
			stateStore,
			binmapStore,
			shimMgr,
		)

		out := cmd.OutOrStdout()
		progress := func(format string, args ...any) {
			fmt.Fprintf(out, format+"\n", args...)
		}

		fmt.Fprintf(out, "Installing: %s@%s\n", tool, version)
		if err := inst.Install(context.Background(), tool, version, progress); err != nil {
			return err
		}
		fmt.Fprintf(out, "Installed: %s@%s\n", tool, version)
		return nil
	},
}

func init() {
	rootCmd.AddCommand(installCmd)
}

// printInstallProgress 是纯函数，将进度消息写入 w。
// 提取为函数便于单元测试。
func printInstallProgress(w io.Writer, format string, args ...any) {
	fmt.Fprintf(w, format+"\n", args...)
}
