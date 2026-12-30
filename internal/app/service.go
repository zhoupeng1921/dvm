// Package app 是 DVM 的应用服务层。
//
// 它把 CLI 与 Web UI（dvm ui）共用的业务动作从 cobra 命令中抽出来：
// 查看已安装运行时、切换激活版本、安装版本、查询 registry 可用版本。
// internal/cli 与 internal/ui 都只负责"参数装配 + 输出呈现"，
// 避免出现两套会随迭代逐渐漂移的实现。
package app

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"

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

// maxVersionRows 限制 JSON 响应中返回的版本条目数量，
// 避免某个 provider 提供几百个历史版本时把响应体撑大。
const maxVersionRows = 200

// VersionView 是单个已安装版本的视图对象。
type VersionView struct {
	Version string `json:"version"`
	DirName string `json:"dirName"`
	Path    string `json:"path"`
	Active  bool   `json:"active"`
}

// ToolView 是单个工具的已安装版本分组。
type ToolView struct {
	Tool     string        `json:"tool"`
	Active   string        `json:"active"`
	Versions []VersionView `json:"versions"`
}

// StateFix 描述一次 state.json 自愈修正（激活版本的目录已不存在）。
type StateFix struct {
	Tool    string `json:"tool"`
	Version string `json:"version"`
	Action  string `json:"action"` // cleared
	Detail  string `json:"detail"`
}

// Overview 是 Web UI 首屏所需的全部状态。
type Overview struct {
	Root     string            `json:"root"`
	Runtimes string            `json:"runtimes"`
	Shims    string            `json:"shims"`
	Active   map[string]string `json:"active"`
	Tools    []ToolView        `json:"tools"`
	// Fixes 本次 Overview 调用触发的 state.json 自愈修正（通常为空）。
	Fixes []StateFix `json:"fixes,omitempty"`
}

// UseResult 描述一次版本切换的结果。
// Warning 非空表示"已切换成功，但 binmap/shim 补齐失败"，属于非致命告警。
type UseResult struct {
	Tool         string `json:"tool"`
	Requested    string `json:"requested"`
	Resolved     string `json:"resolved"`
	ShimsChanged bool   `json:"shimsChanged"`
	Warning      string `json:"warning,omitempty"`
}

// InstallResult 描述一次安装的结果，Resolved 是前缀匹配后的精确版本号。
type InstallResult struct {
	Tool      string `json:"tool"`
	Requested string `json:"requested"`
	Resolved  string `json:"resolved"`
}

// ToolAvailability 是 registry 中一个工具的可用版本概览。
type ToolAvailability struct {
	Tool           string `json:"tool"`
	VersionCount   int    `json:"versionCount"`
	Latest         string `json:"latest"`
	InstalledCount int    `json:"installedCount"`
}

// AvailableVersion 是 registry 中单个可安装版本。
// Status 取值：installed*（已安装且激活）/ installed / available。
type AvailableVersion struct {
	Version string `json:"version"`
	Source  string `json:"source"`
	Status  string `json:"status"`
}

// ToolVersions 是某工具的可用版本查询结果。
type ToolVersions struct {
	Tool     string             `json:"tool"`
	Query    string             `json:"query"`
	Total    int                `json:"total"`
	Versions []AvailableVersion `json:"versions"`
}

// Service 是应用服务层入口。
type Service struct {
	paths    system.PathsResolver
	fetcher  registry.Fetcher
	execPath func() (string, error)
	// registry 非空时优先使用（测试注入 fake）；为空时按 config.toml 构建。
	registry registry.Client
	// installerFactory 非空时用于构造 installer（测试注入 fake）；为空时走真实组装。
	installerFactory func(p system.DvmPaths, reg registry.Client) installer.Installer
	// cmdRunner 用于真实版本探测执行命令（测试注入 fake）；为空时用真实 exec。
	cmdRunner versionCmdRunner
}

// buildInstaller 构造本次调用使用的 installer 实例。
func (s *Service) buildInstaller(p system.DvmPaths, reg registry.Client) installer.Installer {
	if s.installerFactory != nil {
		return s.installerFactory(p, reg)
	}
	return s.installer(p, reg)
}

// New 创建 Service。
// fetcher 为 nil 时使用标准库 HTTP 实现；execPath 为 nil 时使用 os.Executable。
func New(paths system.PathsResolver, fetcher registry.Fetcher, execPath func() (string, error)) *Service {
	if fetcher == nil {
		fetcher = NewHTTPFetcher()
	}
	if execPath == nil {
		execPath = os.Executable
	}
	return &Service{paths: paths, fetcher: fetcher, execPath: execPath}
}

