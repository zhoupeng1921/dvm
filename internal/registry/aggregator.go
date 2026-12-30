package registry

import (
	"context"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	"github.com/pelletier/go-toml/v2"
	"gopkg.in/yaml.v3"

	"gitee.com/zhoushouyi/dvm/internal/config"
)

// Backend 是 registry 数据源的最小抽象：Load 返回该数据源提供的 Manifest。
// 不同实现对应不同来源（TOML 远端、YAML 远端入口、本地 provider 目录等）。
type Backend interface {
	// Load 返回该 Backend 下所有 RuntimeVersion 组成的 Manifest。
	// 返回 error 时，AggregatorClient 视配置决定 fail-fast 或 best-effort；
	// 目前策略：任一 backend 失败 => Fetch 返回错误（避免静默漏条目）。
	Load(ctx context.Context) (*Manifest, error)
	// Source 简短描述，用于冲突报错展示（如 "TOML https://x"、"DIR ./registry"）。
	Source() string
}

// PriorityBackend 可选接口：实时源（Oracle/Adoptium）声明更高优先级（如 10），
// 聚合器在 (Tool,Version,Platform) 三元组冲突时保留高优先级条目并跳过低优先级条目，
// 而不报错。静态 YAML/TOML/本地 provider 未实现该接口，视为优先级 0。
type PriorityBackend interface {
	Priority() int
}

// -------------------- TOMLRemoteBackend --------------------

// TOMLRemoteBackend 读取旧版单一 TOML manifest（Phase 2 原始形态）。
// 与旧 httpClient.Fetch 语义等价，但通过 Fetcher 抽象便于测试。
type TOMLRemoteBackend struct {
	endpoint string
	fetcher  Fetcher
}

// NewTOMLRemoteBackend 创建 TOML Remote Backend。
func NewTOMLRemoteBackend(endpoint string, fetcher Fetcher) Backend {
	return &TOMLRemoteBackend{endpoint: endpoint, fetcher: fetcher}
}

func (b *TOMLRemoteBackend) Source() string {
	return "TOML " + b.endpoint
}

func (b *TOMLRemoteBackend) Load(ctx context.Context) (*Manifest, error) {
	if b.endpoint == "" {
		return nil, fmt.Errorf("TOML endpoint 为空")
	}
	if b.fetcher == nil {
		return nil, fmt.Errorf("TOML backend 缺少 Fetcher")
	}
	rc, err := b.fetcher.Fetch(ctx, b.endpoint)
	if err != nil {
		return nil, fmt.Errorf("拉取 TOML manifest 失败: %w", err)
	}
	defer rc.Close()
	var m Manifest
	if err := toml.NewDecoder(rc).Decode(&m); err != nil {
		return nil, fmt.Errorf("解析 TOML manifest 失败: %w", err)
	}
	// 老 TOML 条目平台字段为空；这里不额外注入 Platform，由 Aggregator 空值视为
	// "任意平台兼容"（保持 NFR-2 向后兼容：旧 manifest 可 resolve 任意平台）。
	for i := range m.Runtimes {
		if m.Runtimes[i].ProviderFile == "" {
			m.Runtimes[i].ProviderFile = b.Source()
		}
	}
	return &m, nil
}

// -------------------- YAMLRemoteEntrypointBackend --------------------

// YAMLRemoteEntrypointBackend 从单一入口 YAML 读取索引并按索引发散拉 tool YAML。
// 入口 YAML 结构：
//
//	tools:
//	  jdk: https://example.org/providers/jdk.yaml
//	  maven: ./maven.yaml   # 相对入口 URL 的路径
//
// 若入口 YAML 未声明 tools，则回退：入口 YAML 本身即为单 tool 文档（要求入口里有 name 字段）。
type YAMLRemoteEntrypointBackend struct {
	entryURL string
	fetcher  Fetcher
}

