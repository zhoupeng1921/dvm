package registry

import (
	"context"
	"strings"
	"testing"
)

func newTestRuntimeBackend(tool, apiBase, download string, body map[string]string) *RuntimeBackend {
	return &RuntimeBackend{
		tool:     tool,
		apiBase:  apiBase,
		download: download,
		mirrors:  map[string]string{},
		fetcher:  &routeFetcher{available: "", assets: map[string]string{}},
		goos:     "windows",
		goarch:   "amd64",
	}
}

func TestRuntimeBackend_NodeLoad(t *testing.T) {
	b := newTestRuntimeBackend("node", "https://nodejs.org/dist", "", nil)
	f := &routeFetcher{available: `{"version":"v22.12.0"}`, assets: map[string]string{}}
	b.fetcher = f
	// node uses /index.json; routeFetcher hits by substring.
	f.assets["/index.json"] = `[{"version":"v22.12.0"}]`
	m, err := b.Load(context.Background())
	if err != nil {
		t.Fatalf("node Load: %v", err)
	}
	if len(m.Runtimes) == 0 {
		t.Fatal("node 应返回条目")
	}
	rv := m.Runtimes[0]
	if rv.Tool != "node" || rv.ProviderFile != "node:official" {
		t.Errorf("tool/provider=%q/%q", rv.Tool, rv.ProviderFile)
	}
	if !strings.HasPrefix(rv.URL, "https://nodejs.org/dist/") {
		t.Errorf("URL=%q", rv.URL)
	}
}

func TestRuntimeBackend_GoLoad(t *testing.T) {
	b := NewRuntimeBackend("go", "https://go.dev/dl", "", &routeFetcher{
		available: "[]",
		assets: map[string]string{
			"/?mode=json&include=all": `[{"version":"go1.24.6","files":[{"filename":"go1.24.6.windows-amd64.zip","os":"windows","arch":"amd64","kind":"archive","sha256":"abc"}]}]`,
		},
	})
	m, err := b.Load(context.Background())
	if err != nil {
		t.Fatalf("go Load: %v", err)
	}
	if len(m.Runtimes) != 1 {
		t.Fatalf("go 条目应 1 条，got %d", len(m.Runtimes))
	}
	want := "https://go.dev/dl/go1.24.6.windows-amd64.zip"
	if m.Runtimes[0].URL != want {
		t.Errorf("URL=%q want %q", m.Runtimes[0].URL, want)
	}
	if m.Runtimes[0].HashHex != "abc" {
		t.Errorf("HashHex=%q", m.Runtimes[0].HashHex)
	}
}

func TestRuntimeBackend_GoMirror(t *testing.T) {
	b := NewRuntimeBackend("go", "https://go.dev/dl", "tuna", &routeFetcher{
		available: "[]",
		assets: map[string]string{
			"/?mode=json&include=all": `[{"version":"go1.24.6","files":[{"filename":"go1.24.6.windows-amd64.zip","os":"windows","arch":"amd64","kind":"archive","sha256":"abc"}]}]`,
		},
	}).WithMirrors(map[string]string{"go:tuna": "https://mirrors.tuna.tsinghua.edu.cn/golang"})
	m, err := b.Load(context.Background())
	if err != nil {
		t.Fatalf("go mirror Load: %v", err)
	}
	want := "https://mirrors.tuna.tsinghua.edu.cn/golang/go1.24.6.windows-amd64.zip"
	if m.Runtimes[0].URL != want {
		t.Errorf("URL=%q want %q", m.Runtimes[0].URL, want)
	}
}

func TestRuntimeBackend_UnknownMirrorRejected(t *testing.T) {
	b := NewRuntimeBackend("go", "https://go.dev/dl", "nosuchmirror", &routeFetcher{}).WithMirrors(MergeRuntimePresetMirrors(nil))
	if _, err := b.Load(context.Background()); err == nil {
		t.Fatal("未知镜像名应报错")
	}
}

func TestRuntimeBackend_UnknownToolRejected(t *testing.T) {
	b := NewRuntimeBackend("cobol", "https://example.invalid", "", &routeFetcher{})
	if _, err := b.Load(context.Background()); err == nil {
		t.Fatal("未知工具应报错")
	}
}
