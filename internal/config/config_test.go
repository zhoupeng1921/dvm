package config

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestDefaultConfig(t *testing.T) {
	cfg := DefaultConfig()
	if cfg.Paths.Runtimes != "runtimes" {
		t.Errorf("DefaultConfig().Paths.Runtimes = %q, want %q", cfg.Paths.Runtimes, "runtimes")
	}
	if cfg.Paths.Shims != "shims" {
		t.Errorf("DefaultConfig().Paths.Shims = %q, want %q", cfg.Paths.Shims, "shims")
	}
	if cfg.Paths.Cache != "cache" {
		t.Errorf("DefaultConfig().Paths.Cache = %q, want %q", cfg.Paths.Cache, "cache")
	}
	// 规则 8：DefaultConfig 中 Registry.URL 必须为空。
	if cfg.Registry.URL != "" {
		t.Errorf("DefaultConfig().Registry.URL = %q, want empty (规则 8)", cfg.Registry.URL)
	}
	// ?? provider?~/.dvm/registry?init ?????????????
	if len(cfg.Registry.ProviderPaths) != 1 || cfg.Registry.ProviderPaths[0] != "registry" {
		t.Errorf("DefaultConfig().Registry.ProviderPaths = %#v, want [registry]", cfg.Registry.ProviderPaths)
	}
	if cfg.Registry.EntrypointYAML != "" {
		t.Errorf("DefaultConfig().Registry.EntrypointYAML = %q, want 空串", cfg.Registry.EntrypointYAML)
	}
	// 默认实时 JDK 源：官方 Adoptium API（开箱即用，可覆盖）。
	if cfg.Registry.JDKAPI != "https://api.adoptium.net" {
		t.Errorf("DefaultConfig().Registry.JDKAPI = %q, want official Adoptium API", cfg.Registry.JDKAPI)
	}
	if cfg.Registry.JDKDownload != "" {
		t.Errorf("DefaultConfig().Registry.JDKDownload = %q, want empty (官方 API 返回地址)", cfg.Registry.JDKDownload)
	}
	if cfg.Registry.RuntimeAPI["node"] != "https://nodejs.org/dist" {
		t.Errorf("DefaultConfig().Registry.RuntimeAPI[node] = %q, want official", cfg.Registry.RuntimeAPI["node"])
	}
}

// TR-1.2: ProviderPaths + EntrypointYAML Save/Load 往返一致。
func TestLoader_SaveRoundTrip_ProviderPaths(t *testing.T) {
	tmp := t.TempDir()
	cfgFile := filepath.Join(tmp, "config.toml")
	loader := NewLoader()

	cfg := &Config{
		Paths: PathsConfig{Runtimes: "runtimes", Shims: "shims", Cache: "cache"},
		Registry: RegistryConfig{
			URL:            "https://example.org/manifest.toml",
			ProviderPaths:  []string{"./registry", "/tmp/p"},
			EntrypointYAML: "https://example.org/index.yaml",
		},
	}
	if err := loader.Save(cfgFile, cfg); err != nil {
		t.Fatalf("Save 失败: %v", err)
	}
	loaded, err := loader.Load(cfgFile)
	if err != nil {
		t.Fatalf("Load 失败: %v", err)
	}
	if loaded.Registry.URL != cfg.Registry.URL {
		t.Errorf("URL = %q want %q", loaded.Registry.URL, cfg.Registry.URL)
	}
	if len(loaded.Registry.ProviderPaths) != len(cfg.Registry.ProviderPaths) {
		t.Fatalf("ProviderPaths len=%d want %d (%v)",
			len(loaded.Registry.ProviderPaths), len(cfg.Registry.ProviderPaths), loaded.Registry.ProviderPaths)
	}
	for i := range cfg.Registry.ProviderPaths {
		if loaded.Registry.ProviderPaths[i] != cfg.Registry.ProviderPaths[i] {
			t.Errorf("ProviderPaths[%d]=%q want %q",
				i, loaded.Registry.ProviderPaths[i], cfg.Registry.ProviderPaths[i])
		}
	}
	if loaded.Registry.EntrypointYAML != cfg.Registry.EntrypointYAML {
		t.Errorf("EntrypointYAML = %q want %q", loaded.Registry.EntrypointYAML, cfg.Registry.EntrypointYAML)
	}
}

