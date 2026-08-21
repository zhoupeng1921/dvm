package runtime

import (
	"os"
	"path/filepath"
	"testing"

	"gitee.com/zhoushouyi/dvm/internal/system"
)

// fakeHomeResolver 实现 system.HomeResolver，用于测试注入。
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

// newTestManager 在临时目录中创建 DVM 结构并返回 manager 与 paths。
func newTestManager(t *testing.T) (*Manager, system.DvmPaths) {
	t.Helper()
	tmp := t.TempDir()
	home := &fakeHomeResolver{home: tmp}
	paths := system.NewPathsResolver(home)
	p, err := paths.Paths()
	if err != nil {
		t.Fatalf("Paths() 错误: %v", err)
	}
	// 创建 runtimes 根目录。
	if err := os.MkdirAll(p.Runtimes, 0755); err != nil {
		t.Fatalf("MkdirAll(runtimes) 失败: %v", err)
	}
	return NewManager(paths), p
}

// createRuntimeDir 在临时 DVM 下创建 runtimes/<tool>/<version> 目录。
func createRuntimeDir(t *testing.T, p system.DvmPaths, tool, version string) {
	t.Helper()
	dir := p.RuntimePath(tool, version)
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatalf("MkdirAll(%s) 失败: %v", dir, err)
	}
}

func TestManager_ScanEmpty(t *testing.T) {
	m, _ := newTestManager(t)
	items, err := m.Scan("jdk")
	if err != nil {
		t.Fatalf("Scan(jdk) 错误: %v", err)
	}
	if len(items) != 0 {
		t.Errorf("Scan(jdk) 空目录应返回 0 项, 返回 %d", len(items))
	}
}

func TestManager_ScanMissingToolDir(t *testing.T) {
	// tool 目录不存在的情形视为"无已安装版本"，不报错。
	m, _ := newTestManager(t)
	items, err := m.Scan("nonexistent")
	if err != nil {
		t.Fatalf("Scan(nonexistent) 错误: %v", err)
	}
	if items != nil && len(items) != 0 {
		t.Errorf("Scan(nonexistent) 应返回空切片, 返回 %d 项", len(items))
	}
}

func TestManager_ScanReturnsRuntimes(t *testing.T) {
	m, p := newTestManager(t)
	createRuntimeDir(t, p, "jdk", "17")
	createRuntimeDir(t, p, "jdk", "21")
	// 同时创建一个普通文件，校验只识别目录。
	if err := os.WriteFile(filepath.Join(p.Runtimes, "jdk", "notadir"), []byte("x"), 0644); err != nil {
		t.Fatalf("WriteFile 失败: %v", err)
	}

	items, err := m.Scan("jdk")
	if err != nil {
		t.Fatalf("Scan(jdk) 错误: %v", err)
	}
	if len(items) != 2 {
		t.Fatalf("Scan(jdk) 返回 %d 项, want 2", len(items))
	}

	// 校验字段：tool 一致，version 集合 = {17, 21}，path 正确。
	versions := map[string]bool{}
	for _, r := range items {
		if r.Tool != "jdk" {
			t.Errorf("Tool = %q, want jdk", r.Tool)
		}
		versions[r.Version] = true
		wantPath := p.RuntimePath("jdk", r.Version)
		if r.Path != wantPath {
			t.Errorf("Path = %q, want %q", r.Path, wantPath)
		}
	}
	for _, want := range []string{"17", "21"} {
		if !versions[want] {
			t.Errorf("Scan 结果缺少 version %q", want)
		}
	}
}

func TestManager_ScanAll(t *testing.T) {
	m, p := newTestManager(t)
	createRuntimeDir(t, p, "jdk", "17")
	createRuntimeDir(t, p, "jdk", "21")
	createRuntimeDir(t, p, "python", "3.12")

	items, err := m.ScanAll()
	if err != nil {
		t.Fatalf("ScanAll() 错误: %v", err)
	}
	if len(items) != 3 {
		t.Fatalf("ScanAll() 返回 %d 项, want 3", len(items))
	}
	// 校验 tool 集合。
	tools := map[string]bool{}
	for _, r := range items {
		tools[r.Tool] = true
	}
	for _, want := range []string{"jdk", "python"} {
		if !tools[want] {
			t.Errorf("ScanAll 结果缺少 tool %q", want)
		}
	}
}

func TestManager_ScanAllEmpty(t *testing.T) {
	m, _ := newTestManager(t)
	items, err := m.ScanAll()
	if err != nil {
		t.Fatalf("ScanAll() 错误: %v", err)
	}
	if len(items) != 0 {
		t.Errorf("ScanAll() 空应返回 0 项, 返回 %d", len(items))
	}
}

func TestManager_Exists(t *testing.T) {
	m, p := newTestManager(t)
	createRuntimeDir(t, p, "jdk", "21")

	tests := []struct {
		name    string
		tool    string
		version string
		want    bool
	}{
		{"exists", "jdk", "21", true},
		{"missing_version", "jdk", "17", false},
		{"missing_tool", "python", "3.12", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := m.Exists(tc.tool, tc.version)
			if err != nil {
				t.Fatalf("Exists(%s,%s) 错误: %v", tc.tool, tc.version, err)
			}
			if got != tc.want {
				t.Errorf("Exists(%s,%s) = %v, want %v", tc.tool, tc.version, got, tc.want)
			}
		})
	}
}

func TestManager_ExistsFileNotDir(t *testing.T) {
	// 当 tool/version 路径存在但为普通文件时，Exists 应返回 false。
	m, p := newTestManager(t)
	// 先创建父目录 runtimes/jdk，再在其中写入普通文件 "21"。
	if err := os.MkdirAll(filepath.Join(p.Runtimes, "jdk"), 0755); err != nil {
		t.Fatalf("MkdirAll 失败: %v", err)
	}
	filePath := p.RuntimePath("jdk", "21")
	if err := os.WriteFile(filePath, []byte("not a dir"), 0644); err != nil {
		t.Fatalf("WriteFile 失败: %v", err)
	}
	got, err := m.Exists("jdk", "21")
	if err != nil {
		t.Fatalf("Exists 错误: %v", err)
	}
	if got {
		t.Error("Exists 普通文件应返回 false")
	}
}

func TestManager_PathsError(t *testing.T) {
	// HomeResolver 失败时所有方法应传播错误。
	home := &fakeHomeResolver{err: errHomeSentinel}
	paths := system.NewPathsResolver(home)
	m := NewManager(paths)

	if _, err := m.Scan("jdk"); err == nil {
		t.Error("Scan 期望返回错误，但返回 nil")
	}
	if _, err := m.ScanAll(); err == nil {
		t.Error("ScanAll 期望返回错误，但返回 nil")
	}
	if _, err := m.Exists("jdk", "21"); err == nil {
		t.Error("Exists 期望返回错误，但返回 nil")
	}
}
