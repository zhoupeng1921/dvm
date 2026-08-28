package cli

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"gitee.com/zhoushouyi/dvm/internal/binmap"
	"gitee.com/zhoushouyi/dvm/internal/config"
	"gitee.com/zhoushouyi/dvm/internal/downloader"
	"gitee.com/zhoushouyi/dvm/internal/extractor"
	"gitee.com/zhoushouyi/dvm/internal/installer"
	"gitee.com/zhoushouyi/dvm/internal/registry"
	"gitee.com/zhoushouyi/dvm/internal/runtime"
	"gitee.com/zhoushouyi/dvm/internal/shim"
	"gitee.com/zhoushouyi/dvm/internal/state"
	"gitee.com/zhoushouyi/dvm/internal/system"
)

// searchStdin 抽象交互输入的来源（默认 os.Stdin），测试可替换。
var searchStdin io.Reader = os.Stdin

// searchInstaller 是安装步骤的注入点，测试可替换为记录型 fake，
// 避免真正联网下载。
var searchInstaller = installSearchVersion

// searchCmd 实现 `dvm search [<tool> [query]]`。
//
// 功能：
//  1. 查询配置的 registry provider（YAML provider / 远端 entrypoint / jdk_api 实时 JDK 源，版本来源为
//     官方渠道）中 <tool> 的可用版本，并标注本机已安装/激活状态；
//  2. 支持版本过滤：dvm search jdk 21（前缀），dvm search node >=20（下限，只显示 >=20 的版本）；
//  3. -i/--install 交互选择要安装的版本（过滤后唯一匹配时直接安装）。
//
// 规则 8：不访问任何硬编码 URL，版本与下载地址完全来自用户配置的 provider。
var searchCmd = &cobra.Command{
	Use:   "search [<tool> [query]]",
	Short: "搜索 registry 中可用的版本并安装",
	Long: `查询配置的 registry provider 中可用的工具版本（来源：YAML/TOML provider、远端入口、jdk_api 实时 JDK 源），
并标注本机已安装 / 激活状态。

用法：
  dvm search                 列出所有可用工具及版本概览
  dvm search jdk             列出 jdk 全部可用版本
  dvm search jdk 21          只看 21.x（版本前缀过滤）
  dvm search node >=20       只看 >=20 的版本（版本下限过滤）
  dvm search node -n 30      最多显示 30 条（-n/--limit）
  dvm search node 20 -i      过滤到 20.x 后交互选择安装；只剩一个匹配时直接安装

版本数据来自 config.toml 的 registry.provider_paths 配置的 provider
（规则 8：下载地址不硬编码，需先通过 dvm provider add 配置）。`,
	Args: cobra.RangeArgs(0, 2),
	RunE: func(cmd *cobra.Command, args []string) error {
		if len(args) == 0 {
			return runSearchAll(cmd)
		}
		return runSearch(cmd, args, searchStdin)
	},
}

func init() {
	searchCmd.Flags().BoolP("install", "i", false, "在结果中交互选择并安装版本（唯一匹配时直接安装）")
	searchCmd.Flags().IntP("limit", "n", 0, "最多显示 N 个版本（0=全部）")
	rootCmd.AddCommand(searchCmd)
}

// runSearchAll 无参数模式：聚合所有 provider 后输出每个工具的可用版本概览。
func runSearchAll(cmd *cobra.Command) error {
	paths := system.NewPathsResolver(system.NewOSHomeResolver())
	p, err := paths.Paths()
	if err != nil {
		return fmt.Errorf("解析路径失败: %w", err)
	}
	return executeSearchAll(cmd.OutOrStdout(), cmd.Context(), newSearchClient(p))
}

// runSearch 单工具模式：列出匹配版本，可选交互安装。
func runSearch(cmd *cobra.Command, args []string, stdin io.Reader) error {
	paths := system.NewPathsResolver(system.NewOSHomeResolver())
	p, err := paths.Paths()
	if err != nil {
		return fmt.Errorf("解析路径失败: %w", err)
	}
	installMode, _ := cmd.Flags().GetBool("install")
	limit, _ := cmd.Flags().GetInt("limit")
	return executeSearch(cmd.OutOrStdout(), cmd.Context(), paths, p, newSearchClient(p), args, stdin, installMode, limit)
}

// newSearchClient 读取 config.toml 并构建聚合 registry client。
// config 缺失或损坏时回退 DefaultConfig（与 install/update 行为一致）。
func newSearchClient(p system.DvmPaths) registry.Client {
	loader := config.NewLoader()
	cfg, err := loader.Load(p.ConfigFile)
	if err != nil {
		cfg = config.DefaultConfig()
	}
	return buildRegistryClient(cfg, p, newStdHTTPFetcher())
}

