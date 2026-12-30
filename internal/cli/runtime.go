package cli

import (
	"fmt"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	"gitee.com/zhoushouyi/dvm/internal/config"
	"gitee.com/zhoushouyi/dvm/internal/registry"
)

// runtimeCmds 是 `dvm node|go|python|rust` 命令组：管理各工具实时源与下载镜像。
// 与 jdk 命令组保持一致的工作流：
//  1. dvm <tool> api <url>      设置官方元数据 API 基地址（写 registry.runtime_api[tool]）
//  2. dvm <tool> download <sel> 选择下载源（official / 镜像名 / 完整 URL）
//  3. dvm <tool> mirror list    列出内置预设 + 自定义镜像
//
// 配置键：
//
//	[registry]
//	runtime_api      = { node="https://nodejs.org/dist", go="https://go.dev/dl", ... }
//	runtime_download = { node="tuna", ... }
//	[registry.runtime_mirrors]
//	"tuna:node" = "https://mirrors.tuna.tsinghua.edu.cn/nodejs-release"
func newRuntimeCmd(tool string) *cobra.Command {
	label := strings.ToUpper(tool)
	cmd := &cobra.Command{
		Use:   tool,
		Short: "管理 " + tool + " 实时源与下载镜像",
		Long: `管理 ` + tool + ` 实时源（官方元数据 API）与下载镜像。
子命令：
  api <url>              设置官方元数据 API 基地址（写 registry.runtime_api.` + tool + `）
  download <sel>         设置下载源："official" / 镜像名 / 完整 URL
  mirror list            列出内置预设 + 自定义镜像
  mirror add <name> <url> 添加/覆盖自定义镜像（写 registry.runtime_mirrors）
  mirror remove <name>   移除自定义镜像`,
	}
	cmd.AddCommand(newRuntimeAPICmd(tool, label))
	cmd.AddCommand(newRuntimeDownloadCmd(tool, label))
	cmd.AddCommand(newRuntimeMirrorCmd(tool, label))
	return cmd
}

func newRuntimeAPICmd(tool, label string) *cobra.Command {
	return &cobra.Command{
		Use:   "api <url>",
		Short: "设置 " + tool + " 官方元数据 API 基地址",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, p, err := loadJdkConfig()
			if err != nil {
				return err
			}
			if cfg.Registry.RuntimeAPI == nil {
				cfg.Registry.RuntimeAPI = map[string]string{}
			}
			url := strings.TrimSpace(args[0])
			if url == "" {
				return fmt.Errorf("API 地址不能为空")
			}
			cfg.Registry.RuntimeAPI[tool] = url
			if err := config.NewLoader().Save(p.ConfigFile, cfg); err != nil {
				return fmt.Errorf("保存配置失败: %w", err)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "runtime_api[%s] set to: %s\n", tool, url)
			return nil
		},
	}
}

func newRuntimeDownloadCmd(tool, label string) *cobra.Command {
	return &cobra.Command{
		Use:   "download <sel>",
		Short: "设置 " + tool + " 下载源（official / 镜像名 / 完整 URL）",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, p, err := loadJdkConfig()
			if err != nil {
				return err
			}
			sel := strings.TrimSpace(args[0])
			if sel == "" {
				return fmt.Errorf("下载源选择不能为空")
			}
			mirrors := registry.MergeRuntimePresetMirrors(cfg.Registry.RuntimeMirrors)
			if !strings.EqualFold(sel, "official") &&
				!strings.HasPrefix(sel, "http://") && !strings.HasPrefix(sel, "https://") {
				if _, ok := mirrors[tool+":"+sel]; !ok {
					return fmt.Errorf("未知镜像名 %q：请用 dvm %s mirror list 查看可选镜像，或提供完整 http(s) 地址", sel, tool)
				}
			}
			if cfg.Registry.RuntimeDownload == nil {
				cfg.Registry.RuntimeDownload = map[string]string{}
			}
			cfg.Registry.RuntimeDownload[tool] = sel
			if err := config.NewLoader().Save(p.ConfigFile, cfg); err != nil {
				return fmt.Errorf("保存配置失败: %w", err)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "runtime_download[%s] set to: %s\n", tool, sel)
			return nil
		},
	}
}

func newRuntimeMirrorCmd(tool, label string) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "mirror",
		Short: "管理 " + tool + " 下载镜像（内置 TUNA 预设 + 自定义）",
	}
	cmd.AddCommand(newRuntimeMirrorListCmd(tool, label))
	cmd.AddCommand(newRuntimeMirrorAddCmd(tool, label))
	cmd.AddCommand(newRuntimeMirrorRemoveCmd(tool, label))
	return cmd
}

