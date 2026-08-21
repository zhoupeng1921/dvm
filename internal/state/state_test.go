package state

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestNewStore(t *testing.T) {
	s := NewStore("/tmp/state.json")
	if s == nil {
		t.Fatal("NewStore 返回 nil")
	}
}

func TestStore_LoadMissingFile(t *testing.T) {
	tmp := t.TempDir()
	// 文件不存在：返回空 State 而非错误。
	s := NewStore(filepath.Join(tmp, "state.json"))
	st, err := s.Load()
	if err != nil {
		t.Fatalf("Load() 缺失文件不应返回错误: %v", err)
	}
	if st == nil {
		t.Fatal("Load() 缺失文件不应返回 nil")
	}
	if len(st.Active) != 0 {
		t.Errorf("缺失文件 Active 应为空, 实际 %d 项", len(st.Active))
	}
}

func TestStore_LoadMalformedJSON(t *testing.T) {
	tmp := t.TempDir()
	path := filepath.Join(tmp, "state.json")
	if err := os.WriteFile(path, []byte("{invalid json"), 0644); err != nil {
		t.Fatalf("WriteFile 失败: %v", err)
	}
	s := NewStore(path)
	if _, err := s.Load(); err == nil {
		t.Fatal("Load() 损坏 JSON 应返回错误")
	}
}

func TestStore_LoadValid(t *testing.T) {
	tmp := t.TempDir()
	path := filepath.Join(tmp, "state.json")
	original := &State{Active: map[string]string{"jdk": "21", "python": "3.12"}}
	data, _ := json.MarshalIndent(original, "", "  ")
	if err := os.WriteFile(path, data, 0644); err != nil {
		t.Fatalf("WriteFile 失败: %v", err)
	}

	s := NewStore(path)
	loaded, err := s.Load()
	if err != nil {
		t.Fatalf("Load() 错误: %v", err)
	}
	if !reflect.DeepEqual(loaded.Active, original.Active) {
		t.Errorf("Loaded = %v, want %v", loaded.Active, original.Active)
	}
}

func TestStore_LoadWithNullActive(t *testing.T) {
	// state.json 中 active 字段为 null 时，Load 后 Active 应为空 map 而非 nil。
	tmp := t.TempDir()
	path := filepath.Join(tmp, "state.json")
	if err := os.WriteFile(path, []byte(`{"active":null}`), 0644); err != nil {
		t.Fatalf("WriteFile 失败: %v", err)
	}
	s := NewStore(path)
	st, err := s.Load()
	if err != nil {
		t.Fatalf("Load() 错误: %v", err)
	}
	if st.Active == nil {
		t.Error("Load 后 Active 应为非 nil 空 map")
	}
	if len(st.Active) != 0 {
		t.Errorf("Active 应为空, 实际 %d 项", len(st.Active))
	}
}

func TestStore_SaveCreatesParentDir(t *testing.T) {
	tmp := t.TempDir()
	// 嵌套父目录不存在，Save 应自动创建。
	path := filepath.Join(tmp, "sub", "deep", "state.json")
	s := NewStore(path)
	st := &State{Active: map[string]string{"jdk": "21"}}
	if err := s.Save(st); err != nil {
		t.Fatalf("Save() 未创建父目录: %v", err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("state 文件未创建: %v", err)
	}
}

func TestStore_SaveAndLoadRoundtrip(t *testing.T) {
	tmp := t.TempDir()
	path := filepath.Join(tmp, "state.json")
	s := NewStore(path)

	st := &State{Active: map[string]string{"jdk": "21", "python": "3.12"}}
	if err := s.Save(st); err != nil {
		t.Fatalf("Save() 错误: %v", err)
	}
	loaded, err := s.Load()
	if err != nil {
		t.Fatalf("Load() 错误: %v", err)
	}
	if !reflect.DeepEqual(loaded.Active, st.Active) {
		t.Errorf("Loaded = %v, want %v", loaded.Active, st.Active)
	}
}

func TestStore_SaveOverwritesExisting(t *testing.T) {
	tmp := t.TempDir()
	path := filepath.Join(tmp, "state.json")
	s := NewStore(path)

	// 第一次保存。
	if err := s.Save(&State{Active: map[string]string{"jdk": "17"}}); err != nil {
		t.Fatalf("Save() 第一次失败: %v", err)
	}
	// 第二次保存（覆盖）。
	if err := s.Save(&State{Active: map[string]string{"jdk": "21", "python": "3.12"}}); err != nil {
		t.Fatalf("Save() 第二次失败: %v", err)
	}
	loaded, err := s.Load()
	if err != nil {
		t.Fatalf("Load() 错误: %v", err)
	}
	if len(loaded.Active) != 2 {
		t.Errorf("覆盖后 Active 应有 2 项, 实际 %d", len(loaded.Active))
	}
	if loaded.Active["jdk"] != "21" {
		t.Errorf("jdk = %q, want 21", loaded.Active["jdk"])
	}
}

func TestStore_SaveNilState(t *testing.T) {
	tmp := t.TempDir()
	path := filepath.Join(tmp, "state.json")
	s := NewStore(path)
	if err := s.Save(nil); err == nil {
		t.Error("Save(nil) 应返回错误")
	}
}

func TestSetActive(t *testing.T) {
	st := &State{Active: map[string]string{"jdk": "17"}}
	out := SetActive(st, "jdk", "21")
	if out.Active["jdk"] != "21" {
		t.Errorf("Active[jdk] = %q, want 21", out.Active["jdk"])
	}
	// 原 State 不应被修改（不可变语义）。
	if st.Active["jdk"] != "17" {
		t.Errorf("原 State 被修改: jdk = %q, want 17", st.Active["jdk"])
	}
	// 其他 tool 应保留。
	if out.Active["jdk"] != "21" {
		t.Errorf("Active[jdk] = %q, want 21", out.Active["jdk"])
	}
}

func TestSetActiveOnNilState(t *testing.T) {
	out := SetActive(nil, "jdk", "21")
	if out == nil || out.Active == nil {
		t.Fatal("SetActive(nil,...) 返回空")
	}
	if out.Active["jdk"] != "21" {
		t.Errorf("Active[jdk] = %q, want 21", out.Active["jdk"])
	}
}

func TestSetActiveOnNilActiveMap(t *testing.T) {
	st := &State{Active: nil}
	out := SetActive(st, "jdk", "21")
	if out.Active == nil {
		t.Fatal("Active 不应为 nil")
	}
	if out.Active["jdk"] != "21" {
		t.Errorf("Active[jdk] = %q, want 21", out.Active["jdk"])
	}
}

func TestGetActive(t *testing.T) {
	st := &State{Active: map[string]string{"jdk": "21"}}
	if got := GetActive(st, "jdk"); got != "21" {
		t.Errorf("GetActive(jdk) = %q, want 21", got)
	}
	if got := GetActive(st, "python"); got != "" {
		t.Errorf("GetActive(python) = %q, want empty", got)
	}
	if got := GetActive(nil, "jdk"); got != "" {
		t.Errorf("GetActive(nil,...) = %q, want empty", got)
	}
}