// executeSearchAll 输出所有工具及其版本概览（纯函数，便于测试）。
func executeSearchAll(out io.Writer, ctx context.Context, regClient registry.Client) error {
	m, err := regClient.Fetch(ctx)
	if err != nil {
		return fmt.Errorf("拉取 registry 清单失败: %w", err)
	}
	byTool := map[string][]string{}
	for _, rv := range m.Runtimes {
		byTool[rv.Tool] = append(byTool[rv.Tool], rv.Version)
	}
	tools := make([]string, 0, len(byTool))
	for t := range byTool {
		tools = append(tools, t)
	}
	sort.Strings(tools)
	if len(tools) == 0 {
		fmt.Fprintln(out, "No tools available.")
		fmt.Fprintln(out, "Provide at least one provider, e.g. dvm provider add <dir|url>.")
		return nil
	}
	fmt.Fprintln(out, "Available tools:")
	for _, t := range tools {
		versions := dedupVersions(byTool[t])
		sortVersionsDesc(versions)
		fmt.Fprintf(out, "  %-8s %d version(s), latest=%s\n", t, len(versions), versions[0])
	}
	return nil
}

// executeSearch 核心逻辑：拉取清单 → 过滤 → 打印 → 可选交互安装。
func executeSearch(out io.Writer, ctx context.Context, paths system.PathsResolver, p system.DvmPaths,
	regClient registry.Client, args []string, stdin io.Reader, installMode bool, limit int) error {
	tool := strings.TrimSpace(args[0])
	query := ""
	if len(args) == 2 {
		query = strings.TrimSpace(args[1])
	}
	if tool == "" {
		return fmt.Errorf("工具名不能为空")
	}

	m, err := regClient.FetchForTool(ctx, tool)
	if err != nil {
		return fmt.Errorf("拉取 registry 清单失败: %w", err)
	}

	// 收集匹配版本（同版本多来源去重，保留首个来源用于展示）。
	byVersion := map[string]string{}
	for _, rv := range m.Runtimes {
		if !matchSearchVersion(rv.Tool, tool, rv.Version, query) {
			continue
		}
		if _, ok := byVersion[rv.Version]; !ok {
			byVersion[rv.Version] = shortSource(rv.ProviderFile)
		}
	}
	versions := make([]string, 0, len(byVersion))
	for v := range byVersion {
		versions = append(versions, v)
	}
	sortVersionsDesc(versions)
	if limit > 0 && len(versions) > limit {
		versions = versions[:limit]
	}

	// 本机已安装 / 激活状态。
	manager := runtime.NewManager(paths)
	installed := map[string]bool{}
	if items, err := manager.Scan(tool); err == nil {
		for _, r := range items {
			installed[r.Version] = true
		}
	}
	active := ""
	if st, err := state.NewStore(p.StateFile).Load(); err == nil {
		active = state.GetActive(st, tool)
	}

	if len(versions) == 0 {
		if query != "" {
			fmt.Fprintf(out, "No versions found for %s matching %q.\n", tool, query)
		} else {
			fmt.Fprintf(out, "No versions found for %s\n", tool)
		}
		return nil
	}

	printSearchResults(out, tool, versions, byVersion, installed, active)

	if !installMode {
		fmt.Fprintln(out)
		fmt.Fprintln(out, "Tip: add `-i` to choose and install (e.g. `dvm search "+tool+" <query> -i`),")
		fmt.Fprintln(out, "     or run `dvm install "+tool+"@<version>` directly.")
		return nil
	}

	chosen, cancelled, err := chooseSearchVersion(out, stdin, versions)
	if err != nil {
		return err
	}
	if cancelled {
		fmt.Fprintln(out, "Cancelled.")
		return nil
	}
	return searchInstaller(ctx, out, paths, p, regClient, tool, chosen)
}

// installSearchVersion 安装 tool@chosen（依赖组装与 install.go 完全一致）。
func installSearchVersion(ctx context.Context, out io.Writer, paths system.PathsResolver, p system.DvmPaths,
	regClient registry.Client, tool, chosen string) error {
	dl := downloader.NewDownloader(downloader.NewHTTPClient())
	stateStore := state.NewStore(p.StateFile)
	binmapStore := binmap.NewStore(p.BinMapFile)
	shimMgr := shim.NewManager(p.Shims, osExecutable)
	inst := installer.NewInstaller(regClient, dl, extractor.NewByArchiveType, paths, stateStore, binmapStore, shimMgr)

	progress := func(format string, a ...any) { fmt.Fprintf(out, format+"\n", a...) }
	fmt.Fprintf(out, "\nInstalling: %s@%s\n", tool, chosen)
	if err := inst.Install(ctx, tool, chosen, progress); err != nil {
		return err
	}
	fmt.Fprintf(out, "Installed: %s@%s\n", tool, chosen)
	return nil
}

