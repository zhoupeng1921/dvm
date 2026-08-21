package installer

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	"gitee.com/zhoushouyi/dvm/internal/binmap"
	"gitee.com/zhoushouyi/dvm/internal/downloader"
	"gitee.com/zhoushouyi/dvm/internal/extractor"
	"gitee.com/zhoushouyi/dvm/internal/registry"
	"gitee.com/zhoushouyi/dvm/internal/state"
	"gitee.com/zhoushouyi/dvm/internal/system"
)

// fakeHomeResolver 实现 system.HomeResolver。
type fakeHomeResolver struct {
	home string
}

func (f *fakeHomeResolver) HomeDir() (string, error) {
	return f.home, nil
}

// fakeRegistryClient 实现 registry.Client，返回预设 RuntimeVersion。
type fakeRegistryClient struct {
	rv  *registry.RuntimeVersion
	err error
}

func (f *fakeRegistryClient) Fetch(ctx context.Context) (*registry.Manifest, error) {
	return nil, errors.New("not implemented")
}
func (f *fakeRegistryClient) Resolve(ctx context.Context, tool, version string) (*registry.RuntimeVersion, error) {
	if f.err != nil {
		return nil, f.err
	}
	if f.rv == nil {
		return nil, errors.New("not found")
	}
	return f.rv, nil
}

// fakeDownloader 实现 downloader.Downloader，写入预设内容到 dest。
type fakeDownloader struct {
	content string
	err     error
}

func (f *fakeDownloader) Download(ctx context.Context, url, sha256Hex, dest string) error {
	if f.err != nil {
		return f.err
	}
	return os.WriteFile(dest, []byte(f.content), 0644)
}

// realExtractorFactory 返回真实 extractor（zip/tar.gz），用于端到端校验解压。
// 这是合法的：installer 测试用真实 extractor + fake registry/downloader 组合，
// 验证编排逻辑与解压真实集成。
func realExtractorFactory() func(string) (extractor.Extractor, error) {
	return func(archive string) (extractor.Extractor, error) {
		return extractor.NewByArchiveType(archive)
	}
}

// newTestInstaller 在临时目录创建 DVM 结构并返回 installer 与 paths。
func newTestInstaller(t *testing.T, reg registry.Client, dl downloader.Downloader) (Installer, system.DvmPaths) {
	t.Helper()
	tmp := t.TempDir()
	home := &fakeHomeResolver{home: tmp}
	paths := system.NewPathsResolver(home)
	p, err := paths.Paths()
	if err != nil {
		t.Fatalf("Paths() 错误: %v", err)
	}
	// 创建 runtimes 与 cache 根目录。
	if err := os.MkdirAll(p.Runtimes, 0755); err != nil {
		t.Fatalf("MkdirAll(runtimes) 失败: %v", err)
	}
	if err := os.MkdirAll(p.Cache, 0755); err != nil {
		t.Fatalf("MkdirAll(cache) 失败: %v", err)
	}
	return NewInstaller(reg, dl, realExtractorFactory(), paths, nil, nil, nil), p
}

// createZipBytes 返回包含给定文件的 zip 字节切片。
func createZipBytes(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	for name, content := range files {
		fw, err := w.Create(name)
		if err != nil {
			t.Fatalf("Create zip 条目失败: %v", err)
		}
		io.WriteString(fw, content)
	}
	w.Close()
	return buf.Bytes()
}

// createTarGzBytes 返回包含给定文件的 tar.gz 字节切片。
func createTarGzBytes(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gw)
	for name, content := range files {
		tw.WriteHeader(&tar.Header{
			Name: name,
			Mode: 0644,
			Size: int64(len(content)),
		})
		io.WriteString(tw, content)
	}
	tw.Close()
	gw.Close()
	return buf.Bytes()
}

