package registry

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gitee.com/zhoushouyi/dvm/internal/config"
)

// -------------------- fake fetcher for multi-URL --------------------

// multiFetcher 按 URL 精确匹配返回 body；否则返回 404 错误。
type multiFetcher struct {
	responses map[string]string // url -> body
	hits      map[string]int    // url -> hits count, 测试用
}

func newMultiFetcher(responses map[string]string) *multiFetcher {
	return &multiFetcher{responses: responses, hits: map[string]int{}}
}

func (m *multiFetcher) Fetch(ctx context.Context, url string) (io.ReadCloser, error) {
	_ = ctx
	m.hits[url]++
	b, ok := m.responses[url]
	if !ok {
		return nil, fmt.Errorf("404 (fake): %s", url)
	}
	return io.NopCloser(strings.NewReader(b)), nil
}

// -------------------- TR-3.1 Legacy Only --------------------

// 仅 TOML backend 时，AggregatorClient 行为与旧 NewClient 等价：
// 跑 client_test.go 中所有原用例可视为回归。这里再追加一条直接对 Aggregator 做等价断言。
func TestAggregatorClient_LegacyOnly(t *testing.T) {
	const tomlManifest = `
[[runtimes]]
tool = "jdk"
version = "17"
url = "https://example.org/jdk-17.zip"
sha256 = "abc123"
archive = "zip"

[[runtimes]]
tool = "jdk"
version = "21"
url = "https://example.org/jdk-21.zip"
sha256 = "def456"
archive = "zip"
`
	fe := &fakeFetcher{body: tomlManifest}
	agg := NewAggregatorClient(NewTOMLRemoteBackend("https://ex/manifest.toml", fe))
	ctx := context.Background()

	// Resolve 两种工具等价。
	rv, err := agg.Resolve(ctx, "jdk", "17")
	if err != nil {
		t.Fatalf("Resolve jdk@17: %v", err)
	}
	if rv.URL != "https://example.org/jdk-17.zip" {
		t.Errorf("URL=%q", rv.URL)
	}
	if rv.LegacySHA256() != "abc123" {
		t.Errorf("LegacySHA256=%q want abc123", rv.LegacySHA256())
	}
	// LatestVersions 排序降序：21 > 17。
	vs, err := agg.LatestVersions(ctx, "jdk")
	if err != nil {
		t.Fatalf("LatestVersions: %v", err)
	}
	if len(vs) != 2 || vs[0] != "21" || vs[1] != "17" {
		t.Errorf("排序结果: %+v", vs)
	}
}

// -------------------- TR-3.2 Merge NoConflict --------------------

func TestAggregatorClient_Merge_NoConflict(t *testing.T) {
	// Backend A (TOML): jdk@17
	tomlBody := `
[[runtimes]]
tool = "jdk"
version = "17"
url = "https://a/jdk17.zip"
archive = "zip"
`
	// Backend B (LocalProviderDir): jdk@21 + maven@3.9
	tmp := t.TempDir()
	err := os.WriteFile(filepath.Join(tmp, "jdk.yaml"), []byte(`
name: jdk
versions:
  "21":
    `+PlatformKey("windows", "amd64")+`:
      url: "https://b/jdk21.zip"
      archive: zip
`), 0644)
	if err != nil {
		t.Fatal(err)
	}
	err = os.WriteFile(filepath.Join(tmp, "maven.yaml"), []byte(`
name: maven
versions:
  "3.9":
    `+PlatformKey("windows", "amd64")+`:
      url: "https://b/mvn.zip"
      archive: zip
      bin:
        - bin/mvn.cmd
`), 0644)
	if err != nil {
		t.Fatal(err)
	}

	agg := NewAggregatorClient(
		NewTOMLRemoteBackend("https://a/manifest.toml", &fakeFetcher{body: tomlBody}),
		NewLocalProviderDirBackend(tmp),
	)
	ctx := context.Background()
	m, err := agg.Fetch(ctx)
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	// JDK latest 排序：21 > 17。
	vs, err := agg.LatestVersions(ctx, "jdk")
	if err != nil {
		t.Fatal(err)
	}
	if len(vs) != 2 || vs[0] != "21" || vs[1] != "17" {
		t.Errorf("jdk 版本排序=%+v", vs)
	}
	mvs, err := agg.LatestVersions(ctx, "maven")
	if err != nil {
		t.Fatal(err)
	}
	if len(mvs) != 1 || mvs[0] != "3.9" {
		t.Errorf("maven 版本=%+v", mvs)
	}
	_ = m
}

