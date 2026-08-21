package cleaner

import (
	"os"
	"path/filepath"
	"testing"

	"gitee.com/zhoushouyi/dvm/internal/binmap"
	"gitee.com/zhoushouyi/dvm/internal/system"
)

// fakeHomeResolver 返回 t.TempDir()。
type fakeHomeResolver struct{ home string }

func (f *fakeHomeResolver) HomeDir() (string, error) { return f.home, nil }

func newTestCleaner(t *testing.T) (Cleaner, system.DvmPaths) {
	t.Helper()
	home := t.TempDir()
	paths := system.NewPathsResolver(&fakeHomeResolver{home: home})
	p, err := paths.Paths()
	if err != nil {
		t.Fatalf("Paths 错误: %v", err)
	}
	// 预置目录 + binmap.json 空文件，模拟 ~/.dvm 已初始化。
	os.MkdirAll(p.Runtimes, 0755)
	os.MkdirAll(p.Shims, 0755)
	os.MkdirAll(p.Cache, 0755)
	_ = os.MkdirAll(filepath.Dir(p.BinMapFile), 0755)
	b := binmap.NewStore(p.BinMapFile)
	_ = b.Save(&binmap.BinMap{Entries: map[string]string{}})
	return NewCleaner(paths), p
}

func writeFile(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatalf("mkdir %q 错误: %v", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, []byte("placeholder"), 0644); err != nil {
		t.Fatalf("写 %q 错误: %v", path, err)
	}
}

func TestPlan_CacheListsFiles(t *testing.T) {
	cl, p := newTestCleaner(t)
	writeFile(t, filepath.Join(p.Cache, "a.zip"))
	writeFile(t, filepath.Join(p.Cache, "b.tar.gz"))
	writeFile(t, filepath.Join(p.Cache, "sub", "nested.zip"))

	plan, err := cl.Plan(TargetCache)
	if err != nil {
		t.Fatalf("Plan(cache) 错误: %v", err)
	}
	if plan.Target != TargetCache {
		t.Errorf("Target = %v, want %v", plan.Target, TargetCache)
	}
	// 3 个文件，不区分层级。
	if len(plan.Items) != 3 {
		t.Fatalf("Items 数 = %d, want 3. Items=%v", len(plan.Items), plan.Items)
	}
	// dry-run 不应删除文件。
	if _, err := os.Stat(filepath.Join(p.Cache, "a.zip")); err != nil {
		t.Errorf("Plan 不应真删文件: %v", err)
	}
}

func TestApply_CacheRemovesFilesOnly(t *testing.T) {
	cl, p := newTestCleaner(t)
	writeFile(t, filepath.Join(p.Cache, "a.zip"))
	writeFile(t, filepath.Join(p.Cache, "subdir", "nested.zip"))

	plan, err := cl.Plan(TargetCache)
	if err != nil {
		t.Fatalf("Plan 错误: %v", err)
	}
	if err := cl.Apply(plan); err != nil {
		t.Fatalf("Apply 错误: %v", err)
	}
	// 文件被删。
	if _, err := os.Stat(filepath.Join(p.Cache, "a.zip")); !os.IsNotExist(err) {
		t.Errorf("a.zip 仍存在: err=%v", err)
	}
	// cache 目录本身保留（方便后续创建）。
	st, err := os.Stat(p.Cache)
	if err != nil || !st.IsDir() {
		t.Errorf("Cache 目录应保留, stat err=%v dir=%v", err, st != nil && st.IsDir())
	}
}

func TestPlan_ShimsListsFiles(t *testing.T) {
	cl, p := newTestCleaner(t)
	writeFile(t, filepath.Join(p.Shims, "java.exe"))
	writeFile(t, filepath.Join(p.Shims, "javac.exe"))
	writeFile(t, filepath.Join(p.Shims, "python.exe"))

	plan, err := cl.Plan(TargetShims)
	if err != nil {
		t.Fatalf("Plan(shims) 错误: %v", err)
	}
	if len(plan.Items) != 3 {
		t.Fatalf("Items = %d, want 3", len(plan.Items))
	}
	// Apply 后 shims 目录仍存在。
	if err := cl.Apply(plan); err != nil {
		t.Fatalf("Apply 错误: %v", err)
	}
	if _, err := os.Stat(p.Shims); err != nil || !((func() bool { st, _ := os.Stat(p.Shims); return st != nil && st.IsDir() })()) {
		t.Errorf("Shims 目录应保留")
	}
	entries, _ := os.ReadDir(p.Shims)
	if len(entries) != 0 {
		t.Errorf("Shims 内容应为空, got %d entries", len(entries))
	}
}