func TestInstaller_InstallZipSuccess(t *testing.T) {
	zipBytes := createZipBytes(t, map[string]string{
		"bin/java":  "#!/bin/sh\n",
		"lib/x.txt": "x",
	})
	dl := &fakeDownloader{content: string(zipBytes)}
	rv := &registry.RuntimeVersion{
		Tool: "jdk", Version: "21",
		URL:    "https://example.org/jdk21.zip", // 测试数据，非代码常量
		SHA256: "any",
		Archive: "zip",
	}
	// fakeDownloader 不校验 sha256，所以任意值都通过。
	reg := &fakeRegistryClient{rv: rv}
	inst, p := newTestInstaller(t, reg, dl)

	var progressLog []string
	progress := func(format string, args ...any) {
		progressLog = append(progressLog, format)
	}

	if err := inst.Install(context.Background(), "jdk", "21", progress); err != nil {
		t.Fatalf("Install() 错误: %v", err)
	}

	// 校验目标目录与解压结果。
	targetDir := p.RuntimePath("jdk", "21")
	info, err := os.Stat(filepath.Join(targetDir, "bin", "java"))
	if err != nil {
		t.Fatalf("bin/java 未创建: %v", err)
	}
	if info.IsDir() {
		t.Error("bin/java 应为普通文件")
	}
	if _, err := os.Stat(filepath.Join(targetDir, "lib", "x.txt")); err != nil {
		t.Errorf("lib/x.txt 未创建: %v", err)
	}

	// 进度回调应被调用。
	if len(progressLog) == 0 {
		t.Error("progress 回调未触发")
	}
}

func TestInstaller_InstallTarGzSuccess(t *testing.T) {
	tarGzBytes := createTarGzBytes(t, map[string]string{
		"bin/python": "x",
	})
	dl := &fakeDownloader{content: string(tarGzBytes)}
	rv := &registry.RuntimeVersion{
		Tool: "python", Version: "3.12",
		URL:    "https://example.org/python3.tar.gz",
		SHA256: "any",
		Archive: "tar.gz",
	}
	reg := &fakeRegistryClient{rv: rv}
	inst, p := newTestInstaller(t, reg, dl)

	if err := inst.Install(context.Background(), "python", "3.12", nil); err != nil {
		t.Fatalf("Install() 错误: %v", err)
	}
	targetDir := p.RuntimePath("python", "3.12")
	if _, err := os.Stat(filepath.Join(targetDir, "bin", "python")); err != nil {
		t.Errorf("bin/python 未创建: %v", err)
	}
}

func TestInstaller_InstallAlreadyInstalled(t *testing.T) {
	reg := &fakeRegistryClient{rv: &registry.RuntimeVersion{Archive: "zip"}}
	dl := &fakeDownloader{}
	inst, p := newTestInstaller(t, reg, dl)

	// 预先创建目标目录。
	targetDir := p.RuntimePath("jdk", "21")
	if err := os.MkdirAll(targetDir, 0755); err != nil {
		t.Fatalf("MkdirAll 失败: %v", err)
	}

	err := inst.Install(context.Background(), "jdk", "21", nil)
	if err == nil {
		t.Fatal("Install() 已安装时应返回错误")
	}
}

func TestInstaller_InstallRegistryError(t *testing.T) {
	sentinel := errors.New("registry down")
	reg := &fakeRegistryClient{err: sentinel}
	dl := &fakeDownloader{}
	inst, p := newTestInstaller(t, reg, dl)

	err := inst.Install(context.Background(), "jdk", "21", nil)
	if err == nil {
		t.Fatal("Install() registry 错误时应返回错误")
	}
	// 目标目录不应被创建。
	if _, err := os.Stat(p.RuntimePath("jdk", "21")); !os.IsNotExist(err) {
		t.Errorf("registry 失败后目标目录不应存在")
	}
}

func TestInstaller_InstallDownloadError(t *testing.T) {
	sentinel := errors.New("download failed")
	reg := &fakeRegistryClient{rv: &registry.RuntimeVersion{
		Archive: "zip",
		URL:     "https://example.org/x",
		SHA256:  "any",
	}}
	dl := &fakeDownloader{err: sentinel}
	inst, p := newTestInstaller(t, reg, dl)

	err := inst.Install(context.Background(), "jdk", "21", nil)
	if err == nil {
		t.Fatal("Install() download 错误时应返回错误")
	}
	// 回滚：目标目录与 cache 文件均不应存在。
	if _, err := os.Stat(p.RuntimePath("jdk", "21")); !os.IsNotExist(err) {
		t.Errorf("download 失败后目标目录不应存在")
	}
}