// -------------------- TR-3.3 Triple Conflict --------------------

func TestAggregatorClient_TripleConflictDetected(t *testing.T) {
	tmp := t.TempDir()
	// 两个本地 provider 目录，都提供 jdk@21 windows-x64，但 URL 不同 → 冲突。
	dir1 := filepath.Join(tmp, "p1")
	dir2 := filepath.Join(tmp, "p2")
	if err := os.MkdirAll(dir1, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dir2, 0755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(dir1, "jdk.yaml"), []byte(`
name: jdk
versions:
  "21":
    `+PlatformKey("windows", "amd64")+`:
      url: "https://src1/jdk21.zip"
      archive: zip
`), 0644)
	_ = os.WriteFile(filepath.Join(dir2, "jdk.yaml"), []byte(`
name: jdk
versions:
  "21":
    `+PlatformKey("windows", "amd64")+`:
      url: "https://src2/jdk21-different.zip"
      archive: zip
`), 0644)
	agg := NewAggregatorClient(
		NewLocalProviderDirBackend(dir1),
		NewLocalProviderDirBackend(dir2),
	)
	_, err := agg.Fetch(context.Background())
	if err == nil {
		t.Fatal("应报冲突错误")
	}
	var ae *AggregateError
	ok := false
	// 用 errors.As 需要额外 import errors；这里 type-switch 简单稳妥。
	switch e := err.(type) {
	case *AggregateError:
		ae = e
		ok = true
	}
	if !ok {
		// 再检查是否包含冲突关键词（AggregateError.Error 开头含"规范化版本冲突"）。
		if !strings.Contains(err.Error(), "规范化版本冲突") {
			t.Fatalf("错误类型非 AggregateError 且不含关键词: %T: %v", err, err)
		}
	} else {
		if len(ae.Conflicts) == 0 {
			t.Fatalf("AggregateError Conflicts 空: %+v", ae)
		}
		c := ae.Conflicts[0]
		if c.Tool != "jdk" || c.Version != "21" {
			t.Errorf("冲突三元组不对: %+v", c)
		}
		// 来源需要列两个 ProviderFile。
	}
}


// PriorityBackend 覆盖：实时源（Oracle/Adoptium, Priority=10）与静态本地 provider
// (Priority=0) 提供相同 (Tool,Version,Platform) 但 URL 不同时，保留高优先条目且不报冲突。
type testStaticBackend struct {
	m Manifest
}

func (b *testStaticBackend) Load(context.Context) (*Manifest, error) { return &b.m, nil }
func (b *testStaticBackend) Source() string                          { return "TEST-STATIC" }

type testLiveBackend struct {
	m Manifest
}

func (b *testLiveBackend) Load(context.Context) (*Manifest, error) { return &b.m, nil }
func (b *testLiveBackend) Source() string                          { return "TEST-LIVE" }
func (b *testLiveBackend) Priority() int                           { return 10 }

func TestAggregatorClient_HighPriorityOverridesStatic(t *testing.T) {
	static := &Manifest{Runtimes: []RuntimeVersion{{
		Tool: "jdk", Version: "21", Platform: "windows-x64", URL: "https://static/jdk21.zip",
		Archive: "zip", ProviderFile: "static",
	}}}
	live := &Manifest{Runtimes: []RuntimeVersion{{
		Tool: "jdk", Version: "21", Platform: "windows-x64", URL: "https://live/jdk21.zip",
		Archive: "zip", ProviderFile: "live",
	}}}
	a := &AggregatorClient{backends: []Backend{
		&testStaticBackend{m: *static},
		&testLiveBackend{m: *live},
	}}
	m, err := a.Fetch(context.Background())
	if err != nil {
		t.Fatalf("高优先级覆盖不应报冲突: %v", err)
	}
	if len(m.Runtimes) != 1 {
		t.Fatalf("应保留 1 条，got %d", len(m.Runtimes))
	}
	if m.Runtimes[0].URL != "https://live/jdk21.zip" {
		t.Errorf("应保留高优先级 live URL，got %q", m.Runtimes[0].URL)
	}
	if m.Runtimes[0].ProviderFile != "live" {
		t.Errorf("ProviderFile 应来自 live，got %q", m.Runtimes[0].ProviderFile)
	}
}