// TR-1.3: 旧 config（仅有 registry.url，无 provider_paths / entrypoint_yaml 字段）加载后应返回空，不报错。
func TestViperLoader_LegacyConfigWithoutProviderFields(t *testing.T) {
	tmp := t.TempDir()
	cfgFile := filepath.Join(tmp, "config.toml")
	// 故意写一个"老版本"TOML 文本：只有 paths + registry.url
	legacy := `
[paths]
runtimes = "runtimes"
shims = "shims"
cache = "cache"

[registry]
url = "https://example.org/manifest.toml"
`
	if err := os.WriteFile(cfgFile, []byte(legacy), 0644); err != nil {
		t.Fatalf("WriteFile 失败: %v", err)
	}
	loader := NewLoader()
	loaded, err := loader.Load(cfgFile)
	if err != nil {
		t.Fatalf("Load legacy config 失败: %v", err)
	}
	if loaded.Registry.URL != "https://example.org/manifest.toml" {
		t.Errorf("URL = %q want original", loaded.Registry.URL)
	}
	if loaded.Registry.ProviderPaths == nil {
		t.Errorf("ProviderPaths 应为非 nil 空切片，实际 nil")
	} else if len(loaded.Registry.ProviderPaths) != 0 {
		t.Errorf("ProviderPaths 长度 = %d want 0", len(loaded.Registry.ProviderPaths))
	}
	if loaded.Registry.EntrypointYAML != "" {
		t.Errorf("EntrypointYAML = %q want 空", loaded.Registry.EntrypointYAML)
	}
}

func TestViperLoader_SaveAndLoad(t *testing.T) {
	tmp := t.TempDir()
	cfgFile := filepath.Join(tmp, "config.toml")

	loader := NewLoader()
	cfg := DefaultConfig()

	// 首次保存应成功
	if err := loader.Save(cfgFile, cfg); err != nil {
		t.Fatalf("Save() 第一次失败: %v", err)
	}
	// 文件应存在
	exists, err := IsConfigFileExists(cfgFile)
	if err != nil {
		t.Fatalf("IsConfigFileExists() 错误: %v", err)
	}
	if !exists {
		t.Fatalf("配置文件未创建: %s", cfgFile)
	}

	// 加载并校验字段
	loaded, err := loader.Load(cfgFile)
	if err != nil {
		t.Fatalf("Load() 失败: %v", err)
	}
	if loaded.Paths.Runtimes != cfg.Paths.Runtimes {
		t.Errorf("Loaded.Runtimes = %q, want %q", loaded.Paths.Runtimes, cfg.Paths.Runtimes)
	}
	if loaded.Paths.Shims != cfg.Paths.Shims {
		t.Errorf("Loaded.Shims = %q, want %q", loaded.Paths.Shims, cfg.Paths.Shims)
	}
	if loaded.Paths.Cache != cfg.Paths.Cache {
		t.Errorf("Loaded.Cache = %q, want %q", loaded.Paths.Cache, cfg.Paths.Cache)
	}
	// DefaultConfig 中 URL 为空，加载后应保持为空。
	if loaded.Registry.URL != "" {
		t.Errorf("Loaded.Registry.URL = %q, want empty", loaded.Registry.URL)
	}
}


func TestViperLoader_JDKFieldsRoundtrip(t *testing.T) {
	tmp := t.TempDir()
	cfgFile := filepath.Join(tmp, "config.toml")

	loader := NewLoader()
	cfg := &Config{
		Paths: PathsConfig{Runtimes: "runtimes", Shims: "shims", Cache: "cache"},
		Registry: RegistryConfig{
			JDKAPI:      "https://example.invalid/adoptium-api",
			JDKDownload: "https://example.invalid/mirror",
		},
	}
	if err := loader.Save(cfgFile, cfg); err != nil {
		t.Fatalf("Save() 失败: %v", err)
	}
	loaded, err := loader.Load(cfgFile)
	if err != nil {
		t.Fatalf("Load() 失败: %v", err)
	}
	if loaded.Registry.JDKAPI != cfg.Registry.JDKAPI {
		t.Errorf("Loaded.JDKAPI = %q, want %q", loaded.Registry.JDKAPI, cfg.Registry.JDKAPI)
	}
	if loaded.Registry.JDKDownload != cfg.Registry.JDKDownload {
		t.Errorf("Loaded.JDKDownload = %q, want %q", loaded.Registry.JDKDownload, cfg.Registry.JDKDownload)
	}
}