// NewDefault 使用真实运行环境构建 Service（OS 主目录 / 标准 HTTP / 当前可执行文件）。
func NewDefault() *Service {
	return New(system.NewPathsResolver(system.NewOSHomeResolver()), NewHTTPFetcher(), os.Executable)
}

// WithRegistry 注入自定义 registry.Client，主要供测试使用。
func (s *Service) WithRegistry(c registry.Client) *Service {
	s.registry = c
	return s
}

// NewRegistryClient 根据配置构建聚合 registry 客户端。
// cfg 为 nil 时退回 DefaultConfig；baseDir 一般传 ~/.dvm，用于解析相对 provider 路径。
func NewRegistryClient(cfg *config.Config, p system.DvmPaths, fetcher registry.Fetcher) registry.Client {
	if cfg == nil {
		cfg = config.DefaultConfig()
	}
	if fetcher == nil {
		fetcher = NewHTTPFetcher()
	}
	return registry.NewClientFromConfig(cfg, p.Root, fetcher)
}

// registryFor 返回本次调用应使用的 registry 客户端。
func (s *Service) registryFor(p system.DvmPaths) registry.Client {
	if s.registry != nil {
		return s.registry
	}
	return NewRegistryClient(s.loadConfig(p), p, s.fetcher)
}

// loadConfig 读取 config.toml；缺失或损坏时退回 DefaultConfig。
func (s *Service) loadConfig(p system.DvmPaths) *config.Config {
	loader := config.NewLoader()
	cfg, err := loader.Load(p.ConfigFile)
	if err != nil || cfg == nil {
		return config.DefaultConfig()
	}
	return cfg
}

// Overview 扫描 runtimes 目录并读取 state.json，返回首屏所需状态。
func (s *Service) Overview(_ context.Context) (*Overview, error) {
	p, err := s.paths.Paths()
	if err != nil {
		return nil, fmt.Errorf("解析路径失败: %w", err)
	}
	items, err := runtime.NewManager(s.paths).ScanAll()
	if err != nil {
		return nil, fmt.Errorf("扫描运行时失败: %w", err)
	}
	st, err := state.NewStore(p.StateFile).Load()
	if err != nil {
		return nil, fmt.Errorf("加载状态失败: %w", err)
	}
	// 自愈：state.json 里激活的版本在磁盘上已不存在（目录被手工删除/改名）→
	// 清除该激活项并写回 state.json，避免 UI/CLI 显示一个无法运行的"幽灵版本"。
	fixes, changed := reconcileActive(st, items)
	if changed {
		_ = state.NewStore(p.StateFile).Save(st) // 自愈写回失败不阻塞首屏
	}
	active := map[string]string{}
	if st != nil {
		for tool, ver := range st.Active {
			if strings.TrimSpace(ver) != "" {
				active[tool] = ver
			}
		}
	}

	byTool := map[string][]runtime.Runtime{}
	for _, r := range items {
		byTool[r.Tool] = append(byTool[r.Tool], r)
	}
	tools := make([]string, 0, len(byTool))
	for t := range byTool {
		tools = append(tools, t)
	}
	sort.Strings(tools)

	ov := &Overview{Root: p.Root, Runtimes: p.Runtimes, Shims: p.Shims, Active: active, Fixes: fixes}
	for _, t := range tools {
		rs := byTool[t]
		// 新版在前，方便在 UI 上直接点最新版本。
		sort.Slice(rs, func(i, j int) bool {
			return registry.CompareVersion(rs[i].Version, rs[j].Version) > 0
		})
		tv := ToolView{Tool: t, Active: active[t]}
		for _, r := range rs {
			tv.Versions = append(tv.Versions, VersionView{
				Version: r.Version,
				DirName: r.DirName,
				Path:    r.Path,
				Active:  active[t] != "" && (active[t] == r.Version || active[t] == r.DirName),
			})
		}
		ov.Tools = append(ov.Tools, tv)
	}
	return ov, nil
}