// NewYAMLRemoteEntrypointBackend 创建 YAML Remote Entry Backend。
func NewYAMLRemoteEntrypointBackend(entryURL string, fetcher Fetcher) Backend {
	return &YAMLRemoteEntrypointBackend{entryURL: entryURL, fetcher: fetcher}
}

func (b *YAMLRemoteEntrypointBackend) Source() string {
	return "YAML " + b.entryURL
}

type entrypointIndex struct {
	Tools map[string]string `yaml:"tools"` // tool name -> URL or relative path
}

func (b *YAMLRemoteEntrypointBackend) Load(ctx context.Context) (*Manifest, error) {
	if b.entryURL == "" {
		return nil, fmt.Errorf("YAML entrypoint 为空")
	}
	if b.fetcher == nil {
		return nil, fmt.Errorf("YAML backend 缺少 Fetcher")
	}
	idxBody, err := b.fetchAll(ctx, b.entryURL)
	if err != nil {
		return nil, err
	}
	// 1) 尝试作为索引 YAML 解析。
	var idx entrypointIndex
	idxErr := yamlUnmarshal(idxBody, &idx)
	if idxErr == nil && len(idx.Tools) > 0 {
		return b.loadByIndex(ctx, idx)
	}
	// 2) 回退：入口 YAML 本身就是一个 ProviderDoc（单 tool）。
	doc, perr := ParseProviderYAML(strings.NewReader(string(idxBody)))
	if perr != nil {
		return nil, fmt.Errorf("入口 YAML 既非索引也非 provider(索引 err=%v; parse err=%w)", idxErr, perr)
	}
	name := doc.Name
	if name == "" {
		name = guessToolFromURL(b.entryURL)
	}
	key := PlatformKey(runtime.GOOS, runtime.GOARCH)
	list := FlattenProvider(doc, name, key, b.entryURL)
	return &Manifest{Runtimes: list}, nil
}

func (b *YAMLRemoteEntrypointBackend) loadByIndex(ctx context.Context, idx entrypointIndex) (*Manifest, error) {
	base := b.entryURL
	merged := Manifest{}
	tools := make([]string, 0, len(idx.Tools))
	for t := range idx.Tools {
		tools = append(tools, t)
	}
	sort.Strings(tools)
	for _, tool := range tools {
		raw := idx.Tools[tool]
		resolved := resolveURL(base, raw)
		body, err := b.fetchAll(ctx, resolved)
		if err != nil {
			return nil, fmt.Errorf("拉取 %s provider YAML 失败: %w", tool, err)
		}
		doc, perr := ParseProviderYAML(strings.NewReader(string(body)))
		if perr != nil {
			return nil, fmt.Errorf("解析 %s provider YAML 失败: %w", tool, perr)
		}
		name := doc.Name
		if name == "" {
			name = tool
		}
		key := PlatformKey(runtime.GOOS, runtime.GOARCH)
		items := FlattenProvider(doc, name, key, resolved)
		merged.Runtimes = append(merged.Runtimes, items...)
	}
	return &merged, nil
}

func (b *YAMLRemoteEntrypointBackend) fetchAll(ctx context.Context, u string) ([]byte, error) {
	rc, err := b.fetcher.Fetch(ctx, u)
	if err != nil {
		return nil, fmt.Errorf("拉取 %s 失败: %w", u, err)
	}
	defer rc.Close()
	data, rerr := io.ReadAll(rc)
	if rerr != nil {
		return nil, fmt.Errorf("读取 %s 响应失败: %w", u, rerr)
	}
	return data, nil
}

// -------------------- LocalProviderDirBackend --------------------

// LocalProviderDirBackend 扫描本地目录下所有 *.yaml 并按文件名（去 .yaml/.yml）作为 tool
// 解析（doc.Name 若非空则以 doc.Name 覆盖，支持 YAML 内显式改名）。
// 每个 YAML 用当前运行平台执行 FlattenProvider（仅返回本机可用条目，避免聚合时出现不可用条目）。
type LocalProviderDirBackend struct {
	dir string
}

