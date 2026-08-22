package registry

import (
	"context"
	"fmt"
	"io"
	"strings"
	"testing"
)

// routeFetcher 按 URL 后缀返回固定 JSON，便于测试 Adoptium 后端。
type routeFetcher struct {
	available string // available_releases 响应体
	assets    map[string]string // assets API URL -> 响应体
	err       error
}

func (f *routeFetcher) Fetch(ctx context.Context, url string) (io.ReadCloser, error) {
	if f.err != nil {
		return nil, f.err
	}
	if strings.Contains(url, "/v3/info/available_releases") {
		return io.NopCloser(strings.NewReader(f.available)), nil
	}
	for k, v := range f.assets {
		if strings.Contains(url, k) {
			return io.NopCloser(strings.NewReader(v)), nil
		}
	}
	return nil, fmt.Errorf("route not found: %s", url)
}

const sampleAvailableReleases = `{"available_releases":[21,17]}`

const sampleAssets21 = `[
	{
		"release_name": "jdk-21.0.2+13",
		"version_data": {"major":21,"openjdk_version":"21.0.2+13-LTS"},
		"binaries": [
			{"package":{"name":"OpenJDK21U-jdk_x64_windows_hotspot_21.0.2_13.zip","link":"https://api.adoptium.net/v3/binary/version/jdk-21.0.2+13/windows/x64/jdk/hotspot/normal/eclipse","checksum":"abc123"}}
		]
	}
]`

func newTestAdoptiumBackend(download string) *AdoptiumBackend {
	return &AdoptiumBackend{
		apiBase:  "https://api.adoptium.net",
		download: download,
		fetcher: &routeFetcher{
			available: sampleAvailableReleases,
			assets: map[string]string{
				"/feature_releases/21/ga": sampleAssets21,
			},
		},
		goos:   "windows",
		goarch: "amd64",
	}
}

func TestAdoptiumBackend_LoadOfficial(t *testing.T) {
	b := newTestAdoptiumBackend("")
	m, err := b.Load(context.Background())
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(m.Runtimes) != 1 {
		t.Fatalf("runtimes len=%d want 1", len(m.Runtimes))
	}
	rv := m.Runtimes[0]
	if rv.Tool != "jdk" || rv.Version != "21.0.2" {
		t.Errorf("tool/version=%q@%q", rv.Tool, rv.Version)
	}
	if rv.URL != "https://api.adoptium.net/v3/binary/version/jdk-21.0.2+13/windows/x64/jdk/hotspot/normal/eclipse" {
		t.Errorf("URL=%q", rv.URL)
	}
	if rv.Archive != "zip" {
		t.Errorf("Archive=%q", rv.Archive)
	}
	if rv.HashAlgo != "sha256" || rv.HashHex != "abc123" {
		t.Errorf("hash=%s/%s", rv.HashAlgo, rv.HashHex)
	}
	if rv.Platform != "windows-x64" {
		t.Errorf("Platform=%q", rv.Platform)
	}
	if !strings.Contains(rv.ProviderFile, "adoptium:") {
		t.Errorf("ProviderFile=%q", rv.ProviderFile)
	}
}

func TestAdoptiumBackend_LoadMirrorBase(t *testing.T) {
	b := newTestAdoptiumBackend("https://mirror.example")
	m, err := b.Load(context.Background())
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	rv := m.Runtimes[0]
	want := "https://mirror.example/21/jdk/x64/windows/OpenJDK21U-jdk_x64_windows_hotspot_21.0.2_13.zip"
	if rv.URL != want {
		t.Errorf("URL=%q want %q", rv.URL, want)
	}
}

func TestAdoptiumBackend_TunaPresetMirror(t *testing.T) {
	// 用户需求：内置中文镜像预置（阿里云/清华/华为），download="tuna" 直接生效。
	// 后端通过 WithMirrors(MergePresetMirrors(nil)) 注入内置预置表后，
	// tuna 是合法镜像名，生成的 URL 指向清华 Adoptium 镜像目录。
	b := newTestAdoptiumBackend("tuna").WithMirrors(MergePresetMirrors(nil))
	m, err := b.Load(context.Background())
	if err != nil {
		t.Fatalf("download=tuna 应使用内置预置镜像而非报错: %v", err)
	}
	rv := m.Runtimes[0]
	want := "https://mirrors.tuna.tsinghua.edu.cn/Adoptium/21/jdk/x64/windows/OpenJDK21U-jdk_x64_windows_hotspot_21.0.2_13.zip"
	if rv.URL != want {
		t.Errorf("URL=%q want %q", rv.URL, want)
	}
	if rv.ProviderFile != "adoptium:tuna" {
		t.Errorf("ProviderFile=%q want adoptium:tuna", rv.ProviderFile)
	}
}

func TestAdoptiumBackend_UnknownMirrorNameRejected(t *testing.T) {
	// 未知镜像名（既非预置也非自定义）仍应报错，防止拼写错误静默走 official 下载。
	b := newTestAdoptiumBackend("nosuchmirror").WithMirrors(MergePresetMirrors(nil))
	if _, err := b.Load(context.Background()); err == nil {
		t.Fatal("未知镜像名应报错")
	}
}

func TestAdoptiumBackend_NoAPIBase(t *testing.T) {
	b := newTestAdoptiumBackend("")
	b.apiBase = ""
	if _, err := b.Load(context.Background()); err == nil {
		t.Fatal("apiBase 为空时应报错")
	}
}

func TestAdoptiumPlatform(t *testing.T) {
	cases := []struct {
		goos, goarch       string
		wantOS, wantArc    string
		wantKey            string
		wantOK             bool
	}{
		{"windows", "amd64", "windows", "x64", "windows-x64", true},
		{"windows", "arm64", "windows", "aarch64", "windows-arm64", true},
		{"linux", "amd64", "linux", "x64", "linux-x64", true},
		{"linux", "arm64", "linux", "aarch64", "linux-arm64", true},
		{"darwin", "amd64", "mac", "x64", "darwin-x64", true},
		{"darwin", "arm64", "mac", "aarch64", "darwin-arm64", true},
		{"plan9", "amd64", "", "", "", false},
	}
	for _, c := range cases {
		osName, arc, key, ok := adoptiumPlatform(c.goos, c.goarch)
		if osName != c.wantOS || arc != c.wantArc || key != c.wantKey || ok != c.wantOK {
			t.Errorf("adoptiumPlatform(%s,%s)=%q,%q,%q,%v", c.goos, c.goarch, osName, arc, key, ok)
		}
	}
}

func TestNormalizeAdoptiumVersion(t *testing.T) {
	cases := map[string]string{
		"21.0.2+13-LTS": "21.0.2",
		"17.0.12+7":     "17.0.12",
		"21.0.12+8":     "21.0.12",
		"":              "",
	}
	for in, want := range cases {
		if got := normalizeAdoptiumVersion(in); got != want {
			t.Errorf("normalizeAdoptiumVersion(%q)=%q want %q", in, got, want)
		}
	}
}

func TestArchiveFromAdoptiumName(t *testing.T) {
	cases := map[string]string{
		"a.tar.gz":      "tar.gz",
		"b.tar.xz":      "tar.xz",
		"c.zip":         "zip",
		"no-ext":        "",
	}
	for in, want := range cases {
		if got := archiveFromAdoptiumName(in); got != want {
			t.Errorf("archiveFromAdoptiumName(%q)=%q want %q", in, got, want)
		}
	}
}
