package cli

import (
	"fmt"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	"gitee.com/zhoushouyi/dvm/internal/config"
	"gitee.com/zhoushouyi/dvm/internal/registry"
	"gitee.com/zhoushouyi/dvm/internal/system"
)

// jdkCmd 是 `dvm jdk` 命令组根：管理实时 JDK 源（Adoptium API）与下载镜像。
var jdkCmd = &cobra.Command{
	Use:   "jdk",
	Short: "管理实时 JDK 源（Adoptium API）与下载镜像",
	Long: `管理 Adoptium 实时 JDK 源与下载镜像（规则 8：地址全部来自配置，不硬编码）。

子命令：
  api <url>               设置 Adoptium API 基地址（写 registry.jdk_api）
  download <sel>          设置下载源："official" / "oracle"(Oracle 官网) / 镜像名 / 完整 URL
  mirror add <name> <url> 添加/覆盖自定义镜像
  mirror list             列出全部镜像（内置预设 + 自定义）
  mirror remove <name>    移除自定义镜像`,
}

// loadJdkConfig 加载 config.toml（缺失回退默认）。
func loadJdkConfig() (*config.Config, system.DvmPaths, error) {
	paths := system.NewPathsResolver(system.NewOSHomeResolver())
	p, err := paths.Paths()
	if err != nil {
		return nil, p, fmt.Errorf("解析路径失败: %w", err)
	}
	loader := config.NewLoader()
	cfg, err := loader.Load(p.ConfigFile)
	if err != nil {
		cfg = config.DefaultConfig()
	}
	return cfg, p, nil
}

// jdkApiCmd 实现 `dvm jdk api <url>`。
var jdkApiCmd = &cobra.Command{
	Use:   "api <url>",
	Short: "设置 Adoptium API 基地址",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		cfg, p, err := loadJdkConfig()
		if err != nil {
			return err
		}
		cfg.Registry.JDKAPI = strings.TrimSpace(args[0])
		if cfg.Registry.JDKAPI == "" {
			return fmt.Errorf("API 地址不能为空")
		}
		if err := config.NewLoader().Save(p.ConfigFile, cfg); err != nil {
			return fmt.Errorf("保存配置失败: %w", err)
		}
		fmt.Fprintf(cmd.OutOrStdout(), "jdk_api set to: %s\n", cfg.Registry.JDKAPI)
		return nil
	},
}

// jdkDownloadCmd 实现 `dvm jdk download <sel>`。
var jdkDownloadCmd = &cobra.Command{
	Use:   "download <sel>",
	Short: "设置 JDK 下载源（official / 镜像名 / 完整 URL）",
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
		if !strings.EqualFold(sel, "official") && !strings.EqualFold(sel, "oracle") &&
			!isKnownMirror(sel, cfg) &&
			!strings.HasPrefix(sel, "http://") && !strings.HasPrefix(sel, "https://") {
			return fmt.Errorf("未知下载源 %q：请用 dvm jdk mirror list 查看可选镜像", sel)
		}
		cfg.Registry.JDKDownload = sel
		if err := config.NewLoader().Save(p.ConfigFile, cfg); err != nil {
			return fmt.Errorf("保存配置失败: %w", err)
		}
		fmt.Fprintf(cmd.OutOrStdout(), "jdk_download set to: %s\n", cfg.Registry.JDKDownload)
		return nil
	},
}

// isKnownMirror 判断名字是否为内置预设或用户自定义镜像。
func isKnownMirror(name string, cfg *config.Config) bool {
	if strings.EqualFold(name, "oracle") {
		return true
	}
	if _, ok := registry.AdoptiumPresetMirrors[name]; ok {
		return true
	}
	if cfg != nil && cfg.Registry.JDKMirrors != nil {
		_, ok := cfg.Registry.JDKMirrors[name]
		return ok
	}
	return false
}

// jdkMirrorCmd 是 `dvm jdk mirror` 命令组根。
var jdkMirrorCmd = &cobra.Command{
	Use:   "mirror",
	Short: "管理 JDK 下载镜像（阿里云/清华/华为预设 + 自定义）",
}

