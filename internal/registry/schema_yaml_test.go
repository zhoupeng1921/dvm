package registry

import (
	"strings"
	"testing"
)

// TR-2.1: 已知映射 + 1 个未知组合。
func TestPlatformKey_AllMappings(t *testing.T) {
	cases := []struct {
		goos, goarch string
		want         string
	}{
		{"windows", "amd64", "windows-x64"},
		{"linux", "amd64", "linux-x64"},
		{"darwin", "arm64", "darwin-arm64"},
		{"windows", "arm64", "windows-arm64"},
		{"linux", "arm64", "linux-arm64"},
		{"linux", "mips", "linux-mips"},
	}
	for _, c := range cases {
		if got := PlatformKey(c.goos, c.goarch); got != c.want {
			t.Errorf("PlatformKey(%q,%q)=%q want %q", c.goos, c.goarch, got, c.want)
		}
	}
}

const sampleJDKYAML = `
name: jdk
versions:
  "21":
    platform:
      windows-x64:
        url: "https://example.org/jdk-21-win.zip"
        sha256: "abc256"
        archive: zip
        home: .
        bin:
          - bin/java.exe
      linux-x64:
        url: "https://example.org/jdk-21-linux.tar.gz"
        sha256: "abc-tgz"
        archive: tar.gz
  "17":
    platform:
      windows-x64:
        url: "https://example.org/jdk-17-win.zip"
        sha512: "aabbcc512"
        archive: zip
`

// TR-2.2: 解析最小 jdk.yaml 样例。
func TestParseProviderYAML_Basic(t *testing.T) {
	doc, err := ParseProviderYAML(strings.NewReader(sampleJDKYAML))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if doc.Name != "jdk" {
		t.Errorf("Name=%q want jdk", doc.Name)
	}
	if _, ok := doc.Versions["21"]; !ok {
		t.Fatal("缺少 version 21")
	}
	if _, ok := doc.Versions["17"]; !ok {
		t.Fatal("缺少 version 17")
	}
	v21 := doc.Versions["21"]
	w := v21.Platform["windows-x64"]
	if w.Archive != "zip" {
		t.Errorf("windows-x64 archive=%q want zip", w.Archive)
	}
	l := v21.Platform["linux-x64"]
	if l.Archive != "tar.gz" {
		t.Errorf("linux-x64 archive=%q want tar.gz", l.Archive)
	}
}

// TR-2.3: Flatten 按当前平台过滤（windows/amd64 → windows-x64）。
func TestFlattenProvider_PlatformFilter(t *testing.T) {
	doc, err := ParseProviderYAML(strings.NewReader(sampleJDKYAML))
	if err != nil {
		t.Fatal(err)
	}
	key := PlatformKey("windows", "amd64")
	list := FlattenProvider(doc, "jdk", key, "jdk.yaml")
	// 期望 2 条：21 + 17（均有 windows-x64 条目）。
	if len(list) != 2 {
		t.Fatalf("len=%d want 2 (list=%+v)", len(list), list)
	}
	seenVer := map[string]struct{}{}
	for _, rv := range list {
		if rv.Tool != "jdk" {
			t.Errorf("Tool=%q want jdk", rv.Tool)
		}
		if rv.Platform != key {
			t.Errorf("Platform=%q want %q", rv.Platform, key)
		}
		seenVer[rv.Version] = struct{}{}
	}
	if _, ok := seenVer["21"]; !ok {
		t.Errorf("缺少 version 21 条目")
	}
	if _, ok := seenVer["17"]; !ok {
		t.Errorf("缺少 version 17 条目")
	}
	if list[0].ProviderFile != "jdk.yaml" {
		t.Errorf("ProviderFile=%q want jdk.yaml", list[0].ProviderFile)
	}
}