// NewLocalProviderDirBackend 创建本地 provider 目录 Backend。
// dir 允许绝对/相对路径；调用方传入前应做 filepath.Abs。
func NewLocalProviderDirBackend(dir string) Backend {
	return &LocalProviderDirBackend{dir: dir}
}

func (b *LocalProviderDirBackend) Source() string {
	return "DIR " + b.dir
}

func (b *LocalProviderDirBackend) Load(ctx context.Context) (*Manifest, error) {
	_ = ctx
	if b.dir == "" {
		return nil, fmt.Errorf("本地 provider 目录为空")
	}
	entries, err := os.ReadDir(b.dir)
	if err != nil {
		if os.IsNotExist(err) {
			// 目录不存在返回空清单 + 警告？统一按空清单（幂等 + 不破坏增量）更好。
			return &Manifest{}, nil
		}
		return nil, fmt.Errorf("读取 provider 目录 %s 失败: %w", b.dir, err)
	}
	key := PlatformKey(runtime.GOOS, runtime.GOARCH)
	out := Manifest{}
	// 稳定顺序：按文件名排序。
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		lower := strings.ToLower(name)
		if !strings.HasSuffix(lower, ".yaml") && !strings.HasSuffix(lower, ".yml") {
			continue
		}
		full := filepath.Join(b.dir, name)
		f, oerr := os.Open(full)
		if oerr != nil {
			return nil, fmt.Errorf("打开 provider 文件 %s 失败: %w", full, oerr)
		}
		doc, perr := ParseProviderYAML(f)
		f.Close()
		if perr != nil {
			return nil, fmt.Errorf("解析 %s 失败: %w", full, perr)
		}
		tool := doc.Name
		if tool == "" {
			tool = strings.TrimSuffix(name, filepath.Ext(name))
		}
		list := FlattenProvider(doc, tool, key, full)
		out.Runtimes = append(out.Runtimes, list...)
	}
	return &out, nil
}

// -------------------- AggregatorClient --------------------

// AggregatorClient 聚合多个 Backend，按 (Tool, Version, Platform) 三元组合并并冲突检测。
// 空 Platform 视为"通配"（老 TOML 条目）：通配条目与同 (Tool,Version) 的任何 Platform
// 同时出现时，优先保留 Platform 具体条目、通配条目被忽略（不视为冲突）。
type AggregatorClient struct {
	backends []Backend
}

// NewAggregatorClient 构造聚合 Client。backends 顺序决定来源先后：先出现的来源在
// resolve 多平台 fallback 时稍优先（当前版本冲突严格不允许共存，顺序仅影响报错信息）。
func NewAggregatorClient(backends ...Backend) Client {
	return &AggregatorClient{backends: backends}
}

// Conflict 描述 (Tool,Version,Platform) 相同的两个冲突条目及其来源。
type Conflict struct {
	Tool     string
	Version  string
	Platform string
	SourceA  string
	SourceB  string
	URLA     string
	URLB     string
}

// AggregateError 聚合 Fetch 期间的冲突集合，信息与 phase7 归一化冲突风格一致。
type AggregateError struct {
	Conflicts []Conflict
}

func (e *AggregateError) Error() string {
	if e == nil || len(e.Conflicts) == 0 {
		return "registry 聚合错误"
	}
	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("规范化版本冲突（%d 条）：请保留其中一个版本后重试\n", len(e.Conflicts)))
	for _, c := range e.Conflicts {
		plat := c.Platform
		if plat == "" {
			plat = "<any>"
		}
		fmt.Fprintf(&sb, "  - %s@%s platform=%s 由 %q (URL %s) 与 %q (URL %s) 同时提供\n",
			c.Tool, c.Version, plat, c.SourceA, c.URLA, c.SourceB, c.URLB)
	}
	return sb.String()
}

// tripleKey = (Tool, Version, Platform)
type tripleKey struct {
	Tool, Version, Platform string
}

