package shim

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"gitee.com/zhoushouyi/dvm/internal/binmap"
	"gitee.com/zhoushouyi/dvm/internal/state"
	"gitee.com/zhoushouyi/dvm/internal/system"
)

// fakeHomeResolver 实现 system.HomeResolver 用于测试。
type fakeHomeResolver struct {
	home string
	err  error
}

func (f *fakeHomeResolver) HomeDir() (string, error) {
	if f.err != nil {
		return "", f.err
	}
	return f.home, nil
}

// fakeStore 实现 state.Store 用于测试。
type fakeStore struct {
	st  *state.State
	err error
}

func (f *fakeStore) Load() (*state.State, error) {
	if f.err != nil {
		return nil, f.err
	}
	if f.st == nil {
		return &state.State{Active: map[string]string{}}, nil
	}
	return f.st, nil
}

func (f *fakeStore) Save(*state.State) error { return nil }

// fakeExec 记录被调用的 path/args，返回预设 code/err。
type fakeExec struct {
	calledPath string
	calledArgs []string
	code       int
	err        error
}

func (f *fakeExec) exec(path string, args []string) (int, error) {
	f.calledPath = path
	f.calledArgs = args
	return f.code, f.err
}

// newTestRouter 在临时目录创建 DVM 结构并返回 router 与 paths。
func newTestRouter(t *testing.T, store state.Store, bm binmap.Store) (*defaultRouter, system.DvmPaths, *fakeExec) {
	t.Helper()
	tmp := t.TempDir()
	home := &fakeHomeResolver{home: tmp}
	paths := system.NewPathsResolver(home)
	p, err := paths.Paths()
	if err != nil {
		t.Fatalf("Paths() 错误: %v", err)
	}
	if err := os.MkdirAll(p.Runtimes, 0755); err != nil {
		t.Fatalf("MkdirAll runtimes 失败: %v", err)
	}
	if err := os.MkdirAll(p.Shims, 0755); err != nil {
		t.Fatalf("MkdirAll shims 失败: %v", err)
	}
	if err := os.MkdirAll(filepath.Dir(p.StateFile), 0755); err != nil {
		t.Fatalf("MkdirAll state dir 失败: %v", err)
	}
	fe := &fakeExec{code: 0}
	r := NewRouter(paths, store, bm, fe.exec).(*defaultRouter)
	return r, p, fe
}

// createRuntimeBinary 在 runtimes/<tool>/<version>/[bin/]<tool> 创建可执行文件。
func createRuntimeBinary(t *testing.T, p system.DvmPaths, tool, version string, useBin bool) string {
	t.Helper()
	var dir string
	if useBin {
		dir = filepath.Join(p.RuntimePath(tool, version), "bin")
	} else {
		dir = p.RuntimePath(tool, version)
	}
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatalf("MkdirAll %s 失败: %v", dir, err)
	}
	name := tool
	if isWindows() {
		name = tool + ".exe"
	}
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte("#!/bin/sh\necho mock"), 0755); err != nil {
		t.Fatalf("WriteFile 失败: %v", err)
	}
	return path
}

func isWindows() bool {
	return runtime.GOOS == "windows"
}

func TestRouter_RouteSuccess(t *testing.T) {
	st := &state.State{Active: map[string]string{"java": "21"}}
	r, p, fe := newTestRouter(t, &fakeStore{st: st}, nil)
	binPath := createRuntimeBinary(t, p, "java", "21", true)

	code, err := r.Route("java", []string{"-version"})
	if err != nil {
		t.Fatalf("Route 失败: %v", err)
	}
	if code != 0 {
		t.Errorf("code = %d, want 0", code)
	}
	if fe.calledPath != binPath {
		t.Errorf("exec path = %q, want %q", fe.calledPath, binPath)
	}
	if len(fe.calledArgs) != 1 || fe.calledArgs[0] != "-version" {
		t.Errorf("exec args = %v, want [-version]", fe.calledArgs)
	}
}

