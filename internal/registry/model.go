// Package registry 提供 DVM 远程 manifest 解析抽象。
//
// registry endpoint 是一个返回 TOML manifest 的 HTTP 端点（URL 由用户通过
// config.toml 显式配置，绝不硬编码，符合 AI_RULES 规则 8）。
// manifest 列出所有可安装的 tool@version 及其下载元数据（URL/SHA256/Archive）。
//
// 所有下载 URL 均来自 manifest 运行时数据，非代码常量。
package registry

// RuntimeVersion 描述一个可安装运行时版本的元数据。
type RuntimeVersion struct {
	Tool    string `toml:"tool" json:"tool"`
	Version string `toml:"version" json:"version"`
	// URL 是该版本的下载地址，来自远程 manifest（规则 8）。
	URL     string `toml:"url" json:"url"`
	SHA256  string `toml:"sha256" json:"sha256"`
	// Archive 取值 "zip" 或 "tar.gz"。
	Archive string `toml:"archive" json:"archive"`
}

// Manifest 是 registry endpoint 返回的完整清单。
type Manifest struct {
	Runtimes []RuntimeVersion `toml:"runtimes" json:"runtimes"`
}