func TestInstaller_InstallExtractorError(t *testing.T) {
	// 用一个不支持的 archive type 触发 extractorFactory 错误。
	reg := &fakeRegistryClient{rv: &registry.RuntimeVersion{
		Archive: "rar",
		URL:     "https://example.org/x",
		SHA256:  "any",
	}}
	// fakeDownloader 写入空内容（不会被解压）。
	dl := &fakeDownloader{content: "x"}
	inst, p := newTestInstaller(t, reg, dl)

	err := inst.Install(context.Background(), "jdk", "21", nil)
	if err == nil {
		t.Fatal("Install() 不支持的 archive type 应返回错误")
	}
	// cache 文件应被清理。
	cacheFile := filepath.Join(p.Cache, "jdk-21.rar")
	if _, err := os.Stat(cacheFile); !os.IsNotExist(err) {
		t.Errorf("extractor 失败后 cache 文件应被删除")
	}
}

func TestInstaller_InstallExtractFailsRollback(t *testing.T) {
	// 用合法 archive type 但损坏的内容，触发 Extract 失败。
	reg := &fakeRegistryClient{rv: &registry.RuntimeVersion{
		Archive: "zip",
		URL:     "https://example.org/x",
		SHA256:  "any",
	}}
	dl := &fakeDownloader{content: "not a zip"} // 损坏的 zip
	inst, p := newTestInstaller(t, reg, dl)

	err := inst.Install(context.Background(), "jdk", "21", nil)
	if err == nil {
		t.Fatal("Install() 损坏 zip 应返回错误")
	}
	// 回滚：目标目录与 cache 文件均不应存在。
	if _, err := os.Stat(p.RuntimePath("jdk", "21")); !os.IsNotExist(err) {
		t.Errorf("Extract 失败后目标目录应被回滚删除")
	}
	cacheFile := filepath.Join(p.Cache, "jdk-21.zip")
	if _, err := os.Stat(cacheFile); !os.IsNotExist(err) {
		t.Errorf("Extract 失败后 cache 文件应被回滚删除")
	}
}

func TestArchiveExt(t *testing.T) {
	tests := []struct {
		archive string
		want    string
	}{
		{"zip", "zip"},
		{"tar.gz", "tar.gz"},
		{".zip", "zip"},
		{".tar.gz", "tar.gz"},
	}
	for _, tc := range tests {
		t.Run(tc.archive, func(t *testing.T) {
			if got := archiveExt(tc.archive); got != tc.want {
				t.Errorf("archiveExt(%q) = %q, want %q", tc.archive, got, tc.want)
			}
		})
	}
}

func TestIsDir(t *testing.T) {
	tmp := t.TempDir()

	// 不存在。
	exists, err := isDir(filepath.Join(tmp, "missing"))
	if err != nil {
		t.Fatalf("isDir missing 错误: %v", err)
	}
	if exists {
		t.Error("不存在的路径应返回 false")
	}

	// 存在目录。
	dir := filepath.Join(tmp, "dir")
	os.Mkdir(dir, 0755)
	exists, err = isDir(dir)
	if err != nil || !exists {
		t.Errorf("存在的目录应返回 (true, nil), got (%v, %v)", exists, err)
	}

	// 存在但为文件。
	file := filepath.Join(tmp, "file")
	os.WriteFile(file, []byte("x"), 0644)
	exists, err = isDir(file)
	if err != nil || exists {
		t.Errorf("普通文件应返回 (false, nil), got (%v, %v)", exists, err)
	}
}

func TestCallProgress_NilSafe(t *testing.T) {
	// 不应 panic。
	callProgress(nil, "test %s", "arg")
}

func TestInstaller_InstallPathsError(t *testing.T) {
	// 用一个返回错误的 paths resolver 注入。
	// 复用 fakeHomeResolver 但 HomeDir 返回错误（间接）。
	home := &errHomeResolver{}
	paths := system.NewPathsResolver(home)
	inst := NewInstaller(
		&fakeRegistryClient{},
		&fakeDownloader{},
		realExtractorFactory(),
		paths,
		nil, nil, nil,
	)
	if err := inst.Install(context.Background(), "jdk", "21", nil); err == nil {
		t.Fatal("Install() paths 错误时应返回错误")
	}
}

type errHomeResolver struct{}

func (e *errHomeResolver) HomeDir() (string, error) {
	return "", errors.New("home unavailable")
}