func TestRouter_RouteStripsExeExt(t *testing.T) {
	if !isWindows() {
		t.Skip("仅 Windows 上 progName 带 .exe 后缀")
	}
	st := &state.State{Active: map[string]string{"java": "21"}}
	r, p, fe := newTestRouter(t, &fakeStore{st: st}, nil)
	binPath := createRuntimeBinary(t, p, "java", "21", true)

	_, err := r.Route("java.exe", []string{})
	if err != nil {
		t.Fatalf("Route(java.exe) 失败: %v", err)
	}
	if fe.calledPath != binPath {
		t.Errorf("exec path = %q, want %q", fe.calledPath, binPath)
	}
}

func TestRouter_RouteNoActiveVersion(t *testing.T) {
	r, _, _ := newTestRouter(t, &fakeStore{st: &state.State{Active: map[string]string{}}}, nil)
	_, err := r.Route("java", nil)
	if err == nil {
		t.Fatal("Route 未激活版本应返回错误")
	}
}

func TestRouter_RouteStoreError(t *testing.T) {
	sentinel := errors.New("store io error")
	r, _, _ := newTestRouter(t, &fakeStore{err: sentinel}, nil)
	_, err := r.Route("java", nil)
	if err == nil {
		t.Fatal("Route store 错误应传播")
	}
}

func TestRouter_RoutePathsError(t *testing.T) {
	home := &fakeHomeResolver{err: errHomeShimSentinel}
	paths := system.NewPathsResolver(home)
	r := NewRouter(paths, &fakeStore{}, nil, func(string, []string) (int, error) { return 0, nil }).(*defaultRouter)
	_, err := r.Route("java", nil)
	if err == nil {
		t.Fatal("Route paths 错误应传播")
	}
}

func TestRouter_RouteBinaryNotFound(t *testing.T) {
	st := &state.State{Active: map[string]string{"java": "21"}}
	r, _, _ := newTestRouter(t, &fakeStore{st: st}, nil)
	// 不创建 runtime binary。
	_, err := r.Route("java", nil)
	if err == nil {
		t.Fatal("Route runtime binary 不存在应返回错误")
	}
}

func TestRouter_RoutePrefersRootOverBin(t *testing.T) {
	st := &state.State{Active: map[string]string{"java": "21"}}
	r, p, fe := newTestRouter(t, &fakeStore{st: st}, nil)
	// 同时在 root 和 bin 下创建 binary，应优先 root。
	rootBin := createRuntimeBinary(t, p, "java", "21", false) // root
	createRuntimeBinary(t, p, "java", "21", true)              // bin

	_, err := r.Route("java", nil)
	if err != nil {
		t.Fatalf("Route 失败: %v", err)
	}
	if fe.calledPath != rootBin {
		t.Errorf("应优先 root binary: got %q, want %q", fe.calledPath, rootBin)
	}
}

func TestRouter_RouteBinaryIsDir(t *testing.T) {
	st := &state.State{Active: map[string]string{"java": "21"}}
	r, p, _ := newTestRouter(t, &fakeStore{st: st}, nil)
	// 在 binary 路径创建目录而非文件，应跳过。
	dir := filepath.Join(p.RuntimePath("java", "21"), "java")
	os.MkdirAll(dir, 0755)
	_, err := r.Route("java", nil)
	if err == nil {
		t.Fatal("Route binary 是目录时应报错")
	}
}

func TestRouter_RouteExecError(t *testing.T) {
	st := &state.State{Active: map[string]string{"java": "21"}}
	r, p, fe := newTestRouter(t, &fakeStore{st: st}, nil)
	createRuntimeBinary(t, p, "java", "21", true)
	fe.err = errors.New("exec failed")
	fe.code = 42

	code, err := r.Route("java", nil)
	if err == nil {
		t.Fatal("Route exec 错误应传播")
	}
	if code != 42 {
		t.Errorf("code = %d, want 42", code)
	}
}

