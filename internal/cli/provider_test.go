package cli

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gitee.com/zhoushouyi/dvm/internal/config"
	"gitee.com/zhoushouyi/dvm/internal/system"
)

type fakeHome struct{ home string }

func (f *fakeHome) HomeDir() (string, error) { return f.home, nil }

func newDvmPathsForTest(t *testing.T, home string) system.DvmPaths {
	t.Helper()
	p, err := system.NewPathsResolver(&fakeHome{home: home}).Paths()
	if err != nil {
		t.Fatalf("resolve DvmPaths 失败: %v", err)
	}
	return p
}

func newTestCtx() context.Context { return context.Background() }

func TestRootCmd_HasProviderCommand(t *testing.T) {
	if findCmd("provider") == nil {
		t.Fatal("root 缺少 provider 子命令")
	}
}

func TestProviderCmd_HasSubcommands(t *testing.T) {
	p := findCmd("provider")
	if p == nil {
		t.Fatal("未找到 provider 命令组")
	}
	cases := []string{"add", "list", "remove"}
	for _, use := range cases {
		if findCmdIn(p, use) == nil {
			t.Errorf("provider 缺少子命令: %s", use)
		}
	}
}

// TestProviderAddRemoveConfigRoundTrip 只针对 config.toml 的读写行为做验证：
// provider add/remove 等价于对 cfg.Registry.ProviderPaths 追加（去重）/删除。
func TestProviderAddRemoveConfigRoundTrip(t *testing.T) {
	tmp := t.TempDir()
	p := newDvmPathsForTest(t, tmp)

	loader := config.NewLoader()
	cfg := config.DefaultConfig()
	// 仅测本地 provider：关闭默认实时源，避免被开箱即用的官方源干扰断言。
	cfg.Registry.JDKAPI = ""
	cfg.Registry.RuntimeAPI = map[string]string{}
	// 默认配置里 runtime_download["uv"] 非空会触发 uv 实时源兜底（走网络），测试里一并关掉
	cfg.Registry.RuntimeDownload = map[string]string{}
	cfg.Registry.ProviderPaths = []string{"./registry"}
	if err := loader.Save(p.ConfigFile, cfg); err != nil {
		t.Fatalf("初始保存失败: %v", err)
	}

	cfg2, err := loader.Load(p.ConfigFile)
	if err != nil {
		t.Fatalf("加载失败: %v", err)
	}
	if len(cfg2.Registry.ProviderPaths) != 1 || cfg2.Registry.ProviderPaths[0] != "./registry" {
		t.Errorf("初始 provider 不对: %+v", cfg2.Registry.ProviderPaths)
	}

	// 等价于 provider add "https://example.org/providers.yaml"
	target := "https://example.org/providers.yaml"
	provider := strings.TrimSpace(target)
	found := false
	for _, existing := range cfg2.Registry.ProviderPaths {
		if strings.TrimSpace(existing) == provider {
			found = true
			break
		}
	}
	if found {
		t.Fatalf("provider 应不存在，却被标记为重复: %s", provider)
	}
	cfg2.Registry.ProviderPaths = append(cfg2.Registry.ProviderPaths, provider)
	if err := loader.Save(p.ConfigFile, cfg2); err != nil {
		t.Fatalf("保存失败: %v", err)
	}

	cfg3, _ := loader.Load(p.ConfigFile)
	duplicate := false
	for _, existing := range cfg3.Registry.ProviderPaths {
		if strings.TrimSpace(existing) == provider {
			duplicate = true
			break
		}
	}
	if !duplicate {
		t.Fatalf("追加后 %q 应出现在 ProviderPaths: %+v", provider, cfg3.Registry.ProviderPaths)
	}

	// 等价于 provider remove "./registry"
	toRemove := "./registry"
	out := make([]string, 0, len(cfg3.Registry.ProviderPaths))
	removed := false
	for _, raw := range cfg3.Registry.ProviderPaths {
		if !removed && strings.TrimSpace(raw) == toRemove {
			removed = true
			continue
		}
		out = append(out, raw)
	}
	if !removed {
		t.Fatalf("remove 未命中 %q，现有 %+v", toRemove, cfg3.Registry.ProviderPaths)
	}
	cfg3.Registry.ProviderPaths = out
	if err := loader.Save(p.ConfigFile, cfg3); err != nil {
		t.Fatalf("保存失败: %v", err)
	}
	cfg4, _ := loader.Load(p.ConfigFile)
	if len(cfg4.Registry.ProviderPaths) != 1 || cfg4.Registry.ProviderPaths[0] != target {
		t.Fatalf("remove 后 ProviderPaths 应只剩 %q，实际 %+v", target, cfg4.Registry.ProviderPaths)
	}
}

