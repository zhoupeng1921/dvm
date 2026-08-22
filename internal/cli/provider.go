package cli

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	"gitee.com/zhoushouyi/dvm/internal/config"
	"gitee.com/zhoushouyi/dvm/internal/registry"
	"gitee.com/zhoushouyi/dvm/internal/system"
)

// providerCmd 是 `dvm provider` 命令组根。
var providerCmd = &cobra.Command{
	Use:   "provider",
	Short: "管理 YAML provider 源（本地目录 / 远程 entrypoint）",
	Long: `管理 DVM 的 provider_paths 列表，用于加载 YAML 格式的 registry。

provider 接受本地目录路径或远程 entrypoint URL，形式：
  - 本地相对路径：./registry        (相对 ~/.dvm 根)
  - 本地绝对路径：/opt/dvm/registry  或  C:\dvm\registry
  - file URL：    file:///opt/dvm/registry
  - 远程 URL：    https://example.org/dvm/providers.yaml

子命令：
  list              列出当前所有 provider 及其贡献的 tool/version 概览
  add <path|url>    追加一个 provider（已存在则拒绝，避免重复）
  remove <path|url> 删除匹配的 provider（精确匹配，空格忽略）`,
}

// providerListCmd 列出当前所有 provider。
var providerListCmd = &cobra.Command{
	Use:   "list",
	Short: "列出当前 provider 及其贡献的 tool 概览",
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
		out := cmd.OutOrStdout()

		// 1. 先输出配置层面的原始 provider_paths（不做网络访问，便于调试）。
		fmt.Fprintln(out, "[Configured providers]")
		if cfg.Registry.URL != "" {
			fmt.Fprintf(out, "  (legacy-toml) %s\n", cfg.Registry.URL)
		}
		if cfg.Registry.EntrypointYAML != "" {
			fmt.Fprintf(out, "  (entrypoint-yaml) %s\n", cfg.Registry.EntrypointYAML)
		}
		if len(cfg.Registry.ProviderPaths) == 0 {
			fmt.Fprintln(out, "  (no provider_paths entries)")
		} else {
			for i, raw := range cfg.Registry.ProviderPaths {
				fmt.Fprintf(out, "  [%d] %s\n", i, raw)
			}
		}

		// 2. 如用户传了 --fetch，进一步去后端 Load 展示每个 source 贡献的 tool 数量。
		fetch, _ := cmd.Flags().GetBool("fetch")
		if !fetch {
			fmt.Fprintln(out)
			fmt.Fprintln(out, "Tip: add --fetch to list tools from each reachable backend (requires network / valid local paths).")
			return nil
		}

		fetcher := newStdHTTPFetcher()
		agg := registry.NewClientFromConfig(cfg, p.Root, fetcher)
		m, ferr := agg.Fetch(context.Background())
		fmt.Fprintln(out)
		if ferr != nil {
			fmt.Fprintf(out, "[Fetch failed] %v\n", ferr)
			// 不返回错误：list 首要目标是展示配置
			return nil
		}
		fmt.Fprintln(out, "[Aggregated tools]")
		byTool := map[string][]string{}
		for _, rv := range m.Runtimes {
			byTool[rv.Tool] = append(byTool[rv.Tool], rv.Version)
		}
		tools := make([]string, 0, len(byTool))
		for t := range byTool {
			tools = append(tools, t)
		}
		sort.Strings(tools)
		for _, t := range tools {
			versions := dedupSort(byTool[t])
			fmt.Fprintf(out, "  %s: %s\n", t, strings.Join(versions, ", "))
		}
		return nil
	},
}

// providerAddCmd 追加 provider，去重。
var providerAddCmd = &cobra.Command{
	Use:   "add <path|url>",
	Short: "追加一个 provider（本地目录或远程 entrypoint URL）",
	Long: `把传入的 provider 写入 config.toml 的 registry.provider_paths。

不接受空字符串；完全一致的 provider 会被拒绝，避免重复装载。

示例：
  dvm provider add ./registry
  dvm provider add https://example.org/dvm/providers.yaml`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		raw := strings.TrimSpace(args[0])
		if raw == "" {
			return fmt.Errorf("provider 不能为空")
		}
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
		// 精确 + trim 去重（不做路径 abs 规范化：相对路径保留原意图，避免 file:// 和相对路径误判同一）。
		for _, existing := range cfg.Registry.ProviderPaths {
			if strings.TrimSpace(existing) == raw {
				return fmt.Errorf("provider 已存在: %s（跳过重复添加）", raw)
			}
		}
		cfg.Registry.ProviderPaths = append(cfg.Registry.ProviderPaths, raw)
		if err := loader.Save(p.ConfigFile, cfg); err != nil {
			return fmt.Errorf("保存配置失败: %w", err)
		}
		fmt.Fprintf(cmd.OutOrStdout(), "Added provider: %s\n", raw)
		return nil
	},
}

// providerRemoveCmd 删除指定 provider。
var providerRemoveCmd = &cobra.Command{
	Use:   "remove <path|url>",
	Short: "删除精确匹配的 provider",
	Long: `按精确（trim 后）相等匹配 registry.provider_paths，删除第一个命中项。
未命中时报错，便于拼写错误场景及早发现。

示例：
  dvm provider remove ./registry`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		target := strings.TrimSpace(args[0])
		if target == "" {
			return fmt.Errorf("provider 不能为空")
		}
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
		out := make([]string, 0, len(cfg.Registry.ProviderPaths))
		removed := false
		for _, raw := range cfg.Registry.ProviderPaths {
			if !removed && strings.TrimSpace(raw) == target {
				removed = true
				continue
			}
			out = append(out, raw)
		}
		if !removed {
			return fmt.Errorf("provider 未找到: %s", target)
		}
		cfg.Registry.ProviderPaths = out
		if err := loader.Save(p.ConfigFile, cfg); err != nil {
			return fmt.Errorf("保存配置失败: %w", err)
		}
		fmt.Fprintf(cmd.OutOrStdout(), "Removed provider: %s\n", target)
		return nil
	},
}

// dedupSort 去重并按字典序排序（用于 provider list --fetch 展示）。
func dedupSort(in []string) []string {
	seen := map[string]struct{}{}
	out := make([]string, 0, len(in))
	for _, v := range in {
		if _, ok := seen[v]; ok {
			continue
		}
		seen[v] = struct{}{}
		out = append(out, v)
	}
	sort.Strings(out)
	return out
}

func init() {
	providerListCmd.Flags().BoolP("fetch", "f", false, "除配置外，还实际拉取后端并展示聚合后的 tool/version")
	providerCmd.AddCommand(providerListCmd)
	providerCmd.AddCommand(providerAddCmd)
	providerCmd.AddCommand(providerRemoveCmd)
	rootCmd.AddCommand(providerCmd)
}
