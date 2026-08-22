// Package extractor 提供解压抽象，支持 zip 与 tar.gz 两种归档格式。
//
// 设计原则：
//   - 接口优先：Extractor 接口便于按 archive type 分发
//   - 安全：解压时拒绝路径越权条目（zip slip / tar slip 防护）
//   - 跨平台：路径操作使用 path/filepath
package extractor

import (
	"fmt"
)

// Extractor 负责将 src 归档文件解压到 destDir。
type Extractor interface {
	// Extract 解压 src 到 destDir（destDir 必须已存在）。
	Extract(src, destDir string) error
}

// NewByArchiveType 按 archive 类型返回对应 Extractor。
// 支持 "zip" / "tar.gz" / "tar.xz"，其他返回错误。
func NewByArchiveType(archiveType string) (Extractor, error) {
	switch archiveType {
	case "zip":
		return &zipExtractor{}, nil
	case "tar.gz":
		return &tarGzExtractor{}, nil
	case "tar.xz":
		return &tarXzExtractor{}, nil
	default:
		return nil, fmt.Errorf("不支持的 archive 类型: %s（仅支持 zip, tar.gz, tar.xz）", archiveType)
	}
}