// Fetch 聚合所有 backend；若 (Tool, Version, Platform) 三元组重复且 URL 不同则报错。
// 老 TOML 通配 Platform="" 条目若与具体 Platform=xxx 同工具同版本共存，不会冲突，
// 且具体条目覆盖通配（通配保留，Resolve 在平台过滤时会自动优先具体条目）。
func (a *AggregatorClient) Fetch(ctx context.Context) (*Manifest, error) {
	type entry struct {
		rv       RuntimeVersion
		source   string
		priority int
	}
	byTriple := map[tripleKey][]entry{}
	// 尽力而为：单个 backend 拉取失败（网络超时/镜像不可用等）只跳过并收集警告，
	// 不拖垮整个清单（如 rust 查询不应被 go.dev 超时阻塞）。全部失败才报错。
	var backendWarnings []string
	for _, be := range a.backends {
		m, err := be.Load(ctx)
		if err != nil {
			backendWarnings = append(backendWarnings, fmt.Sprintf("%s: %v", be.Source(), err))
			continue
		}
		src := be.Source()
		prio := 0
		if pb, ok := be.(PriorityBackend); ok {
			prio = pb.Priority()
		}
		for i := range m.Runtimes {
			rv := m.Runtimes[i]
			if rv.ProviderFile == "" {
				rv.ProviderFile = src
			}
			k := tripleKey{Tool: rv.Tool, Version: rv.Version, Platform: rv.Platform}
			byTriple[k] = append(byTriple[k], entry{rv: rv, source: src, priority: prio})
		}
	}
	if len(byTriple) == 0 && len(backendWarnings) > 0 {
		return nil, fmt.Errorf("所有 backend 加载失败: %s", strings.Join(backendWarnings, "; "))
	}

	// 冲突处理：同三元组下 URL 一致（归一化后）视为同源重复，保留任一条；
	// URL 不同时按来源优先级处理——实现 PriorityBackend 的实时源（Oracle 等，Priority=10）
	// 覆盖静态 YAML/TOML/本地 provider（Priority=0），不报错；
	// 仅当同一最高优先级组内仍存在多个不同 URL 时才报冲突（如两个本地 YAML 撞车）。
	var conflicts []Conflict
	for k, list := range byTriple {
		if len(list) < 2 {
			continue
		}
		maxPrio := 0
		for _, e := range list {
			if e.priority > maxPrio {
				maxPrio = e.priority
			}
		}
		hi := make([]entry, 0, len(list))
		for _, e := range list {
			if e.priority == maxPrio {
				hi = append(hi, e)
			}
		}
		// 高优先组内按 URL 去重（相同 URL 的镜像重复合并）。
		seen := map[string]bool{}
		best := make([]entry, 0, len(hi))
		for _, e := range hi {
			u := normalizeURLForCompare(e.rv.URL)
			if seen[u] {
				continue
			}
			seen[u] = true
			best = append(best, e)
		}
		if len(best) > 1 {
			// 同一优先级内多个不同 URL —— 真实冲突，报错。
			conflicts = append(conflicts, Conflict{
				Tool:     k.Tool,
				Version:  k.Version,
				Platform: k.Platform,
				SourceA:  best[0].source,
				URLA:     best[0].rv.URL,
				SourceB:  best[1].source,
				URLB:     best[1].rv.URL,
			})
			continue
		}
		byTriple[k] = best
	}
	if len(conflicts) > 0 {
		return nil, &AggregateError{Conflicts: conflicts}
	}

	// 组装最终 Manifest（保持稳定顺序：Tool -> Version -> Platform 字典序）。
	all := make([]RuntimeVersion, 0, len(byTriple))
	for _, list := range byTriple {
		all = append(all, list[0].rv)
	}
	sort.Slice(all, func(i, j int) bool {
		if all[i].Tool != all[j].Tool {
			return all[i].Tool < all[j].Tool
		}
		if all[i].Version != all[j].Version {
			return compareVersion(all[i].Version, all[j].Version) > 0 // 新版在前
		}
		return all[i].Platform < all[j].Platform
	})
	return &Manifest{Runtimes: all}, nil
}