// reconcileActive 检查 state.Active 中的每个激活项是否在 items 里有对应版本，
// 失效项（目录被手工删除/改名，或该工具已无任何版本）会被从 st.Active 中删除，
// 并记录到返回的 fixes 里。直接在 st 上修改。
func reconcileActive(st *state.State, items []runtime.Runtime) (fixes []StateFix, changed bool) {
	if st == nil || len(st.Active) == 0 {
		return nil, false
	}
	exist := map[string]map[string]bool{}
	for _, r := range items {
		if exist[r.Tool] == nil {
			exist[r.Tool] = map[string]bool{}
		}
		exist[r.Tool][r.Version] = true
		exist[r.Tool][r.DirName] = true
	}
	for tool, ver := range st.Active {
		if strings.TrimSpace(ver) == "" {
			continue
		}
		if exist[tool][ver] {
			continue
		}
		delete(st.Active, tool)
		changed = true
		fixes = append(fixes, StateFix{
			Tool:    tool,
			Version: ver,
			Action:  "cleared",
			Detail:  fmt.Sprintf("激活版本 %s@%s 的安装目录已不存在，已清除该激活项（请重新 dvm use 或重新安装）", tool, ver),
		})
	}
	sort.Slice(fixes, func(i, j int) bool {
		if fixes[i].Tool != fixes[j].Tool {
			return fixes[i].Tool < fixes[j].Tool
		}
		return fixes[i].Version < fixes[j].Version
	})
	return fixes, changed
}

// ReconcileState 做一次独立的 state.json 自愈（dvm ui 启动时调用），
// 返回被修正的失效激活项；没有失效项时不写文件。
func (s *Service) ReconcileState() ([]StateFix, error) {
	p, err := s.paths.Paths()
	if err != nil {
		return nil, fmt.Errorf("解析路径失败: %w", err)
	}
	items, err := runtime.NewManager(s.paths).ScanAll()
	if err != nil {
		return nil, fmt.Errorf("扫描运行时失败: %w", err)
	}
	store := state.NewStore(p.StateFile)
	st, err := store.Load()
	if err != nil {
		return nil, fmt.Errorf("加载状态失败: %w", err)
	}
	fixes, changed := reconcileActive(st, items)
	if !changed {
		return nil, nil
	}
	if err := store.Save(st); err != nil {
		return fixes, fmt.Errorf("保存状态失败: %w", err)
	}
	return fixes, nil
}

// Use 把 tool 的激活版本切换为 version（支持短前缀，多候选时取最高版本），
// 并在切换后补齐 binmap 映射与 shim。
//
// 返回的 error 仅包含"切换本身失败"（未安装 / 状态读写失败）；
// binmap/shim 补齐失败通过 UseResult.Warning 返回，不影响切换结果。
func (s *Service) Use(ctx context.Context, tool, version string) (*UseResult, error) {
	if err := validateToolVersion(tool, version); err != nil {
		return nil, err
	}
	p, err := s.paths.Paths()
	if err != nil {
		return nil, fmt.Errorf("解析路径失败: %w", err)
	}
	candidates, err := runtime.NewManager(s.paths).Scan(tool)
	if err != nil {
		return nil, fmt.Errorf("扫描运行时失败: %w", err)
	}
	resolved, err := ResolveInstalledVersion(candidates, tool, version)
	if err != nil {
		return nil, err
	}

	store := state.NewStore(p.StateFile)
	st, err := store.Load()
	if err != nil {
		return nil, fmt.Errorf("加载状态失败: %w", err)
	}
	if err := store.Save(state.SetActive(st, tool, resolved)); err != nil {
		return nil, fmt.Errorf("保存状态失败: %w", err)
	}

	res := &UseResult{Tool: tool, Requested: version, Resolved: resolved}
	changed, ensureErr := s.ensureShims(ctx, p, tool, resolved)
	res.ShimsChanged = changed
	if ensureErr != nil {
		res.Warning = ensureErr.Error()
	}
	return res, nil
}

// Install 安装 tool@version（支持前缀匹配），progress 接收逐行进度文本。
// 返回的 InstallResult.Resolved 是解析后的精确版本号。
func (s *Service) Install(ctx context.Context, tool, version string, progress func(line string)) (*InstallResult, error) {
	if err := validateToolVersion(tool, version); err != nil {
		return nil, err
	}
	if progress == nil {
		progress = func(string) {}
	}
	p, err := s.paths.Paths()
	if err != nil {
		return nil, fmt.Errorf("解析路径失败: %w", err)
	}
	reg := s.registryFor(p)

	// 先解析一次，拿到前缀匹配后的精确版本（如 maven@3 → 3.9.16），
	// 这样 UI 能直接显示真正装到哪个版本，也保证目录名始终是精确版本。
	rv, err := reg.Resolve(ctx, tool, version)
	if err != nil {
		return nil, fmt.Errorf("解析元数据失败: %w", err)
	}
	resolved := version
	if rv != nil && strings.TrimSpace(rv.Version) != "" {
		resolved = rv.Version
	}

	inst := s.buildInstaller(p, reg)
	progressFn := func(format string, args ...any) {
		progress(fmt.Sprintf(format, args...))
	}

	progress(fmt.Sprintf("Installing: %s@%s → %s", tool, version, resolved))
	err = inst.Install(ctx, tool, resolved, progressFn)

	// 选择了国内镜像时给一次"官方源兜底"：镜像未收录该版本（404）或镜像不可达时，
	// 自动改用官方源再装一次，而不是直接失败把用户卡住。
	// 用户主动取消（ctx 被取消）则不兜底，直接把取消传出去。
	if err != nil && ctx.Err() == nil {
		cfg := s.loadConfig(p)
		if clearMirrorForTool(cfg, tool) {
			progress(fmt.Sprintf("镜像源安装失败（%v），改用官方源重试…", err))
			official := s.buildInstaller(p, NewRegistryClient(cfg, p, s.fetcher))
			if err2 := official.Install(ctx, tool, resolved, progressFn); err2 == nil {
				err = nil
			} else {
				err = fmt.Errorf("%w；回退官方源同样失败: %v", err, err2)
			}
		}
	}
	if err != nil {
		return nil, err
	}
	progress(fmt.Sprintf("Installed: %s@%s", tool, resolved))
	return &InstallResult{Tool: tool, Requested: version, Resolved: resolved}, nil
}

