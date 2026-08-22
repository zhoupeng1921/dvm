package runtime

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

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

// normalizeVersion 把版本目录名做"去 <tool>- 前缀"的规范化。
// 规则（顺序）：
//  1. 若 dirName 精确大小写匹配 <tool>- 开头 → 剥去；
//  2. 否则若大小写不敏感匹配 <tool>- 开头 → 同样按长度剥去（不改变剩余大小写）；
//  3. 若剥去结果为空串 → 回退为原始 dirName（保证 Version 非空）；
//  4. 其它情形 version == dirName。
func normalizeVersion(tool, dirName string) string {
	if tool == "" || dirName == "" {
		return dirName
	}
	prefix := tool + "-"
	switch {
	case strings.HasPrefix(dirName, prefix):
		v := dirName[len(prefix):]
		if v == "" {
			return dirName
		}
		return v
	case strings.HasPrefix(strings.ToLower(dirName), strings.ToLower(prefix)):
		v := dirName[len(prefix):]
		if v == "" {
			return dirName
		}
		return v
	}
	return dirName
}

// detectNormalizeCollision 检查传入 runtimes 是否存在"规范化 Version 相同但 DirName 不同"的冲突。
// 仅当冲突存在时返回非 nil 错误；错误中包含所有冲突目录名，便于用户清理。
func detectNormalizeCollision(tool string, runtimes []Runtime) error {
	if len(runtimes) < 2 {
		return nil
	}
	bucket := map[string][]string{}
	for _, r := range runtimes {
		bucket[r.Version] = append(bucket[r.Version], r.DirName)
	}
	var errs []string
	for v, names := range bucket {
		dup := false
		seen := map[string]struct{}{}
		for _, n := range names {
			if _, ok := seen[n]; ok {
				continue
			}
			seen[n] = struct{}{}
		}
		if len(seen) >= 2 {
			dup = true
		}
		if dup {
			uniq := make([]string, 0, len(seen))
			for n := range seen {
				uniq = append(uniq, n)
			}
			sort.Strings(uniq)
			errs = append(errs, fmt.Sprintf("version=%q: dirs=%s", v, strings.Join(uniq, ", ")))
		}
	}
	if len(errs) == 0 {
		return nil
	}
	sort.Strings(errs)
	return fmt.Errorf("规范化版本冲突 (tool=%s): %s。请保留其中一个目录后重试", tool, strings.Join(errs, "; "))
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
		dirName := e.Name()
		version := normalizeVersion(tool, dirName)
		result = append(result, Runtime{
			Tool:    tool,
			Version: version,
			DirName: dirName,
			Path:    filepath.Join(base, dirName),
		})
	}
	// T6 规范化冲突检测：若多个子目录剥前缀后得到相同 Version，返回错误。
	// 例：jdk 下同时有 21.0.10 与 jdk-21.0.10 两个目录，都会得到 Version=21.0.10。
	// 此时 dvm use/list/install 的语义均不明确，必须让用户先清理冲突再操作。
	if err := detectNormalizeCollision(tool, result); err != nil {
		return nil, err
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
// "已安装"定义：
//  1. (快速路径) 标准目录 <runtimes>/<tool>/<version> 存在且为目录
//     （dvm install 标准产物都是这个形式）；
//  2. (回退路径) 若快速路径未命中，Scan(tool) 查找规范化 Version == version
//     的条目——若存在（例如目录名实际为 <tool>-<version>），也返回 true。
// 双通道保证手动解压用户（目录名带 <tool>- 前缀）与 dvm install 标准产物共存。
func (m *Manager) Exists(tool, version string) (bool, error) {
	p, err := m.paths.Paths()
	if err != nil {
		return false, err
	}
	// 1) 快速路径：标准产物目录。
	dir := p.RuntimePath(tool, version)
	info, err := os.Stat(dir)
	if err == nil {
		return info.IsDir(), nil
	}
	if !os.IsNotExist(err) {
		return false, err
	}
	// 2) 回退：通过 Scan 比对规范化 Version。
	runtimes, err := m.Scan(tool)
	if err != nil {
		return false, err
	}
	for _, r := range runtimes {
		if r.Version == version {
			return true, nil
		}
	}
	return false, nil
}
