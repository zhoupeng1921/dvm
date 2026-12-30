package registry

import (
	"context"
	"fmt"
	"io"
	"runtime"
	"strings"
	"testing"
)

type mapFetcher struct {
	files map[string]string
}

func (f *mapFetcher) Fetch(_ context.Context, url string) (io.ReadCloser, error) {
	if body, ok := f.files[url]; ok {
		return io.NopCloser(strings.NewReader(body)), nil
	}
	return nil, fmt.Errorf("404 %s", url)
}

func TestMavenBackend_ListsAllVersionsFromMirror(t *testing.T) {
	base := "https://maven.example.invalid/apache"
	listURL := base + "/maven/maven-3/"
	ext := "tar.gz"
	if runtime.GOOS == "windows" {
		ext = "zip"
	}
	sumURL := fmt.Sprintf("%s/maven/maven-3/3.9.16/binaries/apache-maven-3.9.16-bin.%s.sha512", base, ext)
	wantHash := strings.Repeat("ab", 64)
	f := &mapFetcher{files: map[string]string{
		listURL:                         `<a href="3.8.3/">3.8.3/</a><a href="3.10.3/">3.10.3/</a><a href="3.9.16/">3.9.16/</a><a href="../">../</a>`,
		sumURL:                          wantHash + "  apache-maven-3.9.16-bin\n",
		"https://other.example.invalid": "x",
	}}
	b := NewMavenBackend("https://official.example.invalid", "huaweicloud", f).
		WithMirrors(map[string]string{"maven:huaweicloud": base})
	if b.Priority() != 10 {
		t.Errorf("Priority = %d, want 10", b.Priority())
	}
	m, err := b.Load(context.Background())
	if err != nil {
		t.Fatalf("Load 失败: %v", err)
	}
	if len(m.Runtimes) != 3 {
		t.Fatalf("版本数 = %d, want 3: %+v", len(m.Runtimes), m.Runtimes)
	}
	gotOrder := []string{m.Runtimes[0].Version, m.Runtimes[1].Version, m.Runtimes[2].Version}
	if gotOrder[0] != "3.10.3" || gotOrder[1] != "3.9.16" || gotOrder[2] != "3.8.3" {
		t.Errorf("版本排序 = %v", gotOrder)
	}
	rv := m.Runtimes[1]
	wantURL := fmt.Sprintf("%s/maven/maven-3/3.9.16/binaries/apache-maven-3.9.16-bin.%s", base, ext)
	if rv.URL != wantURL {
		t.Errorf("URL = %q, want %q", rv.URL, wantURL)
	}
	if rv.Home != "apache-maven-3.9.16" {
		t.Errorf("Home = %q", rv.Home)
	}
	if rv.HashAlgo != "sha512" || rv.HashHex != wantHash {
		t.Errorf("3.9.16 校验值未填充: %+v", rv)
	}
	if m.Runtimes[0].HashHex != "" {
		t.Errorf("无校验文件的版本应留空: %+v", m.Runtimes[0])
	}
	if backendMayProvide(b, "maven") != true || backendMayProvide(b, "node") != false {
		t.Error("backendMayProvide 对 MavenBackend 判断错误")
	}
}

func TestMavenBackend_InvalidMirror(t *testing.T) {
	b := NewMavenBackend("https://official.example.invalid", "nosuch", &mapFetcher{})
	if _, err := b.Load(context.Background()); err == nil {
		t.Error("未知镜像名应报错")
	}
}