func TestRouter_RouteEmptyProgName(t *testing.T) {
	r, _, _ := newTestRouter(t, &fakeStore{}, nil)
	_, err := r.Route("", nil)
	if err == nil {
		t.Fatal("Route 空 progName 应报错")
	}
}

func TestNewRouter_NilExecUsesDefault(t *testing.T) {
	// nil exec 应使用 defaultExec，不 panic。
	tmp := t.TempDir()
	home := &fakeHomeResolver{home: tmp}
	paths := system.NewPathsResolver(home)
	r := NewRouter(paths, &fakeStore{}, nil, nil)
	if r == nil {
		t.Fatal("NewRouter 返回 nil")
	}
}

func TestFindRuntimeBinary_FindsInBin(t *testing.T) {
	tmp := t.TempDir()
	p := system.DvmPaths{Runtimes: tmp}
	root := p.RuntimePath("java", "21")
	binDir := filepath.Join(root, "bin")
	os.MkdirAll(binDir, 0755)
	name := "java"
	if isWindows() {
		name = "java.exe"
	}
	path := filepath.Join(binDir, name)
	os.WriteFile(path, []byte("x"), 0755)

	got, err := findRuntimeBinary(p, "java", "21", "java")
	if err != nil {
		t.Fatalf("findRuntimeBinary 失败: %v", err)
	}
	if got != path {
		t.Errorf("got = %q, want %q", got, path)
	}
}

// TestFindRuntimeBinary_PrefixedDirFallbacks 验证当 state 中版本为"去前缀"的
// 规范化版本（如 21.0.10），但真实目录是 tool- 前缀形式（jdk-21.0.10）时，
// findRuntimeBinary 会回退 Scan 找到真实 Path 并定位可执行文件。
func TestFindRuntimeBinary_PrefixedDirFallbacks(t *testing.T) {
	tmp := t.TempDir()
	p := system.DvmPaths{Runtimes: tmp}
	// 真实目录：runtimes/jdk/jdk-21.0.10/bin/java(.exe)
	dir := filepath.Join(p.Runtimes, "jdk", "jdk-21.0.10", "bin")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatalf("MkdirAll %s 失败: %v", dir, err)
	}
	name := "java"
	if isWindows() {
		name = "java.exe"
	}
	want := filepath.Join(dir, name)
	if err := os.WriteFile(want, []byte("x"), 0755); err != nil {
		t.Fatalf("WriteFile %s 失败: %v", want, err)
	}

	got, err := findRuntimeBinary(p, "jdk", "21.0.10", "java")
	if err != nil {
		t.Fatalf("findRuntimeBinary 失败: %v", err)
	}
	if got != want {
		t.Errorf("got = %q, want %q", got, want)
	}
}

// TestFindRuntimeBinary_FindsCmdInBin 验证 Maven 这类"发布包里是 bin/<name>.cmd / .bat"
// 的工具，shim 路由能正确命中 <execName>.cmd（而不是只找 <execName>.exe）。
// 同时优先级断言：.exe 存在时优先用 .exe；否则回退 .cmd。
func TestFindRuntimeBinary_FindsCmdInBin(t *testing.T) {
	tmp := t.TempDir()
	p := system.DvmPaths{Runtimes: tmp}
	root := p.RuntimePath("maven", "3.9.16")
	binDir := filepath.Join(root, "bin")
	if err := os.MkdirAll(binDir, 0755); err != nil {
		t.Fatalf("MkdirAll %s 失败: %v", binDir, err)
	}

	// 先写 mvn.cmd（对应 Apache Maven 的实际布局）。
	cmdPath := filepath.Join(binDir, "mvn.cmd")
	if err := os.WriteFile(cmdPath, []byte("@echo off\r\n"), 0755); err != nil {
		t.Fatalf("WriteFile mvn.cmd 失败: %v", err)
	}
	// 再写一个与真实运行无关的 m2.conf，确保路由不会把它误当作可执行。
	confPath := filepath.Join(binDir, "m2.conf")
	if err := os.WriteFile(confPath, []byte("main is org..."), 0644); err != nil {
		t.Fatalf("WriteFile m2.conf 失败: %v", err)
	}

	got, err := findRuntimeBinary(p, "maven", "3.9.16", "mvn")
	if err != nil {
		t.Fatalf("findRuntimeBinary mvn 失败: %v", err)
	}
	if got != cmdPath {
		t.Errorf("mvn resolved path = %q, want %q", got, cmdPath)
	}

	// 现在再创建 mvn.exe（优先级高于 .cmd），确保优先命中 .exe。
	exePath := filepath.Join(binDir, "mvn.exe")
	if err := os.WriteFile(exePath, []byte("pe"), 0755); err != nil {
		t.Fatalf("WriteFile mvn.exe 失败: %v", err)
	}
	got2, err := findRuntimeBinary(p, "maven", "3.9.16", "mvn")
	if err != nil {
		t.Fatalf("findRuntimeBinary mvn (exe+cmd) 失败: %v", err)
	}
	if got2 != exePath {
		t.Errorf("mvn should prefer .exe, got = %q, want %q", got2, exePath)
	}
}

