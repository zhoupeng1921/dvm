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
	"time"
)

// Manager 负责 shim 文件的生成与维护。
// 接口优先设计，便于测试注入 fake。
type Manager interface {
	// Generate 为指定可执行文件名创建 shim（复制可执行源到 shims/<execName>[.exe]）。
	// 幂等：已存在则覆盖。
	Generate(execName string) error
	// List 返回已生成 shim 的可执行文件名列表（按字母序）。
	List() ([]string, error)
	// Remove 删除指定可执行文件的 shim。不存在不视为错误。
	Remove(execName string) error
	// PruneJunk 删除历史遗留的非命令 shim（如 api-ms-*.dll.exe、m2.conf.exe 等）。
	// 用于 install/use 前的历史垃圾清理，避免旧版本残留继续污染 PATH。
	PruneJunk() error
}

// ExecPathFunc 返回作为 shim 复制源的可执行文件路径。
// 抽象为函数便于测试注入 fake 源（避免依赖真实的 os.Executable）。
type ExecPathFunc func() (string, error)

// defaultManager 是 Manager 的默认实现。
type defaultManager struct {
	shimsDir string
	execPath ExecPathFunc
}

// NewManager 创建 Manager。
// shimsDir 为 ~/.dvm/shims 绝对路径（由调用方从 PathsResolver 注入）。
// execPath 返回当前 DVM 二进制路径（生产用 os.Executable，测试注入 fake）。
func NewManager(shimsDir string, execPath ExecPathFunc) Manager {
	return &defaultManager{shimsDir: shimsDir, execPath: execPath}
}

// Generate 复制可执行源到 shims/<execName>[.exe]，权限 0755（Unix 可执行位）。
func (m *defaultManager) Generate(execName string) error {
	if execName == "" {
		return fmt.Errorf("execName 不能为空")
	}
	if containsSeparator(execName) {
		return fmt.Errorf("execName 不允许包含路径分隔符: %s", execName)
	}
	if err := os.MkdirAll(m.shimsDir, 0755); err != nil {
		return fmt.Errorf("创建 shims 目录失败: %w", err)
	}
	src, err := m.execPath()
	if err != nil {
		return fmt.Errorf("获取可执行源路径失败: %w", err)
	}
	srcFile, openErr := os.Open(src)
	if openErr != nil {
		return fmt.Errorf("打开源文件失败: %w", openErr)
	}
	defer srcFile.Close()

	dst := m.shimPath(execName)
	// Windows 上目标可执行文件可能被临时占用（如杀软扫描 / 残留进程瞬态锁），
	// 重试几次避免 dvm install / dvm use 在生成 shim 时偶发失败。
	var dstFile *os.File
	for attempt := 0; attempt < 5; attempt++ {
		dstFile, err = os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0755)
		if err == nil {
			break
		}
		if attempt < 4 {
			time.Sleep(250 * time.Millisecond)
		}
	}
	if err != nil {
		return fmt.Errorf("创建 shim 文件失败: %w", err)
	}
	defer dstFile.Close()
	if _, err := io.Copy(dstFile, srcFile); err != nil {
		return fmt.Errorf("复制 shim 内容失败: %w", err)
	}
	return nil
}

// List 返回 shims 目录下的可执行文件名列表（去掉扩展名，按字母序）。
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
		// 去掉 Windows 可执行文件扩展名得到可执行文件名。
		execName := stripExeExt(name)
		if execName == "" {
			continue
		}
		result = append(result, execName)
	}
	sort.Strings(result)
	return result, nil
}

// Remove 删除指定可执行文件的 shim。文件不存在不视为错误。
func (m *defaultManager) Remove(execName string) error {
	if execName == "" {
		return fmt.Errorf("execName 不能为空")
	}
	if containsSeparator(execName) {
		return fmt.Errorf("execName 不允许包含路径分隔符: %s", execName)
	}
	path := m.shimPath(execName)
	if err := os.Remove(path); err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("删除 shim 失败: %w", err)
	}
	return nil
}

// PruneJunk 扫描 shims 目录，删除历史遗留的非命令 shim。
func (m *defaultManager) PruneJunk() error {
	entries, err := os.ReadDir(m.shimsDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("读取 shims 目录失败: %w", err)
	}
	junkExts := []string{
		".dll", ".conf", ".xml", ".yml", ".yaml", ".json", ".properties", ".cfg",
		".ini", ".txt", ".md", ".policy", ".security", ".java", ".class",
		".jar", ".so", ".dylib", ".pdb", ".lib", ".a", ".o", ".obj",
		".log", ".tmp", ".bak", ".zip", ".tar", ".gz", ".tgz", ".7z", ".rar",
		".ps1xml", ".csproj", ".sql", ".gradle", ".kts",
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		base := stripExeExt(name)
		baseLower := strings.ToLower(base)
		junk := false
		for _, ext := range junkExts {
			if strings.HasSuffix(baseLower, ext) {
				junk = true
				break
			}
		}
		if !junk && strings.HasPrefix(baseLower, "api-ms-") {
			junk = true
		}
		if junk {
			_ = os.Remove(filepath.Join(m.shimsDir, name))
		}
	}
	return nil
}
// shimPath 返回指定可执行文件名的 shim 文件绝对路径。
// Windows 上加 .exe 扩展名（规则 5：跨平台路径处理）。
func (m *defaultManager) shimPath(execName string) string {
	name := execName
	if runtime.GOOS == "windows" {
		name = execName + ".exe"
	}
	return filepath.Join(m.shimsDir, name)
}

// stripExeExt 去掉 Windows .exe 扩展名，返回可执行文件名。
// 非 .exe 文件原样返回（视为有效可执行文件名）。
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
