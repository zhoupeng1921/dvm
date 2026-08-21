package system

import (
	"fmt"
	"os"
)

// DoctorResult 是 doctor 检查的单项结果。
type DoctorResult struct {
	Name   string // 检查项名称
	OK     bool   // 是否通过
	Detail string // 路径或错误描述
}

// Doctor 负责对 DVM 环境进行健康检查。
type Doctor interface {
	// Check 执行所有检查项并返回结果列表。
	// 任一项失败时 Check 自身不返回错误（除非路径解析失败），
	// 由调用方根据结果决定如何反馈。
	Check() ([]DoctorResult, error)
}

// pathDoctor 是 Doctor 的默认实现。
type pathDoctor struct {
	paths PathsResolver
}

// NewDoctor 创建 Doctor。
func NewDoctor(paths PathsResolver) Doctor {
	return &pathDoctor{paths: paths}
}

// Check 检查 DVM 工作目录与配置文件的存在性。
func (d *pathDoctor) Check() ([]DoctorResult, error) {
	p, err := d.paths.Paths()
	if err != nil {
		return nil, fmt.Errorf("解析 DVM 路径失败: %w", err)
	}
	return []DoctorResult{
		checkDir("root directory", p.Root),
		checkDir("runtimes directory", p.Runtimes),
		checkDir("shims directory", p.Shims),
		checkDir("cache directory", p.Cache),
		checkRegularFile("config file", p.ConfigFile),
	}, nil
}

// checkDir 检查 path 是否为存在的目录。
func checkDir(name, path string) DoctorResult {
	info, err := os.Stat(path)
	if err != nil {
		return DoctorResult{Name: name, OK: false, Detail: err.Error()}
	}
	if !info.IsDir() {
		return DoctorResult{Name: name, OK: false, Detail: "路径存在但非目录"}
	}
	return DoctorResult{Name: name, OK: true, Detail: path}
}

// checkRegularFile 检查 path 是否为存在的普通文件。
func checkRegularFile(name, path string) DoctorResult {
	info, err := os.Stat(path)
	if err != nil {
		return DoctorResult{Name: name, OK: false, Detail: err.Error()}
	}
	if info.IsDir() {
		return DoctorResult{Name: name, OK: false, Detail: "路径存在但非普通文件"}
	}
	return DoctorResult{Name: name, OK: true, Detail: path}
}