// TestProviderAggregator_LocalProviderDir 验证 aggregator 对 local YAML 目录的读取能力。
func TestProviderAggregator_LocalProviderDir(t *testing.T) {
	tmp := t.TempDir()
	providersDir := filepath.Join(tmp, "registry")
	if err := ensureDir(providersDir); err != nil {
		t.Fatalf("mkdir 失败: %v", err)
	}
	jdkYAML := "name: jdk\n" +
		"versions:\n" +
		"  \"21\":\n" +
		"    platform:\n" +
		"      windows-x64:\n" +
		"        url: https://example.invalid/jdk-21.zip\n" +
		"        sha256: 0000000000000000000000000000000000000000000000000000000000000000\n" +
		"        archive: zip\n" +
		"        home: .\n" +
		"        bin:\n" +
		"          - bin/java.exe\n"
	if err := writeFile(filepath.Join(providersDir, "jdk.yaml"), jdkYAML); err != nil {
		t.Fatalf("write YAML 失败: %v", err)
	}

	cfg := config.DefaultConfig()
	// 仅测本地 provider：关闭默认实时源，避免被开箱即用的官方源干扰断言。
	cfg.Registry.JDKAPI = ""
	cfg.Registry.RuntimeAPI = map[string]string{}
	// 默认配置里 runtime_download["uv"] 非空会触发 uv 实时源兜底（走网络），测试里一并关掉
	cfg.Registry.RuntimeDownload = map[string]string{}
	cfg.Registry.ProviderPaths = []string{providersDir}
	p := newDvmPathsForTest(t, tmp) // baseDir = tmp/.dvm（providersDir 是绝对路径，不依赖它）

	client := buildRegistryClient(cfg, p, nil)
	m, err := client.Fetch(newTestCtx())
	if err != nil {
		t.Fatalf("Fetch 失败: %v", err)
	}
	if len(m.Runtimes) != 1 {
		t.Fatalf("期望 1 条 RuntimeVersion，实际 %d: %+v", len(m.Runtimes), m.Runtimes)
	}
	rv := m.Runtimes[0]
	if rv.Tool != "jdk" || rv.Version != "21" || rv.URL != "https://example.invalid/jdk-21.zip" {
		t.Errorf("RuntimeVersion 解析异常: %+v", rv)
	}
}

// TestRegistryList_WithLocalProvider 用 aggregator 通路验证 registry list 场景。
func TestRegistryList_WithLocalProvider(t *testing.T) {
	tmp := t.TempDir()
	providersDir := filepath.Join(tmp, "registry")
	if err := ensureDir(providersDir); err != nil {
		t.Fatalf("mkdir 失败: %v", err)
	}
	yamlData := "name: maven\n" +
		"versions:\n" +
		"  \"3.9.16\":\n" +
		"    platform:\n" +
		"      windows-x64:\n" +
		"        url: https://example.invalid/maven-3.9.16.zip\n" +
		"        sha512: 0000\n" +
		"        archive: zip\n" +
		"        bin:\n" +
		"          - bin/mvn.cmd\n"
	if err := writeFile(filepath.Join(providersDir, "maven.yaml"), yamlData); err != nil {
		t.Fatalf("write YAML 失败: %v", err)
	}
	cfg := config.DefaultConfig()
	// 仅测本地 provider：关闭默认实时源，避免被开箱即用的官方源干扰断言。
	cfg.Registry.JDKAPI = ""
	cfg.Registry.RuntimeAPI = map[string]string{}
	// 默认配置里 runtime_download["uv"] 非空会触发 uv 实时源兜底（走网络），测试里一并关掉
	cfg.Registry.RuntimeDownload = map[string]string{}
	cfg.Registry.ProviderPaths = []string{providersDir}
	p := newDvmPathsForTest(t, tmp)
	client := buildRegistryClient(cfg, p, nil)
	m, err := client.Fetch(newTestCtx())
	if err != nil {
		t.Fatalf("Fetch 失败: %v", err)
	}
	byTool := map[string][]string{}
	for _, rv := range m.Runtimes {
		byTool[rv.Tool] = append(byTool[rv.Tool], rv.Version)
	}
	vers, ok := byTool["maven"]
	if !ok {
		t.Fatalf("未找到 maven，分组: %+v", byTool)
	}
	if len(vers) != 1 || vers[0] != "3.9.16" {
		t.Errorf("maven 版本不对: %+v", vers)
	}
}

// TestInstallCmd_RegistryAccessWithoutLegacyURL 验证 cfg.Registry.URL 为空时 aggregator 仍能解析。
func TestInstallCmd_RegistryAccessWithoutLegacyURL(t *testing.T) {
	tmp := t.TempDir()
	providersDir := filepath.Join(tmp, "registry")
	if err := ensureDir(providersDir); err != nil {
		t.Fatalf("mkdir 失败: %v", err)
	}
	jdkYAML := "name: jdk\n" +
		"versions:\n" +
		"  \"17\":\n" +
		"    platform:\n" +
		"      windows-x64:\n" +
		"        url: https://example.invalid/jdk17.zip\n" +
		"        sha256: 0000000000000000000000000000000000000000000000000000000000000000\n" +
		"        archive: zip\n" +
		"        home: .\n" +
		"        bin:\n" +
		"          - bin/java.exe\n"
	if err := writeFile(filepath.Join(providersDir, "jdk.yaml"), jdkYAML); err != nil {
		t.Fatalf("write YAML 失败: %v", err)
	}
	cfg := config.DefaultConfig()
	// 仅测本地 provider：关闭默认实时源，避免被开箱即用的官方源干扰断言。
	cfg.Registry.JDKAPI = ""
	cfg.Registry.RuntimeAPI = map[string]string{}
	// 默认配置里 runtime_download["uv"] 非空会触发 uv 实时源兜底（走网络），测试里一并关掉
	cfg.Registry.RuntimeDownload = map[string]string{}
	cfg.Registry.ProviderPaths = []string{providersDir}
	p := newDvmPathsForTest(t, tmp)
	client := buildRegistryClient(cfg, p, nil)
	rv, err := client.Resolve(newTestCtx(), "jdk", "17")
	if err != nil {
		t.Fatalf("Resolve 失败: %v", err)
	}
	if rv.URL != "https://example.invalid/jdk17.zip" {
		t.Errorf("Resolve URL 错: %+v", rv)
	}
}

// ---------------- tiny filesystem helpers (safe on all platforms) ----------------

func ensureDir(dir string) error { return os.MkdirAll(dir, 0o755) }
func writeFile(path, content string) error {
	if err := ensureDir(filepath.Dir(path)); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(content), 0o644)
}
