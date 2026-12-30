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
	URL            string
	ProviderPaths  []string `toml:"provider_paths" json:"provider_paths"`
	EntrypointYAML string   `toml:"entrypoint_yaml" json:"entrypoint_yaml"`
	// JDKAPI 是 Adoptium 实时 JDK 元数据 API 基地址（如 https://example.invalid/adoptium-api）。
	// 留空表示未启用实时 JDK 源；地址由用户显式配置，符合规则 8。
	JDKAPI string `toml:"jdk_api" json:"jdk_api"`
	// JDKDownload 是 JDK 下载源选择："" / "official"（API 返回的官方地址）、
	// 或任意镜像基地址（需遵循 Adoptium archive 目录布局，由用户完整填写）。
	JDKDownload string `toml:"jdk_download" json:"jdk_download"`
	// JDKMirrors 是 JDK 镜像表：名字 -> 镜像基地址（Adoptium archive 布局）。
	// 内置预设有 aliyun / tuna / huaweicloud 等，可由用户覆盖；规则 8：地址全部来自配置。
	JDKMirrors map[string]string `toml:"jdk_mirrors" json:"jdk_mirrors"`

	// RuntimeAPI 是各工具实时源的官方元数据基地址：tool -> base（留空表示未启用）。
	// 例如：node->https://nodejs.org/dist, go->https://go.dev/dl,
	// python->https://www.python.org/ftp/python, rust->https://static.rust-lang.org/dist
	RuntimeAPI map[string]string `toml:"runtime_api" json:"runtime_api"`
	// RuntimeDownload 是各工具下载源选择：tool -> "official" / 镜像名 / 完整镜像基地址。
	RuntimeDownload map[string]string `toml:"runtime_download" json:"runtime_download"`
	// RuntimeMirrors 是各工具镜像表（扁平）："tool:mirror" -> 镜像基地址。
	// 内置预设（如 tuna:go / tuna:node 等）自动合并，同名自定义覆盖。
	RuntimeMirrors map[string]string `toml:"runtime_mirrors" json:"runtime_mirrors"`

	// SelfUpdateURL 是 `dvm self-update` 的发布清单地址（dist/latest.json）。
	// 可在 config.toml 中覆盖（例如指向自建镜像或内网地址）。
	SelfUpdateURL string `toml:"self_update_url" json:"self_update_url"`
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
			URL: "",
			// 默认 provider：~/.dvm/registry（init 时创建，数据可为空占位）。
			ProviderPaths:  []string{"registry"},
			EntrypointYAML: "",
			// 默认实时源（开箱即用，可被用户覆盖；写入 config.toml 后为外部可配置数据源）。
			JDKAPI:      "https://api.adoptium.net",
			JDKDownload: "",
			JDKMirrors:  map[string]string{},
			RuntimeAPI: map[string]string{
				"node":   "https://nodejs.org/dist",
				"go":     "https://go.dev/dl",
				"python": "https://www.python.org/ftp/python",
				"rust":   "https://static.rust-lang.org/dist",
				"yarn":   "https://registry.npmjs.org",
				"pnpm":   "https://registry.npmjs.org",
				"uv":     "https://api.github.com/repos/astral-sh/uv/releases",
				"php":    "https://downloads.php.net/~windows",
				"pip":    "https://pypi.org/pypi",
				"maven":  "https://dlcdn.apache.org",
			},
			RuntimeDownload: map[string]string{
				"uv": "gh-proxy",
			},
			RuntimeMirrors: map[string]string{},
			// DVM 自身的发布清单（仅描述 dvm 新版本 zip 的地址与校验和，由 package.ps1 生成）。
			SelfUpdateURL: "https://gitee.com/zhoushouyi/dvm/raw/master/dist/latest.json",
		},
	}
}
