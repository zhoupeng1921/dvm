package registry

import (
	"context"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"

	"github.com/pelletier/go-toml/v2"
)

// Fetcher 抽象 HTTP GET，便于测试注入 httptest 服务器。
// 接口优先设计（AI_RULES Coding Style）。
type Fetcher interface {
	// Fetch 返回 endpoint URL 的内容流。
	// 调用方负责关闭返回的 io.ReadCloser。
	Fetch(ctx context.Context, url string) (io.ReadCloser, error)
}

// Client 是 registry 客户端抽象。
type Client interface {
	// Fetch 下载并解析 manifest，返回完整清单。
	Fetch(ctx context.Context) (*Manifest, error)
	// Resolve 在 manifest 中查找 tool@version 元数据。
	// 未找到时返回错误。
	Resolve(ctx context.Context, tool, version string) (*RuntimeVersion, error)
	// LatestVersions 返回该 tool 在 manifest 中所有版本号列表，按"新版在前"降序排列。
	// 若 manifest 中不存在该 tool，返回空切片（而非错误）。
	LatestVersions(ctx context.Context, tool string) ([]string, error)
	FetchForTool(ctx context.Context, tool string) (*Manifest, error)
}

// httpClient 是 Client 的默认实现。
type httpClient struct {
	endpoint string // 来自 config.toml，非代码常量
	fetcher  Fetcher
}

// NewClient 创建 registry Client。
// endpoint 为 manifest URL，由调用方从 config.toml 读取后传入。
func NewClient(endpoint string, fetcher Fetcher) Client {
	return &httpClient{endpoint: endpoint, fetcher: fetcher}
}

// Fetch 下载并解析 manifest。
func (c *httpClient) Fetch(ctx context.Context) (*Manifest, error) {
	if c.endpoint == "" {
		return nil, fmt.Errorf("registry endpoint 未配置（请运行 dvm registry set <url>）")
	}
	rc, err := c.fetcher.Fetch(ctx, c.endpoint)
	if err != nil {
		return nil, fmt.Errorf("拉取 manifest 失败: %w", err)
	}
	defer rc.Close()

	var m Manifest
	if err := toml.NewDecoder(rc).Decode(&m); err != nil {
		return nil, fmt.Errorf("解析 manifest 失败: %w", err)
	}
	return &m, nil
}

// Resolve 在 manifest 中查找指定 tool@version。
// 匹配优先级：
//  1. 精确版本（Version == version）
//  2. 分段点前缀匹配 + 取最高版本（如 "3" → 匹配 "3.9.16" 不匹配 "30"）
//
// 老 TOML manifest 通常不带 Platform 字段，此时空平台条目作为 wildcard 自动回退。
// 返回 ResolvedVersion：当非空且不等于请求 version 时，表示实际通过前缀解析到了具体版本，
// 调用方据此输出提示（最终安装的是精确版本号 rv.Version）。
func (c *httpClient) Resolve(ctx context.Context, tool, version string) (*RuntimeVersion, error) {
	m, err := c.Fetch(ctx)
	if err != nil {
		return nil, err
	}
	candidates := make([]RuntimeVersion, 0, len(m.Runtimes))
	for _, rv := range m.Runtimes {
		if rv.Tool == tool {
			candidates = append(candidates, rv)
		}
	}
	rv, _, found := pickBestMatch(candidates, version, "")
	if !found {
		return nil, fmt.Errorf("manifest 中未找到 %s@%s", tool, version)
	}
	return rv, nil
}

// LatestVersions 按降序返回 tool 的所有版本。
func (c *httpClient) FetchForTool(ctx context.Context, tool string) (*Manifest, error) {
	return c.Fetch(ctx)
}

func (c *httpClient) LatestVersions(ctx context.Context, tool string) ([]string, error) {
	m, err := c.Fetch(ctx)
	if err != nil {
		return nil, err
	}
	var versions []string
	seen := make(map[string]struct{})
	for _, rv := range m.Runtimes {
		if rv.Tool != tool {
			continue
		}
		if _, ok := seen[rv.Version]; ok {
			continue
		}
		seen[rv.Version] = struct{}{}
		versions = append(versions, rv.Version)
	}
	sort.Slice(versions, func(i, j int) bool {
		return compareVersion(versions[i], versions[j]) > 0
	})
	return versions, nil
}

// CompareVersion 按语义分段数值比较两个版本字符串（导出版本，供其他包复用）。
// 返回值：a > b → +1；a < b → -1；相等 → 0。
func CompareVersion(a, b string) int { return compareVersion(a, b) }