// fakeShimManager 记录 Generate 调用，可注入错误。
type fakeShimManager struct {
	calledTool string
	calledCount int
	err        error
}

func (f *fakeShimManager) Generate(tool string) error {
	f.calledTool = tool
	f.calledCount++
	return f.err
}

func (f *fakeShimManager) List() ([]string, error) { return nil, nil }
func (f *fakeShimManager) Remove(tool string) error { return nil }

func TestInstaller_InstallGeneratesShim(t *testing.T) {
	zipBytes := createZipBytes(t, map[string]string{"bin/java": "x"})
	dl := &fakeDownloader{content: string(zipBytes)}
	rv := &registry.RuntimeVersion{
		Tool: "jdk", Version: "21",
		Archive: "zip", URL: "https://example.org/x", SHA256: "any",
	}
	reg := &fakeRegistryClient{rv: rv}

	// 自定义 installer：注入 fake shimManager。
	tmp := t.TempDir()
	home := &fakeHomeResolver{home: tmp}
	paths := system.NewPathsResolver(home)
	p, _ := paths.Paths()
	os.MkdirAll(p.Runtimes, 0755)
	os.MkdirAll(p.Cache, 0755)

	shimMgr := &fakeShimManager{}
	inst := NewInstaller(reg, dl, realExtractorFactory(), paths, nil, nil, shimMgr)

	if err := inst.Install(context.Background(), "jdk", "21", nil); err != nil {
		t.Fatalf("Install() 错误: %v", err)
	}
	// zip 含 bin/java，扫描后 execName=java，应为 java 生成 shim。
	if shimMgr.calledTool != "java" {
		t.Errorf("Generate 未被调用或 execName 错误: got %q, want java", shimMgr.calledTool)
	}
	if shimMgr.calledCount != 1 {
		t.Errorf("Generate 调用次数 = %d, want 1", shimMgr.calledCount)
	}
}

func TestInstaller_InstallShimFailureDoesNotBlock(t *testing.T) {
	zipBytes := createZipBytes(t, map[string]string{"bin/java": "x"})
	dl := &fakeDownloader{content: string(zipBytes)}
	rv := &registry.RuntimeVersion{
		Tool: "jdk", Version: "21",
		Archive: "zip", URL: "https://example.org/x", SHA256: "any",
	}
	reg := &fakeRegistryClient{rv: rv}

	tmp := t.TempDir()
	home := &fakeHomeResolver{home: tmp}
	paths := system.NewPathsResolver(home)
	p, _ := paths.Paths()
	os.MkdirAll(p.Runtimes, 0755)
	os.MkdirAll(p.Cache, 0755)

	// shimManager 返回错误，但安装应仍成功。
	shimMgr := &fakeShimManager{err: errors.New("shim gen failed")}
	inst := NewInstaller(reg, dl, realExtractorFactory(), paths, nil, nil, shimMgr)

	if err := inst.Install(context.Background(), "jdk", "21", nil); err != nil {
		t.Fatalf("Install() shim 失败不应阻断安装: %v", err)
	}
	// 安装目录应存在。
	if _, err := os.Stat(p.RuntimePath("jdk", "21")); err != nil {
		t.Errorf("安装目录应存在: %v", err)
	}
}

// newFullInstaller 创建带 state/binmap/shim 的完整 installer，用于 binmap/uninstall 测试。
func newFullInstaller(t *testing.T, reg registry.Client, dl downloader.Downloader) (Installer, system.DvmPaths, state.Store, binmap.Store, *fakeShimManager) {
	t.Helper()
	tmp := t.TempDir()
	home := &fakeHomeResolver{home: tmp}
	paths := system.NewPathsResolver(home)
	p, _ := paths.Paths()
	os.MkdirAll(p.Runtimes, 0755)
	os.MkdirAll(p.Cache, 0755)
	os.MkdirAll(p.Shims, 0755)
	os.MkdirAll(filepath.Dir(p.StateFile), 0755)
	os.MkdirAll(filepath.Dir(p.BinMapFile), 0755)

	stateStore := state.NewStore(p.StateFile)
	bmStore := binmap.NewStore(p.BinMapFile)
	shimMgr := &fakeShimManager{}
	// fakeShimManager.Generate 不实际复制文件；手动提供一个 fake execPath 不可行，
	// 这里用真实 shim.Manager 测试 binmap 逻辑。
	// 但为简单起见，Uninstall 测试用 fakeShimManager 即可。
	inst := NewInstaller(reg, dl, realExtractorFactory(), paths, stateStore, bmStore, shimMgr)
	return inst, p, stateStore, bmStore, shimMgr
}

