// Package runtime 定义 DVM 运行时（已安装的工具版本）的数据模型与扫描抽象。
//
// 一个 Runtime 表示一个已安装的工具版本，例如 jdk@21。
// Runtime 的 Path 字段为绝对路径，由扫描器在运行时基于 PathsResolver 计算得出，
// 不在代码中硬编码任何路径分隔符，保证跨平台兼容。
package runtime

// Runtime 表示一个已安装的工具版本。
type Runtime struct {
	Tool    string `json:"tool"`
	Version string `json:"version"` // 规范化版本号；若目录名带 "<tool>-" 前缀则已剥去
	DirName string `json:"dirName"` // 文件系统上真实的子目录名（保留原始名，用于定位路径）
	Path    string `json:"path"`    // 绝对路径（基于 DirName 拼接）
}

// RuntimeList 是 Runtime 的列表封装，便于 JSON 序列化。
type RuntimeList struct {
	Runtimes []Runtime `json:"runtimes"`
}
