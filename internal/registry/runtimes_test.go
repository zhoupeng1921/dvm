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

func TestRuntimeBackend_PHPListingParse(t *testing.T) {
	html := `<a href="php-8.2.33-nts-Win32-vs16-x64.zip">php-8.2.33-nts-Win32-vs16-x64.zip</a>
<a href="php-8.1.34-nts-Win32-vs16-x64.zip">php-8.1.34-nts-Win32-vs16-x64.zip</a>`
	entries, err := parsePHPWinListing(html)
	if err != nil {
		t.Fatalf("parsePHPWinListing: %v", err)
	}
	if len(entries) != 2 {
		t.Fatalf("应解析出 2 个版本, got %d", len(entries))
	}
	if entries[0].Version != "8.2.33" {
		t.Errorf("降序排列后最大值应为 8.2.33, got %s", entries[0].Version)
	}
}

func TestRuntimeBackend_PipLoadCarriesSHA256(t *testing.T) {
	b := NewRuntimeBackend("pip", "https://pypi.org/pypi", "", &routeFetcher{
		assets: map[string]string{
			"/pip/json": `{"releases":{"26.2.1":[{"filename":"pip-26.2.1-py3-none-any.whl","url":"https://files.pythonhosted.org/packages/x/pip-26.2.1-py3-none-any.whl","digests":{"sha256":"71138adf1f4ca900cdb7d289c21b7494329f2332b6d85f0e1c42108c0384ed3e"}}]}}`,
		},
	})
	m, err := b.Load(context.Background())
	if err != nil {
		t.Fatalf("pip Load: %v", err)
	}
	if len(m.Runtimes) != 1 {
		t.Fatalf("pip 条目应 1 条，got %d", len(m.Runtimes))
	}
	rv := m.Runtimes[0]
	if rv.HashAlgo != "sha256" || rv.HashHex != "71138adf1f4ca900cdb7d289c21b7494329f2332b6d85f0e1c42108c0384ed3e" {
		t.Errorf("pip 实时源哈希缺失或错误: algo=%q hex=%q", rv.HashAlgo, rv.HashHex)
	}
	if rv.Archive != "zip" {
		t.Errorf("wheel 应解压为 zip 归档, got %q", rv.Archive)
	}
}

func TestRuntimeBackend_PipFilePick(t *testing.T) {
	files := []pipReleaseFile{
		{Filename: "pip-26.2.1-py3-none-any.whl", URL: "https://x/pip.whl"},
		{Filename: "pip-26.2.1.tar.gz", URL: "https://x/pip.tar.gz"},
	}
	f := pickPipFile(files)
	if f == nil || !strings.HasSuffix(f.Filename, ".whl") {
		t.Fatalf("应优先选择 wheel, got %+v", f)
	}
}

func TestRuntimeBackend_NpmPkgBinAndIntegrity(t *testing.T) {
	// pnpm 12+ 新布局：入口在包根目录，bin 无 bin/ 前缀；integrity 为 sha512 base64。
	newLayout := `{"versions":{"12.29.0":{"version":"12.29.0","bin":{"pnpm":"pnpm","pnpx":"pnpx"},"dist":{"tarball":"https://registry.npmjs.org/pnpm/-/pnpm-12.29.0.tgz","integrity":"sha512-3q6a4pKKUXx0tiL0aCmoYSZcAk2KJvCQDVUaiU8CaVG4w6i/oJzM2hUtNUra4p/eozZn9nrWsZwHlFClI5oocQ=="}}}}`
	b := NewRuntimeBackend("pnpm", "https://registry.npmjs.org", "", &routeFetcher{
		assets: map[string]string{"/pnpm": newLayout},
	})
	m, err := b.Load(context.Background())
	if err != nil {
		t.Fatalf("pnpm Load: %v", err)
	}
	if len(m.Runtimes) != 1 {
		t.Fatalf("pnpm 条目应 1 条，got %d", len(m.Runtimes))
	}
	rv := m.Runtimes[0]
	if len(rv.Bin) != 2 || rv.Bin[0] != "pnpm" || rv.Bin[1] != "pnpx" {
		t.Errorf("pnpm 12 bin 解析错: %v", rv.Bin)
	}
	if rv.HashAlgo != "sha512" || len(rv.HashHex) != 128 {
		t.Errorf("integrity 未转成 sha512 hex: algo=%q len=%d", rv.HashAlgo, len(rv.HashHex))
	}

	// 老布局：bin/bin/*.cjs。
	oldLayout := `{"versions":{"10.12.1":{"version":"10.12.1","bin":{"pnpm":"bin/pnpm.cjs","pnpx":"bin/pnpx.cjs"},"dist":{"tarball":"https://registry.npmjs.org/pnpm/-/pnpm-10.12.1.tgz"}}}}`
	b2 := NewRuntimeBackend("pnpm", "https://registry.npmjs.org", "", &routeFetcher{
		assets: map[string]string{"/pnpm": oldLayout},
	})
	m2, err := b2.Load(context.Background())
	if err != nil {
		t.Fatalf("pnpm old Load: %v", err)
	}
	rv2 := m2.Runtimes[0]
	if len(rv2.Bin) != 2 || rv2.Bin[0] != "bin/pnpm.cjs" || rv2.Bin[1] != "bin/pnpx.cjs" {
		t.Errorf("老 pnpm bin 解析错: %v", rv2.Bin)
	}
	if rv2.HashAlgo != "" || rv2.HashHex != "" {
		t.Errorf("无 integrity 时应留空跳过校验: algo=%q hex=%q", rv2.HashAlgo, rv2.HashHex)
	}
}

func TestRuntimeBackend_UnknownToolRejected(t *testing.T) {
	b := NewRuntimeBackend("cobol", "https://example.invalid", "", &routeFetcher{})
	if _, err := b.Load(context.Background()); err == nil {
		t.Fatal("未知工具应报错")
	}
}