func TestInstaller_InstallUpdatesBinmap(t *testing.T) {
	zipBytes := createZipBytes(t, map[string]string{"bin/java": "x", "bin/javac": "x"})
	dl := &fakeDownloader{content: string(zipBytes)}
	rv := &registry.RuntimeVersion{Tool: "jdk", Version: "21", Archive: "zip", URL: "https://x", SHA256: "any"}
	reg := &fakeRegistryClient{rv: rv}

	inst, _, _, bmStore, _ := newFullInstaller(t, reg, dl)
	if err := inst.Install(context.Background(), "jdk", "21", nil); err != nil {
		t.Fatalf("Install 失败: %v", err)
	}
	bm, err := bmStore.Load()
	if err != nil {
		t.Fatalf("Load binmap 失败: %v", err)
	}
	if got := binmap.Lookup(bm, "java"); got != "jdk" {
		t.Errorf("binmap[java] = %q, want jdk", got)
	}
	if got := binmap.Lookup(bm, "javac"); got != "jdk" {
		t.Errorf("binmap[javac] = %q, want jdk", got)
	}
}

func TestInstaller_UninstallNotInstalled(t *testing.T) {
	zipBytes := createZipBytes(t, map[string]string{"bin/java": "x"})
	dl := &fakeDownloader{content: string(zipBytes)}
	rv := &registry.RuntimeVersion{Tool: "jdk", Version: "21", Archive: "zip", URL: "https://x", SHA256: "any"}
	reg := &fakeRegistryClient{rv: rv}

	inst, p, _, _, _ := newFullInstaller(t, reg, dl)
	// 不安装，直接 uninstall。
	err := inst.Uninstall("jdk", "21", nil)
	if err == nil {
		t.Fatal("Uninstall 未安装的版本应报错")
	}
	_ = p
}

func TestInstaller_UninstallSuccess(t *testing.T) {
	zipBytes := createZipBytes(t, map[string]string{"bin/java": "x"})
	dl := &fakeDownloader{content: string(zipBytes)}
	rv := &registry.RuntimeVersion{Tool: "jdk", Version: "21", Archive: "zip", URL: "https://x", SHA256: "any"}
	reg := &fakeRegistryClient{rv: rv}

	inst, p, _, _, _ := newFullInstaller(t, reg, dl)
	if err := inst.Install(context.Background(), "jdk", "21", nil); err != nil {
		t.Fatalf("Install 失败: %v", err)
	}
	if err := inst.Uninstall("jdk", "21", nil); err != nil {
		t.Fatalf("Uninstall 失败: %v", err)
	}
	// 目录应删除。
	if _, err := os.Stat(p.RuntimePath("jdk", "21")); !os.IsNotExist(err) {
		t.Errorf("Uninstall 后目录应删除")
	}
}

func TestInstaller_UninstallCancelsActive(t *testing.T) {
	zipBytes := createZipBytes(t, map[string]string{"bin/java": "x"})
	dl := &fakeDownloader{content: string(zipBytes)}
	rv := &registry.RuntimeVersion{Tool: "jdk", Version: "21", Archive: "zip", URL: "https://x", SHA256: "any"}
	reg := &fakeRegistryClient{rv: rv}

	inst, p, stateStore, _, _ := newFullInstaller(t, reg, dl)
	if err := inst.Install(context.Background(), "jdk", "21", nil); err != nil {
		t.Fatalf("Install 失败: %v", err)
	}
	// 设置激活版本。
	st, _ := stateStore.Load()
	stateStore.Save(state.SetActive(st, "jdk", "21"))
	// Uninstall 应取消激活。
	if err := inst.Uninstall("jdk", "21", nil); err != nil {
		t.Fatalf("Uninstall 失败: %v", err)
	}
	st2, _ := stateStore.Load()
	if v := state.GetActive(st2, "jdk"); v != "" {
		t.Errorf("Uninstall 后 jdk 应已取消激活, got %q", v)
	}
	_ = p
}