// compareVersion 返回值：a > b → +1；a < b → -1；相等 → 0。
// 比较规则：按 "." 切分段；每段优先用整数比较；段数不足的补 0。
// 非纯数字段回退到字符串字典序比较，保证对任意字符串版本均能稳定排序。
func compareVersion(a, b string) int {
	aParts := strings.Split(a, ".")
	bParts := strings.Split(b, ".")
	n := len(aParts)
	if len(bParts) > n {
		n = len(bParts)
	}
	for i := 0; i < n; i++ {
		var as, bs string
		if i < len(aParts) {
			as = aParts[i]
		}
		if i < len(bParts) {
			bs = bParts[i]
		}
		ai, aErr := strconv.Atoi(as)
		bi, bErr := strconv.Atoi(bs)
		switch {
		case aErr == nil && bErr == nil:
			if ai != bi {
				if ai > bi {
					return 1
				}
				return -1
			}
		default:
			// 任一侧非纯数字，回退字符串字典序（带空串的处理）。
			if as != bs {
				if as > bs {
					return 1
				}
				return -1
			}
		}
	}
	return 0
}

// matchVersionPrefix 报告 version 是否以 "<prefix>." 开头（分段语义），或与 prefix 完全相等。
// 例如 prefix="3" 匹配 "3"、"3.9"、"3.9.16"；不匹配 "30"、"3x"。
// prefix="3.9" 匹配 "3.9.16"、"3.9"；不匹配 "3.10"。
func matchVersionPrefix(version, prefix string) bool {
	if prefix == "" {
		return false
	}
	if version == prefix {
		return true
	}
	// 必须在分隔点上匹配，避免 "3" 匹配 "30"。
	return strings.HasPrefix(version, prefix+".")
}

// pickBestMatch 在给定（已按 tool 过滤的）RuntimeVersion 列表中按两阶段挑选最佳版本：
//
//	Priority 1: 版本号完全相等（Version == wantVersion）—— 精确匹配。
//	Priority 2: 版本前缀匹配（按分段点语义），在所有匹配中取版本号最高者。
//
// 所有候选还要按 platformFilter 做平台优先级：platformKey 精确条目 > 空平台通配条目。
//
// 返回值：若 found=false 表示没有任何匹配；否则返回（rv, matchedVersion, viaPrefix），
// 其中 viaPrefix=true 表示是通过前缀匹配解析到的具体版本，调用方用于打印提示信息。
func pickBestMatch(candidates []RuntimeVersion, wantVersion, platformKey string) (best *RuntimeVersion, viaPrefix bool, found bool) {
	// ---- Priority 1: 精确版本匹配 ----
	var exactPlatform *RuntimeVersion
	var exactFallback *RuntimeVersion
	for i := range candidates {
		rv := &candidates[i]
		if rv.Version != wantVersion {
			continue
		}
		if rv.Platform == platformKey {
			exactPlatform = rv
		} else if rv.Platform == "" && exactFallback == nil {
			exactFallback = rv
		}
	}
	if exactPlatform != nil {
		return exactPlatform, false, true
	}
	if exactFallback != nil {
		return exactFallback, false, true
	}

	// ---- Priority 2: 前缀匹配（按分段点） ----
	// 策略：按版本号降序遍历所有 prefix 命中，找到"最高版本号且组内包含本平台或通配平台"的条目。
	// 这避免了"最高版本只有 linux 条目、但下一个较低版本有 windows 条目"时被判定为无匹配的尴尬。
	prefixMatches := make([]RuntimeVersion, 0, len(candidates))
	for _, rv := range candidates {
		if matchVersionPrefix(rv.Version, wantVersion) {
			prefixMatches = append(prefixMatches, rv)
		}
	}
	if len(prefixMatches) > 0 {
		// a. 按版本降序排序（同版本的条目保持相对顺序，不影响）
		sort.SliceStable(prefixMatches, func(i, j int) bool {
			return compareVersion(prefixMatches[i].Version, prefixMatches[j].Version) > 0
		})
		// b. 从高到低，找到第一个"版本组"有 platform=platformKey 或 platform="" 的条目
		i := 0
		for i < len(prefixMatches) {
			curVer := prefixMatches[i].Version
			var platMatch *RuntimeVersion
			var emptyMatch *RuntimeVersion
			j := i
			for j < len(prefixMatches) && prefixMatches[j].Version == curVer {
				rv := &prefixMatches[j]
				if rv.Platform == platformKey {
					platMatch = rv
				} else if rv.Platform == "" && emptyMatch == nil {
					emptyMatch = rv
				}
				j++
			}
			if platMatch != nil {
				return platMatch, true, true
			}
			if emptyMatch != nil {
				return emptyMatch, true, true
			}
			i = j // 下一版本组
		}
	}
	return nil, false, false
}
