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

// ---------- Phase 2.1 版本前缀匹配 ----------

func TestMatchVersionPrefix_EdgeCases(t *testing.T) {
	cases := []struct {
		ver    string
		prefix string
		want   bool
	}{
		// exact
		{"3", "3", true},
		{"3.9.16", "3.9.16", true},
		// dot-separated prefix (the intended semantic)
		{"3.9.16", "3", true},
		{"3.9.16", "3.9", true},
		{"3.9", "3", true},
		// no partial segment match: "3" must NOT match "30" or "3x"
		{"30", "3", false},
		{"3.10", "3.9", false},
		{"3x", "3", false},
		{"21.0.10", "21.0.1", false},  // 分段语义: 21.0.10 段2=10 ≠ 段2=1，不匹配
		{"21.0.1", "21.0.1", true},    // 完全相等
		{"21.0.1_1", "21.0.1", false}, // 但非 "." 分隔的后缀不算
		{"21.0.2", "21.0.1", false},
		{"21.0.2", "2.1", false},
		// empty
		{"", "3", false},
		{"3.9", "", false},
		{"", "", false},
	}
	for _, c := range cases {
		got := matchVersionPrefix(c.ver, c.prefix)
		if got != c.want {
			t.Errorf("matchVersionPrefix(%q, %q) = %v, want %v", c.ver, c.prefix, got, c.want)
		}
	}
}

const manifestForPrefixResolve = `
[[runtimes]]
tool = "maven"
version = "3.8.8"
url = "https://example.invalid/maven-3.8.8.zip"
sha256 = "m388"
archive = "zip"

[[runtimes]]
tool = "maven"
version = "3.9.6"
url = "https://example.invalid/maven-3.9.6.zip"
sha256 = "m396"
archive = "zip"

[[runtimes]]
tool = "maven"
version = "3.9.16"
url = "https://example.invalid/maven-3.9.16.zip"
sha256 = "m3916"
archive = "zip"

[[runtimes]]
tool = "maven"
version = "4.0.0-alpha-2"
url = "https://example.invalid/maven-4.0.0.zip"
sha256 = "m4"
archive = "zip"
`

func TestHttpClient_ResolvePrefix_PicksHighest3x(t *testing.T) {
	c := NewClient("https://example.invalid/m.toml", &fakeFetcher{body: manifestForPrefixResolve})
	// prefix "3" → 最高的 3.x 是 3.9.16
	rv, err := c.Resolve(context.Background(), "maven", "3")
	if err != nil {
		t.Fatalf("Resolve(maven,3) 错误: %v", err)
	}
	if rv.Version != "3.9.16" {
		t.Errorf("maven@3 应解析到最高 3.x = 3.9.16, got %q", rv.Version)
	}
	if rv.SHA256 != "m3916" {
		t.Errorf("SHA256 不匹配: %q (want m3916)", rv.SHA256)
	}

	// prefix "3.9" → 3.9.16
	rv, err = c.Resolve(context.Background(), "maven", "3.9")
	if err != nil {
		t.Fatalf("Resolve(maven,3.9) 错误: %v", err)
	}
	if rv.Version != "3.9.16" {
		t.Errorf("maven@3.9 应解析到 3.9.16, got %q", rv.Version)
	}

	// exact 3.9.6 优先（不提升到 3.9.16）
	rv, err = c.Resolve(context.Background(), "maven", "3.9.6")
	if err != nil {
		t.Fatalf("Resolve(maven,3.9.6) 错误: %v", err)
	}
	if rv.Version != "3.9.6" {
		t.Errorf("maven@3.9.6 精确匹配应返回 3.9.6, got %q", rv.Version)
	}

	// prefix "5" 无匹配 → 错误
	_, err = c.Resolve(context.Background(), "maven", "5")
	if err == nil {
		t.Fatal("maven@5 应返回错误")
	}
	if !strings.Contains(err.Error(), "maven@5") {
		t.Errorf("错误信息应包含 %q, got: %v", "maven@5", err)
	}
}

func TestPickBestMatch_PlatformPriorityWithinBestVersion(t *testing.T) {
	// 构造候选：
	//   3.9.16 linux-x64 条目（更高版本但非当前平台）
	//   3.9.6  windows-x64 条目
	//   3.9.16 windows-x64 条目 (后来加入，测试应精确 win 匹配 3.9.16)
	//   3.9.6  "" (wildcard)
	cands := []RuntimeVersion{
		{Tool: "maven", Version: "3.9.16", Platform: "linux-x64", URL: "L"},
		{Tool: "maven", Version: "3.9.6",  Platform: "windows-x64", URL: "W-3.9.6"},
		{Tool: "maven", Version: "3.9.16", Platform: "windows-x64", URL: "W-3.9.16"},
		{Tool: "maven", Version: "3.9.6",  Platform: "", URL: "WC-3.9.6"},
	}
	rv, viaPrefix, ok := pickBestMatch(cands, "3", "windows-x64")
	if !ok {
		t.Fatal("应能匹配 maven@3 (prefix)")
	}
	if !viaPrefix {
		t.Error("viaPrefix 应为 true（非精确 match）")
	}
	if rv.Version != "3.9.16" || rv.URL != "W-3.9.16" {
		t.Errorf("应选择 3.9.16/windows-x64, got %+v", rv)
	}

	// 去掉 win 的 3.9.16 条目（保留 3.9.16/linux），此时应自动降级到"次高版本 3.9.6/win"
	// （而不是报错"该版本不支持本平台"）。
	cands2 := []RuntimeVersion{
		{Tool: "maven", Version: "3.9.16", Platform: "linux-x64", URL: "L"},
		{Tool: "maven", Version: "3.9.6",  Platform: "windows-x64", URL: "W-3.9.6"},
	}
	rv2, viaPrefix2, ok2 := pickBestMatch(cands2, "3", "windows-x64")
	if !ok2 {
		t.Fatal("最高版本组内无本平台且无 wildcard 时，应自动降级到次高版本组")
	}
	if !viaPrefix2 {
		t.Error("viaPrefix2 应为 true")
	}
	if rv2.Version != "3.9.6" || rv2.URL != "W-3.9.6" {
		t.Errorf("期望降级到 3.9.6/win, got %+v", rv2)
	}
}
