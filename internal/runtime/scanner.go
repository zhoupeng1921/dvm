package runtime

// Scanner 扫描已安装的运行时版本。
// 接口优先设计，使测试可注入内存实现，避免触碰真实文件系统。
type Scanner interface {
	// Scan 返回指定 tool 下已安装的全部版本。
	// 若 tool 目录不存在，返回空切片与 nil 错误（非异常情况）。
	Scan(tool string) ([]Runtime, error)

	// ScanAll 扫描所有工具下的全部版本。
	ScanAll() ([]Runtime, error)

	// Exists 报告指定 tool@version 是否已安装（即目录存在且为目录）。
	Exists(tool, version string) (bool, error)
}
