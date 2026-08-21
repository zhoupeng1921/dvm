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
type RegistryConfig struct {
	URL string
}

// DefaultConfig 返回 DVM 默认配置。
// 各子目录名为相对路径，绝不包含平台特定的分隔符或绝对路径。
// Registry.URL 留空，绝不硬编码下载源（规则 8）。
func DefaultConfig() *Config {
	return &Config{
		Paths: PathsConfig{
			Runtimes: "runtimes",
			Shims:    "shims",
			Cache:    "cache",
		},
		Registry: RegistryConfig{
			URL: "",
		},
	}
}