func newRuntimeMirrorListCmd(tool, label string) *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "列出全部 " + tool + " 镜像（内置预设 + 自定义）",
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, _, err := loadJdkConfig()
			if err != nil {
				return err
			}
			custom := map[string]string{}
			for k, v := range cfg.Registry.RuntimeMirrors {
				if strings.HasPrefix(k, tool+":") {
					custom[strings.TrimPrefix(k, tool+":")] = v
				}
			}
			out := cmd.OutOrStdout()
			names := make([]string, 0, len(registry.RuntimeMirrorPresets)+len(custom))
			seen := map[string]bool{}
			for n := range registry.RuntimeMirrorPresets {
				if strings.HasPrefix(n, tool+":") {
					name := strings.TrimPrefix(n, tool+":")
					names = append(names, name)
					seen[name] = true
				}
			}
			for n := range custom {
				if !seen[n] {
					names = append(names, n)
				}
			}
			sort.Strings(names)
			fmt.Fprintln(out, "["+label+" mirrors]")
			fmt.Fprintf(out, "  %-16s %-30s %s\n", "NAME", "TYPE", "BASE URL")
			for _, n := range names {
				presetURL, isPreset := registry.RuntimeMirrorPresets[tool+":"+n]
				label := "custom"
				base := ""
				if customURL, ok := custom[n]; ok {
					base = customURL
					if isPreset {
						label = "preset(overridden)"
					}
				} else if isPreset {
					base = presetURL
					label = "preset"
				}
				fmt.Fprintf(out, "  %-16s %-30s %s\n", n, label, base)
			}
			fmt.Fprintln(out)
			fmt.Fprintf(out, "当前下载源 (runtime_download[%s]): %s\n", tool, cfg.Registry.RuntimeDownload[tool])
			fmt.Fprintf(out, "切换: dvm %s download <name|official>\n", tool)
			return nil
		},
	}
}

func newRuntimeMirrorAddCmd(tool, label string) *cobra.Command {
	return &cobra.Command{
		Use:   "add <name> <url>",
		Short: "添加/覆盖 " + tool + " 自定义镜像",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			name := strings.TrimSpace(args[0])
			url := strings.TrimSpace(args[1])
			if name == "" || url == "" {
				return fmt.Errorf("name 和 url 都不能为空")
			}
			if !strings.HasPrefix(url, "http://") && !strings.HasPrefix(url, "https://") {
				return fmt.Errorf("镜像地址必须以 http(s):// 开头")
			}
			cfg, p, err := loadJdkConfig()
			if err != nil {
				return err
			}
			if cfg.Registry.RuntimeMirrors == nil {
				cfg.Registry.RuntimeMirrors = map[string]string{}
			}
			cfg.Registry.RuntimeMirrors[tool+":"+name] = url
			if err := config.NewLoader().Save(p.ConfigFile, cfg); err != nil {
				return fmt.Errorf("保存配置失败: %w", err)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "mirror added: %s:%s -> %s\n", tool, name, url)
			return nil
		},
	}
}

func newRuntimeMirrorRemoveCmd(tool, label string) *cobra.Command {
	return &cobra.Command{
		Use:   "remove <name>",
		Short: "移除 " + tool + " 自定义镜像",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			name := strings.TrimSpace(args[0])
			cfg, p, err := loadJdkConfig()
			if err != nil {
				return err
			}
			key := tool + ":" + name
			if cfg.Registry.RuntimeMirrors == nil || len(cfg.Registry.RuntimeMirrors) == 0 {
				return fmt.Errorf("没有自定义镜像可移除: %s", name)
			}
			if _, ok := cfg.Registry.RuntimeMirrors[key]; !ok {
				return fmt.Errorf("自定义镜像不存在: %s", name)
			}
			delete(cfg.Registry.RuntimeMirrors, key)
			if err := config.NewLoader().Save(p.ConfigFile, cfg); err != nil {
				return fmt.Errorf("保存配置失败: %w", err)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "mirror removed: %s:%s\n", tool, name)
			return nil
		},
	}
}

func init() {
	for _, tool := range []string{"node", "go", "python", "rust", "php", "pip", "uv", "yarn", "pnpm", "maven"} {
		rootCmd.AddCommand(newRuntimeCmd(tool))
	}
}
