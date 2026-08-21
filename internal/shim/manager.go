// Package shim 实现 DVM 的 shim 机制（AI_RULES 规则 4）。
//
// shim 是 DVM 主二进制的副本，放在 ~/.dvm/shims/<tool>[.exe]。
// 当用户在命令行输入 java/python 等命令时，shell 在 PATH 中找到 shim 并执行它；
// shim 启动后检测自身 basename（如 "java"）识别为 shim 模式，
// 读取 state.json 找到激活版本，找到对应 runtime 二进制并 exec 替换进程。
//
// shim 本身不持有版本信息，每次执行动态路由，切换版本无需重新生成（版本隔离，规则 3）。
package shim

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
)

// Manager 负责 shim 文件的生成与维护。
// 接口优先设计，便于测试注入 fake。
type Manager interface {
	// Generate 为指定 tool 创建 shim（复制可执行源到 shims/<tool>[.exe]）。
	// 幂等：已存在则覆盖。
	Generate(tool string) error
	// List 返回已生成 shim 的 tool 名列表（按字母序）。
	List() ([]string, error)
	// Remove 删除指定 tool 的 shim。不存在不视为错误。
	Remove(tool string) error
}

// ExecPathFunc 返回作为 shim 复制源的可执行文件路径。
// 抽象为函数便于测试注入 fake 源（避免依赖真实的 os.Executable）。
type ExecPathFunc func() (string, error)

// defaultManager 是 Manager 的默认实现。
type defaultManager struct {
	shimsDir  string
	execPath  ExecPathFunc
}

// NewManager 创建 Manager。
// shimsDir 为 ~/.dvm/shims 绝对路径（由调用方从 PathsResolver 注入）。
// execPath 返回当前 DVM 二进制路径（生产用 os.Executable，测试注入 fake）。
func NewManager(shimsDir string, execPath ExecPathFunc) Manager {
	return &defaultManager{shimsDir: shimsDir, execPath: execPath}
}

// Generate 复制可执行源到 shims/<tool>[.exe]，权限 0755（Unix 可执行位）。
func (m *defaultManager) Generate(tool string) error {
	if tool == "" {
		return fmt.Errorf("tool 不能为空")
	}
	if containsSeparator(tool) {
		return fmt.Errorf("tool 名不允许包含路径分隔符: %s", tool)
	}
	if err := os.MkdirAll(m.shimsDir, 0755); err != nil {
		return fmt.Errorf("创建 shims 目录失败: %w", err)
	}
	src, err := m.execPath()
	if err != nil {
		return fmt.Errorf("获取可执行源路径失败: %w", err)
	}
	srcFile, err := os.Open(src)
	if err != nil {
		return fmt.Errorf("打开源文件失败: %w", err)
	}
	defer srcFile.Close()

	dst := m.shimPath(tool)
	dstFile, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0755)
	if err != nil {
		return fmt.Errorf("创建 shim 文件失败: %w", err)
	}
	defer dstFile.Close()
	if _, err := io.Copy(dstFile, srcFile); err != nil {
		return fmt.Errorf("复制 shim 内容失败: %w", err)
	}
	return nil
}

// List 返回 shims 目录下的 tool 名列表（去掉扩展名，按字母序）。
func (m *defaultManager) List() ([]string, error) {
	entries, err := os.ReadDir(m.shimsDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("读取 shims 目录失败: %w", err)
	}
	result := make([]string, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		// 去掉 Windows 可执行文件扩展名得到 tool 名。
		tool := stripExeExt(name)
		if tool == "" {
			continue
		}
		result = append(result, tool)
	}
	sort.Strings(result)
	return result, nil
}

// Remove 删除指定 tool 的 shim。文件不存在不视为错误。
func (m *defaultManager) Remove(tool string) error {
	if tool == "" {
		return fmt.Errorf("tool 不能为空")
	}
	if containsSeparator(tool) {
		return fmt.Errorf("tool 名不允许包含路径分隔符: %s", tool)
	}
	path := m.shimPath(tool)
	if err := os.Remove(path); err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("删除 shim 失败: %w", err)
	}
	return nil
}

// shimPath 返回指定 tool 的 shim 文件绝对路径。
// Windows 上加 .exe 扩展名（规则 5：跨平台路径处理）。
func (m *defaultManager) shimPath(tool string) string {
	name := tool
	if runtime.GOOS == "windows" {
		name = tool + ".exe"
	}
	return filepath.Join(m.shimsDir, name)
}

// stripExeExt 去掉 Windows .exe 扩展名，返回 tool 名。
// 非 .exe 文件原样返回（视为有效 tool 名）。
func stripExeExt(name string) string {
	if runtime.GOOS == "windows" {
		if strings.HasSuffix(strings.ToLower(name), ".exe") {
			return name[:len(name)-len(".exe")]
		}
	}
	return name
}

// containsSeparator 防止 tool 名注入路径分隔符。
func containsSeparator(s string) bool {
	return strings.ContainsAny(s, `/\`)
}