func TestPlanApply_BinmapResetsFile(t *testing.T) {
	cl, p := newTestCleaner(t)
	// 先写入非空 binmap。
	store := binmap.NewStore(p.BinMapFile)
	bm := &binmap.BinMap{Entries: map[string]string{}}
	bm.Entries["java"] = "jdk"
	bm.Entries["javac"] = "jdk"
	if err := store.Save(bm); err != nil {
		t.Fatalf("初始保存 binmap 错误: %v", err)
	}

	plan, err := cl.Plan(TargetBinmap)
	if err != nil {
		t.Fatalf("Plan(binmap) 错误: %v", err)
	}
	if len(plan.Items) != 1 {
		t.Fatalf("Items = %d, want 1", len(plan.Items))
	}
	if plan.Items[0].Kind != "binmap" {
		t.Errorf("Item.Kind = %q, want binmap", plan.Items[0].Kind)
	}
	if err := cl.Apply(plan); err != nil {
		t.Fatalf("Apply(binmap) 错误: %v", err)
	}
	// 读回应为空 entries。
	got, err := store.Load()
	if err != nil {
		t.Fatalf("binmap.Load 错误: %v", err)
	}
	if len(got.Entries) != 0 {
		t.Errorf("Apply 后 Entries 应清空, got=%v", got.Entries)
	}
	// 文件应存在（不是删除）。
	if _, err := os.Stat(p.BinMapFile); err != nil {
		t.Errorf("binmap.json 仍应存在: %v", err)
	}
}

func TestPlanApply_AllMergesThreePlans(t *testing.T) {
	cl, p := newTestCleaner(t)
	writeFile(t, filepath.Join(p.Cache, "a.zip"))
	writeFile(t, filepath.Join(p.Cache, "b.zip"))
	writeFile(t, filepath.Join(p.Shims, "java.exe"))

	store := binmap.NewStore(p.BinMapFile)
	bm := &binmap.BinMap{Entries: map[string]string{}}
	bm.Entries["python"] = "python"
	if err := store.Save(bm); err != nil {
		t.Fatalf("写 binmap 错误: %v", err)
	}

	plan, err := cl.Plan(TargetAll)
	if err != nil {
		t.Fatalf("Plan(all) 错误: %v", err)
	}
	// cache(2) + shims(1) + binmap(1) = 4
	if len(plan.Items) != 4 {
		t.Fatalf("Plan(all) Items=%d, want 4, items=%v", len(plan.Items), plan.Items)
	}
	if err := cl.Apply(plan); err != nil {
		t.Fatalf("Apply(all) 错误: %v", err)
	}
	cacheEntries, _ := os.ReadDir(p.Cache)
	if len(cacheEntries) != 0 {
		t.Errorf("cache 应清空, 有 %d 项", len(cacheEntries))
	}
	shimEntries, _ := os.ReadDir(p.Shims)
	if len(shimEntries) != 0 {
		t.Errorf("shims 应清空, 有 %d 项", len(shimEntries))
	}
	got, _ := store.Load()
	if len(got.Entries) != 0 {
		t.Errorf("binmap 应为空, got %v", got.Entries)
	}
}

func TestPlan_EmptyDirsReturnZeroItems(t *testing.T) {
	cl, _ := newTestCleaner(t)
	// 目录都已创建但为空。
	for _, target := range []Target{TargetCache, TargetShims} {
		plan, err := cl.Plan(target)
		if err != nil {
			t.Fatalf("Plan(%s) 错误: %v", target, err)
		}
		if len(plan.Items) != 0 {
			t.Errorf("Plan(%s) 应 0 项, got %v", target, plan.Items)
		}
		// Apply 也不该报错。
		if err := cl.Apply(plan); err != nil {
			t.Errorf("Apply empty plan(%s) 错误: %v", target, err)
		}
	}
}

func TestPlan_UnknownTargetReturnsError(t *testing.T) {
	cl, _ := newTestCleaner(t)
	_, err := cl.Plan(Target("whatever"))
	if err == nil {
		t.Fatal("未知 target 应报错")
	}
}