// Resolve 查找 tool@version。匹配优先级：
//  1. 精确版本（Version == version）
//  2. 分段点前缀匹配 + 取版本号最高者（如 maven@3 → 3.9.16，不匹配 30）
//
// 平台匹配优先级（每一级版本挑选时都执行）：
//  1. 本平台（runtime.GOOS/GOARCH 生成 key）具体条目
//  2. Platform 空（老 TOML 通配条目）
//     都不存在 → 错误。

// FetchForTool 返回仅含指定 tool 的 Manifest，用于 search/install 按工具按需加载。
// 相比 Fetch（全量聚合所有 backend），单工具查询只加载可能提供该工具的 backend：
//   - LocalProviderDirBackend：本地目录读取开销小，始终加载（无法预先知道内容）；
//   - TOML/YAML 远程与实时源：携带工具的 backend 才会加载，跳过无关远程源，
//     避免 search node/go 时被 uv 的 github.com API 或其它不可达源拖慢。
//
// 冲突与优先级语义与 Fetch 完全一致；tool 不存在时返回空 Manifest（而非错误）。
func (a *AggregatorClient) FetchForTool(ctx context.Context, tool string) (*Manifest, error) {
	tool = strings.TrimSpace(strings.ToLower(tool))
	if tool == "" {
		return a.Fetch(ctx)
	}
	type entry struct {
		rv       RuntimeVersion
		source   string
		priority int
	}
	byTriple := map[tripleKey][]entry{}
	var backendWarnings []string
	for _, be := range a.backends {
		// 远程/实时 backend 只有工具名匹配时才加载；本地目录始终加载。
		if !backendMayProvide(be, tool) {
			continue
		}
		m, err := be.Load(ctx)
		if err != nil {
			backendWarnings = append(backendWarnings, fmt.Sprintf("%s: %v", be.Source(), err))
			continue
		}
		src := be.Source()
		prio := 0
		if pb, ok := be.(PriorityBackend); ok {
			prio = pb.Priority()
		}
		for i := range m.Runtimes {
			rv := m.Runtimes[i]
			if rv.Tool != tool {
				continue
			}
			if rv.ProviderFile == "" {
				rv.ProviderFile = src
			}
			k := tripleKey{Tool: rv.Tool, Version: rv.Version, Platform: rv.Platform}
			byTriple[k] = append(byTriple[k], entry{rv: rv, source: src, priority: prio})
		}
	}
	if len(byTriple) == 0 && len(backendWarnings) > 0 {
		return nil, fmt.Errorf("所有 backend 加载失败: %s", strings.Join(backendWarnings, "; "))
	}
	// 与 Fetch 相同的冲突处理：同一三元组内 URL 相同视为同源重复；
	// URL 不同且优先级相同才报冲突；高优先级（实时源）覆盖低优先级（静态）。
	var conflicts []Conflict
	for k, list := range byTriple {
		if len(list) < 2 {
			continue
		}
		maxPrio := 0
		for _, e := range list {
			if e.priority > maxPrio {
				maxPrio = e.priority
			}
		}
		hi := make([]entry, 0, len(list))
		for _, e := range list {
			if e.priority == maxPrio {
				hi = append(hi, e)
			}
		}
		seen := map[string]bool{}
		best := make([]entry, 0, len(hi))
		for _, e := range hi {
			u := normalizeURLForCompare(e.rv.URL)
			if seen[u] {
				continue
			}
			seen[u] = true
			best = append(best, e)
		}
		if len(best) > 1 {
			conflicts = append(conflicts, Conflict{
				Tool:     k.Tool,
				Version:  k.Version,
				Platform: k.Platform,
				SourceA:  best[0].source,
				URLA:     best[0].rv.URL,
				SourceB:  best[1].source,
				URLB:     best[1].rv.URL,
			})
			continue
		}
		byTriple[k] = best
	}
	if len(conflicts) > 0 {
		return nil, &AggregateError{Conflicts: conflicts}
	}
	all := make([]RuntimeVersion, 0, len(byTriple))
	for _, list := range byTriple {
		all = append(all, list[0].rv)
	}
	sort.Slice(all, func(i, j int) bool {
		if all[i].Version != all[j].Version {
			return compareVersion(all[i].Version, all[j].Version) > 0
		}
		return all[i].Platform < all[j].Platform
	})
	return &Manifest{Runtimes: all}, nil
}

