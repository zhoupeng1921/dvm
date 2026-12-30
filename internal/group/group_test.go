package group

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"gitee.com/zhoushouyi/dvm/internal/system"
)

func TestValidateName(t *testing.T) {
	bad := []string{"", " ", "a b", "a/b", "a\\b", "a@b", ".", "..", strings.Repeat("x", 65)}
	for _, n := range bad {
		if err := ValidateName(n); err == nil {
			t.Errorf("ValidateName(%q) 应返回错误", n)
		}
	}
	for _, n := range []string{"web", "node22-java21", "全栈项目_1", "a.b"} {
		if err := ValidateName(n); err != nil {
			t.Errorf("ValidateName(%q) 不应报错: %v", n, err)
		}
	}
}

func TestStore_SaveLoadRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", FileName)
	s := NewStore(path)

	// 文件不存在：空 File 不报错
	f, err := s.Load()
	if err != nil {
		t.Fatalf("Load 缺失文件失败: %v", err)
	}
	if len(f.Groups) != 0 {
		t.Errorf("缺失文件应返回空 Groups，实际 %v", f.Groups)
	}

	if err := Set(f, "web", map[string]string{"node": "22", "jdk": "21"}); err != nil {
		t.Fatalf("Set 失败: %v", err)
	}
	if err := Set(f, "legacy", map[string]string{"node": "18"}); err != nil {
		t.Fatalf("Set 失败: %v", err)
	}
	if err := s.Save(f); err != nil {
		t.Fatalf("Save 失败: %v", err)
	}
	got, err := s.Load()
	if err != nil {
		t.Fatalf("重新 Load 失败: %v", err)
	}
	if !reflect.DeepEqual(got.Groups, f.Groups) {
		t.Errorf("Groups = %v, want %v", got.Groups, f.Groups)
	}
	if names := Names(got); !reflect.DeepEqual(names, []string{"legacy", "web"}) {
		t.Errorf("Names = %v", names)
	}
	if tools, ok := Lookup(got, "web"); !ok || tools["node"] != "22" || tools["jdk"] != "21" {
		t.Errorf("Lookup(web) = %v, %v", tools, ok)
	}
	if !Remove(got, "web") {
		t.Error("Remove(web) 应返回 true")
	}
	if Remove(got, "web") {
		t.Error("重复 Remove 应返回 false")
	}
}

func TestSet_Validation(t *testing.T) {
	f := &File{}
	if err := Set(f, "web", nil); err == nil {
		t.Error("空分组应报错")
	}
	if err := Set(f, "web", map[string]string{"bad tool": "1"}); err == nil {
		t.Error("非法工具名应报错")
	}
	if err := Set(f, "web", map[string]string{"node": "1/2"}); err == nil {
		t.Error("非法版本应报错")
	}
	if len(f.Groups) != 0 {
		t.Errorf("校验失败不应修改分组定义: %v", f.Groups)
	}
}

func TestProject_SaveLoadFind(t *testing.T) {
	root := t.TempDir()
	projDir := filepath.Join(root, "proj")
	subDir := filepath.Join(projDir, "src", "main")
	if err := os.MkdirAll(subDir, 0755); err != nil {
		t.Fatal(err)
	}
	projFile := filepath.Join(projDir, ProjectFileName)
	if err := SaveProject(projFile, &Project{Group: "web", Tools: map[string]string{"jdk": "21"}}); err != nil {
		t.Fatalf("SaveProject 失败: %v", err)
	}
	loaded, err := LoadProject(projFile)
	if err != nil {
		t.Fatalf("LoadProject 失败: %v", err)
	}
	if loaded.Group != "web" || loaded.Tools["jdk"] != "21" {
		t.Errorf("解析结果异常: %+v", loaded)
	}
	// 从子目录向上查找
	foundPath, found, err := FindProject(subDir)
	if err != nil {
		t.Fatalf("FindProject 失败: %v", err)
	}
	if foundPath != projFile || found == nil || found.Group != "web" {
		t.Errorf("FindProject = %q, %+v", foundPath, found)
	}
	// 没有项目文件的目录返回空
	if p, pr, err := FindProject(filepath.Join(root, "other")); err != nil || p != "" || pr != nil {
		t.Errorf("无项目文件应返回空, got %q %+v %v", p, pr, err)
	}
}