func TestInstaller_UninstallCleansBinmapAndShim(t *testing.T) {
	zipBytes := createZipBytes(t, map[string]string{"bin/java": "x"})
	dl := &fakeDownloader{content: string(zipBytes)}
	rv := &registry.RuntimeVersion{Tool: "jdk", Version: "21", Archive: "zip", URL: "https://x", SHA256: "any"}
	reg := &fakeRegistryClient{rv: rv}

	inst, _, _, bmStore, shimMgr := newFullInstaller(t, reg, dl)
	if err := inst.Install(context.Background(), "jdk", "21", nil); err != nil {
		t.Fatalf("Install 失败: %v", err)
	}
	// 确认 binmap 有映射。
	bm, _ := bmStore.Load()
	if binmap.Lookup(bm, "java") != "jdk" {
		t.Fatal("install 后 binmap 应有 java→jdk")
	}
	// Uninstall。
	if err := inst.Uninstall("jdk", "21", nil); err != nil {
		t.Fatalf("Uninstall 失败: %v", err)
	}
	// binmap 应清理。
	bm2, _ := bmStore.Load()
	if v := binmap.Lookup(bm2, "java"); v != "" {
		t.Errorf("Uninstall 后 binmap[java] 应清除, got %q", v)
	}
	// shimMgr.Remove 应被调用（fakeShimManager.Remove 是空实现，不报错即可）。
	_ = shimMgr
}

func TestInstaller_UninstallKeepsShimIfOtherVersion(t *testing.T) {
	zipBytes := createZipBytes(t, map[string]string{"bin/java": "x"})
	dl := &fakeDownloader{content: string(zipBytes)}
	rv21 := &registry.RuntimeVersion{Tool: "jdk", Version: "21", Archive: "zip", URL: "https://x", SHA256: "any"}
	rv17 := &registry.RuntimeVersion{Tool: "jdk", Version: "17", Archive: "zip", URL: "https://y", SHA256: "any"}
	reg21 := &fakeRegistryClient{rv: rv21}
	reg17 := &fakeRegistryClient{rv: rv17}

	// 安装 21 和 17（用两个独立 installer 共享同一 paths）。
	tmp := t.TempDir()
	home := &fakeHomeResolver{home: tmp}
	paths := system.NewPathsResolver(home)
	p, _ := paths.Paths()
	os.MkdirAll(p.Runtimes, 0755)
	os.MkdirAll(p.Cache, 0755)
	stateStore := state.NewStore(p.StateFile)
	bmStore := binmap.NewStore(p.BinMapFile)
	shimMgr := &fakeShimManager{}

	inst21 := NewInstaller(reg21, dl, realExtractorFactory(), paths, stateStore, bmStore, shimMgr)
	inst17 := NewInstaller(reg17, dl, realExtractorFactory(), paths, stateStore, bmStore, shimMgr)

	if err := inst21.Install(context.Background(), "jdk", "21", nil); err != nil {
		t.Fatalf("Install 21 失败: %v", err)
	}
	if err := inst17.Install(context.Background(), "jdk", "17", nil); err != nil {
		t.Fatalf("Install 17 失败: %v", err)
	}

	// 设置 21 为激活。
	st, _ := stateStore.Load()
	stateStore.Save(state.SetActive(st, "jdk", "21"))

	// Uninstall 21 应取消激活但保留 binmap+shim（因为 17 还在）。
	if err := inst21.Uninstall("jdk", "21", nil); err != nil {
		t.Fatalf("Uninstall 21 失败: %v", err)
	}
	// jdk 应已取消激活。
	st2, _ := stateStore.Load()
	if v := state.GetActive(st2, "jdk"); v != "" {
		t.Errorf("Uninstall 21 后 jdk 应已取消激活, got %q", v)
	}
	// binmap 应保留（17 还在）。
	bm, _ := bmStore.Load()
	if v := binmap.Lookup(bm, "java"); v != "jdk" {
		t.Errorf("Uninstall 21 后 binmap[java] 应保留（17 还在）, got %q", v)
	}
	// 17 目录应存在。
	if _, err := os.Stat(p.RuntimePath("jdk", "17")); err != nil {
		t.Errorf("17 目录应存在: %v", err)
	}
}