// clearMirrorForTool 把配置中该工具的下载源改回官方（原地修改）。
// 返回 true 表示确实清掉了镜像选择（此前配置了镜像）。
// 注：jdk_download == "oracle" 不是镜像选择（是 Oracle 后端开关），不动它。
func clearMirrorForTool(cfg *config.Config, tool string) bool {
	if cfg == nil {
		return false
	}
	if strings.EqualFold(tool, "jdk") {
		d := strings.TrimSpace(cfg.Registry.JDKDownload)
		if d == "" || strings.EqualFold(d, "official") || strings.EqualFold(d, "oracle") {
			return false
		}
		cfg.Registry.JDKDownload = ""
		return true
	}
	d := strings.TrimSpace(cfg.Registry.RuntimeDownload[tool])
	if d == "" || strings.EqualFold(d, "official") {
		return false
	}
	if cfg.Registry.RuntimeDownload == nil {
		return false
	}
	delete(cfg.Registry.RuntimeDownload, tool)
	return true
}

// RemoveResult 描述一次卸载的结果。
type RemoveResult struct {
	Tool    string `json:"tool"`
	Version string `json:"version"`
}

// Remove 卸载 tool@version（精确版本号或目录名均可），progress 接收逐行进度文本。
// 语义与 `dvm uninstall` 一致：若该版本正处于激活状态会自动取消激活；
// 若该工具已无其它版本，会连带清理 binmap 映射与 shim。
func (s *Service) Remove(ctx context.Context, tool, version string, progress func(line string)) (*RemoveResult, error) {
	if err := validateToolVersion(tool, version); err != nil {
		return nil, err
	}
	if progress == nil {
		progress = func(string) {}
	}
	p, err := s.paths.Paths()
	if err != nil {
		return nil, fmt.Errorf("解析路径失败: %w", err)
	}
	inst := s.installer(p, s.registryFor(p))
	progressFn := func(format string, args ...any) {
		progress(fmt.Sprintf(format, args...))
	}
	progress(fmt.Sprintf("Removing: %s@%s", tool, version))
	if err := inst.Uninstall(tool, version, progressFn); err != nil {
		return nil, err
	}
	_ = ctx // Uninstall 不接收 context（本地文件删除，耗时可忽略）
	progress(fmt.Sprintf("Removed: %s@%s", tool, version))
	return &RemoveResult{Tool: tool, Version: version}, nil
}

