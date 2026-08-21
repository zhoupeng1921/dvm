package config

import (
	"os"
	"path/filepath"
)

// mkdirAll 是一个可被测试覆盖的辅助函数，封装 os.MkdirAll。
// 在标准库已是跨平台实现，这里封装仅为统一错误处理。
var mkdirAll = os.MkdirAll

// IsConfigFileExists 返回配置文件是否存在。
// 该函数用于 doctor 检查，封装为 config 包级函数避免越权。
func IsConfigFileExists(configFile string) (bool, error) {
	info, err := os.Stat(configFile)
	if err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, err
	}
	if info.IsDir() {
		return false, nil
	}
	return true, nil
}

// ResolveRelativePath 将相对路径基于 root 解析为绝对路径。
// 用于从配置中的相对路径生成实际访问路径。
func ResolveRelativePath(root, relative string) string {
	if filepath.IsAbs(relative) {
		return filepath.Clean(relative)
	}
	return filepath.Join(root, relative)
}
