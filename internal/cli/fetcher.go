package cli

import (
	"context"
	"fmt"
	"io"
	"net/http"

	"gitee.com/zhoushouyi/dvm/internal/downloader"
)

// stdHTTPFetcher 实现 registry.Fetcher，基于 net/http 标准客户端。
// 仅此文件依赖 net/http，CLI 其他文件不直接 import net/http。
type stdHTTPFetcher struct {
	client *http.Client
}

// newStdHTTPFetcher 创建基于标准库的 registry.Fetcher。
func newStdHTTPFetcher() *stdHTTPFetcher {
	return &stdHTTPFetcher{client: http.DefaultClient}
}

// Fetch 拉取 url 内容流。调用方负责关闭返回的 ReadCloser。
// 非 2xx 状态视为错误。
func (f *stdHTTPFetcher) Fetch(ctx context.Context, url string) (io.ReadCloser, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, fmt.Errorf("构造请求失败: %w", err)
	}
	req.Header.Set("User-Agent", downloader.DefaultUserAgent)
	resp, err := f.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("拉取 manifest 失败: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		resp.Body.Close()
		return nil, fmt.Errorf("拉取 manifest 失败: HTTP %d", resp.StatusCode)
	}
	return resp.Body, nil
}
