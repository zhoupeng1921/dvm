// Package registry 提供 DVM 远程 manifest 解析抽象。
//
// registry endpoint 是一个返回 TOML manifest 的 HTTP 端点（URL 由用户通过
// config.toml 显式配置，绝不硬编码，符合 AI_RULES 规则 8）。
// manifest 列出所有可安装的 tool@version 及其下载元数据（URL/SHA256/Archive）。
//
// 所有下载 URL 均来自 manifest 运行时数据，非代码常量。
package registry

import "strings"

// RuntimeVersion 描述一个可安装运行时版本的元数据。
//
// Phase 2.1 扩展字段（Platform / HashAlgo / HashHex / Home / Bin / ProviderFile）
// 由 YAML provider 解析填入；老 TOML flat 条目仅填 Tool / Version / URL / SHA256 /
// Archive。为保持 NFR-2 兼容，SHA256 字段不删，installer 在 hash 选择时按
// HashHex 优先、SHA256 回退的双通道处理。
type RuntimeVersion struct {
	Tool    string `toml:"tool" json:"tool" yaml:"-"`
	Version string `toml:"version" json:"version" yaml:"-"`
	// URL 是该版本的下载地址，来自远程 manifest 或 YAML provider（规则 8）。
	URL string `toml:"url" json:"url" yaml:"-"`
	// SHA256 为老 TOML 字段保留；新代码优先使用 HashHex + HashAlgo。
	SHA256 string `toml:"sha256" json:"sha256" yaml:"-"`
	// Archive 取值 "zip" 或 "tar.gz"。
	Archive string `toml:"archive" json:"archive" yaml:"-"`

	// ---------- Phase 2.1 扩展字段 ----------
	// Platform 形如 windows-x64 / linux-x64 / darwin-arm64。
	// 空值表示"老 TOML 条目未区分平台"，聚合时作为任意平台兼容。
	Platform string `json:"platform,omitempty"`
	// HashAlgo 为空等价 sha256；目前支持 sha256 / sha512。
	HashAlgo string `json:"hash_algo,omitempty"`
	// HashHex 与 HashAlgo 对应，小写 hex。空表示无 hash（跳过校验并告警）。
	HashHex string `json:"hash_hex,omitempty"`
	// Home 是归档内部 SDK 真正根目录的相对偏移；空或 "." 即归档根。
	// 例如 Eclipse Temurin zip：内容在 jdk-21.0.10+9/ 内，这里填 "jdk-21.0.10+9"。
	Home string `json:"home,omitempty"`
	// Bin 列出预期的可执行文件（相对 SDK 根）。installer 自检使用；
	// 空则由 scanExecutables 兜底扫描根 + bin/ 目录。
	Bin []string `json:"bin,omitempty"`
	// ProviderFile 记录该条目来源（YAML 文件名或 remote URL），仅用于日志/冲突提示。
	ProviderFile string `json:"provider_file,omitempty"`
}

// LegacySHA256 返回兼容老调用方的 sha256 字符串。
// 若新字段 HashAlgo=sha256（或空）且 HashHex 有值，优先返回 HashHex；
// 否则回退到旧 SHA256 字段。主要用于 phase 3~7 中已有依赖 runtime.SHA256 字段
// 的兼容路径（如 installer 的 hash 推断前已做优先选择，这里仅对外 getter）。
func (v RuntimeVersion) LegacySHA256() string {
	algo := strings.ToLower(strings.TrimSpace(v.HashAlgo))
	if (algo == "" || algo == "sha256") && strings.TrimSpace(v.HashHex) != "" {
		return v.HashHex
	}
	return v.SHA256
}

// Manifest 是 registry endpoint 返回的完整清单。
type Manifest struct {
	Runtimes []RuntimeVersion `toml:"runtimes" json:"runtimes"`
}