// backendMayProvide 判断 backend 是否可能产出指定 tool：
//   - 本地目录 / TOML / YAML 远程 backend 无法预先知道内容，始终加载；
//   - 实时源（RuntimeBackend / Adoptium / Oracle）按工具名精确匹配，跳过无关源。
func backendMayProvide(be Backend, tool string) bool {
	switch b := be.(type) {
	case *LocalProviderDirBackend, *TOMLRemoteBackend, *YAMLRemoteEntrypointBackend:
		return true
	case *RuntimeBackend:
		return strings.EqualFold(b.tool, tool)
	case *AdoptiumBackend, *OracleBackend:
		return strings.EqualFold(tool, "jdk")
	case *URLRewriteBackend:
		// 解包后按内层 Backend 判断，避免实时源被保守加载导致无关工具请求拖慢/超时
		return backendMayProvide(b.inner, tool)
	case *MavenBackend:
		return strings.EqualFold(tool, "maven")
	}
	// 未知类型（未来新增 backend）保守加载，避免漏掉条目。
	return true
}
func (a *AggregatorClient) Resolve(ctx context.Context, tool, version string) (*RuntimeVersion, error) {
	m, err := a.FetchForTool(ctx, tool)
	if err != nil {
		return nil, err
	}
	key := PlatformKey(runtime.GOOS, runtime.GOARCH)
	candidates := make([]RuntimeVersion, 0, len(m.Runtimes))
	for _, rv := range m.Runtimes {
		if rv.Tool == tool {
			candidates = append(candidates, rv)
		}
	}
	rv, _, found := pickBestMatch(candidates, version, key)
	if !found {
		return nil, fmt.Errorf("manifest 中未找到 %s@%s (当前平台 %s)", tool, version, key)
	}
	return rv, nil
}

// LatestVersions 返回 tool 所有版本（去重），按降序排序。
// 版本匹配忽略 Platform（即：只要 tool@version 在某平台存在就算收录）。
func (a *AggregatorClient) LatestVersions(ctx context.Context, tool string) ([]string, error) {
	m, err := a.FetchForTool(ctx, tool)
	if err != nil {
		return nil, err
	}
	seen := map[string]struct{}{}
	var out []string
	for _, rv := range m.Runtimes {
		if rv.Tool != tool {
			continue
		}
		if _, ok := seen[rv.Version]; ok {
			continue
		}
		seen[rv.Version] = struct{}{}
		out = append(out, rv.Version)
	}
	sort.Slice(out, func(i, j int) bool {
		return compareVersion(out[i], out[j]) > 0
	})
	return out, nil
}

// -------------------- NewClientFromConfig --------------------

