package shim

import (
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"testing"
)

// newTestManager 在临时目录创建 shims 目录并返回 manager 与路径。
// srcPath 是用于复制的假"可执行源"文件。
func newTestManager(t *testing.T) (*defaultManager, string, string) {
	t.Helper()
	tmp := t.TempDir()
	shimsDir := filepath.Join(tmp, "shims")
	if err := os.MkdirAll(shimsDir, 0755); err != nil {
		t.Fatalf("MkdirAll shims 失败: %v", err)
	}
	// 创建假的可执行源文件。
	srcPath := filepath.Join(tmp, "fake-dvm")
	if err := os.WriteFile(srcPath, []byte("fake binary content"), 0755); err != nil {
		t.Fatalf("WriteFile src 失败: %v", err)
	}
	execPath := func() (string, error) { return srcPath, nil }
	m := &defaultManager{shimsDir: shimsDir, execPath: execPath}
	return m, shimsDir, srcPath
}

func TestManager_GenerateCreatesShim(t *testing.T) {
	m, shimsDir, _ := newTestManager(t)
	if err := m.Generate("java"); err != nil {
		t.Fatalf("Generate(java) 失败: %v", err)
	}
	want := filepath.Join(shimsDir, shimFileName("java"))
	if _, err := os.Stat(want); err != nil {
		t.Fatalf("shim 文件未创建: %v", err)
	}
}

func TestManager_GenerateIdempotent(t *testing.T) {
	m, _, _ := newTestManager(t)
	if err := m.Generate("java"); err != nil {
		t.Fatalf("Generate 第一次失败: %v", err)
	}
	// 再次生成应覆盖，不报错。
	if err := m.Generate("java"); err != nil {
		t.Fatalf("Generate 第二次失败: %v", err)
	}
}

func TestManager_GenerateCreatesShimsDirIfMissing(t *testing.T) {
	tmp := t.TempDir()
	shimsDir := filepath.Join(tmp, "sub", "shims")
	srcPath := filepath.Join(tmp, "src")
	os.WriteFile(srcPath, []byte("x"), 0755)
	m := &defaultManager{shimsDir: shimsDir, execPath: func() (string, error) { return srcPath, nil }}
	if err := m.Generate("java"); err != nil {
		t.Fatalf("Generate 未创建嵌套 shims 目录: %v", err)
	}
}

func TestManager_GenerateEmptyTool(t *testing.T) {
	m, _, _ := newTestManager(t)
	if err := m.Generate(""); err == nil {
		t.Fatal("Generate(\"\") 应返回错误")
	}
}

func TestManager_GeneratePathInjection(t *testing.T) {
	m, _, _ := newTestManager(t)
	cases := []string{"java/bin", "java\\x", "a/b"}
	for _, tool := range cases {
		if err := m.Generate(tool); err == nil {
			t.Errorf("Generate(%q) 应拒绝路径分隔符", tool)
		}
	}
}

func TestManager_GenerateSrcError(t *testing.T) {
	m, _, _ := newTestManager(t)
	// 注入返回错误的 execPath。
	m.execPath = func() (string, error) { return "", errExecSentinel }
	if err := m.Generate("java"); err == nil {
		t.Fatal("Generate execPath 错误时应返回错误")
	}
}

func TestManager_GenerateSrcOpenError(t *testing.T) {
	tmp := t.TempDir()
	shimsDir := filepath.Join(tmp, "shims")
	os.MkdirAll(shimsDir, 0755)
	// execPath 指向不存在的文件。
	m := &defaultManager{shimsDir: shimsDir, execPath: func() (string, error) { return filepath.Join(tmp, "missing"), nil }}
	if err := m.Generate("java"); err == nil {
		t.Fatal("Generate 源不存在时应返回错误")
	}
}

func TestManager_List(t *testing.T) {
	m, _, _ := newTestManager(t)
	// 生成多个 shim。
	for _, tool := range []string{"python", "java", "go"} {
		if err := m.Generate(tool); err != nil {
			t.Fatalf("Generate(%s) 失败: %v", tool, err)
		}
	}
	got, err := m.List()
	if err != nil {
		t.Fatalf("List 失败: %v", err)
	}
	want := []string{"go", "java", "python"}
	sort.Strings(want)
	if len(got) != len(want) {
		t.Fatalf("List 返回 %d 项, want %d", len(got), len(want))
	}
	for i, v := range got {
		if v != want[i] {
			t.Errorf("List[%d] = %q, want %q", i, v, want[i])
		}
	}
}

func TestManager_ListEmpty(t *testing.T) {
	m, _, _ := newTestManager(t)
	got, err := m.List()
	if err != nil {
		t.Fatalf("List 失败: %v", err)
	}
	if len(got) != 0 {
		t.Errorf("空 shims List 应返回 0 项, 返回 %d", len(got))
	}
}

