// Package config 定义 DVM 配置的数据模型与读写抽象。
//
// 配置文件为 TOML 格式，位于 ~/.dvm/config.toml。
// 路径相关字段存储相对路径（相对于 ~/.dvm 根目录），由调用方拼绝对路径，
// 以保证跨平台兼容且不硬编码绝对路径。
package config

// Config 是 DVM 配置的内存表示。
type Config struct {
	Paths    PathsConfig
	Registry RegistryConfig
}

// PathsConfig 是路径相关配置，存储相对路径（相对于 ~/.dvm 根目录）。
type PathsConfig struct {
	Runtimes string
	Shims    string
	Cache    string
}

// RegistryConfig 是 registry endpoint 相关配置。
// URL 留空表示未配置；规则 8 要求下载地址不硬编码，
// 因此 DefaultConfig 中 URL 必须为空，由用户显式设置。
//
// Phase 2.1 扩展：
//
//	ProviderPaths: 本地 YAML provider 目录或远端 YAML 入口 URL 列表。
//	               每项可以是相对路径、绝对路径、file:/// 前缀的本地目录，
//	               也可以是 http(s):// 指向的远端入口 YAML。
//	EntrypointYAML: 远端单一 YAML 入口 URL（仅保留一项时的便捷字段，效果等价
//	                于在 ProviderPaths 中追加一次）。
type RegistryConfig struct {
	URL             string
	ProviderPaths   []string `toml:"provider_paths" json:"provider_paths"`
	EntrypointYAML  string   `toml:"entrypoint_yaml" json:"entrypoint_yaml"`
}

// DefaultConfig 返回 DVM 默认配置。
// 各子目录名为相对路径，绝不包含平台特定的分隔符或绝对路径。
// Registry.URL / ProviderPaths / EntrypointYAML 都留空，绝不硬编码下载源（规则 8）。
func DefaultConfig() *Config {
	return &Config{
		Paths: PathsConfig{
			Runtimes: "runtimes",
			Shims:    "shims",
			Cache:    "cache",
		},
		Registry: RegistryConfig{
			URL:            "",
			ProviderPaths:  []string{},
			EntrypointYAML: "",
		},
	}
}
