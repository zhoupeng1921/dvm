package registry

import (
	"context"
	"fmt"
	"io"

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
