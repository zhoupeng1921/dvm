package cli

import (
	"gitee.com/zhoushouyi/dvm/internal/config"
	"gitee.com/zhoushouyi/dvm/internal/registry"
	"gitee.com/zhoushouyi/dvm/internal/system"
)

// buildRegistryClient 根据 cfg 与 DVM 根路径构建 AggregatorClient。
// cfg 允许为 nil（退回 DefaultConfig），便于 prune/use 等在 config.toml 缺失时也保持可用。
// baseDir 使用 p.Root（~/.dvm），用于解析 provider_paths 中的相对路径。
func buildRegistryClient(cfg *config.Config, p system.DvmPaths, fetcher registry.Fetcher) registry.Client {
	if cfg == nil {
		cfg = config.DefaultConfig()
	}
	baseDir := p.Root
	if baseDir == "" {
		// 兜底：极端情况下 Root 为空，则使用当前工作目录语义不成立；
		// 仍传空串让 NewClientFromConfig 正常组合（远程 backend 完全不依赖 baseDir）。
		baseDir = ""
	}
	if fetcher == nil {
		fetcher = newStdHTTPFetcher()
	}
	return registry.NewClientFromConfig(cfg, baseDir, fetcher)
}
