package system

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPathDoctor_CheckAllOK(t *testing.T) {
	tmp := t.TempDir()
	home := &fakeHomeResolver{home: tmp}
	paths := NewPathsResolver(home)

	// 预先创建完整目录结构与配置文件。
	p, _ := paths.Paths()
	for _, dir := range []string{p.Root, p.Runtimes, p.Shims, p.Cache} {
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatalf("MkdirAll(%s): %v", dir, err)
		}
	}
	if err := os.WriteFile(p.ConfigFile, []byte("test"), 0644); err != nil {
		t.Fatalf("WriteFile 失败: %v", err)
	}

	doc := NewDoctor(paths)
	results, err := doc.Check()
	if err != nil {
		t.Fatalf("Check() 错误: %v", err)
	}
	if len(results) != 5 {
		t.Fatalf("结果数量 = %d, want 5", len(results))
	}
	for _, r := range results {
		if !r.OK {
			t.Errorf("%s: 期望 OK, 实际 FAIL: %s", r.Name, r.Detail)
		}
	}
}

func TestPathDoctor_CheckMissingDirs(t *testing.T) {
	// 仅创建 home，未执行 init。
	tmp := t.TempDir()
	home := &fakeHomeResolver{home: tmp}
	paths := NewPathsResolver(home)

	doc := NewDoctor(paths)
	results, err := doc.Check()
	if err != nil {
		t.Fatalf("Check() 错误: %v", err)
	}
	// 所有项应失败。
	for _, r := range results {
		if r.OK {
			t.Errorf("%s: 未初始化时应 FAIL, 但 OK=true (Detail=%s)", r.Name, r.Detail)
		}
	}
}

func TestPathDoctor_CheckDirIsActuallyFile(t *testing.T) {
	// 将 runtimes 目录替换为普通文件，校验 checkDir 的"非目录"分支。
	tmp := t.TempDir()
	home := &fakeHomeResolver{home: tmp}
	paths := NewPathsResolver(home)
	p, _ := paths.Paths()

	if err := os.MkdirAll(p.Root, 0755); err != nil {
		t.Fatalf("MkdirAll(root) 失败: %v", err)
	}
	if err := os.WriteFile(p.Runtimes, []byte("not a dir"), 0644); err != nil {
		t.Fatalf("WriteFile 失败: %v", err)
	}

	doc := NewDoctor(paths)
	results, err := doc.Check()
	if err != nil {
		t.Fatalf("Check() 错误: %v", err)
	}

	var runtimesResult *DoctorResult
	for i := range results {
		if results[i].Name == "runtimes directory" {
			runtimesResult = &results[i]
		}
	}
	if runtimesResult == nil {
		t.Fatal("未找到 runtimes directory 检查项")
	}
	if runtimesResult.OK {
		t.Error("runtimes 是普通文件时 OK=true, 期望 false")
	}
	if runtimesResult.Detail != "路径存在但非目录" {
		t.Errorf("Detail = %q, want %q", runtimesResult.Detail, "路径存在但非目录")
	}
}

func TestPathDoctor_CheckConfigIsDir(t *testing.T) {
	// 将 config.toml 替换为目录，校验 checkRegularFile 的"非文件"分支。
	tmp := t.TempDir()
	home := &fakeHomeResolver{home: tmp}
	paths := NewPathsResolver(home)
	p, _ := paths.Paths()

	if err := os.MkdirAll(p.Root, 0755); err != nil {
		t.Fatalf("MkdirAll(root) 失败: %v", err)
	}
	if err := os.MkdirAll(p.ConfigFile, 0755); err != nil {
		t.Fatalf("MkdirAll(config) 失败: %v", err)
	}

	doc := NewDoctor(paths)
	results, err := doc.Check()
	if err != nil {
		t.Fatalf("Check() 错误: %v", err)
	}

	var cfgResult *DoctorResult
	for i := range results {
		if results[i].Name == "config file" {
			cfgResult = &results[i]
		}
	}
	if cfgResult == nil {
		t.Fatal("未找到 config file 检查项")
	}
	if cfgResult.OK {
		t.Error("config 是目录时 OK=true, 期望 false")
	}
	if cfgResult.Detail != "路径存在但非普通文件" {
		t.Errorf("Detail = %q, want %q", cfgResult.Detail, "路径存在但非普通文件")
	}
}

func TestPathDoctor_PathsError(t *testing.T) {
	home := &fakeHomeResolver{err: errSentinel}
	paths := NewPathsResolver(home)
	doc := NewDoctor(paths)
	if _, err := doc.Check(); err == nil {
		t.Fatal("Check() 期望返回错误，但返回 nil")
	}
}

func TestCheckDirAndFileHelpers(t *testing.T) {
	tmp := t.TempDir()

	// 不存在
	r := checkDir("test", filepath.Join(tmp, "missing"))
	if r.OK {
		t.Error("不存在目录应返回 OK=false")
	}

	// 存在目录
	dir := filepath.Join(tmp, "ok")
	if err := os.Mkdir(dir, 0755); err != nil {
		t.Fatalf("Mkdir 失败: %v", err)
	}
	r = checkDir("test", dir)
	if !r.OK {
		t.Errorf("存在目录应返回 OK=true, Detail=%s", r.Detail)
	}

	// 文件
	file := filepath.Join(tmp, "file")
	if err := os.WriteFile(file, []byte("x"), 0644); err != nil {
		t.Fatalf("WriteFile 失败: %v", err)
	}
	rf := checkRegularFile("test", file)
	if !rf.OK {
		t.Errorf("存在文件应返回 OK=true, Detail=%s", rf.Detail)
	}

	// 不存在文件
	rf = checkRegularFile("test", filepath.Join(tmp, "missing"))
	if rf.OK {
		t.Error("不存在文件应返回 OK=false")
	}

	// 目录作为文件校验
	rf = checkRegularFile("test", dir)
	if rf.OK {
		t.Error("目录作为 checkRegularFile 应返回 OK=false")
	}
}