// AvailableTools 返回可用于 UI 工具选择器的工具清单（含本机已安装数量）。
//
// 刻意不访问远程实时源（Adoptium / nodejs.org / go.dev 等）：这些源在弱网或不可达时
// 会把首屏拖到几十秒，表现为工具下拉框长期停在"加载中…"。这里只用零网络开销的来源：
//  1. provider_paths 中的本地目录：扫描 *.yaml / *.yml，工具名取 YAML 的 name 字段（缺省用文件名）
//  2. config 中声明的实时源工具名：runtime_api 的 key，以及启用 jdk_api 时的 jdk
//
// 仅当本地来源为空且配置了远程 provider（provider_paths 中的 http(s) URL / entrypoint_yaml /
// registry.url）时，才退化为按 ctx 超时做一次 Fetch。
func (s *Service) AvailableTools(ctx context.Context) ([]ToolAvailability, error) {
	p, err := s.paths.Paths()
	if err != nil {
		return nil, fmt.Errorf("解析路径失败: %w", err)
	}
	cfg := s.loadConfig(p)

	found := map[string]toolMeta{}
	hasRemote := strings.TrimSpace(cfg.Registry.URL) != "" ||
		strings.TrimSpace(cfg.Registry.EntrypointYAML) != ""
	for _, raw := range cfg.Registry.ProviderPaths {
		entry := strings.TrimSpace(raw)
		if entry == "" {
			continue
		}
		lower := strings.ToLower(entry)
		switch {
		case strings.HasPrefix(lower, "file://"):
			scanProviderDir(fileURLToPath(entry), found)
		case strings.HasPrefix(lower, "http://"), strings.HasPrefix(lower, "https://"):
			hasRemote = true
		default:
			dir := entry
			if !filepath.IsAbs(dir) {
				dir = filepath.Join(p.Root, dir)
			}
			scanProviderDir(dir, found)
		}
	}
	for t := range cfg.Registry.RuntimeAPI {
		name := strings.ToLower(strings.TrimSpace(t))
		if name == "" {
			continue
		}
		if _, ok := found[name]; !ok {
			found[name] = toolMeta{}
		}
	}
	if strings.TrimSpace(cfg.Registry.JDKAPI) != "" {
		if _, ok := found["jdk"]; !ok {
			found["jdk"] = toolMeta{}
		}
	}
	// 兜底：只有远端来源时才联网聚合一次（受调用方 ctx 超时约束）。
	if len(found) == 0 && hasRemote {
		m, ferr := s.registryFor(p).Fetch(ctx)
		if ferr != nil {
			return nil, fmt.Errorf("拉取 registry 清单失败: %w", ferr)
		}
		byTool := map[string][]string{}
		for _, rv := range m.Runtimes {
			byTool[rv.Tool] = append(byTool[rv.Tool], rv.Version)
		}
		for t, versions := range byTool {
			versions = dedupStrings(versions)
			sortVersionsDesc(versions)
			if len(versions) > 0 {
				found[t] = toolMeta{count: len(versions), latest: versions[0]}
			}
		}
	}

	installedCount := map[string]int{}
	if items, serr := runtime.NewManager(s.paths).ScanAll(); serr == nil {
		for _, r := range items {
			installedCount[r.Tool]++
		}
	}

	tools := make([]string, 0, len(found))
	for t := range found {
		tools = append(tools, t)
	}
	sort.Strings(tools)

	out := make([]ToolAvailability, 0, len(tools))
	for _, t := range tools {
		meta := found[t]
		out = append(out, ToolAvailability{
			Tool:           t,
			VersionCount:   meta.count,
			Latest:         meta.latest,
			InstalledCount: installedCount[t],
		})
	}
	return out, nil
}

// AvailableVersions 返回某工具在 registry 中匹配 query 的可用版本，
// 并标注本机已安装 / 激活状态。
func (s *Service) AvailableVersions(ctx context.Context, tool, query string) (*ToolVersions, error) {
	tool = strings.TrimSpace(tool)
	query = strings.TrimSpace(query)
	if tool == "" {
		return nil, fmt.Errorf("工具名不能为空")
	}
	p, err := s.paths.Paths()
	if err != nil {
		return nil, fmt.Errorf("解析路径失败: %w", err)
	}
	m, err := s.registryFor(p).FetchForTool(ctx, tool)
	if err != nil {
		return nil, fmt.Errorf("拉取 registry 清单失败: %w", err)
	}

	byVersion := map[string]string{}
	for _, rv := range m.Runtimes {
		if !strings.EqualFold(rv.Tool, tool) {
			continue
		}
		if !matchVersionQuery(rv.Version, query) {
			continue
		}
		if _, ok := byVersion[rv.Version]; !ok {
			byVersion[rv.Version] = shortSource(rv.ProviderFile)
		}
	}
	// 前缀无命中时退化为包含匹配（如只记得版本中间片段 "29" 也能搜到 11.29.1），
	// 输入为空时仍返回全部版本（前端默认取最新 10 个展示）。
	if len(byVersion) == 0 && query != "" && !strings.HasPrefix(query, ">=") {
		ql := strings.ToLower(query)
		for _, rv := range m.Runtimes {
			if !strings.EqualFold(rv.Tool, tool) {
				continue
			}
			if !strings.Contains(strings.ToLower(rv.Version), ql) {
				continue
			}
			if _, ok := byVersion[rv.Version]; !ok {
				byVersion[rv.Version] = shortSource(rv.ProviderFile)
			}
		}
	}
	versions := make([]string, 0, len(byVersion))
	for v := range byVersion {
		versions = append(versions, v)
	}
	sortVersionsDesc(versions)
	total := len(versions)
	if len(versions) > maxVersionRows {
		versions = versions[:maxVersionRows]
	}

	installed := map[string]bool{}
	if items, serr := runtime.NewManager(s.paths).Scan(tool); serr == nil {
		for _, r := range items {
			installed[r.Version] = true
		}
	}
	active := ""
	if st, serr := state.NewStore(p.StateFile).Load(); serr == nil {
		active = state.GetActive(st, tool)
	}

	out := &ToolVersions{Tool: tool, Query: query, Total: total, Versions: make([]AvailableVersion, 0, len(versions))}
	for _, v := range versions {
		status := "available"
		if installed[v] {
			status = "installed"
			if v == active {
				status = "installed*"
			}
		}
		out.Versions = append(out.Versions, AvailableVersion{Version: v, Source: byVersion[v], Status: status})
	}
	return out, nil
}