// -------------------- TR-3.4 NewClientFromConfig 路径分派 --------------------

func TestNewClientFromConfig_AllPaths(t *testing.T) {
	tmp := t.TempDir()
	localRel := "./local-providers"
	_ = os.MkdirAll(filepath.Join(tmp, localRel), 0755)
	cfg := &config.Config{
		Paths:    config.PathsConfig{Runtimes: "runtimes", Shims: "shims", Cache: "cache"},
		Registry: config.RegistryConfig{
			URL:            "https://ex/manifest.toml",
			EntrypointYAML: "https://ex/entry.yaml",
			ProviderPaths: []string{
				localRel,                          // relative local
				"file://" + filepath.Join(tmp, "abs-providers"), // file:// prefix absolute
				"https://ex/yaml-index.yaml",
			},
		},
	}
	fetcher := newMultiFetcher(map[string]string{
		"https://ex/manifest.toml":      "[[runtimes]]\ntool=\"x\"\nversion=\"1\"\nurl=\"https://x/x.zip\"\narchive=\"zip\"\n",
		"https://ex/entry.yaml":         "name: entrytool\nversions: {}\n",
		"https://ex/yaml-index.yaml":    "tools:\n  far: \"https://ex/far.yaml\"\n",
		"https://ex/far.yaml":           "name: far\nversions: {}\n",
	})
	cli := NewClientFromConfig(cfg, tmp, fetcher)
	agg, ok := cli.(*AggregatorClient)
	if !ok {
		t.Fatalf("NewClientFromConfig 返回类型=%T 期望 *AggregatorClient", cli)
	}
	// 预期 backend 数：
	// 1) TOML(URL)  2) EntrypointYAML  3) relative local  4) file:// abs  5) https remote
	if len(agg.backends) != 5 {
		t.Fatalf("backends 数量=%d want 5 (backends=%+v)", len(agg.backends), describeBackends(agg.backends))
	}
	// 顺序验证来源字符串粗略判断：
	names := make([]string, 0, len(agg.backends))
	for _, b := range agg.backends {
		names = append(names, b.Source())
	}
	checks := []struct{ idx int; prefix string }{
		{0, "TOML https://ex/manifest.toml"},
		{1, "YAML https://ex/entry.yaml"},
		{2, "DIR "},  // relative
		{3, "DIR "},  // file:// abs
		{4, "YAML https://ex/yaml-index.yaml"},
	}
	for _, c := range checks {
		if !strings.HasPrefix(names[c.idx], c.prefix) {
			t.Errorf("backend[%d]=%q，前缀应含 %q", c.idx, names[c.idx], c.prefix)
		}
	}
	// 远程 URL 请求应在 Fetch 时触发：调用一次 Fetch 检查 hits。
	if _, err := agg.Fetch(context.Background()); err != nil {
		t.Fatalf("Fetch err=%v", err)
	}
	if fetcher.hits["https://ex/manifest.toml"] != 1 ||
		fetcher.hits["https://ex/entry.yaml"] != 1 ||
		fetcher.hits["https://ex/yaml-index.yaml"] != 1 ||
		fetcher.hits["https://ex/far.yaml"] != 1 {
		t.Errorf("fetch hits=%+v 期望各 URL 各 hit 1 次", fetcher.hits)
	}
}

func describeBackends(bs []Backend) []string {
	out := make([]string, 0, len(bs))
	for _, b := range bs {
		out = append(out, fmt.Sprintf("%T(%s)", b, b.Source()))
	}
	return out
}

// -------------------- 附加：remote entrypoint 索引分派 --------------------

