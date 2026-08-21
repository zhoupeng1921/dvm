package cli

import (
	"context"
	"fmt"
	"sort"

	"github.com/spf13/cobra"

	"gitee.com/zhoushouyi/dvm/internal/config"
	"gitee.com/zhoushouyi/dvm/internal/registry"
	"gitee.com/zhoushouyi/dvm/internal/system"
)

// registryCmd 是 `dvm registry` 命令组根。
var registryCmd = &cobra.Command{
	Use:   "registry",
	Short: "管理 registry endpoint 配置",
	Long: `管理 DVM 的 registry endpoint URL（规则 8：下载地址不硬编码于代码）。

子命令：
  set <url>    设置 registry endpoint URL
  get          显示当前 registry endpoint URL
  list         拉取 manifest 列出所有可安装的 tool@version`,
}

// registrySetCmd 实现 `dvm registry set <url>`。
var registrySetCmd = &cobra.Command{
	Use:   "set <url>",
	Short: "设置 registry endpoint URL",
	Long: `将 registry endpoint URL 写入 ~/.dvm/config.toml。

例如：
  dvm registry set https://example.org/manifest.toml`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		url := args[0]
		paths := system.NewPathsResolver(system.NewOSHomeResolver())
		p, err := paths.Paths()
		if err != nil {
			return fmt.Errorf("解析路径失败: %w", err)
		}
		loader := config.NewLoader()
		cfg, err := loader.Load(p.ConfigFile)
		if err != nil {
			// 配置文件可能不存在，回退到默认配置后写入。
			cfg = config.DefaultConfig()
		}
		cfg.Registry.URL = url
		if err := loader.Save(p.ConfigFile, cfg); err != nil {
			return fmt.Errorf("保存配置失败: %w", err)
		}
		fmt.Fprintf(cmd.OutOrStdout(), "registry endpoint set to: %s\n", url)
		return nil
	},
}

// registryGetCmd 实现 `dvm registry get`。
var registryGetCmd = &cobra.Command{
	Use:   "get",
	Short: "显示当前 registry endpoint URL",
	RunE: func(cmd *cobra.Command, args []string) error {
		paths := system.NewPathsResolver(system.NewOSHomeResolver())
		p, err := paths.Paths()
		if err != nil {
			return fmt.Errorf("解析路径失败: %w", err)
		}
		loader := config.NewLoader()
		cfg, err := loader.Load(p.ConfigFile)
		if err != nil {
			return fmt.Errorf("加载配置失败: %w", err)
		}
		out := cmd.OutOrStdout()
		if cfg.Registry.URL == "" {
			fmt.Fprintln(out, "registry endpoint 未配置（请运行 dvm registry set <url>）")
			return nil
		}
		fmt.Fprintln(out, cfg.Registry.URL)
		return nil
	},
}

// registryListCmd 实现 `dvm registry list`。
var registryListCmd = &cobra.Command{
	Use:   "list",
	Short: "列出 registry manifest 中所有可安装版本",
	RunE: func(cmd *cobra.Command, args []string) error {
		paths := system.NewPathsResolver(system.NewOSHomeResolver())
		p, err := paths.Paths()
		if err != nil {
			return fmt.Errorf("解析路径失败: %w", err)
		}
		loader := config.NewLoader()
		cfg, err := loader.Load(p.ConfigFile)
		if err != nil {
			return fmt.Errorf("加载配置失败: %w", err)
		}
		if cfg.Registry.URL == "" {
			return fmt.Errorf("registry endpoint 未配置，请先运行: dvm registry set <url>")
		}
		fetcher := newStdHTTPFetcher()
		regClient := registry.NewClient(cfg.Registry.URL, fetcher)
		manifest, err := regClient.Fetch(context.Background())
		if err != nil {
			return fmt.Errorf("拉取 manifest 失败: %w", err)
		}
		out := cmd.OutOrStdout()
		// 按 tool 分组并按字母序输出，便于阅读。
		byTool := map[string][]string{}
		tools := map[string]bool{}
		for _, rv := range manifest.Runtimes {
			if !tools[rv.Tool] {
				tools[rv.Tool] = true
			}
			byTool[rv.Tool] = append(byTool[rv.Tool], rv.Version)
		}
		sortedTools := make([]string, 0, len(tools))
		for t := range tools {
			sortedTools = append(sortedTools, t)
		}
		sort.Strings(sortedTools)
		for _, tool := range sortedTools {
			versions := byTool[tool]
			sort.Strings(versions)
			fmt.Fprintf(out, "%s: %s\n", tool, joinVersions(versions))
		}
		return nil
	},
}

// joinVersions 将版本切片用 ", " 连接为字符串。
func joinVersions(versions []string) string {
	if len(versions) == 0 {
		return ""
	}
	out := versions[0]
	for _, v := range versions[1:] {
		out += ", " + v
	}
	return out
}

func init() {
	registryCmd.AddCommand(registrySetCmd)
	registryCmd.AddCommand(registryGetCmd)
	registryCmd.AddCommand(registryListCmd)
	rootCmd.AddCommand(registryCmd)
}
