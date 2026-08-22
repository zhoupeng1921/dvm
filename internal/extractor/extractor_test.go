package extractor

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"io"
	"os"
	"path/filepath"
	"github.com/ulikunitz/xz"
	"testing"
)

// createZipFixture 创建包含给定文件路径映射的 zip 文件到 path。
func createZipFixture(t *testing.T, path string, files map[string]string) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatalf("创建 zip 失败: %v", err)
	}
	defer f.Close()
	w := zip.NewWriter(f)
	for name, content := range files {
		fw, err := w.Create(name)
		if err != nil {
			t.Fatalf("创建 zip 条目 %s 失败: %v", name, err)
		}
		if _, err := io.WriteString(fw, content); err != nil {
			t.Fatalf("写入 zip 条目 %s 失败: %v", name, err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatalf("关闭 zip writer 失败: %v", err)
	}
}

// createTarGzFixture 创建包含给定文件路径映射的 tar.gz 文件到 path。
func createTarGzFixture(t *testing.T, path string, files map[string]string) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatalf("创建 tar.gz 失败: %v", err)
	}
	defer f.Close()
	gw := gzip.NewWriter(f)
	defer gw.Close()
	tw := tar.NewWriter(gw)
	for name, content := range files {
		hdr := &tar.Header{
			Name: name,
			Mode: 0644,
			Size: int64(len(content)),
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatalf("写 tar header %s 失败: %v", name, err)
		}
		if _, err := io.WriteString(tw, content); err != nil {
			t.Fatalf("写 tar 内容 %s 失败: %v", name, err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("关闭 tar writer 失败: %v", err)
	}
}

func TestNewByArchiveType(t *testing.T) {
	tests := []struct {
		name        string
		archive     string
		wantErr     bool
	}{
		{"zip", "zip", false},
		{"tar.gz", "tar.gz", false},
		{"tar.xz", "tar.xz", false},
		{"unsupported", "rar", true},
		{"empty", "", true},
		{"bz2", "tar.bz2", true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			e, err := NewByArchiveType(tc.archive)
			if tc.wantErr {
				if err == nil {
					t.Errorf("NewByArchiveType(%q) 期望错误，但返回 nil", tc.archive)
				}
				return
			}
			if err != nil {
				t.Errorf("NewByArchiveType(%q) 错误: %v", tc.archive, err)
			}
			if e == nil {
				t.Errorf("NewByArchiveType(%q) 返回 nil", tc.archive)
			}
		})
	}
}

func TestZipExtractor_Extract(t *testing.T) {
	tmp := t.TempDir()
	zipPath := filepath.Join(tmp, "test.zip")
	destDir := filepath.Join(tmp, "out")
	if err := os.MkdirAll(destDir, 0755); err != nil {
		t.Fatalf("MkdirAll 失败: %v", err)
	}

	files := map[string]string{
		"hello.txt":            "hello",
		"sub/deep/world.txt":   "world",
		"emptydir/":            "",
	}
	createZipFixture(t, zipPath, files)

	e, _ := NewByArchiveType("zip")
	if err := e.Extract(zipPath, destDir); err != nil {
		t.Fatalf("Extract 失败: %v", err)
	}

	// 校验文件内容。
	got, err := os.ReadFile(filepath.Join(destDir, "hello.txt"))
	if err != nil {
		t.Fatalf("读取 hello.txt 失败: %v", err)
	}
	if string(got) != "hello" {
		t.Errorf("hello.txt 内容 = %q, want %q", string(got), "hello")
	}

	got2, err := os.ReadFile(filepath.Join(destDir, "sub", "deep", "world.txt"))
	if err != nil {
		t.Fatalf("读取 sub/deep/world.txt 失败: %v", err)
	}
	if string(got2) != "world" {
		t.Errorf("world.txt 内容 = %q, want %q", string(got2), "world")
	}

	// 校验目录条目。
	info, err := os.Stat(filepath.Join(destDir, "emptydir"))
	if err != nil {
		t.Fatalf("Stat emptydir 失败: %v", err)
	}
	if !info.IsDir() {
		t.Error("emptydir 应为目录")
	}
}

