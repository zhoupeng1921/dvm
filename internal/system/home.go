// Package system 提供 DVM 与系统交互的核心抽象：主目录解析、路径计算、
// 工作目录初始化与健康检查。
//
// 所有路径操作均使用 Go 标准库 path/filepath，保证跨平台兼容。
// 所有核心组件均以接口暴露，具体实现通过 NewXxx 构造函数注入依赖，
// 便于测试替换为内存实现。
package system

import (
	"os"
	"path/filepath"
)

// HomeResolver 解析用户主目录（跨平台）。
// 抽象为接口，使测试可注入自定义主目录而无需修改环境变量。
type HomeResolver interface {
	HomeDir() (string, error)
}

// osHomeResolver 使用 Go 标准库 os.UserHomeDir 实现。
// os.UserHomeDir 已正确处理 Windows（%USERPROFILE%）、Linux/macOS（$HOME）。
type osHomeResolver struct{}

// NewOSHomeResolver 返回基于 OS 标准库的主目录解析器。
func NewOSHomeResolver() HomeResolver {
	return &osHomeResolver{}
}

// HomeDir 返回当前用户主目录，并使用 filepath.Clean 规范化路径分隔符。
func (r *osHomeResolver) HomeDir() (string, error) {
	h, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Clean(h), nil
}