func TestYAMLRemoteEntrypointBackend_IndexAndToolResolve(t *testing.T) {
	mf := newMultiFetcher(map[string]string{
		"https://ex/providers/index.yaml": "tools:\n  jdk: ./jdk.yaml\n  mvn: maven.yaml\n",
		"https://ex/providers/jdk.yaml": `
name: jdk
versions:
  "21":
    ` + PlatformKey("windows", "amd64") + `:
      url: "https://ex/jdk21.zip"
      archive: zip
`,
		"https://ex/providers/maven.yaml": `
name: maven
versions:
  "3.9":
    ` + PlatformKey("windows", "amd64") + `:
      url: "https://ex/mvn.zip"
      archive: zip
`,
	})
	be := NewYAMLRemoteEntrypointBackend("https://ex/providers/index.yaml", mf)
	m, err := be.Load(context.Background())
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	tools := map[string]struct{}{}
	for _, rv := range m.Runtimes {
		tools[rv.Tool] = struct{}{}
	}
	if _, ok := tools["jdk"]; !ok {
		t.Errorf("缺少 jdk: %+v", m.Runtimes)
	}
	if _, ok := tools["maven"]; !ok {
		t.Errorf("缺少 maven: %+v", m.Runtimes)
	}
}

// 附加：冲突时不同 URL 同三元组才判冲突；URL 一致（镜像重复）不判冲突。
func TestAggregatorClient_SameURL_NoConflict(t *testing.T) {
	tmp := t.TempDir()
	dir1 := filepath.Join(tmp, "p1")
	dir2 := filepath.Join(tmp, "p2")
	_ = os.MkdirAll(dir1, 0755)
	_ = os.MkdirAll(dir2, 0755)
	same := `
name: jdk
versions:
  "21":
    ` + PlatformKey("windows", "amd64") + `:
      url: "https://same/jdk21.zip"
      archive: zip
`
	_ = os.WriteFile(filepath.Join(dir1, "jdk.yaml"), []byte(same), 0644)
	_ = os.WriteFile(filepath.Join(dir2, "jdk.yaml"), []byte(same), 0644)
	agg := NewAggregatorClient(
		NewLocalProviderDirBackend(dir1),
		NewLocalProviderDirBackend(dir2),
	)
	m, err := agg.Fetch(context.Background())
	if err != nil {
		t.Fatalf("相同 URL 不应冲突: %v", err)
	}
	if len(m.Runtimes) != 1 {
		t.Errorf("runtimes len=%d want 1", len(m.Runtimes))
	}
}

// 附加：httptest + YAMLRemoteEntrypointBackend 单 provider（入口 YAML 本身就是 doc）。
func TestYAMLRemoteEntrypointBackend_SingleDoc(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `
name: go
versions:
  "1.24":
    `+PlatformKey("windows", "amd64")+`:
      url: "https://go.dev/dl/go.zip"
      archive: zip
`)
	}))
	defer srv.Close()
	be := NewYAMLRemoteEntrypointBackend(srv.URL, newHTTPLikeFetcher())
	m, err := be.Load(context.Background())
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(m.Runtimes) != 1 || m.Runtimes[0].Tool != "go" {
		t.Errorf("Runtimes=%+v", m.Runtimes)
	}
}

// newHTTPLikeFetcher 返回一个基于 default HTTP client 的 Fetcher（用于 httptest server）。
func newHTTPLikeFetcher() Fetcher {
	return &httpLikeFetcher{c: http.DefaultClient}
}

type httpLikeFetcher struct {
	c *http.Client
}

func (h *httpLikeFetcher) Fetch(ctx context.Context, url string) (io.ReadCloser, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := h.c.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		resp.Body.Close()
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return resp.Body, nil
}

func TestAggregatorClient_RuntimeAPIFallback(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Registry.RuntimeDownload = map[string]string{"node": "tuna"}
	rt := NewRuntimeBackend("node", RuntimeOfficialAPIs["node"], "tuna",
		&routeFetcher{
			available: `[{"version":"v22.12.0"}]`,
			assets: map[string]string{
				"/index.json": `[{"version":"v22.12.0"},{"version":"v20.17.0"}]`,
			},
		}).WithMirrors(MergeRuntimePresetMirrors(nil))
	agg := &AggregatorClient{backends: []Backend{rt}}
	m, err := agg.Fetch(context.Background())
	if err != nil { t.Fatalf("Fetch: %v", err) }
	if len(m.Runtimes) == 0 { t.Fatal("应返回实时版本") }
}