// NewClientFromConfig 依据 config 中 Registry 字段组装 AggregatorClient。
// 顺序：
//  1. cfg.Registry.URL 非空 → TOMLRemoteBackend（legacy 兼容）
//  2. cfg.Registry.EntrypointYAML 非空 → YAMLRemoteEntrypointBackend
//  3. cfg.Registry.ProviderPaths[i]：
//     - "http://" 或 "https://" 开头 → YAMLRemoteEntrypointBackend
//     - "file://" 前缀 → fileURLToPath 转为本地目录 → LocalProviderDirBackend
//     - 其他本地路径（相对/绝对）→ LocalProviderDirBackend，相对路径基于 baseDir 解析。
//
// baseDir 一般传 ~/.dvm 根，用于把相对 provider_paths 解析为绝对路径。
// fetcher 可为 nil（仅当所有 backend 都非 remote 时没问题；否则 fetcher=nil 会在 Load 时报错）。
func NewClientFromConfig(cfg *config.Config, baseDir string, fetcher Fetcher) Client {
	backends := []Backend{}
	if cfg != nil {
		if strings.TrimSpace(cfg.Registry.URL) != "" {
			backends = append(backends, NewTOMLRemoteBackend(strings.TrimSpace(cfg.Registry.URL), fetcher))
		}
		if strings.TrimSpace(cfg.Registry.EntrypointYAML) != "" {
			backends = append(backends, NewYAMLRemoteEntrypointBackend(strings.TrimSpace(cfg.Registry.EntrypointYAML), fetcher))
		}
		if strings.TrimSpace(cfg.Registry.JDKAPI) != "" {
			if strings.EqualFold(cfg.Registry.JDKDownload, "oracle") {
				backends = append(backends, NewOracleBackend(""))
			} else {
				backends = append(backends, NewAdoptiumBackend(cfg.Registry.JDKAPI, cfg.Registry.JDKDownload, fetcher).WithMirrors(MergePresetMirrors(cfg.Registry.JDKMirrors)))
			}
		}
		// 多工具实时源：node/go/python/rust（registry.runtime_api[tool] 配置官方 API 入口）。
		// 下载源选择 runtime_download[tool] 支持 official / 镜像名 / 完整镜像基地址。
		for _, tool := range []string{"node", "go", "python", "rust", "php", "pip", "yarn", "pnpm", "uv"} {
			api := strings.TrimSpace(cfg.Registry.RuntimeAPI[tool])
			// 用户选了下载源（runtime_download）但未配 API 时，用内置官方基地址兜底，
			// 使“选源后即可查询实时版本”。
			if api == "" && strings.TrimSpace(cfg.Registry.RuntimeDownload[tool]) != "" {
				api = RuntimeOfficialAPIs[tool]
			}
			if api != "" {
				runtimeMirrors := MergeRuntimePresetMirrors(cfg.Registry.RuntimeMirrors)
				backends = append(backends, NewRuntimeBackend(tool, api, cfg.Registry.RuntimeDownload[tool], fetcher).WithMirrors(runtimeMirrors))
			}
		}
		for _, raw := range cfg.Registry.ProviderPaths {
			p := strings.TrimSpace(raw)
			if p == "" {
				continue
			}
			switch {
			case strings.HasPrefix(p, "http://") || strings.HasPrefix(p, "https://"):
				backends = append(backends, NewYAMLRemoteEntrypointBackend(p, fetcher))
			case strings.HasPrefix(p, "file://"):
				abs := absPath(baseDir, fileURLToPath(p))
				backends = append(backends, NewLocalProviderDirBackend(abs))
			default:
				abs := absPath(baseDir, p)
				backends = append(backends, NewLocalProviderDirBackend(abs))
			}
		}
	}
	// maven：动态版本源（从所选下载源目录列表发现全部版本），优先于静态 maven.yaml；
	// 静态 provider 仍保留为离线兜底，选了镜像时由 URLRewriteBackend 重写其官方地址。
	if cfg != nil {
		if base := runtimeDownloadBase(cfg, "maven"); base != "" {
			for i := range backends {
				backends[i] = NewURLRewriteBackend(backends[i], "maven", base)
			}
		}
		mavenAPI := strings.TrimSpace(cfg.Registry.RuntimeAPI["maven"])
		if mavenAPI == "" && strings.TrimSpace(cfg.Registry.RuntimeDownload["maven"]) != "" {
			mavenAPI = RuntimeOfficialAPIs["maven"]
		}
		if mavenAPI != "" {
			backends = append(backends,
				NewMavenBackend(mavenAPI, cfg.Registry.RuntimeDownload["maven"], fetcher).
					WithMirrors(MergeRuntimePresetMirrors(cfg.Registry.RuntimeMirrors)))
		}
	}
	return NewAggregatorClient(backends...)
}

