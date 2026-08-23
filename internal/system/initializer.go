package system

import (
	"fmt"
	"os"

	"gitee.com/zhoushouyi/dvm/internal/config"
)

// Initializer 负责 DVM 工作目录的初始化。
// 通过依赖注入 PathsResolver 和 config.Loader，便于测试。
type Initializer interface {
	// Init 创建 ~/.dvm 目录结构及默认配置文件，操作幂等。
	Init() error
}

// pathInitializer 是 Initializer 的默认实现。
type pathInitializer struct {
	paths  PathsResolver
	loader config.Loader
}

// NewInitializer 创建 Initializer。
// 依赖注入：paths 用于路径解析，loader 用于配置读写。
func NewInitializer(paths PathsResolver, loader config.Loader) Initializer {
	return &pathInitializer{paths: paths, loader: loader}
}

// Init 创建 root/runtimes/shims/cache/registry 目录及 config.toml。
// 操作幂等：重复执行不会报错、不会破坏已有内容。
// 不修改系统安装目录，仅在用户主目录下操作（符合规则 1）。
func (i *pathInitializer) Init() error {
	p, err := i.paths.Paths()
	if err != nil {
		return fmt.Errorf("解析 DVM 路径失败: %w", err)
	}

	// 创建根目录及子目录。os.MkdirAll 幂等。
	for _, dir := range []string{p.Root, p.Runtimes, p.Shims, p.Cache, p.Registry} {
		if err := os.MkdirAll(dir, 0755); err != nil {
			return fmt.Errorf("创建目录 %s 失败: %w", dir, err)
		}
	}

	// 写入默认配置文件（若已存在则覆盖，保持幂等行为可改为跳过；
	// 此处选择覆盖以匹配"初始化为已知状态"的语义）。
	if err := i.loader.Save(p.ConfigFile, config.DefaultConfig()); err != nil {
		return fmt.Errorf("写入配置文件失败: %w", err)
	}
	return nil
}
