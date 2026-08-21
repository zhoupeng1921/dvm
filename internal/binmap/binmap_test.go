package binmap

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestLoad_MissingFileReturnsEmpty(t *testing.T) {
	dir := t.TempDir()
	store := NewStore(filepath.Join(dir, "missing.json"))
	bm, err := store.Load()
	if err != nil {
		t.Fatalf("Load 缺失文件不应报错: %v", err)
	}
	if bm == nil || bm.Entries == nil || len(bm.Entries) != 0 {
		t.Errorf("缺失文件应返回空 BinMap, got %+v", bm)
	}
}

func TestLoad_CorruptJSON(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "binmap.json")
	os.WriteFile(path, []byte("{not json"), 0644)
	store := NewStore(path)
	if _, err := store.Load(); err == nil {
		t.Fatal("Load 损坏 JSON 应报错")
	}
}

func TestLoad_Normal(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "binmap.json")
	content := `{"entries":{"java":"jdk","python":"python"}}`
	os.WriteFile(path, []byte(content), 0644)
	store := NewStore(path)
	bm, err := store.Load()
	if err != nil {
		t.Fatalf("Load 失败: %v", err)
	}
	if got := Lookup(bm, "java"); got != "jdk" {
		t.Errorf("Lookup(java) = %q, want jdk", got)
	}
}

func TestLoad_NullEntries(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "binmap.json")
	os.WriteFile(path, []byte(`{"entries":null}`), 0644)
	store := NewStore(path)
	bm, err := store.Load()
	if err != nil {
		t.Fatalf("Load 失败: %v", err)
	}
	if bm.Entries == nil {
		t.Error("Load entries:null 应初始化为空 map")
	}
}

func TestSave_CreatesParentDir(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sub", "deep", "binmap.json")
	store := NewStore(path)
	bm := &BinMap{Entries: map[string]string{"java": "jdk"}}
	if err := store.Save(bm); err != nil {
		t.Fatalf("Save 未创建嵌套父目录: %v", err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Errorf("Save 后文件不存在: %v", err)
	}
}

func TestSaveLoad_RoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "binmap.json")
	store := NewStore(path)
	original := &BinMap{Entries: map[string]string{"java": "jdk", "javac": "jdk"}}
	if err := store.Save(original); err != nil {
		t.Fatalf("Save 失败: %v", err)
	}
	loaded, err := store.Load()
	if err != nil {
		t.Fatalf("Load 失败: %v", err)
	}
	if !reflect.DeepEqual(loaded.Entries, original.Entries) {
		t.Errorf("往返不一致: got %+v, want %+v", loaded.Entries, original.Entries)
	}
}

func TestSave_OverwriteExisting(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "binmap.json")
	store := NewStore(path)
	store.Save(&BinMap{Entries: map[string]string{"a": "x"}})
	if err := store.Save(&BinMap{Entries: map[string]string{"b": "y"}}); err != nil {
		t.Fatalf("Save 覆盖失败: %v", err)
	}
	loaded, _ := store.Load()
	if len(loaded.Entries) != 1 || loaded.Entries["b"] != "y" {
		t.Errorf("覆盖后内容错误: %+v", loaded.Entries)
	}
	if _, ok := loaded.Entries["a"]; ok {
		t.Error("覆盖后旧条目应消失")
	}
}

func TestSave_NilReturnsError(t *testing.T) {
	dir := t.TempDir()
	store := NewStore(filepath.Join(dir, "binmap.json"))
	if err := store.Save(nil); err == nil {
		t.Error("Save(nil) 应返回错误")
	}
}

func TestAdd(t *testing.T) {
	bm := &BinMap{Entries: map[string]string{"python": "python"}}
	got := Add(bm, "java", "jdk")
	if got.Entries["java"] != "jdk" {
		t.Errorf("Add 后未找到新条目")
	}
	if got.Entries["python"] != "python" {
		t.Errorf("Add 不应影响既有条目")
	}
}

func TestAdd_Idempotent(t *testing.T) {
	bm := &BinMap{Entries: map[string]string{"java": "jdk"}}
	got := Add(bm, "java", "jdk")
	if len(got.Entries) != 1 {
		t.Errorf("Add 重复应幂等, len = %d", len(got.Entries))
	}
}

func TestAdd_Immutable(t *testing.T) {
	bm := &BinMap{Entries: map[string]string{"python": "python"}}
	_ = Add(bm, "java", "jdk")
	if _, ok := bm.Entries["java"]; ok {
		t.Error("Add 不应修改原 BinMap")
	}
}

func TestAdd_NilReceiver(t *testing.T) {
	got := Add(nil, "java", "jdk")
	if got.Entries["java"] != "jdk" {
		t.Errorf("Add(nil) 应创建新实例")
	}
}

func TestRemoveByTool(t *testing.T) {
	bm := &BinMap{Entries: map[string]string{
		"java":    "jdk",
		"javac":   "jdk",
		"python":  "python",
	}}
	got := RemoveByTool(bm, "jdk")
	if _, ok := got.Entries["java"]; ok {
		t.Error("RemoveByTool 未删除 java")
	}
	if _, ok := got.Entries["javac"]; ok {
		t.Error("RemoveByTool 未删除 javac")
	}
	if got.Entries["python"] != "python" {
		t.Error("RemoveByTool 误删其他 tool 条目")
	}
}

func TestRemoveByTool_Immutable(t *testing.T) {
	bm := &BinMap{Entries: map[string]string{"java": "jdk"}}
	_ = RemoveByTool(bm, "jdk")
	if _, ok := bm.Entries["java"]; !ok {
		t.Error("RemoveByTool 不应修改原 BinMap")
	}
}

func TestLookup(t *testing.T) {
	bm := &BinMap{Entries: map[string]string{"java": "jdk"}}
	if got := Lookup(bm, "java"); got != "jdk" {
		t.Errorf("Lookup(java) = %q, want jdk", got)
	}
	if got := Lookup(bm, "missing"); got != "" {
		t.Errorf("Lookup(missing) = %q, want empty", got)
	}
}

func TestLookup_Nil(t *testing.T) {
	if got := Lookup(nil, "java"); got != "" {
		t.Errorf("Lookup(nil) 应返回空串, got %q", got)
	}
}

func TestTools(t *testing.T) {
	bm := &BinMap{Entries: map[string]string{
		"java":   "jdk",
		"javac":  "jdk",
		"python": "python",
		"go":     "go",
	}}
	got := Tools(bm)
	want := []string{"go", "jdk", "python"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Tools = %v, want %v", got, want)
	}
}

func TestTools_Empty(t *testing.T) {
	if got := Tools(&BinMap{Entries: map[string]string{}}); len(got) != 0 {
		t.Errorf("Tools 空 = %v, want []", got)
	}
	if got := Tools(nil); got != nil {
		t.Errorf("Tools(nil) = %v, want nil", got)
	}
}

func TestParentDir(t *testing.T) {
	// 仅确保函数不 panic 且返回非空。
	got := parentDir(filepath.Join("a", "b", "c.json"))
	if got == "" {
		t.Error("parentDir 不应返回空串")
	}
	_ = parentDir("x")
}