func TestLoadContext_MergeAndResolve(t *testing.T) {
	root := t.TempDir()
	dvmRoot := filepath.Join(root, ".dvm")
	projDir := filepath.Join(root, "myproj")
	subDir := filepath.Join(projDir, "app")
	if err := os.MkdirAll(subDir, 0755); err != nil {
		t.Fatal(err)
	}
	// 已安装版本：node 18/22.20.0；jdk 17.0.8 / 21.0.10
	for _, d := range []string{
		filepath.Join(dvmRoot, "runtimes", "node", "18.20.0"),
		filepath.Join(dvmRoot, "runtimes", "node", "22.20.0"),
		filepath.Join(dvmRoot, "runtimes", "jdk", "jdk-17.0.8"),
		filepath.Join(dvmRoot, "runtimes", "jdk", "jdk-21.0.10"),
	} {
		if err := os.MkdirAll(d, 0755); err != nil {
			t.Fatal(err)
		}
	}
	groupsPath := filepath.Join(dvmRoot, FileName)
	gf := &File{}
	if err := Set(gf, "web", map[string]string{"node": "22", "jdk": "17"}); err != nil {
		t.Fatal(err)
	}
	if err := NewStore(groupsPath).Save(gf); err != nil {
		t.Fatal(err)
	}
	projFile := filepath.Join(projDir, ProjectFileName)
	if err := SaveProject(projFile, &Project{Group: "web", Tools: map[string]string{"jdk": "21", "missing": "1.0"}}); err != nil {
		t.Fatal(err)
	}

	ctx, err := LoadContext(subDir, groupsPath)
	if err != nil {
		t.Fatalf("LoadContext 失败: %v", err)
	}
	if ctx == nil {
		t.Fatal("应找到项目配置")
	}
	if ctx.File != projFile || ctx.Group != "web" {
		t.Errorf("File=%q Group=%q", ctx.File, ctx.Group)
	}
	if ctx.Entries["node"].Version != "22" || ctx.Entries["node"].Source != "group:web" {
		t.Errorf("node entry = %+v", ctx.Entries["node"])
	}
	if ctx.Entries["jdk"].Version != "21" || ctx.Entries["jdk"].Source != "project" {
		t.Errorf("jdk entry 应被 [tools] 覆盖: %+v", ctx.Entries["jdk"])
	}

	p := system.DvmPaths{Root: dvmRoot, Runtimes: filepath.Join(dvmRoot, "runtimes")}
	ctx.Resolve(p)
	if v, src, ok := ctx.EffectiveFor("node"); !ok || v != "22.20.0" || src != "group:web" {
		t.Errorf("EffectiveFor(node) = %q, %q, %v", v, src, ok)
	}
	if v, src, ok := ctx.EffectiveFor("jdk"); !ok || v != "21.0.10" || src != "project" {
		t.Errorf("EffectiveFor(jdk) = %q, %q, %v", v, src, ok)
	}
	if _, _, ok := ctx.EffectiveFor("missing"); ok {
		t.Error("未安装的工具不应生效")
	}
	if ctx.Entries["missing"].Warning == "" {
		t.Error("未安装的工具应记录 Warning")
	}
	if _, _, ok := ctx.EffectiveFor("python"); ok {
		t.Error("项目未指定的工具不应生效")
	}
}

func TestLoadContext_Warnings(t *testing.T) {
	root := t.TempDir()
	projDir := filepath.Join(root, "p")
	if err := os.MkdirAll(projDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := SaveProject(filepath.Join(projDir, ProjectFileName), &Project{Group: "not-exist"}); err != nil {
		t.Fatal(err)
	}
	ctx, err := LoadContext(projDir, filepath.Join(root, "groups.json"))
	if err != nil {
		t.Fatalf("LoadContext 失败: %v", err)
	}
	if len(ctx.Warnings) == 0 || !strings.Contains(ctx.Warnings[0], "not-exist") {
		t.Errorf("应提示分组不存在: %v", ctx.Warnings)
	}
	if len(ctx.Entries) != 0 {
		t.Errorf("不存在的分组不应产生条目: %v", ctx.Entries)
	}

	// 损坏的项目文件不中断调用：返回带 Warning 的空上下文（shim 会告警并回退全局）
	badDir := filepath.Join(root, "bad")
	if err := os.MkdirAll(badDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(badDir, ProjectFileName), []byte("group = [broken"), 0644); err != nil {
		t.Fatal(err)
	}
	badCtx, err := LoadContext(badDir, "")
	if err != nil {
		t.Fatalf("损坏的项目文件不应返回错误: %v", err)
	}
	if badCtx == nil || len(badCtx.Warnings) == 0 || !strings.Contains(badCtx.Warnings[0], "解析") {
		t.Errorf("应在 Warnings 中提示解析失败: %+v", badCtx)
	}
	if len(badCtx.Entries) != 0 {
		t.Errorf("解析失败不应产生条目: %v", badCtx.Entries)
	}
}