// TestCandidateBinaryPaths_Order 核对 Windows 下候选路径顺序与扩展集合，
// 防止后续重构回退"只查 .exe"的旧行为。
func TestCandidateBinaryPaths_Order(t *testing.T) {
	root := filepath.FromSlash("/tmp/runtime")
	got := candidateBinaryPaths(root, "mvn")

	containsAnyExt := func(bases []string, needle string) bool {
		for _, b := range bases {
			if filepath.Base(b) == needle {
				return true
			}
		}
		return false
	}

	if runtime.GOOS == "windows" {
		// 必须覆盖 .exe / .cmd / .bat / bare 四档扩展名。
		for _, want := range []string{"mvn.exe", "mvn.cmd", "mvn.bat", "mvn"} {
			if !containsAnyExt(got, want) {
				t.Errorf("candidate missing %q in Windows mode, got = %v", want, got)
			}
		}
		// 顺序：根目录 mvn.exe 应排在 bin/mvn.cmd 之前（先根目录后 bin 目录）。
		rootIdx, binIdx := -1, -1
		for i, p := range got {
			if p == filepath.Join(root, "mvn.exe") {
				rootIdx = i
			}
			if p == filepath.Join(root, "bin", "mvn.cmd") {
				binIdx = i
			}
		}
		if rootIdx == -1 || binIdx == -1 {
			t.Fatalf("expected markers missing, got = %v", got)
		}
		if rootIdx >= binIdx {
			t.Errorf("root candidates should precede bin candidates; order = %v", got)
		}
	} else {
		for _, want := range []string{"mvn", "mvn.exe"} {
			if !containsAnyExt(got, want) {
				t.Errorf("candidate missing %q in Unix mode, got = %v", want, got)
			}
		}
	}
}

// errHomeShimSentinel 是测试哨兵错误。
var errHomeShimSentinel = errors.New("sentinel home error for shim test")

// fakeBinmapStore 实现 binmap.Store 用于测试。
type fakeBinmapStore struct {
	bm  *binmap.BinMap
	err error
}

func (f *fakeBinmapStore) Load() (*binmap.BinMap, error) {
	if f.err != nil {
		return nil, f.err
	}
	if f.bm == nil {
		return &binmap.BinMap{Entries: map[string]string{}}, nil
	}
	return f.bm, nil
}

func (f *fakeBinmapStore) Save(*binmap.BinMap) error { return nil }

// createRuntimeBinaryNamed 在 runtimes/<tool>/<version>/[bin/]<execName> 创建可执行文件。
// 用于 binmap 测试（tool≠execName，如 tool=jdk execName=java）。
func createRuntimeBinaryNamed(t *testing.T, p system.DvmPaths, tool, version, execName string, useBin bool) string {
	t.Helper()
	var dir string
	if useBin {
		dir = filepath.Join(p.RuntimePath(tool, version), "bin")
	} else {
		dir = p.RuntimePath(tool, version)
	}
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatalf("MkdirAll %s 失败: %v", dir, err)
	}
	name := execName
	if isWindows() {
		name = execName + ".exe"
	}
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte("mock"), 0755); err != nil {
		t.Fatalf("WriteFile 失败: %v", err)
	}
	return path
}