func TestZipExtractor_RejectsZipSlip(t *testing.T) {
	tmp := t.TempDir()
	zipPath := filepath.Join(tmp, "evil.zip")
	destDir := filepath.Join(tmp, "out")
	if err := os.MkdirAll(destDir, 0755); err != nil {
		t.Fatalf("MkdirAll 失败: %v", err)
	}

	// 构造含 ../escape.txt 的 zip。
	f, err := os.Create(zipPath)
	if err != nil {
		t.Fatalf("Create 失败: %v", err)
	}
	w := zip.NewWriter(f)
	fw, err := w.Create("../escape.txt")
	if err != nil {
		t.Fatalf("Create 条目失败: %v", err)
	}
	io.WriteString(fw, "evil")
	w.Close()
	f.Close()

	e, _ := NewByArchiveType("zip")
	err = e.Extract(zipPath, destDir)
	if err == nil {
		t.Fatal("Extract 应拒绝 zip slip 条目")
	}
	// escape.txt 不应在 destDir 之外创建。
	if _, err := os.Stat(filepath.Join(tmp, "escape.txt")); !os.IsNotExist(err) {
		t.Errorf("zip slip 防护失败: escape.txt 在 destDir 之外被创建")
	}
}

func TestZipExtractor_RejectsAbsolutePath(t *testing.T) {
	tmp := t.TempDir()
	zipPath := filepath.Join(tmp, "evil.zip")
	destDir := filepath.Join(tmp, "out")
	if err := os.MkdirAll(destDir, 0755); err != nil {
		t.Fatalf("MkdirAll 失败: %v", err)
	}

	// 构造含绝对路径条目的 zip（unix 风格 /evil.txt）。
	f, err := os.Create(zipPath)
	if err != nil {
		t.Fatalf("Create 失败: %v", err)
	}
	w := zip.NewWriter(f)
	fw, err := w.Create("/evil.txt")
	if err != nil {
		t.Fatalf("Create 条目失败: %v", err)
	}
	io.WriteString(fw, "evil")
	w.Close()
	f.Close()

	e, _ := NewByArchiveType("zip")
	if err := e.Extract(zipPath, destDir); err == nil {
		t.Fatal("Extract 应拒绝绝对路径条目")
	}
}

func TestZipExtractor_MissingFile(t *testing.T) {
	e, _ := NewByArchiveType("zip")
	if err := e.Extract("/nonexistent.zip", t.TempDir()); err == nil {
		t.Fatal("Extract 不存在的 src 应返回错误")
	}
}

func TestTarGzExtractor_Extract(t *testing.T) {
	tmp := t.TempDir()
	arcPath := filepath.Join(tmp, "test.tar.gz")
	destDir := filepath.Join(tmp, "out")
	if err := os.MkdirAll(destDir, 0755); err != nil {
		t.Fatalf("MkdirAll 失败: %v", err)
	}

	files := map[string]string{
		"hello.txt":          "hello",
		"sub/world.txt":     "world",
	}
	createTarGzFixture(t, arcPath, files)

	e, _ := NewByArchiveType("tar.gz")
	if err := e.Extract(arcPath, destDir); err != nil {
		t.Fatalf("Extract 失败: %v", err)
	}

	got, err := os.ReadFile(filepath.Join(destDir, "hello.txt"))
	if err != nil {
		t.Fatalf("读取 hello.txt 失败: %v", err)
	}
	if string(got) != "hello" {
		t.Errorf("hello.txt = %q, want hello", string(got))
	}

	got2, err := os.ReadFile(filepath.Join(destDir, "sub", "world.txt"))
	if err != nil {
		t.Fatalf("读取 sub/world.txt 失败: %v", err)
	}
	if string(got2) != "world" {
		t.Errorf("world.txt = %q, want world", string(got2))
	}
}

func TestTarGzExtractor_RejectsZipSlip(t *testing.T) {
	tmp := t.TempDir()
	arcPath := filepath.Join(tmp, "evil.tar.gz")
	destDir := filepath.Join(tmp, "out")
	if err := os.MkdirAll(destDir, 0755); err != nil {
		t.Fatalf("MkdirAll 失败: %v", err)
	}

	// 手工构造含 ../escape.txt 的 tar.gz。
	f, err := os.Create(arcPath)
	if err != nil {
		t.Fatalf("Create 失败: %v", err)
	}
	defer f.Close()
	gw := gzip.NewWriter(f)
	tw := tar.NewWriter(gw)
	content := []byte("evil")
	tw.WriteHeader(&tar.Header{Name: "../escape.txt", Mode: 0644, Size: int64(len(content))})
	tw.Write(content)
	tw.Close()
	gw.Close()

	e, _ := NewByArchiveType("tar.gz")
	if err := e.Extract(arcPath, destDir); err == nil {
		t.Fatal("Extract 应拒绝 tar slip 条目")
	}
	if _, err := os.Stat(filepath.Join(tmp, "escape.txt")); !os.IsNotExist(err) {
		t.Errorf("tar slip 防护失败: escape.txt 在 destDir 之外被创建")
	}
}

