package cli

import (
	"context"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"gitee.com/zhoushouyi/dvm/internal/config"
	"gitee.com/zhoushouyi/dvm/internal/downloader"
	"gitee.com/zhoushouyi/dvm/internal/shim"
	"gitee.com/zhoushouyi/dvm/internal/system"
	"gitee.com/zhoushouyi/dvm/internal/updater"
)

// selfUpdateCmd 实现 `dvm self-update [--check] [--force] [--url <manifest>]`。
// 流程：拉取发布清单（默认 https://gitee.com/zhoushouyi/dvm/raw/master/dist/latest.json，
// 可在 config.toml 的 registry.self_update_url 覆盖）→ 下载 zip → SHA256 校验 →
// 提取 dvm.exe 原子替换当前二进制（保留 .old 备份）→ 重链 shims 硬链接。
var selfUpdateCmd = &cobra.Command{
	Use:   "self-update",
	Short: "更新 DVM 自身到最新发布版本（SHA256 校验 + 原子替换 + 重链 shim）",
	Long: `更新 DVM 自身到最新发布版本。

流程：
  1. 拉取发布清单 dist/latest.json（默认来自 Gitee 仓库，可在 config.toml 的
     registry.self_update_url 中覆盖，或用 --url 临时指定）
  2. 对比当前版本 / commit，判断是否有更新
  3. 下载最新 zip 并做 SHA256 校验（校验失败不会替换当前版本）
  4. 从 zip 提取 dvm.exe，原子替换当前二进制（旧文件保留为 dvm.exe.old 供回退）
  5. 把 ~/.dvm/shims 下的 shim 重新硬链接到新二进制

示例：
  dvm self-update              # 检查并更新到最新版本
  dvm self-update --check      # 只检查是否有更新，不下载不替换
  dvm self-update --force      # 即使已是同一构建也强制重新下载替换
  dvm self-update --url https://example.com/dvm/latest.json  # 指定清单地址`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		check, _ := cmd.Flags().GetBool("check")
		force, _ := cmd.Flags().GetBool("force")
		urlFlag, _ := cmd.Flags().GetString("url")

		paths := system.NewPathsResolver(system.NewOSHomeResolver())
		p, err := paths.Paths()
		if err != nil {
			return fmt.Errorf("解析路径失败: %w", err)
		}

		cfg, err := config.NewLoader().Load(p.ConfigFile)
		if err != nil {
			cfg = config.DefaultConfig()
		}
		manifestURL := strings.TrimSpace(urlFlag)
		if manifestURL == "" {
			manifestURL = strings.TrimSpace(cfg.Registry.SelfUpdateURL)
		}
		if manifestURL == "" {
			return fmt.Errorf("更新清单地址为空：请在 ~/.dvm/config.toml 的 [registry] 下设置 self_update_url，或使用 --url 指定")
		}

		opts := updater.Options{
			ManifestURL:    manifestURL,
			CurrentVersion: Version,
			CurrentCommit:  GitCommit,
			CheckOnly:      check,
			Force:          force,
			Client:         downloader.NewHTTPClient(),
			ExecPath:       osExecutable,
			Out:            cmd.OutOrStdout(),
		}
		if !check {
			shimMgr := shim.NewManager(p.Shims, osExecutable)
			opts.Relink = func() (int, error) { return shimMgr.RelinkAll() }
		}
		_, err = updater.Run(context.Background(), opts)
		return err
	},
}

func init() {
	selfUpdateCmd.Flags().BoolP("check", "c", false, "仅检查是否有新版本，不下载、不替换")
	selfUpdateCmd.Flags().BoolP("force", "f", false, "强制重新下载并替换（忽略版本 / commit 比较）")
	selfUpdateCmd.Flags().String("url", "", "发布清单地址（覆盖 config.toml 中的 registry.self_update_url）")
	rootCmd.AddCommand(selfUpdateCmd)
}
