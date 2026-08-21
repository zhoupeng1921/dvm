// Package downloader 提供 HTTP 下载与 sha256 校验抽象。
//
// 所有下载 URL 均由调用方传入（来自 registry manifest 运行时数据），
// 本包绝不硬编码任何 URL（AI_RULES 规则 8）。
package downloader

import (
	"context"
	"net/http"
)

// HTTPClient 抽象 HTTP GET，便于测试注入 httptest 服务器。
// 接口接受 ctx 以支持取消与超时。
type HTTPClient interface {
	Get(ctx context.Context, url string) (*http.Response, error)
}

// httpStdClient 包装 net/http 标准客户端。
type httpStdClient struct {
	client *http.Client
}

// NewHTTPClient 返回基于标准库的 HTTPClient。
func NewHTTPClient() HTTPClient {
	return &httpStdClient{client: http.DefaultClient}
}

// Get 用 ctx 构造请求并委托到底层 http.Client。
func (c *httpStdClient) Get(ctx context.Context, url string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	return c.client.Do(req)
}