// ResolveInstalledVersion 把用户输入的 version 解析为已安装运行时中的规范化 Version。
// 匹配优先级（按命中类型）：
//  1. Version 精确命中（"21.0.10"）
//  2. DirName 精确命中（"jdk-21.0.10"）
//  3. Version 前缀命中（"21"→"21.0.10"）
//  4. DirName 前缀命中（"jdk-21"→"jdk-21.0.10"）
//
// 前缀命中多个候选时取版本号最高者（与 registry.Resolve 的前缀语义保持一致）；
// 非前缀层（1/2）命中多个候选视为冲突并报错。
func ResolveInstalledVersion(candidates []runtime.Runtime, tool, version string) (string, error) {
	if len(candidates) == 0 {
		return "", fmt.Errorf("运行时未安装: %s@%s", tool, version)
	}

	byPriority := make([][]string, 4)
	collect := func(bucketIdx int, r runtime.Runtime) {
		for _, existing := range byPriority[bucketIdx] {
			if existing == r.Version {
				return
			}
		}
		byPriority[bucketIdx] = append(byPriority[bucketIdx], r.Version)
	}

	prefixDot := version + "."
	for _, r := range candidates {
		vHitExact := r.Version == version
		dHitExact := r.DirName == version
		vHitPrefix := !vHitExact && strings.HasPrefix(r.Version, prefixDot)
		dHitPrefix := !dHitExact && strings.HasPrefix(r.DirName, prefixDot)

		switch {
		case vHitExact:
			collect(0, r)
		case dHitExact:
			collect(1, r)
		case vHitPrefix:
			collect(2, r)
		case dHitPrefix:
			collect(3, r)
		}
	}

	var finalMatches []string
	var isPrefixTier bool
	for i := 0; i < len(byPriority); i++ {
		if len(byPriority[i]) > 0 {
			finalMatches = byPriority[i]
			sort.Strings(finalMatches)
			isPrefixTier = (i == 2 || i == 3)
			break
		}
	}

	if len(finalMatches) == 0 {
		return "", fmt.Errorf("运行时未安装: %s@%s", tool, version)
	}
	if len(finalMatches) == 1 {
		return finalMatches[0], nil
	}
	if isPrefixTier {
		best := finalMatches[0]
		for _, v := range finalMatches[1:] {
			if registry.CompareVersion(v, best) > 0 {
				best = v
			}
		}
		return best, nil
	}
	return "", fmt.Errorf("版本 %q 有多个已安装版本匹配，请使用完整版本号或目录名: %s", version, strings.Join(finalMatches, ", "))
}

// installer 组装一个 Installer（依赖与 CLI install 完全一致）。
func (s *Service) installer(p system.DvmPaths, reg registry.Client) installer.Installer {
	return s.installerWithShims(p, reg, shim.NewManager(p.Shims, s.execPath))
}

// installerWithShims 组装 Installer，并复用调用方给定的 shim 管理器。
func (s *Service) installerWithShims(p system.DvmPaths, reg registry.Client, shimMgr shim.Manager) installer.Installer {
	dl := downloader.NewDownloader(downloader.NewHTTPClient())
	stateStore := state.NewStore(p.StateFile)
	binmapStore := binmap.NewStore(p.BinMapFile)
	return installer.NewInstaller(reg, dl, extractor.NewByArchiveType, s.paths, stateStore, binmapStore, shimMgr)
}

// ensureShims 为指定 tool@version 补齐 binmap 映射与 shim 文件。
func (s *Service) ensureShims(ctx context.Context, p system.DvmPaths, tool, version string) (bool, error) {
	shimMgr := shim.NewManager(p.Shims, s.execPath)
	shimMgr.PruneJunk() // 清理历史遗留的垃圾 shim（幂等，失败忽略）

	inst := s.installerWithShims(p, s.registryFor(p), shimMgr)
	return inst.EnsureBinmapAndShims(ctx, tool, version)
}

