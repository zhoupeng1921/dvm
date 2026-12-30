package system

import (
	"path/filepath"
)

// DvmPaths 包含 DVM 工作目录的全部绝对路径。
// 所有路径均通过 filepath.Join 拼接，跨平台一致。
type DvmPaths struct {
	Root       string // ~/.dvm
	Runtimes   string // ~/.dvm/runtimes
	Shims      string // ~/.dvm/shims
	Cache      string // ~/.dvm/cache
	Registry   string // ~/.dvm/registry（默认 YAML provider 目录）
	ConfigFile string // ~/.dvm/config.toml
	StateFile  string // ~/.dvm/state.json
	BinMapFile string // ~/.dvm/binmap.json (可执行文件→tool 映射)
}

// RuntimePath 返回指定工具与版本对应的安装目录绝对路径。
// 调用方负责确保 tool/version 不含路径分隔符等危险字符。
// 路径通过 filepath.Join 拼接，跨平台一致（规则 5）。
func (p DvmPaths) RuntimePath(tool, version string) string {
	return filepath.Join(p.Runtimes, tool, version)
}

// GroupsPath 返回分组定义文件（~/.dvm/groups.json）的绝对路径。
// 使用 Root 派生而非独立字段，兼容只填 Root 的测试构造。
func (p DvmPaths) GroupsPath() string {
	return filepath.Join(p.Root, FileGroupsName)
}

// FileGroupsName 是分组定义文件名。
const FileGroupsName = "groups.json"

// PathsResolver 解析 DVM 工作目录路径。
type PathsResolver interface {
	// Paths 返回当前用户对应的 DVM 路径集合。
	Paths() (DvmPaths, error)
}

// homePathsResolver 基于 HomeResolver 计算路径。
type homePathsResolver struct {
	home HomeResolver
}

// NewPathsResolver 基于 HomeResolver 创建路径解析器。
// 依赖注入：可在测试中传入 fake HomeResolver。
func NewPathsResolver(home HomeResolver) PathsResolver {
	return &homePathsResolver{home: home}
}

// Paths 计算并返回 DvmPaths。
// 子目录名 "runtimes"/"shims"/"cache" 是固定的相对名称，
// 不构成硬编码版本号或下载地址，符合 DVM 规则 7/8。
func (r *homePathsResolver) Paths() (DvmPaths, error) {
	h, err := r.home.HomeDir()
	if err != nil {
		return DvmPaths{}, err
	}
	root := filepath.Join(h, ".dvm")
	return DvmPaths{
		Root:       root,
		Runtimes:   filepath.Join(root, "runtimes"),
		Shims:      filepath.Join(root, "shims"),
		Cache:      filepath.Join(root, "cache"),
		Registry:   filepath.Join(root, "registry"),
		ConfigFile: filepath.Join(root, "config.toml"),
		StateFile:  filepath.Join(root, "state.json"),
		BinMapFile: filepath.Join(root, "binmap.json"),
	}, nil
}