// matchSearchVersion 判断 (tool, version) 是否命中搜索条件：
// 工具名大小写不敏感精确匹配；query 非空时按版本前缀匹配（大小写不敏感）。
func matchSearchVersion(tool, wantTool, version, query string) bool {
	if !strings.EqualFold(tool, wantTool) {
		return false
	}
	if query == "" {
		return true
	}
	// >= 前缀：版本下限过滤（如 ">=20" 只保留 >=20 的版本）。
	if strings.HasPrefix(query, ">=") {
		minV := strings.TrimSpace(strings.TrimPrefix(query, ">="))
		if minV == "" {
			return true
		}
		return registry.CompareVersion(version, minV) >= 0
	}
	return strings.HasPrefix(strings.ToLower(version), strings.ToLower(query))
}

// sortVersionsDesc 按语义版本降序排序（新版在前）。
func sortVersionsDesc(versions []string) {
	sort.Slice(versions, func(i, j int) bool {
		return registry.CompareVersion(versions[i], versions[j]) > 0
	})
}

// dedupVersions 去重并保持首次出现顺序。
func dedupVersions(in []string) []string {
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

// shortSource 把 ProviderFile（本地路径或 URL）缩写为便于展示的短名。
func shortSource(s string) string {
	if s == "" {
		return "-"
	}
	if strings.Contains(s, "://") {
		return s
	}
	if base := filepath.Base(s); base != "." && base != string(filepath.Separator) && base != "" {
		return base
	}
	return s
}

// printSearchResults 输出版本表格：# / VERSION / STATUS / SOURCE。
// STATUS 取值：installed*（已安装且激活）/ installed / available。
func printSearchResults(w io.Writer, tool string, versions []string, sources map[string]string,
	installed map[string]bool, active string) {
	statusOf := func(v string) string {
		switch {
		case installed[v] && v == active:
			return "installed*"
		case installed[v]:
			return "installed"
		default:
			return "available"
		}
	}
	colVer, colSt, colSrc := "VERSION", "STATUS", "SOURCE"
	const colNumW = 3
	wVer, wSt, wSrc := len(colVer), len(colSt), len(colSrc)
	statuses := make([]string, len(versions))
	for i, v := range versions {
		statuses[i] = statusOf(v)
		if n := len(v); n > wVer {
			wVer = n
		}
		if n := len(statuses[i]); n > wSt {
			wSt = n
		}
		if n := len(sources[v]); n > wSrc {
			wSrc = n
		}
	}
	fmt.Fprintf(w, "Available versions for %s (%d):\n", tool, len(versions))
	rowFmt := fmt.Sprintf("  %%-%ds  %%-%ds  %%-%ds  %%-%ds\n", colNumW, wVer, wSt, wSrc)
	fmt.Fprintf(w, rowFmt, "#", colVer, colSt, colSrc)
	sep := fmt.Sprintf("  %s  %s  %s  %s",
		strings.Repeat("-", colNumW),
		strings.Repeat("-", wVer),
		strings.Repeat("-", wSt),
		strings.Repeat("-", wSrc))
	fmt.Fprintln(w, sep)
	for i, v := range versions {
		fmt.Fprintf(w, rowFmt, strconv.Itoa(i+1), v, statuses[i], sources[v])
	}
}

// chooseSearchVersion 在 --install 模式决定安装哪个版本：
// 唯一匹配直接返回；多个匹配打印提示并读取用户输入序号；空输入视为取消。
func chooseSearchVersion(out io.Writer, stdin io.Reader, versions []string) (chosen string, cancelled bool, err error) {
	if len(versions) == 0 {
		return "", false, fmt.Errorf("没有可安装的版本")
	}
	if len(versions) == 1 {
		return versions[0], false, nil
	}
	fmt.Fprintf(out, "\nSelect a version to install [1-%d, Enter=cancel]: ", len(versions))
	line, rerr := bufio.NewReader(stdin).ReadString('\n')
	if rerr != nil && rerr != io.EOF {
		return "", false, fmt.Errorf("读取输入失败: %w", rerr)
	}
	line = strings.TrimSpace(line)
	if line == "" {
		return "", true, nil
	}
	n, aerr := strconv.Atoi(line)
	if aerr != nil || n < 1 || n > len(versions) {
		return "", false, fmt.Errorf("无效序号 %q（请输入 1-%d）", line, len(versions))
	}
	return versions[n-1], false, nil
}