// MirrorOption 是"下载源"下拉框的单个可选项。
type MirrorOption struct {
	Value string `json:"value"` // "official" 或镜像名（对应 config 里 runtime_download / jdk_download 的值）
	Label string `json:"label"` // 展示名称，如 "清华 TUNA 镜像"
	Base  string `json:"base,omitempty"`
}

// MirrorState 描述某工具当前的下载源与可选项。
type MirrorState struct {
	Tool    string         `json:"tool"`
	Current string         `json:"current"` // "official" 或镜像名
	Options []MirrorOption `json:"options"`
	Hint    string         `json:"hint,omitempty"`
}

// mirrorDisplayNames 是镜像名的中文展示名。
var mirrorDisplayNames = map[string]string{
	"tuna":       "清华 TUNA 镜像",
	"aliyun":     "阿里云镜像",
	"ustc":       "中科大镜像",
	"huaweicloud": "华为云镜像",
	"npmmirror":  "npmmirror 镜像",
	"gh-proxy":   "gh-proxy 代理（GitHub 加速）",
	"windows":    "windows.php.net",
	"oracle":     "Oracle JDK 官方 CDN（国内可直连）",
}

func mirrorLabel(name string) string {
	if l, ok := mirrorDisplayNames[strings.ToLower(name)]; ok {
		return l
	}
	return name
}

// MirrorOptions 返回某工具可选的下载源（官方 + 内置国内镜像预设）。
// 只读取配置与 registry 包内置的预设表，不发起网络请求。
func (s *Service) MirrorOptions(tool string) (*MirrorState, error) {
	tool = strings.ToLower(strings.TrimSpace(tool))
	if tool == "" {
		return nil, fmt.Errorf("工具名不能为空")
	}
	p, err := s.paths.Paths()
	if err != nil {
		return nil, fmt.Errorf("解析路径失败: %w", err)
	}
	cfg := s.loadConfig(p)

	st := &MirrorState{
		Tool:    tool,
		Current: "official",
		Options: []MirrorOption{{Value: "official", Label: "官方源（直连）"}},
	}

	if tool == "jdk" {
		// jdk 的"官方源"是 Adoptium/Temurin（下载地址在 GitHub）；另外提供 Oracle 官方 CDN，
		// 国内通常可直连（GitHub 不通时的替代分发）。
		st.Options[0].Label = "Adoptium/Temurin 官方（GitHub）"
		st.Options = append(st.Options, MirrorOption{
			Value: "oracle",
			Label: mirrorLabel("oracle"),
		})
		for name, base := range registry.MergePresetMirrors(cfg.Registry.JDKMirrors) {
			st.Options = append(st.Options, MirrorOption{Value: name, Label: mirrorLabel(name), Base: base})
		}
		if cur := strings.TrimSpace(cfg.Registry.JDKDownload); cur != "" && !strings.EqualFold(cur, "official") {
			st.Current = cur
		}
	} else {
		mirrors := registry.MergeRuntimePresetMirrors(cfg.Registry.RuntimeMirrors)
		prefix := tool + ":"
		for key, base := range mirrors {
			if !strings.HasPrefix(key, prefix) {
				continue
			}
			name := strings.TrimPrefix(key, prefix)
			st.Options = append(st.Options, MirrorOption{Value: name, Label: mirrorLabel(name), Base: base})
		}
		if cur := strings.TrimSpace(cfg.Registry.RuntimeDownload[tool]); cur != "" && !strings.EqualFold(cur, "official") {
			st.Current = cur
		}
	}

	// 除官方源外的选项按名字排序，保证每次展示顺序稳定
	rest := st.Options[1:]
	sort.Slice(rest, func(i, j int) bool { return rest[i].Value < rest[j].Value })

	// 当前值是自定义基地址（非预设名）时也作为可选项列出
	if st.Current != "official" {
		found := false
		for _, o := range st.Options {
			if o.Value == st.Current {
				found = true
				break
			}
		}
		if !found {
			st.Options = append(st.Options, MirrorOption{Value: st.Current, Label: st.Current, Base: st.Current})
		}
	}

	if len(st.Options) == 1 {
		st.Hint = "该工具使用本地 provider 里写死的下载地址，没有内置国内镜像可选"
	}
	return st, nil
}

