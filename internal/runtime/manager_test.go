package runtime

import (
	"os"
	"path/filepath"
	"strings"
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

// createRuntimeDir 在临时 DVM 下创建 runtimes/<tool>/<version> 目录（标准产物形式，DirName==version）。
func createRuntimeDir(t *testing.T, p system.DvmPaths, tool, version string) {
	t.Helper()
	dir := p.RuntimePath(tool, version)
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatalf("MkdirAll(%s) 失败: %v", dir, err)
	}
}

// createRuntimeDirByDirName 按任意 dirName 直接创建 runtimes/<tool>/<dirName>/ 目录，
// 用于模拟"手动解压带 <tool>- 前缀的目录名"场景（DirName != 规范化 Version）。
func createRuntimeDirByDirName(t *testing.T, p system.DvmPaths, tool, dirName string) {
	t.Helper()
	dir := filepath.Join(p.Runtimes, tool, dirName)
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

// -------- Task 1 新单测：版本规范化 + DirName + Exists 双通道 --------

func TestNormalizeVersion(t *testing.T) {
	cases := []struct {
		tool    string
		dirName string
		want    string
	}{
		// 纯 version：不变
		{"jdk", "21.0.10", "21.0.10"},
		// 剥 <tool>- 前缀（大小写精确）
		{"jdk", "jdk-21.0.10", "21.0.10"},
		// 大小写不敏感剥前缀
		{"jdk", "JDK-17.0.20", "17.0.20"},
		{"JDK", "jdk-11", "11"},
		// 非该 tool 的前缀（如 graalvm- 放到 jdk 下）：不剥
		{"jdk", "graalvm-17", "graalvm-17"},
		// 空结果回退：刚好 "<tool>-"
		{"jdk", "jdk-", "jdk-"},
		{"jdk", "JDK-", "JDK-"},
		// 其它场景：空参原样
		{"", "21", "21"},
		{"jdk", "", ""},
	}
	for _, c := range cases {
		got := normalizeVersion(c.tool, c.dirName)
		if got != c.want {
			t.Errorf("normalizeVersion(%q,%q)=%q, want %q", c.tool, c.dirName, got, c.want)
		}
	}
}

func TestManager_Scan_PrefixedDirName(t *testing.T) {
	m, p := newTestManager(t)
	// 混合场景：同 tool 下既有标准产物也有带前缀的产物。
	createRuntimeDir(t, p, "jdk", "21.0.2")
	createRuntimeDirByDirName(t, p, "jdk", "jdk-21.0.10")
	createRuntimeDirByDirName(t, p, "jdk", "JDK-17.0.20")
	createRuntimeDirByDirName(t, p, "jdk", "jdk-") // 空结果回退

	items, err := m.Scan("jdk")
	if err != nil {
		t.Fatalf("Scan 错误: %v", err)
	}
	if len(items) != 4 {
		t.Fatalf("Scan 返回 %d 项, want 4", len(items))
	}
	checks := map[string]struct {
		wantVersion string
		wantDirName string
	}{
		"21.0.2":   {wantVersion: "21.0.2", wantDirName: "21.0.2"},
		"21.0.10":  {wantVersion: "21.0.10", wantDirName: "jdk-21.0.10"},
		"17.0.20":  {wantVersion: "17.0.20", wantDirName: "JDK-17.0.20"},
		"jdk-":     {wantVersion: "jdk-", wantDirName: "jdk-"},
	}
	gotVersions := map[string]Runtime{}
	for _, r := range items {
		if r.Tool != "jdk" {
			t.Errorf("Runtime Tool=%q, want jdk", r.Tool)
		}
		if r.DirName == "" {
			t.Errorf("DirName 不应为空 (Version=%q)", r.Version)
		}
		// Path 末尾应匹配 DirName（真正定位到目录）。
		if filepath.Base(r.Path) != r.DirName {
			t.Errorf("Runtime Path=%q 末尾 != DirName=%q", r.Path, r.DirName)
		}
		// 磁盘上真的存在。
		if _, staterr := os.Stat(r.Path); staterr != nil {
			t.Errorf("Runtime Path=%q 不存在: %v", r.Path, staterr)
		}
		gotVersions[r.Version] = r
	}
	for v, want := range checks {
		r, ok := gotVersions[v]
		if !ok {
			t.Errorf("Scan 缺失 Version=%q", v)
			continue
		}
		if r.DirName != want.wantDirName {
			t.Errorf("Version=%q 的 DirName=%q, want %q", v, r.DirName, want.wantDirName)
		}
	}
}

func TestManager_Exists_DualChannel(t *testing.T) {
	m, p := newTestManager(t)
	// 标准 install 形式：RuntimePath == version dir
	createRuntimeDir(t, p, "jdk", "21.0.2")
	// 手动解压前缀形式
	createRuntimeDirByDirName(t, p, "jdk", "jdk-21.0.10")

	cases := []struct {
		name    string
		tool    string
		version string
		want    bool
	}{
		{"pure_fastpath", "jdk", "21.0.2", true},
		{"prefix_fallback", "jdk", "21.0.10", true},
		{"nope", "jdk", "11", false},
		{"nope_tool", "py", "3", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := m.Exists(tc.tool, tc.version)
			if err != nil {
				t.Fatalf("Exists err=%v", err)
			}
			if got != tc.want {
				t.Errorf("Exists(%s,%s)=%v want %v", tc.tool, tc.version, got, tc.want)
			}
		})
	}
}

