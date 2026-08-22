package cli

import (
	"context"
	"fmt"
	"sort"

	"github.com/spf13/cobra"

	"gitee.com/zhoushouyi/dvm/internal/config"
	"gitee.com/zhoushouyi/dvm/internal/system"
)

// registryCmd 是 `dvm registry` 命令组根。
var registryCmd = &cobra.Command{
	Use:   "registry",
	Short: "管理 registry endpoint 配置",
	Long: `管理 DVM 的 registry endpoint URL（规则 8：下载地址不硬编码于代码）。

子命令：
  set <url>    设置 TOML manifest endpoint URL（legacy 兼容）
  get          显示当前 legacy endpoint URL
  list         通过 aggregator 拉取所有 backend 的合并清单并列出 tool@version`,
}

// registrySetCmd 实现 `dvm registry set <url>`。
var registrySetCmd = &cobra.Command{
	Use:   "set <url>",
	Short: "设置 TOML registry endpoint URL（legacy）",
	Long: `将 TOML manifest endpoint URL 写入 ~/.dvm/config.toml 的 registry.url 字段。

建议新用户优先使用 YAML provider 机制（` + "`dvm provider add`" + `）。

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
	Short: "显示当前 TOML endpoint URL（legacy）",
	Long:  "仅输出 config.toml 中 registry.url 字段的值，便于脚本消费；provider 相关入口请使用 `dvm provider list`。",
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
			fmt.Fprintln(out, "registry endpoint 未配置（请运行 dvm registry set <url>，或使用 dvm provider add）")
			return nil
		}
		fmt.Fprintln(out, cfg.Registry.URL)
		return nil
	},
}

// registryListCmd 实现 `dvm registry list`。
var registryListCmd = &cobra.Command{
	Use:   "list",
	Short: "列出 aggregator 合并后的所有可安装 tool@version",
	Long: `通过 NewClientFromConfig 组合：
  1) registry.url 上的 TOML manifest
  2) registry.entrypoint_yaml
  3) registry.provider_paths 里的每一个目录/URL
并展示聚合结果（冲突会报错，便于管理员排查）。`,
	RunE: func(cmd *cobra.Command, args []string) error {
		paths := system.NewPathsResolver(system.NewOSHomeResolver())
		p, err := paths.Paths()
		if err != nil {
			return fmt.Errorf("解析路径失败: %w", err)
		}
		loader := config.NewLoader()
		cfg, err := loader.Load(p.ConfigFile)
		if err != nil {
			cfg = config.DefaultConfig()
		}
		fetcher := newStdHTTPFetcher()
		regClient := buildRegistryClient(cfg, p, fetcher)
		manifest, err := regClient.Fetch(context.Background())
		if err != nil {
			return fmt.Errorf("拉取 manifest 失败: %w", err)
		}
		out := cmd.OutOrStdout()
		if len(manifest.Runtimes) == 0 {
			fmt.Fprintln(out, "（没有注册版本，请配置 registry 或 provider 后重试）")
			return nil
		}
		// 按 tool 分组并按字母序输出，便于阅读。
		byTool := map[string][]string{}
		tools := []string{}
		seen := map[string]struct{}{}
		for _, rv := range manifest.Runtimes {
			if _, ok := seen[rv.Tool]; !ok {
				seen[rv.Tool] = struct{}{}
				tools = append(tools, rv.Tool)
			}
			byTool[rv.Tool] = append(byTool[rv.Tool], rv.Version)
		}
		sort.Strings(tools)
		for _, tool := range tools {
			versions := byTool[tool]
			sort.Strings(versions)
			fmt.Fprintf(out, "%s: %s\n", tool, joinVersions(dedup(versions)))
		}
		return nil
	},
}

func dedup(in []string) []string {
	seen := map[string]struct{}{}
	out := make([]string, 0, len(in))
	for _, v := range in {
		if _, ok := seen[v]; ok {
			continue
		}
		seen[v] = struct{}{}
		out = append(out, v)
	}
	return out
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