// SetMirror 持久化某工具的下载源选择（写入 ~/.dvm/config.toml）。
// value 为 "official" 或镜像名（tuna / aliyun / …）或 http(s) 基地址。
func (s *Service) SetMirror(tool, value string) error {
	tool = strings.ToLower(strings.TrimSpace(tool))
	value = strings.TrimSpace(value)
	if tool == "" {
		return fmt.Errorf("工具名不能为空")
	}
	if value == "" {
		value = "official"
	}
	if !strings.EqualFold(value, "official") && !strings.HasPrefix(value, "http://") && !strings.HasPrefix(value, "https://") {
		// 镜像名必须存在于该工具的内置预设中
		state, err := s.MirrorOptions(tool)
		if err != nil {
			return err
		}
		known := false
		for _, o := range state.Options {
			if o.Value == value {
				known = true
				break
			}
		}
		if !known {
			return fmt.Errorf("未知的下载源 %q（工具 %s）", value, tool)
		}
	}

	p, err := s.paths.Paths()
	if err != nil {
		return fmt.Errorf("解析路径失败: %w", err)
	}
	cfg := s.loadConfig(p)
	if tool == "jdk" {
		if strings.EqualFold(value, "official") {
			cfg.Registry.JDKDownload = ""
		} else {
			cfg.Registry.JDKDownload = value
		}
	} else {
		if cfg.Registry.RuntimeDownload == nil {
			cfg.Registry.RuntimeDownload = map[string]string{}
		}
		if strings.EqualFold(value, "official") {
			delete(cfg.Registry.RuntimeDownload, tool)
		} else {
			cfg.Registry.RuntimeDownload[tool] = value
		}
	}
	if err := config.NewLoader().Save(p.ConfigFile, cfg); err != nil {
		return fmt.Errorf("保存配置失败: %w", err)
	}
	return nil
}

// validateToolVersion 校验 tool / version 不含路径分隔符与 ".."，避免越出 runtimes 目录。
func validateToolVersion(tool, version string) error {
	if strings.TrimSpace(tool) == "" || strings.TrimSpace(version) == "" {
		return fmt.Errorf("tool 与 version 均不可为空")
	}
	for _, v := range []string{tool, version} {
		if len(v) > 64 {
			return fmt.Errorf("参数过长: %s", v)
		}
		if strings.ContainsAny(v, `/\`) || strings.Contains(v, "..") {
			return fmt.Errorf("参数中不允许包含路径分隔符或 '..': %s", v)
		}
	}
	return nil
}

// matchVersionQuery 判断版本是否命中查询条件：
// 空查询全部命中；">=20" 为版本下限；其他按大小写不敏感前缀匹配。
func matchVersionQuery(version, query string) bool {
	if query == "" {
		return true
	}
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

// dedupStrings 去重并保持首次出现顺序。
func dedupStrings(in []string) []string {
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

// toolMeta 是本地 provider YAML 解析出的工具概览（不联网）。
type toolMeta struct {
	count  int
	latest string
}

// scanProviderDir 扫描本地 provider 目录下的 *.yaml / *.yml，把工具名与版本概览写入 out。
// 目录不存在或不可读时静默跳过（等价于该 provider 暂未配置）。
func scanProviderDir(dir string, out map[string]toolMeta) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		ext := strings.ToLower(filepath.Ext(e.Name()))
		if ext != ".yaml" && ext != ".yml" {
			continue
		}
		tool := strings.ToLower(strings.TrimSuffix(e.Name(), ext))
		name, meta := parseProviderMeta(filepath.Join(dir, e.Name()))
		if name != "" {
			tool = name
		}
		if tool == "" {
			continue
		}
		if cur, ok := out[tool]; !ok || meta.count > cur.count {
			out[tool] = meta
		}
	}
}

// parseProviderMeta 只解析 provider YAML 的 name 与 versions 键，用于本地快速概览。
func parseProviderMeta(file string) (string, toolMeta) {
	data, err := os.ReadFile(file)
	if err != nil {
		return "", toolMeta{}
	}
	var doc struct {
		Name     string               `yaml:"name"`
		Versions map[string]yaml.Node `yaml:"versions"`
	}
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return "", toolMeta{}
	}
	meta := toolMeta{count: len(doc.Versions)}
	for v := range doc.Versions {
		if meta.latest == "" || registry.CompareVersion(v, meta.latest) > 0 {
			meta.latest = v
		}
	}
	return strings.ToLower(strings.TrimSpace(doc.Name)), meta
}

// fileURLToPath 把 file:// 形式的 provider 路径还原为本地路径（跨平台）。
func fileURLToPath(raw string) string {
	rest := strings.TrimPrefix(raw, "file://")
	if unescaped, err := url.PathUnescape(rest); err == nil {
		rest = unescaped
	}
	// Windows 盘符形式 file:///G:/x → G:/x
	if len(rest) >= 3 && rest[0] == '/' && rest[2] == ':' {
		rest = rest[1:]
	}
	return filepath.FromSlash(rest)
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