func TestRouter_RouteWithBinmap(t *testing.T) {
	// binmap: java→jdk, javac→jdk
	bm := &binmap.BinMap{Entries: map[string]string{"java": "jdk", "javac": "jdk"}}
	// state: jdk 激活 21
	st := &state.State{Active: map[string]string{"jdk": "21"}}
	r, p, fe := newTestRouter(t, &fakeStore{st: st}, &fakeBinmapStore{bm: bm})

	// 创建 runtimes/jdk/21/bin/java.exe
	binPath := createRuntimeBinaryNamed(t, p, "jdk", "21", "java", true)

	code, err := r.Route("java", []string{"-version"})
	if err != nil {
		t.Fatalf("Route(java) 失败: %v", err)
	}
	if code != 0 {
		t.Errorf("code = %d, want 0", code)
	}
	if fe.calledPath != binPath {
		t.Errorf("exec path = %q, want %q", fe.calledPath, binPath)
	}
}

func TestRouter_RouteWithBinmapMultipleExes(t *testing.T) {
	bm := &binmap.BinMap{Entries: map[string]string{"java": "jdk", "javac": "jdk"}}
	st := &state.State{Active: map[string]string{"jdk": "21"}}
	r, p, fe := newTestRouter(t, &fakeStore{st: st}, &fakeBinmapStore{bm: bm})

	// 创建 java 和 javac
	javaPath := createRuntimeBinaryNamed(t, p, "jdk", "21", "java", true)
	createRuntimeBinaryNamed(t, p, "jdk", "21", "javac", true)

	// 路由 java
	_, err := r.Route("java", nil)
	if err != nil {
		t.Fatalf("Route(java) 失败: %v", err)
	}
	if fe.calledPath != javaPath {
		t.Errorf("java exec path = %q, want %q", fe.calledPath, javaPath)
	}

	// 路由 javac
	_, err = r.Route("javac", nil)
	if err != nil {
		t.Fatalf("Route(javac) 失败: %v", err)
	}
}

func TestRouter_RouteBinmapFallback(t *testing.T) {
	// binmap 为空，fallback 用 execName 作 tool（兼容 python）
	st := &state.State{Active: map[string]string{"python": "3.12"}}
	r, p, fe := newTestRouter(t, &fakeStore{st: st}, &fakeBinmapStore{})

	binPath := createRuntimeBinaryNamed(t, p, "python", "3.12", "python", true)
	_, err := r.Route("python", nil)
	if err != nil {
		t.Fatalf("Route(python) fallback 失败: %v", err)
	}
	if fe.calledPath != binPath {
		t.Errorf("fallback exec path = %q, want %q", fe.calledPath, binPath)
	}
}

func TestRouter_RouteBinmapStoreError(t *testing.T) {
	st := &state.State{Active: map[string]string{"jdk": "21"}}
	sentinel := errors.New("binmap io error")
	r, _, _ := newTestRouter(t, &fakeStore{st: st}, &fakeBinmapStore{err: sentinel})
	_, err := r.Route("java", nil)
	if err == nil {
		t.Fatal("Route binmap 错误应传播")
	}
}

func TestRouter_RouteBinmapHitButNoActiveVersion(t *testing.T) {
	bm := &binmap.BinMap{Entries: map[string]string{"java": "jdk"}}
	st := &state.State{Active: map[string]string{}}  // jdk 未激活
	r, _, _ := newTestRouter(t, &fakeStore{st: st}, &fakeBinmapStore{bm: bm})
	_, err := r.Route("java", nil)
	if err == nil {
		t.Fatal("Route binmap 命中但未激活应报错")
	}
}
