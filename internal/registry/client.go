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
func (c *httpClient) Resolve(ctx context.Context, tool, version string) (*RuntimeVersion, error) {
	m, err := c.Fetch(ctx)
	if err != nil {
		return nil, err
	}
	for i := range m.Runtimes {
		rv := &m.Runtimes[i]
		if rv.Tool == tool && rv.Version == version {
			return rv, nil
		}
	}
	return nil, fmt.Errorf("manifest 中未找到 %s@%s", tool, version)
}

// LatestVersions 按降序返回 tool 的所有版本。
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

// compareVersion 按语义分段数值比较两个版本字符串。
// 返回值：a > b → +1；a < b → -1；相等 → 0。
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
