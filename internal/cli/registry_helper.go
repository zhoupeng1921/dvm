package cli

import (
	"gitee.com/zhoushouyi/dvm/internal/app"
	"gitee.com/zhoushouyi/dvm/internal/config"
	"gitee.com/zhoushouyi/dvm/internal/registry"
	"gitee.com/zhoushouyi/dvm/internal/system"
)

// buildRegistryClient 根据 cfg 与 DVM 根路径构建 AggregatorClient。
// cfg 允许为 nil（退回 DefaultConfig），便于 prune/use 等在 config.toml 缺失时也保持可用。
// 实际实现在 internal/app（CLI 与 Web UI 共用），这里只做 CLI 侧入口保留。
func buildRegistryClient(cfg *config.Config, p system.DvmPaths, fetcher registry.Fetcher) registry.Client {
	return app.NewRegistryClient(cfg, p, fetcher)
}