func TestManager_ListMissingDir(t *testing.T) {
	tmp := t.TempDir()
	m := &defaultManager{shimsDir: filepath.Join(tmp, "nonexistent"), execPath: func() (string, error) { return "", nil }}
	got, err := m.List()
	if err != nil {
		t.Fatalf("List 缺失目录不应报错: %v", err)
	}
	if len(got) != 0 {
		t.Errorf("List 缺失目录应返回 0 项, 返回 %d", len(got))
	}
}

func TestManager_ListSkipsDirs(t *testing.T) {
	m, shimsDir, _ := newTestManager(t)
	// 创建一个子目录，应被跳过。
	os.MkdirAll(filepath.Join(shimsDir, "subdir"), 0755)
	if err := m.Generate("java"); err != nil {
		t.Fatalf("Generate 失败: %v", err)
	}
	got, err := m.List()
	if err != nil {
		t.Fatalf("List 失败: %v", err)
	}
	if len(got) != 1 || got[0] != "java" {
		t.Errorf("List = %v, want [java]", got)
	}
}

func TestManager_Remove(t *testing.T) {
	m, _, _ := newTestManager(t)
	if err := m.Generate("java"); err != nil {
		t.Fatalf("Generate 失败: %v", err)
	}
	if err := m.Remove("java"); err != nil {
		t.Fatalf("Remove 失败: %v", err)
	}
	// 校验文件已删除。
	want := filepath.Join(m.shimsDir, shimFileName("java"))
	if _, err := os.Stat(want); !os.IsNotExist(err) {
		t.Errorf("Remove 后文件仍存在")
	}
}

func TestManager_RemoveMissingNotError(t *testing.T) {
	m, _, _ := newTestManager(t)
	if err := m.Remove("nonexistent"); err != nil {
		t.Errorf("Remove 不存在的 shim 不应报错: %v", err)
	}
}

func TestManager_RemoveEmpty(t *testing.T) {
	m, _, _ := newTestManager(t)
	if err := m.Remove(""); err == nil {
		t.Fatal("Remove(\"\") 应返回错误")
	}
}

func TestManager_RemovePathInjection(t *testing.T) {
	m, _, _ := newTestManager(t)
	if err := m.Remove("a/b"); err == nil {
		t.Fatal("Remove 应拒绝路径分隔符")
	}
}

func TestStripExeExt(t *testing.T) {
	if runtime.GOOS == "windows" {
		if got := stripExeExt("java.exe"); got != "java" {
			t.Errorf("stripExeExt(java.exe) = %q, want java", got)
		}
		if got := stripExeExt("JAVA.EXE"); got != "JAVA" {
			t.Errorf("stripExeExt(JAVA.EXE) = %q, want JAVA", got)
		}
	}
	if got := stripExeExt("java"); got != "java" {
		t.Errorf("stripExeExt(java) = %q, want java", got)
	}
}

func TestContainsSeparator(t *testing.T) {
	cases := []struct {
		s    string
		want bool
	}{
		{"java", false},
		{"java/bin", true},
		{`java\x`, true},
		{"", false},
	}
	for _, tc := range cases {
		if got := containsSeparator(tc.s); got != tc.want {
			t.Errorf("containsSeparator(%q) = %v, want %v", tc.s, got, tc.want)
		}
	}
}

// shimFileName 返回 shim 文件名（含平台扩展名），便于测试统一。
func shimFileName(tool string) string {
	if runtime.GOOS == "windows" {
		return tool + ".exe"
	}
	return tool
}

func TestManager_PruneJunkRemovesJunk(t *testing.T) {
	m, shimsDir, _ := newTestManager(t)
	if err := m.Generate("java"); err != nil {
		t.Fatalf("Generate(java) 失败: %v", err)
	}
	junkNames := []string{
		shimFileName("api-ms-win-core-console-l1-1-0.dll"),
		shimFileName("m2.conf"),
		shimFileName("settings.xml"),
	}
	for _, j := range junkNames {
		if err := os.WriteFile(filepath.Join(shimsDir, j), []byte("junk"), 0755); err != nil {
			t.Fatalf("Create junk %s 失败: %v", j, err)
		}
	}
	if err := m.PruneJunk(); err != nil {
		t.Fatalf("PruneJunk 失败: %v", err)
	}
	got, err := m.List()
	if err != nil {
		t.Fatalf("List 失败: %v", err)
	}
	if len(got) != 1 || got[0] != "java" {
		t.Errorf("PruneJunk 后 List = %v, want [java]", got)
	}
}

func TestManager_PruneJunkKeepsCommands(t *testing.T) {
	m, _, _ := newTestManager(t)
	for _, tool := range []string{"java", "node", "mvn", "python"} {
		if err := m.Generate(tool); err != nil {
			t.Fatalf("Generate(%s) 失败: %v", tool, err)
		}
	}
	if err := m.PruneJunk(); err != nil {
		t.Fatalf("PruneJunk 失败: %v", err)
	}
	got, err := m.List()
	if err != nil {
		t.Fatalf("List 失败: %v", err)
	}
	if len(got) != 4 {
		t.Errorf("PruneJunk 误删: got %v, want 4 项", got)
	}
}