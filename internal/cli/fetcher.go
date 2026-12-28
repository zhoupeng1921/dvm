package cli

import (
	"gitee.com/zhoushouyi/dvm/internal/app"
	"gitee.com/zhoushouyi/dvm/internal/registry"
)

// newStdHTTPFetcher 返回基于标准库的 registry.Fetcher。
// 实现已下沉到 internal/app（dvm ui 与 CLI 共用同一份 HTTP 拉取逻辑），
// 这里仅保留 CLI 侧的构造入口，避免各处改动。
func newStdHTTPFetcher() registry.Fetcher {
	return app.NewHTTPFetcher()
}