// runtimeDownloadBase 返回某工具 runtime_download 配置对应的镜像基地址；
// 未配置 / official / 非法镜像名返回空串。
func runtimeDownloadBase(cfg *config.Config, tool string) string {
	cur := strings.TrimSpace(cfg.Registry.RuntimeDownload[tool])
	if cur == "" || strings.EqualFold(cur, "official") {
		return ""
	}
	if strings.HasPrefix(cur, "http://") || strings.HasPrefix(cur, "https://") {
		return cur
	}
	mirrors := MergeRuntimePresetMirrors(cfg.Registry.RuntimeMirrors)
	if base, ok := mirrors[tool+":"+cur]; ok {
		return base
	}
	return ""
}

// -------------------- helpers --------------------

// yamlUnmarshal 是 yaml.v3 的一个薄封装，便于在 Load 错误里复用。
func yamlUnmarshal(data []byte, out any) error {
	return yaml.Unmarshal(data, out)
}

// normalizeURLForCompare 在冲突检测中做比对前归一：去末尾 /、大小写 insensitive。
// 若未来需要支持 mirror URL 等价，可在这里扩展。
func normalizeURLForCompare(u string) string {
	return strings.ToLower(strings.TrimRight(strings.TrimSpace(u), "/"))
}

// fileURLToPath 把 file:// URL 转成本地文件系统路径。
// 兼容常见形式：
//   - file:///C:/path（Windows 标准 file URL，URL Path 为 "/C:/path"，需去掉前导 "/"）
//   - file://C:\path（Windows 反斜杠非标准形式；url.Parse 失败时兜底去掉前缀）
//   - file:///opt/dvm/registry（Unix 绝对路径）
//   - file://server/share/path（UNC 形式 → \\server\share\path）
//
// 修复背景：file:///G:/path 若仅 TrimPrefix("file://") 会得到 "/G:/path"，
// 在 Windows 上 filepath.IsAbs 判定其为相对路径，导致误拼到 ~/.dvm 下。
func fileURLToPath(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		// url.Parse 失败（如反斜杠形式）：退化为去掉前缀，由 absPath 归一。
		return strings.TrimPrefix(raw, "file://")
	}
	p := u.Path
	if u.Host != "" && u.Host != "localhost" {
		// UNC：file://server/share → \\server\share。
		return filepath.FromSlash("//" + u.Host + p)
	}
	if runtime.GOOS == "windows" {
		p = strings.TrimPrefix(p, "/")
	}
	return filepath.FromSlash(p)
}

// absPath 根据 baseDir 把 p 转为绝对路径；p 已是绝对路径则直接 Clean 返回。
// filepath.Abs 会在 Windows 上正确处理盘符。baseDir 空则回退到当前工作目录。
func absPath(baseDir, p string) string {
	if filepath.IsAbs(p) {
		return filepath.Clean(p)
	}
	root := baseDir
	if root == "" {
		if wd, err := os.Getwd(); err == nil {
			root = wd
		}
	}
	if root == "" {
		return filepath.Clean(p)
	}
	return filepath.Clean(filepath.Join(root, p))
}

// resolveURL 把 (base, ref) 解析为绝对 URL；若 ref 已是 http(s) 绝对 URL 则直接返回。
// 远端入口索引里的 "./maven.yaml" 使用标准 url.Parse 做相对解析。
func resolveURL(base, ref string) string {
	ref = strings.TrimSpace(ref)
	if strings.HasPrefix(ref, "http://") || strings.HasPrefix(ref, "https://") {
		return ref
	}
	b, err := url.Parse(base)
	if err != nil {
		return ref // base 非法：退化返回原引用
	}
	r, err := url.Parse(ref)
	if err != nil {
		return ref
	}
	return b.ResolveReference(r).String()
}

// guessToolFromURL 从远端 URL 文件名推断 tool 名；失败返回空（上层会再兜底）。
func guessToolFromURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	name := filepath.Base(u.Path)
	name = strings.TrimSuffix(name, filepath.Ext(name))
	name = strings.TrimSuffix(name, filepath.Ext(name)) // 去 .tar.gz 两次
	return name
}