// TR-2.4: Hash algo 推断：
//   - 仅 sha256 → sha256
//   - 仅 sha512 → sha512
//   - 两者都有 → sha256 优先
//   - 都无 → 空 algo + 空 hex
func TestFlattenProvider_HashAlgoInfer(t *testing.T) {
	y := `
name: mix
versions:
  "a":
    windows-x64:
      url: "https://ex/a.zip"
      sha256: "s256"
  "b":
    windows-x64:
      url: "https://ex/b.zip"
      sha512: "s512"
  "c":
    windows-x64:
      url: "https://ex/c.zip"
      sha256: "both256"
      sha512: "both512"
  "d":
    windows-x64:
      url: "https://ex/d.zip"
`
	doc, err := ParseProviderYAML(strings.NewReader(y))
	if err != nil {
		t.Fatal(err)
	}
	key := PlatformKey("windows", "amd64")
	list := FlattenProvider(doc, "mix", key, "mix.yaml")
	by := map[string]RuntimeVersion{}
	for _, rv := range list {
		by[rv.Version] = rv
	}

	if rv := by["a"]; rv.HashAlgo != "sha256" || rv.HashHex != "s256" {
		t.Errorf("a: (%q,%q) want (sha256,s256)", rv.HashAlgo, rv.HashHex)
	}
	if rv := by["b"]; rv.HashAlgo != "sha512" || rv.HashHex != "s512" {
		t.Errorf("b: (%q,%q) want (sha512,s512)", rv.HashAlgo, rv.HashHex)
	}
	if rv := by["c"]; rv.HashAlgo != "sha256" || rv.HashHex != "both256" {
		t.Errorf("c 应优先 sha256: (%q,%q)", rv.HashAlgo, rv.HashHex)
	}
	if rv := by["d"]; rv.HashAlgo != "" || rv.HashHex != "" {
		t.Errorf("d 都空应留空: (%q,%q)", rv.HashAlgo, rv.HashHex)
	}
}

// 额外：直接 PlatformMap 形态（maven 风格，无额外 platform 层）也能 Flatten。
func TestFlattenProvider_DirectPlatformMap(t *testing.T) {
	y := `
name: maven
versions:
  "3.9.16":
    windows-x64:
      url: "https://ex/mvn.zip"
      sha512: "mvn512"
      archive: zip
      bin:
        - bin/mvn.cmd
`
	doc, err := ParseProviderYAML(strings.NewReader(y))
	if err != nil {
		t.Fatal(err)
	}
	key := PlatformKey("windows", "amd64")
	list := FlattenProvider(doc, "maven", key, "maven.yaml")
	if len(list) != 1 {
		t.Fatalf("len=%d want 1", len(list))
	}
	rv := list[0]
	if rv.HashAlgo != "sha512" || rv.HashHex != "mvn512" {
		t.Errorf("hash=%q/%q", rv.HashAlgo, rv.HashHex)
	}
	if len(rv.Bin) != 1 || rv.Bin[0] != "bin/mvn.cmd" {
		t.Errorf("Bin=%+v", rv.Bin)
	}
	if rv.Archive != "zip" {
		t.Errorf("archive=%q want zip", rv.Archive)
	}
}

// 空 URL 条目应被 flatten 跳过（避免空壳）。
func TestFlattenProvider_SkipEmptyURL(t *testing.T) {
	y := `
name: tool
versions:
  "skip":
    windows-x64:
      archive: zip
  "ok":
    windows-x64:
      url: "https://ex/x.zip"
`
	doc, err := ParseProviderYAML(strings.NewReader(y))
	if err != nil {
		t.Fatal(err)
	}
	list := FlattenProvider(doc, "tool", PlatformKey("windows", "amd64"), "t.yaml")
	if len(list) != 1 || list[0].Version != "ok" {
		t.Errorf("list len=%d expect only 'ok' (got=%+v)", len(list), list)
	}
}

// normalizeHome："." 与空串统一归为空，便于 installer 判空即归档根。
func Test_normalizeHome(t *testing.T) {
	cases := map[string]string{
		".":          "",
		"":           "",
		"pkg/jdk":    "pkg/jdk",
		"pkg/jdk/":   "pkg/jdk",
		"pkg\\jdk\\": "pkg\\jdk",
	}
	for in, want := range cases {
		if got := normalizeHome(in); got != want {
			t.Errorf("normalizeHome(%q)=%q want %q", in, got, want)
		}
	}
}
