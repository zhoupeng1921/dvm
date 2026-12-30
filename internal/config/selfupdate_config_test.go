package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDefaultConfig_SelfUpdateURL(t *testing.T) {
	cfg := DefaultConfig()
	if cfg.Registry.SelfUpdateURL == "" {
		t.Fatal("DefaultConfig().Registry.SelfUpdateURL 不应为空")
	}
}

func TestLoader_SelfUpdateURL_Roundtrip(t *testing.T) {
	tmp := t.TempDir()
	cfgFile := filepath.Join(tmp, "config.toml")
	loader := NewLoader()

	const custom = "https://example.invalid/dvm/latest.json"
	cfg := DefaultConfig()
	cfg.Registry.SelfUpdateURL = custom
	if err := loader.Save(cfgFile, cfg); err != nil {
		t.Fatalf("Save 失败: %v", err)
	}
	loaded, err := loader.Load(cfgFile)
	if err != nil {
		t.Fatalf("Load 失败: %v", err)
	}
	if loaded.Registry.SelfUpdateURL != custom {
		t.Errorf("SelfUpdateURL = %q, want %q", loaded.Registry.SelfUpdateURL, custom)
	}
}

func TestLoader_SelfUpdateURL_LegacyFallback(t *testing.T) {
	tmp := t.TempDir()
	cfgFile := filepath.Join(tmp, "config.toml")
	legacy := `
[paths]
runtimes = "runtimes"
shims = "shims"
cache = "cache"

[registry]
url = ""
`
	if err := os.WriteFile(cfgFile, []byte(legacy), 0644); err != nil {
		t.Fatalf("WriteFile 失败: %v", err)
	}
	loaded, err := NewLoader().Load(cfgFile)
	if err != nil {
		t.Fatalf("Load 失败: %v", err)
	}
	if loaded.Registry.SelfUpdateURL != DefaultConfig().Registry.SelfUpdateURL {
		t.Errorf("旧配置缺少 self_update_url 时应回落默认值，得到 %q", loaded.Registry.SelfUpdateURL)
	}
}
