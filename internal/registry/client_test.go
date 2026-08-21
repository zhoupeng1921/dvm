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

// manifestForVersionSort 为 LatestVersions 测试准备多版本、多段号的数据集。
const manifestForVersionSort = `
[[runtimes]]
tool = "jdk"
version = "17"
url = "https://example.org/jdk-17.zip"
sha256 = "a"
archive = "zip"

[[runtimes]]
tool = "jdk"
version = "17.0.8"
url = "https://example.org/jdk-17.0.8.zip"
sha256 = "b"
archive = "zip"

[[runtimes]]
tool = "jdk"
version = "21"
url = "https://example.org/jdk-21.zip"
sha256 = "c"
archive = "zip"

[[runtimes]]
tool = "jdk"
version = "21.0.2"
url = "https://example.org/jdk-21.0.2.zip"
sha256 = "d"
archive = "zip"

[[runtimes]]
tool = "jdk"
version = "2.9.3"
url = "https://example.org/jdk-old.zip"
sha256 = "e"
archive = "zip"

[[runtimes]]
tool = "jdk"
version = "2.10.0"
url = "https://example.org/jdk-old2.zip"
sha256 = "f"
archive = "zip"

[[runtimes]]
tool = "python"
version = "3.12"
url = "https://example.org/py-3.12.tar.gz"
sha256 = "g"
archive = "tar.gz"
`

func TestClient_LatestVersions_SingleToolSort(t *testing.T) {
	c := NewClient("https://example.org/m", &fakeFetcher{body: manifestForVersionSort})
	got, err := c.LatestVersions(context.Background(), "jdk")
	if err != nil {
		t.Fatalf("LatestVersions(jdk) 错误: %v", err)
	}
	// 预期降序：21.0.2 > 21 > 17.0.8 > 17 > 2.10.0 > 2.9.3
	want := []string{"21.0.2", "21", "17.0.8", "17", "2.10.0", "2.9.3"}
	if len(got) != len(want) {
		t.Fatalf("LatestVersions 长度 = %d, want %d. got=%v", len(got), len(want), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("LatestVersions[%d] = %q, want %q. full=%v", i, got[i], want[i], got)
		}
	}
}

func TestClient_LatestVersions_NumericCompareCorrect(t *testing.T) {
	// 核心断言：2.10.0 > 2.9.3（数值比较，不是字典序）。
	c := NewClient("https://example.org/m", &fakeFetcher{body: manifestForVersionSort})
	got, err := c.LatestVersions(context.Background(), "jdk")
	if err != nil {
		t.Fatalf("LatestVersions 错误: %v", err)
	}
	i210 := indexOf(got, "2.10.0")
	i293 := indexOf(got, "2.9.3")
	if i210 < 0 || i293 < 0 {
		t.Fatalf("应包含 2.10.0 和 2.9.3, got=%v", got)
	}
	if i210 >= i293 {
		t.Errorf("2.10.0 应排在 2.9.3 之前, 2.10.0 idx=%d, 2.9.3 idx=%d, list=%v", i210, i293, got)
	}
}

func TestClient_LatestVersions_NoSuchTool(t *testing.T) {
	c := NewClient("https://example.org/m", &fakeFetcher{body: manifestForVersionSort})
	got, err := c.LatestVersions(context.Background(), "go")
	if err != nil {
		t.Fatalf("LatestVersions(未存在 tool) 不应返回错误, got err=%v", err)
	}
	if len(got) != 0 {
		t.Errorf("LatestVersions(未存在 tool) 应返回空切片, got=%v", got)
	}
}

func TestClient_LatestVersions_FetchError(t *testing.T) {
	sentinel := errors.New("network dead")
	c := NewClient("https://example.org/m", &fakeFetcher{err: sentinel})
	if _, err := c.LatestVersions(context.Background(), "jdk"); err == nil {
		t.Fatal("LatestVersions fetch 错误时应返回错误")
	}
}

func TestClient_LatestVersions_EmptyEndpoint(t *testing.T) {
	c := NewClient("", &fakeFetcher{})
	if _, err := c.LatestVersions(context.Background(), "jdk"); err == nil {
		t.Fatal("LatestVersions endpoint 为空应返回错误")
	}
}

func indexOf(list []string, s string) int {
	for i, v := range list {
		if v == s {
			return i
		}
	}
	return -1
}
