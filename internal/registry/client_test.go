package registry

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
)

// fakeFetcher 是 Fetcher 的测试替身。
type fakeFetcher struct {
	body string
	err  error
}

func (f *fakeFetcher) Fetch(ctx context.Context, url string) (io.ReadCloser, error) {
	if f.err != nil {
		return nil, f.err
	}
	return io.NopCloser(strings.NewReader(f.body)), nil
}

const validManifest = `
[[runtimes]]
tool = "jdk"
version = "17"
url = "https://example.org/jdk-17.zip"
sha256 = "abc123"
archive = "zip"

[[runtimes]]
tool = "jdk"
version = "21"
url = "https://example.org/jdk-21.tar.gz"
sha256 = "def456"
archive = "tar.gz"

[[runtimes]]
tool = "python"
version = "3.12"
url = "https://example.org/python-3.12.tar.gz"
sha256 = "ghi789"
archive = "tar.gz"
`

func TestClient_FetchEmptyEndpoint(t *testing.T) {
	c := NewClient("", &fakeFetcher{})
	if _, err := c.Fetch(context.Background()); err == nil {
		t.Fatal("Fetch() endpoint 为空时应返回错误")
	}
}

func TestClient_FetchValidManifest(t *testing.T) {
	c := NewClient("https://example.org/manifest.toml", &fakeFetcher{body: validManifest})
	m, err := c.Fetch(context.Background())
	if err != nil {
		t.Fatalf("Fetch() 错误: %v", err)
	}
	if len(m.Runtimes) != 3 {
		t.Fatalf("Manifest.Runtimes 长度 = %d, want 3", len(m.Runtimes))
	}
	// 校验第一条记录。
	first := m.Runtimes[0]
	if first.Tool != "jdk" || first.Version != "17" {
		t.Errorf("第一条记录 = %s@%s, want jdk@17", first.Tool, first.Version)
	}
	if first.Archive != "zip" {
		t.Errorf("第一条 Archive = %q, want zip", first.Archive)
	}
}

func TestClient_FetchFetcherError(t *testing.T) {
	sentinel := errors.New("network down")
	c := NewClient("https://example.org/manifest.toml", &fakeFetcher{err: sentinel})
	if _, err := c.Fetch(context.Background()); err == nil {
		t.Fatal("Fetch() fetcher 错误时应返回错误")
	}
}

func TestClient_FetchMalformedTOML(t *testing.T) {
	c := NewClient("https://example.org/manifest.toml", &fakeFetcher{body: "{not toml"})
	if _, err := c.Fetch(context.Background()); err == nil {
		t.Fatal("Fetch() 损坏 TOML 应返回错误")
	}
}

func TestClient_ResolveFound(t *testing.T) {
	c := NewClient("https://example.org/manifest.toml", &fakeFetcher{body: validManifest})
	rv, err := c.Resolve(context.Background(), "jdk", "21")
	if err != nil {
		t.Fatalf("Resolve(jdk,21) 错误: %v", err)
	}
	if rv.Tool != "jdk" {
		t.Errorf("Tool = %q, want jdk", rv.Tool)
	}
	if rv.Version != "21" {
		t.Errorf("Version = %q, want 21", rv.Version)
	}
	if rv.Archive != "tar.gz" {
		t.Errorf("Archive = %q, want tar.gz", rv.Archive)
	}
	if rv.URL == "" {
		t.Error("URL 不应为空（来自 manifest）")
	}
	if rv.SHA256 == "" {
		t.Error("SHA256 不应为空")
	}
}

func TestClient_ResolveNotFound(t *testing.T) {
	c := NewClient("https://example.org/manifest.toml", &fakeFetcher{body: validManifest})
	_, err := c.Resolve(context.Background(), "go", "1.22")
	if err == nil {
		t.Fatal("Resolve(未注册 tool) 应返回错误")
	}
}

func TestClient_ResolveEmptyEndpoint(t *testing.T) {
	c := NewClient("", &fakeFetcher{})
	if _, err := c.Resolve(context.Background(), "jdk", "21"); err == nil {
		t.Fatal("Resolve() endpoint 为空时应返回错误")
	}
}
