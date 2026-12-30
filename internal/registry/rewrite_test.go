package registry

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"gitee.com/zhoushouyi/dvm/internal/config"
)

type stubBackend struct {
	source   string
	priority int
	manifest *Manifest
}

func (s *stubBackend) Load(context.Context) (*Manifest, error) { return s.manifest, nil }
func (s *stubBackend) Source() string                          { return s.source }
func (s *stubBackend) Priority() int                           { return s.priority }

func TestURLRewriteBackend_RewritesOnlyTargetTool(t *testing.T) {
	origURL := "https://example.invalid/maven/maven-3/3.9.16/binaries/apache-maven-3.9.16-bin.zip"
	inner := &stubBackend{
		source:   "DIR test",
		priority: 0,
		manifest: &Manifest{Runtimes: []RuntimeVersion{
			{Tool: "maven", Version: "3.9.16", URL: origURL, Platform: "windows-x64"},
			{Tool: "node", Version: "22.0.0", URL: "https://example.invalid/node/node-v22.0.0.zip", Platform: "windows-x64"},
		}},
	}
	wrapped := NewURLRewriteBackend(inner, "maven", "https://mirror.example.org/apache/")
	if wrapped.Priority() != 0 {
		t.Errorf("priority = %d, want 0", wrapped.Priority())
	}
	m, err := wrapped.Load(context.Background())
	if err != nil {
		t.Fatalf("Load 失败: %v", err)
	}
	wantMaven := "https://mirror.example.org/apache/maven/maven-3/3.9.16/binaries/apache-maven-3.9.16-bin.zip"
	if m.Runtimes[0].URL != wantMaven {
		t.Errorf("maven URL = %q, want %q", m.Runtimes[0].URL, wantMaven)
	}
	if m.Runtimes[1].URL != inner.manifest.Runtimes[1].URL {
		t.Errorf("node URL 不应被改写: %q", m.Runtimes[1].URL)
	}
	if inner.manifest.Runtimes[0].URL != origURL {
		t.Errorf("内层 manifest 不应被修改: %q", inner.manifest.Runtimes[0].URL)
	}
}

func TestBackendMayProvide_UnwrapsRewrite(t *testing.T) {
	rb := NewRuntimeBackend("node", "https://example.invalid", "", nil)
	wrapped := NewURLRewriteBackend(rb, "maven", "https://mirror.example.org/apache")
	if backendMayProvide(wrapped, "maven") {
		t.Error("被包裹的 node 实时源不应为 maven 加载（会导致无关请求拖慢/超时）")
	}
	if !backendMayProvide(wrapped, "node") {
		t.Error("被包裹的 node 实时源仍应匹配 node")
	}
}

func TestNewClientFromConfig_MavenMirror(t *testing.T) {
	dir := t.TempDir()
	plat := PlatformKey(runtime.GOOS, runtime.GOARCH)
	yaml := fmt.Sprintf("name: maven\nversions:\n  \"3.9.16\":\n    %s:\n      url: https://example.invalid/maven/maven-3/3.9.16/binaries/apache-maven-3.9.16-bin.zip\n      sha512: aabbcc\n      archive: zip\n      home: apache-maven-3.9.16\n      bin:\n        - bin/mvn\n", plat)
	if err := os.WriteFile(filepath.Join(dir, "maven.yaml"), []byte(yaml), 0644); err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{Registry: config.RegistryConfig{
		ProviderPaths:   []string{dir},
		RuntimeDownload: map[string]string{"maven": "aliyun"},
	}}
	client := NewClientFromConfig(cfg, dir, nil)
	rv, err := client.Resolve(context.Background(), "maven", "3.9.16")
	if err != nil {
		t.Fatalf("Resolve 失败: %v", err)
	}
	if !strings.HasPrefix(rv.URL, "https://mirrors.aliyun.com/apache/maven/maven-3/3.9.16/binaries/") {
		t.Errorf("镜像 URL 未生效: %q", rv.URL)
	}

	// 选回 official 时不重写
	cfg.Registry.RuntimeDownload["maven"] = "official"
	rv2, err := NewClientFromConfig(cfg, dir, nil).Resolve(context.Background(), "maven", "3.9.16")
	if err != nil {
		t.Fatalf("Resolve(official) 失败: %v", err)
	}
	if !strings.HasPrefix(rv2.URL, "https://example.invalid/maven/maven-3/") {
		t.Errorf("official URL 不应重写: %q", rv2.URL)
	}
}
