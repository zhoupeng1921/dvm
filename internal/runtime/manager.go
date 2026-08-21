package runtime

import (
	"os"
	"path/filepath"

	"gitee.com/zhoushouyi/dvm/internal/system"
)

// Manager 是 Scanner 的默认实现，基于 system.PathsResolver 解析路径。
// 通过依赖注入 PathsResolver，便于测试用 fake home 替身。
type Manager struct {
	paths system.PathsResolver
}

// NewManager 创建 Manager。
// 依赖注入：paths 用于解析 runtimes 根目录与具体运行时路径。
func NewManager(paths system.PathsResolver) *Manager {
	return &Manager{paths: paths}
}

// Scan 列出指定 tool 下已安装的全部版本目录。
// 目录不存在的情形视为"无已安装版本"，返回空切片与 nil 错误。
func (m *Manager) Scan(tool string) ([]Runtime, error) {
	p, err := m.paths.Paths()
	if err != nil {
		return nil, err
	}
	base := filepath.Join(p.Runtimes, tool)
	entries, err := os.ReadDir(base)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	result := make([]Runtime, 0, len(entries))
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		result = append(result, Runtime{
			Tool:    tool,
			Version: e.Name(),
			Path:    filepath.Join(base, e.Name()),
		})
	}
	return result, nil
}

// ScanAll 扫描所有工具下的全部版本。
// 工具列表来自 runtimes 根目录下的子目录，每个子目录视为一个 tool。
func (m *Manager) ScanAll() ([]Runtime, error) {
	p, err := m.paths.Paths()
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(p.Runtimes)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	result := make([]Runtime, 0)
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		items, err := m.Scan(e.Name())
		if err != nil {
			return nil, err
		}
		result = append(result, items...)
	}
	return result, nil
}

// Exists 报告 tool@version 是否已安装。
// "已安装"定义为对应路径存在且为目录。
func (m *Manager) Exists(tool, version string) (bool, error) {
	p, err := m.paths.Paths()
	if err != nil {
		return false, err
	}
	dir := p.RuntimePath(tool, version)
	info, err := os.Stat(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, err
	}
	return info.IsDir(), nil
}