func TestTarGzExtractor_RejectsSymlink(t *testing.T) {
	tmp := t.TempDir()
	arcPath := filepath.Join(tmp, "evil.tar.gz")
	destDir := filepath.Join(tmp, "out")
	if err := os.MkdirAll(destDir, 0755); err != nil {
		t.Fatalf("MkdirAll 失败: %v", err)
	}

	f, err := os.Create(arcPath)
	if err != nil {
		t.Fatalf("Create 失败: %v", err)
	}
	defer f.Close()
	gw := gzip.NewWriter(f)
	tw := tar.NewWriter(gw)
	tw.WriteHeader(&tar.Header{
		Name:     "link.txt",
		Linkname: "/etc/passwd",
		Typeflag: tar.TypeSymlink,
		Mode:     0644,
	})
	tw.Close()
	gw.Close()

	e, _ := NewByArchiveType("tar.gz")
	if err := e.Extract(arcPath, destDir); err == nil {
		t.Fatal("Extract 应拒绝符号链接条目")
	}
}

func TestTarGzExtractor_MissingFile(t *testing.T) {
	e, _ := NewByArchiveType("tar.gz")
	if err := e.Extract("/nonexistent.tar.gz", t.TempDir()); err == nil {
		t.Fatal("Extract 不存在的 src 应返回错误")
	}
}

func TestTarGzExtractor_MalformedGzip(t *testing.T) {
	tmp := t.TempDir()
	arcPath := filepath.Join(tmp, "bad.tar.gz")
	if err := os.WriteFile(arcPath, []byte("not gzip"), 0644); err != nil {
		t.Fatalf("WriteFile 失败: %v", err)
	}
	e, _ := NewByArchiveType("tar.gz")
	if err := e.Extract(arcPath, t.TempDir()); err == nil {
		t.Fatal("Extract 损坏 gzip 应返回错误")
	}
}

func TestSanitizeExtractPath_Valid(t *testing.T) {
	// 通过 zipExtractor.Extract 间接覆盖即可，这里直接测试合法路径拼接。
	tmp := t.TempDir()
	got, err := sanitizeExtractPath("sub/file.txt", tmp)
	if err != nil {
		t.Fatalf("sanitizeExtractPath 合法路径返回错误: %v", err)
	}
	want := filepath.Join(tmp, "sub", "file.txt")
	if got != want {
		t.Errorf("got = %q, want %q", got, want)
	}
}


func TestTarXzExtractor_Extract(t *testing.T) {
	tmp := t.TempDir()
	xzPath := filepath.Join(tmp, "test.tar.xz")
	destDir := filepath.Join(tmp, "out")
	if err := os.MkdirAll(destDir, 0755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	content := []byte("hello from tar.xz\n")
	if err := tw.WriteHeader(&tar.Header{Name: "hello.txt", Mode: 0644, Size: int64(len(content))}); err != nil {
		t.Fatalf("tar header: %v", err)
	}
	if _, err := tw.Write(content); err != nil {
		t.Fatalf("tar write: %v", err)
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("tar close: %v", err)
	}
	f, err := os.Create(xzPath)
	if err != nil {
		t.Fatalf("create xz: %v", err)
	}
	w, err := xz.NewWriter(f)
	if err != nil {
		t.Fatalf("xz writer: %v", err)
	}
	if _, err := w.Write(buf.Bytes()); err != nil {
		t.Fatalf("xz write: %v", err)
	}
	if err := w.Close(); err != nil {
		t.Fatalf("xz close: %v", err)
	}
	f.Close()

	e, err := NewByArchiveType("tar.xz")
	if err != nil {
		t.Fatalf("NewByArchiveType(tar.xz): %v", err)
	}
	if err := e.Extract(xzPath, destDir); err != nil {
		t.Fatalf("tar.xz Extract: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(destDir, "hello.txt"))
	if err != nil {
		t.Fatalf("read extracted: %v", err)
	}
	if string(got) != "hello from tar.xz\n" {
		t.Errorf("content mismatch: %q", string(got))
	}
}
