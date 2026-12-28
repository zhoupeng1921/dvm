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
	// RelinkAll 把 shims 目录里仍是"整份独立副本"的 shim 转成指向可执行源的硬链接，
	// 返回成功转换的个数（幂等；已是硬链接、跨卷等情况会跳过）。
	// 用于把旧版本复制出来的 shim 一次性瘦身：N 个 shim 从 N 份二进制变成 1 份。
	RelinkAll() (int, error)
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

// Generate 为 execName 创建 shim：优先硬链接到可执行源（同卷时全部 shim 共享一份数据，
// 不再各自复制整份 dvm 二进制）；硬链接不可用（跨卷 / 文件系统不支持）时回退为整份复制。
// 幂等：已是指向同一源的硬链接则跳过，旧副本/旧链接会被替换。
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
	dst := m.shimPath(execName)
	// 源与目标就是同一个文件（例如直接从 shims 目录运行 dvm）：不能删了重建。
	if sameFile(src, dst) {
		return nil
	}
	return m.linkOrCopy(src, dst)
}

// RelinkAll 实现 Manager 接口：把仍是独立副本的 shim 转成指向源二进制的硬链接。
func (m *defaultManager) RelinkAll() (int, error) {
	entries, err := os.ReadDir(m.shimsDir)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, nil
		}
		return 0, fmt.Errorf("读取 shims 目录失败: %w", err)
	}
	src, err := m.execPath()
	if err != nil {
		return 0, fmt.Errorf("获取可执行源路径失败: %w", err)
	}
	srcInfo, err := os.Stat(src)
	if err != nil {
		return 0, fmt.Errorf("读取可执行源失败: %w", err)
	}
	converted := 0
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if stripExeExt(name) == "" {
			continue
		}
		p := filepath.Join(m.shimsDir, name)
		info, ierr := os.Stat(p)
		if ierr != nil {
			continue
		}
		if os.SameFile(srcInfo, info) {
			continue // 已是硬链接到同一源
		}
		if lerr := m.linkOrCopy(src, p); lerr != nil {
			continue // 单个条目失败不影响其余（best-effort）
		}
		converted++
	}
	return converted, nil
}

// linkOrCopy 让 dst 成为指向 src 的硬链接，失败则回退为整份复制。
func (m *defaultManager) linkOrCopy(src, dst string) error {
	if err := removeWithRetry(dst); err != nil {
		return err
	}
	if err := os.Link(src, dst); err == nil {
		return nil
	}
	return m.copyShim(src, dst)
}

// copyShim 把 src 内容整份复制到 dst（权限 0755）。
// Windows 上目标可执行文件可能被临时占用（如杀软扫描 / 残留进程瞬态锁），
// 重试几次避免 dvm install / dvm use 在生成 shim 时偶发失败。
func (m *defaultManager) copyShim(src, dst string) error {
	srcFile, openErr := os.Open(src)
	if openErr != nil {
		return fmt.Errorf("打开源文件失败: %w", openErr)
	}
	defer srcFile.Close()

	var dstFile *os.File
	var err error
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

// removeWithRetry 删除旧 shim（被占用时重试）。文件不存在不视为错误。
func removeWithRetry(p string) error {
	var err error
	for attempt := 0; attempt < 5; attempt++ {
		err = os.Remove(p)
		if err == nil || os.IsNotExist(err) {
			return nil
		}
		if attempt < 4 {
			time.Sleep(250 * time.Millisecond)
		}
	}
	return fmt.Errorf("删除旧 shim 失败: %w", err)
}

// sameFile 判断 a、b 是否指向同一个文件（硬链接或同一路径）。
func sameFile(a, b string) bool {
	ai, aerr := os.Stat(a)
	bi, berr := os.Stat(b)
	if aerr != nil || berr != nil {
		return false
	}
	return os.SameFile(ai, bi)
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
