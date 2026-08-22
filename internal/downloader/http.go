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

// DefaultUserAgent 是 DVM 发起的 HTTP 请求统一 User-Agent。
// TUNA 等国内镜像会拒绝 Go 默认的 "Go-http-client/1.1"（返回 403），
// 因此所有 HTTP 出口（下载器 + registry fetcher）必须设置此 UA。
const DefaultUserAgent = "DVM/0.1.0 (+https://gitee.com/zhoushouyi/dvm) curl/8"

// Get 用 ctx 构造请求（带统一 User-Agent）并委托到底层 http.Client。
func (c *httpStdClient) Get(ctx context.Context, url string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", DefaultUserAgent)
	return c.client.Do(req)
}