// jdkMirrorListCmd 列出全部镜像（内置预设 + 用户配置）。
var jdkMirrorListCmd = &cobra.Command{
	Use:   "list",
	Short: "列出全部 JDK 镜像（内置预设 + 自定义）",
	RunE: func(cmd *cobra.Command, args []string) error {
		cfg, _, err := loadJdkConfig()
		if err != nil {
			return err
		}
		custom := cfg.Registry.JDKMirrors
		if custom == nil {
			custom = map[string]string{}
		}
		out := cmd.OutOrStdout()

		presets := map[string]string{"oracle": "https://download.oracle.com/java"}
		for n, u := range registry.AdoptiumPresetMirrors {
			presets[n] = u
		}
		names := make([]string, 0, len(presets)+len(custom))
		seen := map[string]bool{}
		for n := range presets {
			names = append(names, n)
			seen[n] = true
		}
		for n := range custom {
			if !seen[n] {
				names = append(names, n)
			}
		}
		sort.Strings(names)

		fmt.Fprintln(out, "[JDK mirrors]")
		fmt.Fprintf(out, "  %-16s %-30s %s\n", "NAME", "TYPE", "BASE URL")
		for _, n := range names {
			presetURL, isPreset := presets[n]
			label := "custom"
			base := ""
			if customURL, ok := custom[n]; ok {
				base = customURL
				if isPreset {
					label = "preset(overridden)"
				}
			} else if isPreset {
				base = presetURL
				if n == "oracle" {
					label = "oracle-official"
				} else {
					label = "preset"
				}
			}
			fmt.Fprintf(out, "  %-16s %-30s %s\n", n, label, base)
		}
		fmt.Fprintln(out)
		fmt.Fprintf(out, "当前下载源 (jdk_download): %s\n", cfg.Registry.JDKDownload)
		fmt.Fprintln(out, "切换: dvm jdk download <name|official>")
		return nil
	},
}

// jdkMirrorAddCmd 添加/覆盖自定义镜像（同名覆盖内置预设）。
var jdkMirrorAddCmd = &cobra.Command{
	Use:   "add <name> <url>",
	Short: "添加或覆盖一个镜像",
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
		if cfg.Registry.JDKMirrors == nil {
			cfg.Registry.JDKMirrors = map[string]string{}
		}
		cfg.Registry.JDKMirrors[name] = url
		if err := config.NewLoader().Save(p.ConfigFile, cfg); err != nil {
			return fmt.Errorf("保存配置失败: %w", err)
		}
		fmt.Fprintf(cmd.OutOrStdout(), "mirror added: %s -> %s\n", name, url)
		return nil
	},
}

// jdkMirrorRemoveCmd 移除自定义镜像。
var jdkMirrorRemoveCmd = &cobra.Command{
	Use:   "remove <name>",
	Short: "移除自定义镜像",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		name := strings.TrimSpace(args[0])
		cfg, p, err := loadJdkConfig()
		if err != nil {
			return err
		}
		if cfg.Registry.JDKMirrors == nil || len(cfg.Registry.JDKMirrors) == 0 {
			return fmt.Errorf("没有自定义镜像可移除: %s", name)
		}
		if _, ok := cfg.Registry.JDKMirrors[name]; !ok {
			return fmt.Errorf("自定义镜像不存在: %s", name)
		}
		delete(cfg.Registry.JDKMirrors, name)
		if err := config.NewLoader().Save(p.ConfigFile, cfg); err != nil {
			return fmt.Errorf("保存配置失败: %w", err)
		}
		fmt.Fprintf(cmd.OutOrStdout(), "mirror removed: %s\n", name)
		return nil
	},
}

func init() {
	jdkMirrorCmd.AddCommand(jdkMirrorListCmd)
	jdkMirrorCmd.AddCommand(jdkMirrorAddCmd)
	jdkMirrorCmd.AddCommand(jdkMirrorRemoveCmd)
	jdkCmd.AddCommand(jdkApiCmd)
	jdkCmd.AddCommand(jdkDownloadCmd)
	jdkCmd.AddCommand(jdkMirrorCmd)
	rootCmd.AddCommand(jdkCmd)
}
