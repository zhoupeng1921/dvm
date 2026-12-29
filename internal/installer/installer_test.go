package installer

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	goruntime "runtime"
	"sort"
	"strings"
	"testing"

	"gitee.com/zhoushouyi/dvm/internal/binmap"
	"gitee.com/zhoushouyi/dvm/internal/downloader"
	"gitee.com/zhoushouyi/dvm/internal/extractor"
	"gitee.com/zhoushouyi/dvm/internal/registry"
	runtimelib "gitee.com/zhoushouyi/dvm/internal/runtime"
	"gitee.com/zhoushouyi/dvm/internal/state"
	"gitee.com/zhoushouyi/dvm/internal/system"
)

// hashSHA256 返回内容的 sha256 hex（小写），便于让 tests 中 RV.SHA256 与实际下载内容对齐，
// 以免新 Install 的终态 VerifyFile 阶段因占位 hash 失败。
func hashSHA256(content string) string {
	h := sha256.New()
	_, _ = io.WriteString(h, content)
	return hex.EncodeToString(h.Sum(nil))
}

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
	// LatestVersions 预设返回值（供 Update 使用）。
	latestVersions map[string][]string
	latestErr      error
}

func (f *fakeRegistryClient) Fetch(ctx context.Context) (*registry.Manifest, error) {
	return nil, errors.New("not implemented")
}
func (f *fakeRegistryClient) FetchForTool(ctx context.Context, tool string) (*registry.Manifest, error) {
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
func (f *fakeRegistryClient) LatestVersions(ctx context.Context, tool string) ([]string, error) {
	if f.latestErr != nil {
		return nil, f.latestErr
	}
	return f.latestVersions[tool], nil
}

// fakeDownloader 实现 downloader.Downloader，写入预设内容到 dest。
// 用于回归与 cache hit 测试（DownloadCalls 计数允许断言 cache hit 时未再调用 Download）。
type fakeDownloader struct {
	content       string
	err           error
	DownloadCalls int // 每次 Download 调用原子计数（测试环境单 goroutine，无需锁）
}

func (f *fakeDownloader) Download(ctx context.Context, url, checksumHex, algo, dest string, cb downloader.ProgressCallback) error {
	_ = ctx
	_ = url
	_ = checksumHex
	_ = algo
	f.DownloadCalls++
	if f.err != nil {
		return f.err
	}
	// 按 Task 4 新语义：至少触发一次 data 结束事件与 verify 相关事件，便于 T5 进度验证。
	if cb != nil {
		defer func() { _ = recover() }()
		n := int64(len(f.content))
		cb(downloader.ProgressEvent{Kind: "data", Written: n, Total: n})
		if strings.TrimSpace(checksumHex) == "" {
			cb(downloader.ProgressEvent{Kind: "verify-skip"})
		} else {
			cb(downloader.ProgressEvent{Kind: "verify-ok", WantHex: checksumHex, GotHex: checksumHex, Algo: algo})
		}
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0755); err != nil {
		return err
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
	content := string(zipBytes)
	dl := &fakeDownloader{content: content}
	rv := &registry.RuntimeVersion{
		Tool: "jdk", Version: "21",
		URL:     "https://example.org/jdk21.zip", // 测试数据，非代码常量
		SHA256:  hashSHA256(content),
		Archive: "zip",
	}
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
	content := string(tarGzBytes)
	dl := &fakeDownloader{content: content}
	rv := &registry.RuntimeVersion{
		Tool: "python", Version: "3.12",
		URL:     "https://example.org/python3.tar.gz",
		SHA256:  hashSHA256(content),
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
		// Hash 留空：download 阶段就失败，不会走到 VerifyFile；留空保证 cache-hit 分支也不触发 VerifyFile。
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
	}}
	// fakeDownloader 写入空内容（不会被解压）。
	dl := &fakeDownloader{content: "x"}
	inst, p := newTestInstaller(t, reg, dl)

	err := inst.Install(context.Background(), "jdk", "21", nil)
	if err == nil {
		t.Fatal("Install() 不支持的 archive type 应返回错误")
	}
	// cache 文件应被清理。
	cacheFile := filepath.Join(p.Cache, "downloads", "jdk-21.rar")
	if _, err := os.Stat(cacheFile); !os.IsNotExist(err) {
		t.Errorf("extractor 失败后 cache 文件应被删除 (cacheFile=%s)", cacheFile)
	}
}

func TestInstaller_InstallExtractFailsRollback(t *testing.T) {
	// 用合法 archive type 但损坏的内容，触发 Extract 失败。
	reg := &fakeRegistryClient{rv: &registry.RuntimeVersion{
		Archive: "zip",
		URL:     "https://example.org/x",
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
	cacheFile := filepath.Join(p.Cache, "downloads", "jdk-21.zip")
	if _, err := os.Stat(cacheFile); !os.IsNotExist(err) {
		t.Errorf("Extract 失败后 cache 文件应被回滚删除 (cacheFile=%s)", cacheFile)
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

// TestScanExecutables_SkipsNonExecutablesInBin 验证 scanExecutables 不会再把 bin/
// 下的 m2.conf / settings.xml 这类非可执行文件也当作命令注册（Maven 场景）。
// 行为：bin/ 仍然使用 skipExec=true 宽松语义（兼容 zip 丢可执行位 + 裸名启动脚本），
// 但新增"非可执行扩展名黑名单"过滤 conf/xml/properties 等。
func TestScanExecutables_SkipsNonExecutablesInBin(t *testing.T) {
	dir := t.TempDir()
	binDir := filepath.Join(dir, "bin")
	if err := os.MkdirAll(binDir, 0755); err != nil {
		t.Fatalf("MkdirAll %s 失败: %v", binDir, err)
	}

	// 放几类典型文件：批处理 / PE 可执行 / 配置文件 / 数据文件 / 裸名脚本。
	files := []string{
		"mvn.cmd",            // Windows 批处理（可执行）
		"mvn.bat",            // Windows 旧批处理（可执行）
		"java.exe",           // PE 可执行
		"m2.conf",            // Maven 配置（非可执行，黑名单）
		"settings.xml",       // Maven 配置（非可执行，黑名单）
		"logging.properties", // .properties 也应被黑名单剔除
	}
	for _, f := range files {
		fp := filepath.Join(binDir, f)
		if err := os.WriteFile(fp, []byte("x"), 0755); err != nil {
			t.Fatalf("WriteFile %s 失败: %v", fp, err)
		}
	}
	// 再加一个无扩展名脚本 helper（bin/ 的宽松语义应允许通过，这是 zip 丢位兜底）。
	// 再加 mvnyjp（Maven 真实的裸名脚本，Windows 上不是 .exe 但宽松语义仍要收录）。
	for _, bare := range []string{"helper", "mvnyjp"} {
		fp := filepath.Join(binDir, bare)
		if err := os.WriteFile(fp, []byte("#!/bin/sh\nx"), 0755); err != nil {
			t.Fatalf("WriteFile %s 失败: %v", fp, err)
		}
	}

	got, err := scanExecutables(dir)
	if err != nil {
		t.Fatalf("scanExecutables 失败: %v", err)
	}
	sort.Strings(got)

	// 跨平台统一断言：
	//  - 必须包含: java (strip java.exe)、mvn (strip mvn.cmd/mvn.bat 合并)、helper、mvnyjp
	//  - 不能包含: m2.conf、settings.xml、settings、logging、logging.properties、m2
	mustHave := map[string]bool{"java": true, "mvn": true, "helper": true, "mvnyjp": true}
	mustMiss := map[string]bool{
		"m2.conf": true, "m2": true,
		"settings.xml": true, "settings": true,
		"logging.properties": true, "logging": true,
	}
	has := map[string]bool{}
	for _, g := range got {
		has[g] = true
	}
	for k := range mustHave {
		if !has[k] {
			t.Errorf("scan 应包含 %q, got = %v", k, got)
		}
	}
	for k := range mustMiss {
		if has[k] {
			t.Errorf("scan 不应包含 %q, got = %v", k, got)
		}
	}
}

// TestScanExecutables_PrefersCmdWithoutDups 验证 bin 下同时存在 mvn / mvn.cmd 两
// 种形式（Maven zip 实际内容）时，返回结果不会出现两份 execName。
// TestScanExecutables_IgnoresRootJsNoise 验证根目录下的 .js/.mjs 库文件
// （pnpm 12 包根的 install.js、native-binary.mjs）不会被当成命令生成 shim；
// 根目录的 .cmd 启动器（pnpm.cmd 等）仍正常识别。
func TestScanExecutables_IgnoresRootJsNoise(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"pnpm.cmd", "pnpx.cmd", "pn.cmd", "pnx.cmd", "install.js", "native-binary.mjs", "pnpm", "README.md"} {
		fp := filepath.Join(dir, name)
		if err := os.WriteFile(fp, []byte("x"), 0755); err != nil {
			t.Fatalf("WriteFile %s 失败: %v", fp, err)
		}
	}
	got, err := scanExecutables(dir)
	if err != nil {
		t.Fatalf("scanExecutables 失败: %v", err)
	}
	sort.Strings(got)
	if len(got) != 4 {
		t.Fatalf("scan = %v, want 4 个命令 (pn pnpm pnpx pnx)", got)
	}
	for i, want := range []string{"pn", "pnpm", "pnpx", "pnx"} {
		if got[i] != want {
			t.Errorf("got[%d]=%q want %q (all=%v)", i, got[i], want, got)
		}
	}
}

func TestScanExecutables_PrefersCmdWithoutDups(t *testing.T) {
	dir := t.TempDir()
	binDir := filepath.Join(dir, "bin")
	os.MkdirAll(binDir, 0755)
	for _, f := range []string{"mvn", "mvn.cmd", "mvnDebug", "mvnDebug.cmd"} {
		fp := filepath.Join(binDir, f)
		if err := os.WriteFile(fp, []byte("x"), 0755); err != nil {
			t.Fatalf("WriteFile %s 失败: %v", fp, err)
		}
	}
	got, err := scanExecutables(dir)
	if err != nil {
		t.Fatalf("scanExecutables 失败: %v", err)
	}
	if len(got) != 2 {
		t.Errorf("scan len = %d want 2 (mvn, mvnDebug), got = %v", len(got), got)
	}
	sort.Strings(got)
	if got[0] != "mvn" || got[1] != "mvnDebug" {
		t.Errorf("scan = %v, want [mvn mvnDebug]", got)
	}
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

// fakeShimManager 记录 Generate/List/Remove 调用，可注入错误。
// 为支持 EnsureBinmapAndShims changed/idempotent 计数：
//   - existing 记录调用前"已存在"的 shim 名（由测试提前注入）。
//   - generated 记录所有通过 Generate 新增的 shim 名（去重，不记录重复调用）。
//   - removed 记录 Remove 的调用参数。
//
// List 返回 existing + generated 的并集（按字典序排序）。
type fakeShimManager struct {
	existing  []string
	generated []string
	removed   []string
	err       error
}

func (f *fakeShimManager) Generate(tool string) error {
	if f.err != nil {
		return f.err
	}
	for _, s := range f.generated {
		if s == tool {
			return nil
		}
	}
	f.generated = append(f.generated, tool)
	sort.Strings(f.generated)
	return nil
}

func (f *fakeShimManager) List() ([]string, error) {
	m := map[string]struct{}{}
	for _, s := range f.existing {
		m[s] = struct{}{}
	}
	for _, s := range f.generated {
		m[s] = struct{}{}
	}
	out := make([]string, 0, len(m))
	for s := range m {
		out = append(out, s)
	}
	sort.Strings(out)
	return out, nil
}

func (f *fakeShimManager) PruneJunk() error {
	return nil
}

func (f *fakeShimManager) RelinkAll() (int, error) {
	return 0, nil
}
func (f *fakeShimManager) Remove(tool string) error {
	f.removed = append(f.removed, tool)
	return nil
}

func TestInstaller_InstallGeneratesShim(t *testing.T) {
	zipBytes := createZipBytes(t, map[string]string{"bin/java": "x"})
	content := string(zipBytes)
	dl := &fakeDownloader{content: content}
	rv := &registry.RuntimeVersion{
		Tool: "jdk", Version: "21",
		Archive: "zip", URL: "https://example.org/x", SHA256: hashSHA256(content),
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
	if shimMgr.generated == nil || len(shimMgr.generated) != 1 || shimMgr.generated[0] != "java" {
		t.Errorf("Generate 未被调用或 execName 错误: got %v, want [java]", shimMgr.generated)
	}
}

func TestInstaller_InstallShimFailureDoesNotBlock(t *testing.T) {
	zipBytes := createZipBytes(t, map[string]string{"bin/java": "x"})
	content := string(zipBytes)
	dl := &fakeDownloader{content: content}
	rv := &registry.RuntimeVersion{
		Tool: "jdk", Version: "21",
		Archive: "zip", URL: "https://example.org/x", SHA256: hashSHA256(content),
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
	content := string(zipBytes)
	dl := &fakeDownloader{content: content}
	rv := &registry.RuntimeVersion{Tool: "jdk", Version: "21", Archive: "zip", URL: "https://x", SHA256: hashSHA256(content)}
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
	content := string(zipBytes)
	dl := &fakeDownloader{content: content}
	rv := &registry.RuntimeVersion{Tool: "jdk", Version: "21", Archive: "zip", URL: "https://x", SHA256: hashSHA256(content)}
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
	content := string(zipBytes)
	dl := &fakeDownloader{content: content}
	rv := &registry.RuntimeVersion{Tool: "jdk", Version: "21", Archive: "zip", URL: "https://x", SHA256: hashSHA256(content)}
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
	content := string(zipBytes)
	dl := &fakeDownloader{content: content}
	rv := &registry.RuntimeVersion{Tool: "jdk", Version: "21", Archive: "zip", URL: "https://x", SHA256: hashSHA256(content)}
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
	content := string(zipBytes)
	dl := &fakeDownloader{content: content}
	rv := &registry.RuntimeVersion{Tool: "jdk", Version: "21", Archive: "zip", URL: "https://x", SHA256: hashSHA256(content)}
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
	content := string(zipBytes)
	dl := &fakeDownloader{content: content}
	rv21 := &registry.RuntimeVersion{Tool: "jdk", Version: "21", Archive: "zip", URL: "https://x", SHA256: hashSHA256(content)}
	rv17 := &registry.RuntimeVersion{Tool: "jdk", Version: "17", Archive: "zip", URL: "https://y", SHA256: hashSHA256(content)}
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

// -------------------------------------------------------------------
// Update 相关测试（Phase 5）
// -------------------------------------------------------------------

// makeUpdateInstaller 创建带完整依赖（含 state/binmap/shim/registry latestVersions）的 installer。
// zipContent: 预置给 downloader 的 zip 字节。
// latestVersions: registry.LatestVersions 返回值。例如 {"jdk":["21","17"]}。
// rv: registry.Resolve 返回目标版本的元数据（Archive=zip）。
func makeUpdateInstaller(t *testing.T, zipBytes []byte, latestVersions map[string][]string, rv *registry.RuntimeVersion, stateStore state.Store) (Installer, system.DvmPaths, binmap.Store, *fakeShimManager) {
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

	reg := &fakeRegistryClient{rv: rv, latestVersions: latestVersions}
	dl := &fakeDownloader{content: string(zipBytes)}
	if stateStore == nil {
		stateStore = state.NewStore(p.StateFile)
	}
	bmStore := binmap.NewStore(p.BinMapFile)
	shimMgr := &fakeShimManager{}
	inst := NewInstaller(reg, dl, realExtractorFactory(), paths, stateStore, bmStore, shimMgr)
	return inst, p, bmStore, shimMgr
}

func TestUpdate_UpgradeToLatestFrom17(t *testing.T) {
	// 先安装 jdk@17（手动 mkdir 模拟已安装旧版本），再 update jdk → 装 21 并切激活。
	zipBytes := createZipBytes(t, map[string]string{"bin/java": "java-code-21"})
	latest := map[string][]string{"jdk": {"21", "17"}}
	rv := &registry.RuntimeVersion{Tool: "jdk", Version: "21", Archive: "zip", URL: "https://x", SHA256: hashSHA256(string(zipBytes))}

	inst, p, _, _ := makeUpdateInstaller(t, zipBytes, latest, rv, nil)
	// 预置旧版本 17 目录（不经过 installer 安装，避免触发 registry.Resolve 需要）。
	os.MkdirAll(p.RuntimePath("jdk", "17"), 0755)
	os.WriteFile(filepath.Join(p.RuntimePath("jdk", "17"), "bin"), []byte("placeholder"), 0644)
	// 激活 17。
	stateStore := state.NewStore(p.StateFile)
	st, _ := stateStore.Load()
	stateStore.Save(state.SetActive(st, "jdk", "17"))

	installed, err := inst.Update(context.Background(), "jdk", false, nil)
	if err != nil {
		t.Fatalf("Update(jdk) 错误: %v", err)
	}
	if installed != "21" {
		t.Errorf("installedVersion = %q, want 21", installed)
	}
	// 新版本目录存在。
	if _, err := os.Stat(p.RuntimePath("jdk", "21")); err != nil {
		t.Errorf("jdk/21 目录应存在: %v", err)
	}
	// 旧版本目录仍在（非删除模式）。
	if _, err := os.Stat(p.RuntimePath("jdk", "17")); err != nil {
		t.Errorf("jdk/17 旧目录应保留: %v", err)
	}
	// 激活应切换为 21。
	st2, _ := stateStore.Load()
	if v := state.GetActive(st2, "jdk"); v != "21" {
		t.Errorf("激活版本应为 21, got %q", v)
	}
}

func TestUpdate_AlreadyLatest(t *testing.T) {
	zipBytes := createZipBytes(t, map[string]string{"bin/java": "21"})
	latest := map[string][]string{"jdk": {"21"}}
	rv := &registry.RuntimeVersion{Tool: "jdk", Version: "21", Archive: "zip", URL: "https://x", SHA256: hashSHA256(string(zipBytes))}
	inst, p, _, _ := makeUpdateInstaller(t, zipBytes, latest, rv, nil)
	// 先装 21。
	if err := inst.Install(context.Background(), "jdk", "21", nil); err != nil {
		t.Fatalf("Install 21 失败: %v", err)
	}
	// Update 应 skip，不报错。
	installed, err := inst.Update(context.Background(), "jdk", false, nil)
	if err != nil {
		t.Fatalf("Update(已最新) 不应报错, got %v", err)
	}
	if installed != "21" {
		t.Errorf("installedVersion = %q, want 21（已是最新仍返回版号）", installed)
	}
	_ = p
}

func TestUpdate_ToSpecificVersion(t *testing.T) {
	zipBytes := createZipBytes(t, map[string]string{"bin/python": "x"})
	latest := map[string][]string{"python": {"3.13", "3.12"}}
	rv := &registry.RuntimeVersion{Tool: "python", Version: "3.13", Archive: "zip", URL: "https://x", SHA256: hashSHA256(string(zipBytes))}
	inst, p, _, _ := makeUpdateInstaller(t, zipBytes, latest, rv, nil)
	// update 到指定 3.13（spec 带 @version）。
	got, err := inst.Update(context.Background(), "python@3.13", false, nil)
	if err != nil {
		t.Fatalf("Update(python@3.13) 错误: %v", err)
	}
	if got != "3.13" {
		t.Errorf("got installedVersion=%q, want 3.13", got)
	}
	if _, err := os.Stat(p.RuntimePath("python", "3.13")); err != nil {
		t.Errorf("python/3.13 目录应存在: %v", err)
	}
}

func TestUpdate_ForceReinstall(t *testing.T) {
	zipBytes := createZipBytes(t, map[string]string{"bin/java": "fresh-copy"})
	latest := map[string][]string{"jdk": {"21"}}
	rv := &registry.RuntimeVersion{Tool: "jdk", Version: "21", Archive: "zip", URL: "https://x", SHA256: hashSHA256(string(zipBytes))}
	inst, p, _, _ := makeUpdateInstaller(t, zipBytes, latest, rv, nil)
	// 先安装。
	if err := inst.Install(context.Background(), "jdk", "21", nil); err != nil {
		t.Fatalf("Install 21 错误: %v", err)
	}
	// 在目录中放一个标记文件，验证 force 时会先删再装。
	marker := filepath.Join(p.RuntimePath("jdk", "21"), "MARKER.TXT")
	os.WriteFile(marker, []byte("old"), 0644)
	// 非 force 直接跳过，marker 保留。
	if _, err := inst.Update(context.Background(), "jdk@21", false, nil); err != nil {
		t.Fatalf("Update no-force 不应报错: %v", err)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Errorf("非 force 时 marker 应保留")
	}
	// force 时应重新安装：目录先卸载 → marker 删除 → 重新解压。
	if _, err := inst.Update(context.Background(), "jdk@21", true, nil); err != nil {
		t.Fatalf("Update force 错误: %v", err)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Errorf("force 后 MARKER.TXT 应已删除（目录被 Uninstall+Install 重建）")
	}
}

func TestUpdate_Downgrade(t *testing.T) {
	zipBytes := createZipBytes(t, map[string]string{"bin/java": "x"})
	latest := map[string][]string{"jdk": {"21", "17"}}
	rv := &registry.RuntimeVersion{Tool: "jdk", Version: "17", Archive: "zip", URL: "https://x", SHA256: hashSHA256(string(zipBytes))}
	inst, p, _, _ := makeUpdateInstaller(t, zipBytes, latest, rv, nil)
	// 先装 21。
	os.MkdirAll(p.RuntimePath("jdk", "21"), 0755)
	// 激活 21。
	stateStore := state.NewStore(p.StateFile)
	st, _ := stateStore.Load()
	stateStore.Save(state.SetActive(st, "jdk", "21"))

	// 显式指定 @17 → 降级。
	got, err := inst.Update(context.Background(), "jdk@17", false, nil)
	if err != nil {
		t.Fatalf("Update(jdk@17 downgrade) 错误: %v", err)
	}
	if got != "17" {
		t.Errorf("got=%q, want 17", got)
	}
	st2, _ := stateStore.Load()
	if v := state.GetActive(st2, "jdk"); v != "17" {
		t.Errorf("降级后激活应为 17, got %q", v)
	}
}

func TestUpdate_ToolNotInRegistry(t *testing.T) {
	zipBytes := createZipBytes(t, map[string]string{"bin/java": "x"})
	latest := map[string][]string{} // jdk 不在 latestVersions
	rv := &registry.RuntimeVersion{Tool: "jdk", Version: "21", Archive: "zip", URL: "https://x", SHA256: hashSHA256(string(zipBytes))}
	inst, _, _, _ := makeUpdateInstaller(t, zipBytes, latest, rv, nil)

	_, err := inst.Update(context.Background(), "jdk", false, nil)
	if err == nil {
		t.Fatal("Update(registry 无此 tool) 应返回错误")
	}
}

func TestUpdate_FailInstallPreservesOld(t *testing.T) {
	// 正常的 latest + Resolve 返回 jdk@21 元数据，但 downloader 注入错误。
	latest := map[string][]string{"jdk": {"21", "17"}}
	rv := &registry.RuntimeVersion{Tool: "jdk", Version: "21", Archive: "zip", URL: "https://x", SHA256: ""}
	reg := &fakeRegistryClient{rv: rv, latestVersions: latest}
	dl := &fakeDownloader{err: errors.New("server 500")}

	tmp := t.TempDir()
	home := &fakeHomeResolver{home: tmp}
	paths := system.NewPathsResolver(home)
	p, _ := paths.Paths()
	os.MkdirAll(p.Runtimes, 0755)
	os.MkdirAll(p.Cache, 0755)
	os.MkdirAll(filepath.Dir(p.StateFile), 0755)
	os.MkdirAll(p.RuntimePath("jdk", "17"), 0755) // 预置 17

	stateStore := state.NewStore(p.StateFile)
	st, _ := stateStore.Load()
	stateStore.Save(state.SetActive(st, "jdk", "17"))

	inst := NewInstaller(reg, dl, realExtractorFactory(), paths, stateStore, nil, nil)
	_, err := inst.Update(context.Background(), "jdk", false, nil)
	if err == nil {
		t.Fatal("Update download 失败应返回错误")
	}
	// 旧目录 17 必须保留。
	if _, err := os.Stat(p.RuntimePath("jdk", "17")); err != nil {
		t.Errorf("Update 失败后旧版本 17 目录应保留: %v", err)
	}
	// 激活不变（仍为 17）。
	st2, _ := stateStore.Load()
	if v := state.GetActive(st2, "jdk"); v != "17" {
		t.Errorf("失败后激活仍应为 17, got %q", v)
	}
}

func TestUpdate_ForceFailRollback(t *testing.T) {
	// --force 模式：卸载 21 → 安装 21（中途失败）。结果：21 目录不应存在（Uninstall 已删，Install 已回滚）。
	latest := map[string][]string{"jdk": {"21"}}
	zipOK := createZipBytes(t, map[string]string{"bin/java": "x"})
	rv := &registry.RuntimeVersion{Tool: "jdk", Version: "21", Archive: "zip", URL: "https://x", SHA256: hashSHA256(string(zipOK))}
	// 先正常装 21，再构造一个会失败的 installer 用于 force。
	reg := &fakeRegistryClient{rv: rv, latestVersions: latest}
	dlOK := &fakeDownloader{content: string(zipOK)}
	dlFail := &fakeDownloader{err: errors.New("boom")}

	tmp := t.TempDir()
	home := &fakeHomeResolver{home: tmp}
	paths := system.NewPathsResolver(home)
	p, _ := paths.Paths()
	os.MkdirAll(p.Runtimes, 0755)
	os.MkdirAll(p.Cache, 0755)
	os.MkdirAll(filepath.Dir(p.StateFile), 0755)
	stateStore := state.NewStore(p.StateFile)
	bmStore := binmap.NewStore(p.BinMapFile)
	shimMgr := &fakeShimManager{}

	instOK := NewInstaller(reg, dlOK, realExtractorFactory(), paths, stateStore, bmStore, shimMgr)
	if err := instOK.Install(context.Background(), "jdk", "21", nil); err != nil {
		t.Fatalf("预安装 21 失败: %v", err)
	}
	// 激活 21。
	st, _ := stateStore.Load()
	stateStore.Save(state.SetActive(st, "jdk", "21"))

	// 删除预安装留下的 cache 文件，确保 force 模式下再次安装必须经过 downloader（从而触发 dlFail 错误）。
	preCache := filepath.Join(p.Cache, "downloads", "jdk-21.zip")
	_ = os.Remove(preCache)
	if _, sErr := os.Stat(preCache); !os.IsNotExist(sErr) {
		t.Fatalf("清理预安装 cache 失败: stat err=%v", sErr)
	}

	// 用 fail 的 downloader 构造新 installer 执行 force。
	instFail := NewInstaller(reg, dlFail, realExtractorFactory(), paths, stateStore, bmStore, shimMgr)
	_, err := instFail.Update(context.Background(), "jdk@21", true, nil)
	if err == nil {
		t.Fatal("force update 安装失败应返回错误")
	}
	if _, err := os.Stat(p.RuntimePath("jdk", "21")); !os.IsNotExist(err) {
		t.Errorf("force 失败后 jdk/21 目录应已被清理, 实际 err=%v", err)
	}
}

func TestUpdate_NotPreviouslyActive(t *testing.T) {
	zipBytes := createZipBytes(t, map[string]string{"bin/python": "x"})
	latest := map[string][]string{"python": {"3.13", "3.12"}}
	rv := &registry.RuntimeVersion{Tool: "python", Version: "3.13", Archive: "zip", URL: "https://x", SHA256: hashSHA256(string(zipBytes))}
	inst, p, _, _ := makeUpdateInstaller(t, zipBytes, latest, rv, nil)
	// 安装旧的 3.12 但不激活。
	os.MkdirAll(p.RuntimePath("python", "3.12"), 0755)
	stateStore := state.NewStore(p.StateFile)
	// 确认 state 无 python 激活。
	st, _ := stateStore.Load()
	if v := state.GetActive(st, "python"); v != "" {
		t.Fatalf("初始 python 激活应为空, got %q", v)
	}

	got, err := inst.Update(context.Background(), "python", false, nil)
	if err != nil {
		t.Fatalf("Update 错误: %v", err)
	}
	if got != "3.13" {
		t.Errorf("got=%q, want 3.13", got)
	}
	// 更新后 python 仍不应被激活（保持"未激活"）。
	st2, _ := stateStore.Load()
	if v := state.GetActive(st2, "python"); v != "" {
		t.Errorf("原未激活，升级后仍应未激活, got %q", v)
	}
}

func TestUpdate_InvalidSpec(t *testing.T) {
	inst, _, _, _ := makeUpdateInstaller(t, nil, nil, nil, nil)
	// spec 不合法：无 tool 或版本为空。
	cases := []string{"", "@17", "jdk@", "jdk@1@2"}
	for _, s := range cases {
		_, err := inst.Update(context.Background(), s, false, nil)
		if err == nil {
			t.Errorf("spec %q 应返回错误", s)
		}
	}
}

func TestUpdate_LatestErrorPropagates(t *testing.T) {
	sentinel := errors.New("registry Latest error")
	reg := &fakeRegistryClient{latestErr: sentinel}
	dl := &fakeDownloader{}
	tmp := t.TempDir()
	home := &fakeHomeResolver{home: tmp}
	paths := system.NewPathsResolver(home)
	p, _ := paths.Paths()
	os.MkdirAll(p.Runtimes, 0755)
	os.MkdirAll(p.Cache, 0755)
	inst := NewInstaller(reg, dl, realExtractorFactory(), paths, nil, nil, nil)
	_, err := inst.Update(context.Background(), "jdk", false, nil)
	if err == nil {
		t.Fatal("LatestVersions 错误应由 Update 透传")
	}
}

// -------------------------------------------------------------------
// CheckUpdates 相关测试（Phase 5 --check）
// -------------------------------------------------------------------

// fakeScanner 实现 runtime.Scanner，返回预设的安装版本列表。
type fakeScanner struct {
	installed []runtimelib.Runtime
	exists    map[[2]string]bool
}

func newFakeScanner(installs []runtimelib.Runtime) *fakeScanner {
	fs := &fakeScanner{installed: installs, exists: map[[2]string]bool{}}
	for _, r := range installs {
		fs.exists[[2]string{r.Tool, r.Version}] = true
	}
	return fs
}
func (f *fakeScanner) Scan(tool string) ([]runtimelib.Runtime, error) {
	var out []runtimelib.Runtime
	for _, r := range f.installed {
		if r.Tool == tool {
			out = append(out, r)
		}
	}
	return out, nil
}
func (f *fakeScanner) ScanAll() ([]runtimelib.Runtime, error) {
	return append([]runtimelib.Runtime(nil), f.installed...), nil
}
func (f *fakeScanner) Exists(tool, version string) (bool, error) {
	return f.exists[[2]string{tool, version}], nil
}

func TestCheckUpdates_AllUpToDate(t *testing.T) {
	scanner := newFakeScanner([]runtimelib.Runtime{
		{Tool: "jdk", Version: "21", Path: "/dvm/runtimes/jdk/21"},
	})
	reg := &fakeRegistryClient{latestVersions: map[string][]string{"jdk": {"21"}}}
	tmp := t.TempDir()
	home := &fakeHomeResolver{home: tmp}
	paths := system.NewPathsResolver(home)
	p, _ := paths.Paths()
	os.MkdirAll(filepath.Dir(p.StateFile), 0755)
	stateStore := state.NewStore(p.StateFile)
	inst := NewInstallerWithScanner(reg, nil, nil, paths, stateStore, nil, nil, scanner)

	rows, err := inst.CheckUpdates(context.Background(), "")
	if err != nil {
		t.Fatalf("CheckUpdates 错误: %v", err)
	}
	if len(rows) != 0 {
		t.Errorf("应为 0 条可升级, got=%v", rows)
	}
}

func TestCheckUpdates_OneUpgradable(t *testing.T) {
	scanner := newFakeScanner([]runtimelib.Runtime{
		{Tool: "jdk", Version: "17", Path: "/x"},
		{Tool: "jdk", Version: "21", Path: "/y"},
		{Tool: "python", Version: "3.12", Path: "/z"},
	})
	reg := &fakeRegistryClient{latestVersions: map[string][]string{
		"jdk":    {"21.0.2", "21", "17", "17.0.8"},
		"python": {"3.13", "3.12"},
	}}
	tmp := t.TempDir()
	home := &fakeHomeResolver{home: tmp}
	paths := system.NewPathsResolver(home)
	p, _ := paths.Paths()
	os.MkdirAll(filepath.Dir(p.StateFile), 0755)
	stateStore := state.NewStore(p.StateFile)
	// 激活 jdk=21 / python 空
	st, _ := stateStore.Load()
	stateStore.Save(state.SetActive(st, "jdk", "21"))

	inst := NewInstallerWithScanner(reg, nil, nil, paths, stateStore, nil, nil, scanner)
	rows, err := inst.CheckUpdates(context.Background(), "")
	if err != nil {
		t.Fatalf("CheckUpdates 错误: %v", err)
	}
	// jdk: 最新 21.0.2 > 已安装 max(21,17)=21 → 可升级
	// python: 最新 3.13 > 已安装 3.12 → 可升级
	want := map[string]string{
		"jdk":    "21.0.2",
		"python": "3.13",
	}
	if len(rows) != len(want) {
		t.Fatalf("CheckUpdates 行数 = %d, want %d. rows=%v", len(rows), len(want), rows)
	}
	for _, r := range rows {
		latest, ok := want[r.Tool]
		if !ok {
			t.Errorf("未知 tool: %s", r.Tool)
			continue
		}
		if r.Latest != latest {
			t.Errorf("%s latest = %q, want %q", r.Tool, r.Latest, latest)
		}
		if !r.Upgradable {
			t.Errorf("%s 应为可升级", r.Tool)
		}
	}
	// jdk 激活应为 21。
	for _, r := range rows {
		if r.Tool == "jdk" && r.Active != "21" {
			t.Errorf("jdk Active = %q, want 21", r.Active)
		}
		if r.Tool == "python" && r.Active != "" {
			t.Errorf("python Active = %q, want 空", r.Active)
		}
	}
}

func TestCheckUpdates_SingleTool(t *testing.T) {
	scanner := newFakeScanner([]runtimelib.Runtime{
		{Tool: "jdk", Version: "17"},
		{Tool: "python", Version: "3.12"},
	})
	reg := &fakeRegistryClient{latestVersions: map[string][]string{
		"jdk":    {"21", "17"},
		"python": {"3.13", "3.12"},
	}}
	tmp := t.TempDir()
	home := &fakeHomeResolver{home: tmp}
	paths := system.NewPathsResolver(home)
	p, _ := paths.Paths()
	os.MkdirAll(filepath.Dir(p.StateFile), 0755)
	inst := NewInstallerWithScanner(reg, nil, nil, paths, state.NewStore(p.StateFile), nil, nil, scanner)
	rows, err := inst.CheckUpdates(context.Background(), "jdk")
	if err != nil {
		t.Fatalf("CheckUpdates(jdk) 错误: %v", err)
	}
	if len(rows) != 1 || rows[0].Tool != "jdk" {
		t.Fatalf("只应返回 jdk, got=%v", rows)
	}
}

func TestCheckUpdates_NotInRegistry(t *testing.T) {
	scanner := newFakeScanner([]runtimelib.Runtime{
		{Tool: "jdk", Version: "21"},
		{Tool: "privtool", Version: "1.0"}, // registry 中不存在
	})
	reg := &fakeRegistryClient{latestVersions: map[string][]string{
		"jdk": {"21"},
	}}
	tmp := t.TempDir()
	home := &fakeHomeResolver{home: tmp}
	paths := system.NewPathsResolver(home)
	p, _ := paths.Paths()
	os.MkdirAll(filepath.Dir(p.StateFile), 0755)
	inst := NewInstallerWithScanner(reg, nil, nil, paths, state.NewStore(p.StateFile), nil, nil, scanner)
	rows, err := inst.CheckUpdates(context.Background(), "")
	if err != nil {
		t.Fatalf("CheckUpdates 不应因缺失 tool 返回错误: %v", err)
	}
	// privtool 不应出现（不在 registry → 不可判定，视为跳过）
	// jdk 已是最新 → 跳过
	if len(rows) != 0 {
		t.Errorf("应为 0 行, got=%v", rows)
	}
	// 额外：确认返回 rows 中 Upgradable=false 的 NotInRegistry 不被返回
	for _, r := range rows {
		if r.Tool == "privtool" {
			t.Error("Not in registry 的 tool 不应出现在 rows")
		}
	}
}

func TestCheckUpdates_InstalledSortedDesc(t *testing.T) {
	scanner := newFakeScanner([]runtimelib.Runtime{
		{Tool: "jdk", Version: "8"},
		{Tool: "jdk", Version: "17.0.8"},
		{Tool: "jdk", Version: "2.10.0"},
		{Tool: "jdk", Version: "17"},
	})
	reg := &fakeRegistryClient{latestVersions: map[string][]string{"jdk": {"21"}}}
	tmp := t.TempDir()
	home := &fakeHomeResolver{home: tmp}
	paths := system.NewPathsResolver(home)
	p, _ := paths.Paths()
	os.MkdirAll(filepath.Dir(p.StateFile), 0755)
	inst := NewInstallerWithScanner(reg, nil, nil, paths, state.NewStore(p.StateFile), nil, nil, scanner)
	rows, err := inst.CheckUpdates(context.Background(), "jdk")
	if err != nil {
		t.Fatalf("CheckUpdates 错误: %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("应返回 1 行, got=%v", rows)
	}
	// 已安装版本应按降序：17.0.8, 17, 8, 2.10.0
	want := "17.0.8, 17, 8, 2.10.0"
	if rows[0].Installed != want {
		t.Errorf("Installed = %q, want %q", rows[0].Installed, want)
	}
}

func TestCheckUpdates_LatestErrorNotFatalForSingleTool(t *testing.T) {
	scanner := newFakeScanner([]runtimelib.Runtime{
		{Tool: "jdk", Version: "21"},
	})
	reg := &fakeRegistryClient{latestErr: errors.New("boom")}
	tmp := t.TempDir()
	home := &fakeHomeResolver{home: tmp}
	paths := system.NewPathsResolver(home)
	p, _ := paths.Paths()
	os.MkdirAll(filepath.Dir(p.StateFile), 0755)
	inst := NewInstallerWithScanner(reg, nil, nil, paths, state.NewStore(p.StateFile), nil, nil, scanner)
	_, err := inst.CheckUpdates(context.Background(), "jdk")
	if err == nil {
		t.Fatal("单个 tool 的 LatestVersions 错误应作为错误返回（否则无法区分 \"最新=无\" 与 \"获取失败\"）")
	}
}

// -------------------------------------------------------------------
// Prune 相关测试（Phase 6）
// -------------------------------------------------------------------

// seedRuntimeDir 在 {tmp}/.dvm/runtimes 下创建 <tool>/<version>/bin/java.exe，
// 与 homePathsResolver（home=tmp → root={tmp}/.dvm）路径一致，让 runtime.Manager 能扫描到。
func seedRuntimeDir(t *testing.T, home, tool, version string) {
	t.Helper()
	runtimeDir := filepath.Join(home, ".dvm", "runtimes", tool, version, "bin")
	if err := os.MkdirAll(runtimeDir, 0755); err != nil {
		t.Fatalf("Mkdir %s 错误: %v", runtimeDir, err)
	}
	if err := os.WriteFile(filepath.Join(runtimeDir, "java.exe"), []byte("x"), 0755); err != nil {
		t.Fatalf("写 java.exe 错误: %v", err)
	}
}

func TestPrune_Keep2_ActivateProtected(t *testing.T) {
	tmp := t.TempDir()
	seedRuntimeDir(t, tmp, "jdk", "11")
	seedRuntimeDir(t, tmp, "jdk", "17")
	seedRuntimeDir(t, tmp, "jdk", "21")

	home := &fakeHomeResolver{home: tmp}
	paths := system.NewPathsResolver(home)
	statePath := filepath.Join(tmp, ".dvm", "state.json")
	_ = os.MkdirAll(filepath.Dir(statePath), 0755)
	_ = os.WriteFile(statePath, []byte(`{"active":{}}`), 0644)
	stateStore := state.NewStore(statePath)
	st, _ := stateStore.Load()
	stateStore.Save(state.SetActive(st, "jdk", "21"))

	inst := NewInstaller(nil, nil, realExtractorFactory(), paths, stateStore, nil, nil)

	plan, err := inst.Prune(context.Background(), "jdk", false, 2, false, nil)
	if err != nil {
		t.Fatalf("Prune dry-run 错误: %v", err)
	}
	if len(plan.Removed) != 1 || plan.Removed[0].Version != "11" {
		t.Errorf("Removed = %v, want 仅 jdk@11", plan.Removed)
	}
	// Kept 含 21=active protected；17=kept-latest。
	found := map[string]string{} // version → reason
	for _, k := range plan.Kept {
		found[k.Version] = k.Reason
	}
	if found["21"] != "active protected" {
		t.Errorf("jdk 21 的保留原因 = %q, want active protected", found["21"])
	}
	if found["17"] != "kept-latest" {
		t.Errorf("jdk 17 的保留原因 = %q, want kept-latest", found["17"])
	}
}

func TestPrune_Keep1_BumpActiveOutOfLatestWindow(t *testing.T) {
	tmp := t.TempDir()
	for _, v := range []string{"11", "17", "21"} {
		seedRuntimeDir(t, tmp, "jdk", v)
	}
	home := &fakeHomeResolver{home: tmp}
	paths := system.NewPathsResolver(home)
	statePath := filepath.Join(tmp, ".dvm", "state.json")
	_ = os.MkdirAll(filepath.Dir(statePath), 0755)
	_ = os.WriteFile(statePath, []byte(`{"active":{}}`), 0644)
	stateStore := state.NewStore(statePath)
	st, _ := stateStore.Load()
	stateStore.Save(state.SetActive(st, "jdk", "17"))

	inst := NewInstaller(nil, nil, realExtractorFactory(), paths, stateStore, nil, nil)

	plan, err := inst.Prune(context.Background(), "jdk", false, 1, false, nil)
	if err != nil {
		t.Fatalf("Prune dry-run 错误: %v", err)
	}
	if len(plan.Removed) != 1 || plan.Removed[0].Version != "11" {
		t.Errorf("Removed = %v, want jdk@11", plan.Removed)
	}
	if len(plan.Kept) != 2 {
		t.Errorf("Kept 数 = %d, want 2 (17 被 active 强制保留, 21 是 keep=1)", len(plan.Kept))
	}
}

func TestPrune_SpecificVersion(t *testing.T) {
	tmp := t.TempDir()
	seedRuntimeDir(t, tmp, "jdk", "11")
	seedRuntimeDir(t, tmp, "jdk", "17")
	home := &fakeHomeResolver{home: tmp}
	paths := system.NewPathsResolver(home)
	statePath := filepath.Join(tmp, ".dvm", "state.json")
	_ = os.MkdirAll(filepath.Dir(statePath), 0755)
	_ = os.WriteFile(statePath, []byte(`{"active":{}}`), 0644)
	stateStore := state.NewStore(statePath)
	st, _ := stateStore.Load()
	stateStore.Save(state.SetActive(st, "jdk", "17"))

	inst := NewInstaller(nil, nil, realExtractorFactory(), paths, stateStore, nil, nil)

	plan, err := inst.Prune(context.Background(), "jdk@11", false, 0, false, nil) // keep 不使用
	if err != nil {
		t.Fatalf("Prune spec=@v 错误: %v", err)
	}
	if len(plan.Removed) != 1 || plan.Removed[0].Version != "11" {
		t.Errorf("Removed = %v, want jdk@11", plan.Removed)
	}
}

func TestPrune_SpecificVersionIsActive_Reject(t *testing.T) {
	tmp := t.TempDir()
	seedRuntimeDir(t, tmp, "jdk", "21")
	home := &fakeHomeResolver{home: tmp}
	paths := system.NewPathsResolver(home)
	statePath := filepath.Join(tmp, ".dvm", "state.json")
	_ = os.MkdirAll(filepath.Dir(statePath), 0755)
	_ = os.WriteFile(statePath, []byte(`{"active":{}}`), 0644)
	stateStore := state.NewStore(statePath)
	st, _ := stateStore.Load()
	stateStore.Save(state.SetActive(st, "jdk", "21"))

	inst := NewInstaller(nil, nil, realExtractorFactory(), paths, stateStore, nil, nil)

	_, err := inst.Prune(context.Background(), "jdk@21", false, 2, false, nil)
	if err == nil {
		t.Fatal("激活版本 @21 直接指定应报错拒绝")
	}
	if !strings.Contains(err.Error(), "激活") {
		t.Errorf("错误信息应提示激活版本: %v", err)
	}
}

func TestPrune_All_MultipleTools(t *testing.T) {
	tmp := t.TempDir()
	for _, v := range []string{"8", "11", "17", "21"} {
		seedRuntimeDir(t, tmp, "jdk", v)
	}
	for _, v := range []string{"3.10", "3.11", "3.12"} {
		seedRuntimeDir(t, tmp, "python", v)
	}
	home := &fakeHomeResolver{home: tmp}
	paths := system.NewPathsResolver(home)
	statePath := filepath.Join(tmp, ".dvm", "state.json")
	_ = os.MkdirAll(filepath.Dir(statePath), 0755)
	_ = os.WriteFile(statePath, []byte(`{"active":{}}`), 0644)
	stateStore := state.NewStore(statePath)
	st, _ := stateStore.Load()
	stateStore.Save(state.SetActive(st, "jdk", "17"))

	inst := NewInstaller(nil, nil, realExtractorFactory(), paths, stateStore, nil, nil)

	plan, err := inst.Prune(context.Background(), "", true, 2, false, nil)
	if err != nil {
		t.Fatalf("Prune all keep=2 错误: %v", err)
	}
	rm := map[string][]string{}
	for _, r := range plan.Removed {
		rm[r.Tool] = append(rm[r.Tool], r.Version)
	}
	sort.Strings(rm["jdk"])
	sort.Strings(rm["python"])
	if got := strings.Join(rm["jdk"], ","); got != "11,8" {
		t.Errorf("jdk 应删 8,11, got=%q", got)
	}
	if got := strings.Join(rm["python"], ","); got != "3.10" {
		t.Errorf("python 应删 3.10, got=%q", got)
	}
}

func TestPrune_KeepZero_ReturnsError(t *testing.T) {
	tmp := t.TempDir()
	home := &fakeHomeResolver{home: tmp}
	paths := system.NewPathsResolver(home)
	stateStore := state.NewStore(filepath.Join(tmp, ".dvm", "state.json"))
	inst := NewInstaller(nil, nil, nil, paths, stateStore, nil, nil)
	_, err := inst.Prune(context.Background(), "jdk", false, 0, false, nil)
	if err == nil {
		t.Fatal("keep=0 应参数错误")
	}
	if !strings.Contains(err.Error(), "--keep") {
		t.Errorf("错误信息应提示 --keep, got=%v", err)
	}
}

func TestPrune_ForceReallyRemoves(t *testing.T) {
	tmp := t.TempDir()
	for _, v := range []string{"11", "17", "21"} {
		seedRuntimeDir(t, tmp, "jdk", v)
	}
	home := &fakeHomeResolver{home: tmp}
	paths := system.NewPathsResolver(home)
	statePath := filepath.Join(tmp, ".dvm", "state.json")
	_ = os.MkdirAll(filepath.Dir(statePath), 0755)
	_ = os.WriteFile(statePath, []byte(`{"active":{}}`), 0644)
	stateStore := state.NewStore(statePath)
	st, _ := stateStore.Load()
	stateStore.Save(state.SetActive(st, "jdk", "21"))

	inst := NewInstaller(nil, nil, realExtractorFactory(), paths, stateStore, nil, nil)

	// keep=2: 删 11
	plan, err := inst.Prune(context.Background(), "jdk", false, 2, true, nil)
	if err != nil {
		t.Fatalf("Prune force 错误: %v", err)
	}
	if len(plan.Removed) != 1 || plan.Removed[0].Version != "11" {
		t.Errorf("Removed = %v, want jdk@11", plan.Removed)
	}
	if _, err := os.Stat(filepath.Join(tmp, ".dvm", "runtimes", "jdk", "11")); !os.IsNotExist(err) {
		t.Errorf("force=true 后 jdk/11 应被删除, stat err=%v", err)
	}
	// 17、21 仍在。
	for _, v := range []string{"17", "21"} {
		if _, err := os.Stat(filepath.Join(tmp, ".dvm", "runtimes", "jdk", v)); err != nil {
			t.Errorf("jdk/%s 不应被删: %v", v, err)
		}
	}
}

// TestPrune_Keep1_RemovesPrefixedDir 验证手动解压场景：目录名带 tool- 前缀时，
// pruneByKeep 的 Removed 列表使用规范化 Version（17.0.8），force 模式下
// Uninstall 能通过 resolveRuntimeDir 回退到真实目录 jdk-17.0.8 完成删除。
func TestPrune_Keep1_RemovesPrefixedDir(t *testing.T) {
	tmp := t.TempDir()
	// 17.0.8 用前缀目录名，21.0.10 用标准目录名（混合形态）。
	seedRuntimeDirManually(t, tmp, "jdk", "jdk-17.0.8", "java", "javac")
	seedRuntimeDirManually(t, tmp, "jdk", "21.0.10", "java", "javac")

	home := &fakeHomeResolver{home: tmp}
	paths := system.NewPathsResolver(home)
	p, _ := paths.Paths()
	statePath := p.StateFile
	_ = os.MkdirAll(filepath.Dir(statePath), 0755)
	_ = os.WriteFile(statePath, []byte(`{"active":{}}`), 0644)
	stateStore := state.NewStore(statePath)
	st, _ := stateStore.Load()
	// active=21.0.10（与规范化 Version 一致，state 存储契约）。
	stateStore.Save(state.SetActive(st, "jdk", "21.0.10"))

	inst := NewInstaller(nil, nil, realExtractorFactory(), paths, stateStore, nil, nil)

	// keep=1 + force：应仅删除 17.0.8（前缀目录）。
	plan, err := inst.Prune(context.Background(), "jdk", false, 1, true, nil)
	if err != nil {
		t.Fatalf("Prune keep=1 错误: %v", err)
	}
	if len(plan.Removed) != 1 || plan.Removed[0].Version != "17.0.8" {
		t.Fatalf("Removed = %v, want [jdk@17.0.8]", plan.Removed)
	}
	// 目录 jdk/jdk-17.0.8 必须真正消失（说明 Uninstall 正确回退到 DirName）。
	prefixedDir := filepath.Join(p.Runtimes, "jdk", "jdk-17.0.8")
	if _, err := os.Stat(prefixedDir); !os.IsNotExist(err) {
		t.Errorf("前缀目录 %s 应被删除, stat err=%v", prefixedDir, err)
	}
	// 21.0.10 保留。
	still := filepath.Join(p.Runtimes, "jdk", "21.0.10")
	if _, err := os.Stat(still); err != nil {
		t.Errorf("21.0.10 应保留, stat err=%v", err)
	}
	// active 版本仍为 21.0.10，不被误删。
	st2, _ := stateStore.Load()
	if got := state.GetActive(st2, "jdk"); got != "21.0.10" {
		t.Errorf("active jdk = %q, want 21.0.10", got)
	}
}

// seedRuntimeDirManually 在 runtimes/<tool>/<dirName>/bin/ 下写入 execName.exe（Windows）或 execName（Unix），
// 模拟"用户手动解压、dvm 从未接触"的安装现场。dirName 允许带 tool- 前缀，例 jdk-21.0.10。
func seedRuntimeDirManually(t *testing.T, home string, tool, dirName string, execNames ...string) {
	t.Helper()
	base := filepath.Join(home, ".dvm", "runtimes", tool, dirName, "bin")
	if err := os.MkdirAll(base, 0755); err != nil {
		t.Fatalf("MkdirAll %s 失败: %v", base, err)
	}
	if len(execNames) == 0 {
		execNames = []string{tool} // 默认放一个同名可执行
	}
	for _, n := range execNames {
		name := n
		if goruntime.GOOS == "windows" {
			name += ".exe"
		}
		fp := filepath.Join(base, name)
		if err := os.WriteFile(fp, []byte("#!/bin/sh\necho "+n), 0755); err != nil {
			t.Fatalf("写入 %s 失败: %v", fp, err)
		}
	}
}

// newLocalEnsureInstaller 用真实文件系统 + 真实 runtime.Manager 构建一个仅"本地补齐"的 installer。
func newLocalEnsureInstaller(t *testing.T, tmp string, shimMgr *fakeShimManager) (Installer, system.DvmPaths, state.Store, binmap.Store) {
	t.Helper()
	home := &fakeHomeResolver{home: tmp}
	paths := system.NewPathsResolver(home)
	p, _ := paths.Paths()
	for _, d := range []string{p.Runtimes, p.Cache, p.Shims} {
		if err := os.MkdirAll(d, 0755); err != nil {
			t.Fatalf("MkdirAll %s: %v", d, err)
		}
	}
	for _, f := range []string{p.StateFile, p.BinMapFile} {
		if err := os.MkdirAll(filepath.Dir(f), 0755); err != nil {
			t.Fatalf("MkdirAll parent %s: %v", f, err)
		}
	}
	stateStore := state.NewStore(p.StateFile)
	bmStore := binmap.NewStore(p.BinMapFile)
	if shimMgr == nil {
		shimMgr = &fakeShimManager{}
	}
	// registry / downloader / extractor 全部置 nil——EnsureBinmapAndShims 不用它们。
	inst := NewInstaller(nil, nil, nil, paths, stateStore, bmStore, shimMgr)
	return inst, p, stateStore, bmStore
}

func TestEnsureBinmapAndShims_ManualPrefixed(t *testing.T) {
	tmp := t.TempDir()
	// 手动解压：目录名 jdk-21.0.10，带 jdk- 前缀；bin 下 java.exe + javac.exe。
	seedRuntimeDirManually(t, tmp, "jdk", "jdk-21.0.10", "java", "javac")
	shimMgr := &fakeShimManager{}
	inst, _, _, bmStore := newLocalEnsureInstaller(t, tmp, shimMgr)

	// 1st call：应补 binmap + shims，changed=true。
	changed, err := inst.EnsureBinmapAndShims(context.Background(), "jdk", "21.0.10")
	if err != nil {
		t.Fatalf("Ensure 首次调用错误: %v", err)
	}
	if !changed {
		t.Errorf("首次 Ensure 应返回 changed=true，got false")
	}
	// shimMgr 应有 [java javac]
	if !reflect.DeepEqual(shimMgr.generated, []string{"java", "javac"}) {
		t.Errorf("shims generated = %v，want [java javac]", shimMgr.generated)
	}
	// binmap：java->jdk, javac->jdk
	bm, lerr := bmStore.Load()
	if lerr != nil {
		t.Fatalf("读取 binmap 失败: %v", lerr)
	}
	if got := binmap.Lookup(bm, "java"); got != "jdk" {
		t.Errorf("binmap[java]=%q，want jdk", got)
	}
	if got := binmap.Lookup(bm, "javac"); got != "jdk" {
		t.Errorf("binmap[javac]=%q，want jdk", got)
	}

	// 2nd call：幂等，changed=false。
	changed2, err := inst.EnsureBinmapAndShims(context.Background(), "jdk", "21.0.10")
	if err != nil {
		t.Fatalf("Ensure 二次调用错误: %v", err)
	}
	if changed2 {
		t.Errorf("二次 Ensure 应返回 changed=false（幂等），got true")
	}
	// generated 没变（shimMgr.Generate 幂等去重内部已处理）。
	if !reflect.DeepEqual(shimMgr.generated, []string{"java", "javac"}) {
		t.Errorf("二次调用后 shims generated = %v，want [java javac] 不变", shimMgr.generated)
	}
}

func TestEnsureBinmapAndShims_NotInstalled(t *testing.T) {
	tmp := t.TempDir()
	shimMgr := &fakeShimManager{}
	inst, _, _, _ := newLocalEnsureInstaller(t, tmp, shimMgr)

	// 没装 jdk@99
	_, err := inst.EnsureBinmapAndShims(context.Background(), "jdk", "99")
	if err == nil {
		t.Fatalf("Ensure 未安装版本应报错，got nil")
	}
	if !strings.Contains(err.Error(), "未安装") {
		t.Errorf("错误信息应包含 未安装: %v", err)
	}
}

// TestEnsureBinmapAndShims_AlreadyMappedByOtherTool 验证：
// java 已被 fakejdk 占用时，Ensure 仍按"last-write-wins"重写并视为 changed=true。
// 这与 binmap.Add 的行为保持一致（Install 流程也用 Add）。
func TestEnsureBinmapAndShims_AlreadyMappedByOtherTool(t *testing.T) {
	tmp := t.TempDir()
	seedRuntimeDirManually(t, tmp, "jdk", "jdk-21.0.10", "java")
	shimMgr := &fakeShimManager{}
	inst, _, _, bmStore := newLocalEnsureInstaller(t, tmp, shimMgr)
	// 预置旧 binmap 让 java -> fakejdk
	old := binmap.Add(&binmap.BinMap{Entries: map[string]string{}}, "java", "fakejdk")
	if err := bmStore.Save(old); err != nil {
		t.Fatalf("预置 binmap 失败: %v", err)
	}

	changed, err := inst.EnsureBinmapAndShims(context.Background(), "jdk", "21.0.10")
	if err != nil {
		t.Fatalf("Ensure 错误: %v", err)
	}
	if !changed {
		t.Errorf("重写占用 binmap 时应返回 changed=true")
	}
	// 最终指向 jdk
	bm, _ := bmStore.Load()
	if got := binmap.Lookup(bm, "java"); got != "jdk" {
		t.Errorf("重写后 binmap[java]=%q，want jdk", got)
	}
}