func TestViperLoader_RegistryURLRoundtrip(t *testing.T) {
	tmp := t.TempDir()
	cfgFile := filepath.Join(tmp, "config.toml")

	loader := NewLoader()
	// 显式设置 registry URL（规则 8：URL 来自配置，非代码常量）。
	cfg := &Config{
		Paths: PathsConfig{Runtimes: "runtimes", Shims: "shims", Cache: "cache"},
		Registry: RegistryConfig{URL: "https://example.org/manifest.toml"},
	}
	if err := loader.Save(cfgFile, cfg); err != nil {
		t.Fatalf("Save() 失败: %v", err)
	}
	loaded, err := loader.Load(cfgFile)
	if err != nil {
		t.Fatalf("Load() 失败: %v", err)
	}
	if loaded.Registry.URL != cfg.Registry.URL {
		t.Errorf("Loaded.Registry.URL = %q, want %q", loaded.Registry.URL, cfg.Registry.URL)
	}
}

func TestViperLoader_SaveCreatesParentDir(t *testing.T) {
	tmp := t.TempDir()
	cfgFile := filepath.Join(tmp, "sub", "deep", "config.toml")

	loader := NewLoader()
	if err := loader.Save(cfgFile, DefaultConfig()); err != nil {
		t.Fatalf("Save() 未创建父目录: %v", err)
	}
	if _, err := os.Stat(cfgFile); err != nil {
		t.Fatalf("配置文件未创建: %v", err)
	}
}

func TestViperLoader_LoadMissingFile(t *testing.T) {
	tmp := t.TempDir()
	loader := NewLoader()
	_, err := loader.Load(filepath.Join(tmp, "nonexistent.toml"))
	if err == nil {
		t.Fatal("Load() 应返回错误，但返回 nil")
	}
}

func TestIsConfigFileExists(t *testing.T) {
	tmp := t.TempDir()

	// 不存在
	exists, err := IsConfigFileExists(filepath.Join(tmp, "no.toml"))
	if err != nil {
		t.Fatalf("IsConfigFileExists() 错误: %v", err)
	}
	if exists {
		t.Error("不存在文件应返回 false")
	}

	// 存在
	cfgFile := filepath.Join(tmp, "yes.toml")
	if err := os.WriteFile(cfgFile, []byte("test"), 0644); err != nil {
		t.Fatalf("WriteFile 失败: %v", err)
	}
	exists, err = IsConfigFileExists(cfgFile)
	if err != nil {
		t.Fatalf("IsConfigFileExists() 错误: %v", err)
	}
	if !exists {
		t.Error("存在文件应返回 true")
	}

	// 目录代替文件应返回 false
	exists, err = IsConfigFileExists(tmp)
	if err != nil {
		t.Fatalf("IsConfigFileExists() 错误: %v", err)
	}
	if exists {
		t.Error("目录不应视为配置文件")
	}
}

func TestResolveRelativePath(t *testing.T) {
	// 期望值使用 filepath.Join 构造，保证跨平台一致。
	root := filepath.Join(string(os.PathSeparator), "root", ".dvm")
	// 构造当前平台真实绝对路径用于透传测试。
	absPath := filepath.Join(string(os.PathSeparator), "abs", "path")
	if runtime.GOOS == "windows" {
		// Windows 绝对路径需要盘符前缀。
		absPath = "C:" + absPath
	}
	tests := []struct {
		name     string
		root     string
		relative string
		want     string
	}{
		{"simple", root, "runtimes", filepath.Join(root, "runtimes")},
		{"absolute_passthrough", root, absPath, absPath},
		{"dot_relative", root, "." + string(os.PathSeparator) + "cache", filepath.Join(root, "cache")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := ResolveRelativePath(tt.root, tt.relative)
			if got != tt.want {
				t.Errorf("ResolveRelativePath(%q,%q) = %q, want %q", tt.root, tt.relative, got, tt.want)
			}
		})
	}
}