// TestScan_NormalizeConflict 验证 T6 规范化冲突检测：同 tool 下两个不同 DirName
// 剥前缀后得到相同 Version 时，Scan 返回错误（不是默默去重）。
func TestScan_NormalizeConflict(t *testing.T) {
	tmp := t.TempDir()
	base := filepath.Join(tmp, ".dvm", "runtimes", "jdk")
	if err := os.MkdirAll(filepath.Join(base, "21.0.10"), 0755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(base, "jdk-21.0.10"), 0755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	// 再加一个不冲突的 17，确认 17 不干扰冲突检测。
	if err := os.MkdirAll(filepath.Join(base, "17"), 0755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}

	home := &fakeHomeResolver{home: tmp}
	paths := system.NewPathsResolver(home)
	mgr := NewManager(paths)

	list, err := mgr.Scan("jdk")
	if err == nil {
		t.Fatalf("Scan 规范化冲突时应报错，got list=%v", list)
	}
	if !strings.Contains(err.Error(), "21.0.10") || !strings.Contains(err.Error(), "jdk-21.0.10") {
		t.Errorf("错误信息应包含两个冲突目录名: %v", err)
	}
	if !strings.Contains(err.Error(), "规范化版本冲突") {
		t.Errorf("错误信息应包含 '规范化版本冲突': %v", err)
	}
}

// TestScan_NoConflict_IdenticalDirNames 验证：同一 DirName 重复出现只可能是 FS 故障
// （Dir.ReadDir 不可能重复返回同 Name 条目）；空列表 / 单元素 / 不同 Version 时不报错。
func TestScan_NoConflictVariants(t *testing.T) {
	tmp := t.TempDir()
	base := filepath.Join(tmp, ".dvm", "runtimes", "jdk")
	if err := os.MkdirAll(filepath.Join(base, "jdk-21.0.10"), 0755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(base, "17.0.20"), 0755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	home := &fakeHomeResolver{home: tmp}
	paths := system.NewPathsResolver(home)
	mgr := NewManager(paths)
	list, err := mgr.Scan("jdk")
	if err != nil {
		t.Fatalf("正常情况 Scan 不应报错: %v", err)
	}
	if len(list) != 2 {
		t.Errorf("Scan 返回 %d 项，want 2", len(list))
	}
}
