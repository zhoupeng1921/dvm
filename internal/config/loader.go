package config

import (
	"fmt"
	"path/filepath"

	"github.com/spf13/viper"
)

// Loader 负责 DVM 配置的加载与保存。
// 接口优先设计，便于在测试中替换为内存实现。
type Loader interface {
	// Load 从指定 TOML 文件加载配置。
	Load(configFile string) (*Config, error)
	// Save 将配置保存为 TOML 文件，若文件已存在则覆盖。
	Save(configFile string, cfg *Config) error
}

// viperLoader 基于 spf13/viper 实现 Loader。
type viperLoader struct{}

// NewLoader 返回基于 viper 的配置加载器。
func NewLoader() Loader {
	return &viperLoader{}
}

// Load 从 configFile 读取 TOML 配置。
func (l *viperLoader) Load(configFile string) (*Config, error) {
	v := viper.New()
	v.SetConfigFile(configFile)
	if err := v.ReadInConfig(); err != nil {
		return nil, fmt.Errorf("读取配置文件失败: %w", err)
	}
	// provider_paths 可能在旧配置中未定义；viper.GetStringSlice 未定义时返回 []string{}。
	providerPaths := v.GetStringSlice("registry.provider_paths")
	if providerPaths == nil {
		providerPaths = []string{}
	}
	// runtime_download / runtime_api 与 DefaultConfig 合并：配置文件里缺省的 tool
	// （如 uv）沿用内置国内镜像默认值，避免"空表覆盖默认值"退回官方直链。
	defaults := DefaultConfig()
	rd := v.GetStringMapString("registry.runtime_download")
	if rd == nil {
		rd = map[string]string{}
	}
	ra := v.GetStringMapString("registry.runtime_api")
	if ra == nil {
		ra = map[string]string{}
	}
	for k, val := range defaults.Registry.RuntimeDownload {
		if _, ok := rd[k]; !ok {
			rd[k] = val
		}
	}
	for k, val := range defaults.Registry.RuntimeAPI {
		if _, ok := ra[k]; !ok {
			ra[k] = val
		}
	}
	// self_update_url 为新字段：旧 config.toml 里没有该键时回落到默认发布清单地址，
	// 保证升级 dvm 后 `dvm self-update` 无需手动改配置即可用。
	selfUpdateURL := v.GetString("registry.self_update_url")
	if selfUpdateURL == "" {
		selfUpdateURL = defaults.Registry.SelfUpdateURL
	}
	return &Config{
		Paths: PathsConfig{
			Runtimes: v.GetString("paths.runtimes"),
			Shims:    v.GetString("paths.shims"),
			Cache:    v.GetString("paths.cache"),
		},
		Registry: RegistryConfig{
			URL:            v.GetString("registry.url"),
			ProviderPaths:  providerPaths,
			EntrypointYAML: v.GetString("registry.entrypoint_yaml"),
			JDKAPI:          v.GetString("registry.jdk_api"),
			JDKDownload:     v.GetString("registry.jdk_download"),
			JDKMirrors:      v.GetStringMapString("registry.jdk_mirrors"),
			RuntimeAPI:      ra,
			RuntimeDownload: rd,
			RuntimeMirrors:  v.GetStringMapString("registry.runtime_mirrors"),
			SelfUpdateURL:   selfUpdateURL,
		},
	}, nil
}

// Save 将 cfg 写入 configFile。
// 使用 viper 写入，确保父目录存在。
func (l *viperLoader) Save(configFile string, cfg *Config) error {
	v := viper.New()
	v.SetConfigType("toml")
	v.Set("paths.runtimes", cfg.Paths.Runtimes)
	v.Set("paths.shims", cfg.Paths.Shims)
	v.Set("paths.cache", cfg.Paths.Cache)
	v.Set("registry.url", cfg.Registry.URL)
	// 避免序列化 nil；统一用非 nil 切片保证 roundtrip 后长度一致。
	pp := cfg.Registry.ProviderPaths
	if pp == nil {
		pp = []string{}
	}
	v.Set("registry.provider_paths", pp)
	v.Set("registry.entrypoint_yaml", cfg.Registry.EntrypointYAML)
	v.Set("registry.jdk_api", cfg.Registry.JDKAPI)
	v.Set("registry.jdk_download", cfg.Registry.JDKDownload)
	v.Set("registry.jdk_mirrors", cfg.Registry.JDKMirrors)
	v.Set("registry.runtime_api", cfg.Registry.RuntimeAPI)
	v.Set("registry.runtime_download", cfg.Registry.RuntimeDownload)
	v.Set("registry.runtime_mirrors", cfg.Registry.RuntimeMirrors)
	v.Set("registry.self_update_url", cfg.Registry.SelfUpdateURL)

	// viper 的 WriteConfigAs 要求父目录存在。
	dir := filepath.Dir(configFile)
	if err := mkdirAll(dir, 0755); err != nil {
		return fmt.Errorf("创建配置目录失败: %w", err)
	}
	if err := v.WriteConfigAs(configFile); err != nil {
		return fmt.Errorf("写入配置文件失败: %w", err)
	}
	return nil
}
