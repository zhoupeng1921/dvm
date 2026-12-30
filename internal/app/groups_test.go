package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gitee.com/zhoushouyi/dvm/internal/group"
	"gitee.com/zhoushouyi/dvm/internal/state"
	"gitee.com/zhoushouyi/dvm/internal/system"
)

// newGroupSandbox 准备一个带 runtimes 与 state 的临时 DVM 目录。
func newGroupSandbox(t *testing.T, dirs []string, active map[string]string) (*Service, string, system.DvmPaths) {
	t.Helper()
	home := t.TempDir()
	for _, d := range dirs {
		if err := os.MkdirAll(filepath.Join(home, ".dvm", "runtimes", filepath.FromSlash(d)), 0755); err != nil {
			t.Fatalf("创建目录失败: %v", err)
		}
	}
	svc := New(system.NewPathsResolver(fakeHome{dir: home}), nil, nil)
	p, err := svc.paths.Paths()
	if err != nil {
		t.Fatal(err)
	}
	if active != nil {
		if err := state.NewStore(p.StateFile).Save(&state.State{Active: active}); err != nil {
			t.Fatal(err)
		}
	}
	return svc, home, p
}

func TestGroupSaveCreateUseRemove(t *testing.T) {
	svc, _, p := newGroupSandbox(t,
		[]string{"node/18.20.0", "node/22.20.0", "jdk/jdk-17.0.8", "jdk/jdk-21.0.10"},
		map[string]string{"node": "18.20.0", "jdk": "17.0.8"},
	)
	// GroupSave：把当前激活保存为分组
	gv, err := svc.GroupSave("legacy")
	if err != nil {
		t.Fatalf("GroupSave 失败: %v", err)
	}
	if gv.Tools["node"] != "18.20.0" || gv.Tools["jdk"] != "17.0.8" {
		t.Errorf("保存的分组成员异常: %v", gv.Tools)
	}
	// GroupCreate：显式创建（版本可写前缀）
	if _, err := svc.GroupCreate("modern", map[string]string{"node": "22", "jdk": "21"}); err != nil {
		t.Fatalf("GroupCreate 失败: %v", err)
	}
	groups, err := svc.Groups()
	if err != nil {
		t.Fatalf("Groups 失败: %v", err)
	}
	if len(groups) != 2 || groups[0].Name != "legacy" || groups[1].Name != "modern" {
		t.Fatalf("Groups = %+v", groups)
	}
	if !groups[0].Matched || groups[1].Matched {
		t.Errorf("Matched 状态异常: legacy=%v modern=%v", groups[0].Matched, groups[1].Matched)
	}

	// GroupUse：按组切换全局激活版本
	results, err := svc.GroupUse(context.Background(), "modern")
	if err != nil {
		t.Fatalf("GroupUse 失败: %v", err)
	}
	if len(results) != 2 {
		t.Fatalf("GroupUse 结果数 = %d, want 2", len(results))
	}
	resolved := map[string]string{}
	for _, r := range results {
		resolved[r.Tool] = r.Resolved
	}
	if resolved["node"] != "22.20.0" || resolved["jdk"] != "21.0.10" {
		t.Errorf("解析结果异常: %v", resolved)
	}
	st, _ := state.NewStore(p.StateFile).Load()
	if st.Active["node"] != "22.20.0" || st.Active["jdk"] != "21.0.10" {
		t.Errorf("state 未更新: %v", st.Active)
	}
	groups, _ = svc.Groups()
	for _, g := range groups {
		if g.Name == "modern" && !g.Matched {
			t.Error("切换后 modern 应标记为当前匹配")
		}
		if g.Name == "legacy" && g.Matched {
			t.Error("切换后 legacy 不应再标记为当前匹配")
		}
	}

	// GroupRemove
	if err := svc.GroupRemove("legacy"); err != nil {
		t.Fatalf("GroupRemove 失败: %v", err)
	}
	if err := svc.GroupRemove("legacy"); err == nil {
		t.Error("删除不存在的分组应报错")
	}
}

func TestGroupUse_MissingVersionAbortsWithoutPartialState(t *testing.T) {
	svc, _, p := newGroupSandbox(t,
		[]string{"node/22.20.0", "jdk/jdk-21.0.10"},
		map[string]string{"node": "22.20.0", "jdk": "21.0.10"},
	)
	if _, err := svc.GroupCreate("broken", map[string]string{"node": "22", "jdk": "99"}); err != nil {
		t.Fatal(err)
	}
	_, err := svc.GroupUse(context.Background(), "broken")
	if err == nil || !strings.Contains(err.Error(), "jdk@99") {
		t.Fatalf("应提示未安装 jdk@99，实际: %v", err)
	}
	st, _ := state.NewStore(p.StateFile).Load()
	if st.Active["node"] != "22.20.0" || st.Active["jdk"] != "21.0.10" {
		t.Errorf("失败时不应做部分切换，state = %v", st.Active)
	}
}

func TestEffectiveVersions_ProjectOverridesGlobal(t *testing.T) {
	svc, home, p := newGroupSandbox(t,
		[]string{"node/18.20.0", "node/22.20.0", "jdk/jdk-21.0.10"},
		map[string]string{"node": "22.20.0", "jdk": "21.0.10"},
	)
	if _, err := svc.GroupCreate("modern", map[string]string{"node": "22", "jdk": "21"}); err != nil {
		t.Fatal(err)
	}
	projDir := filepath.Join(home, "myproj")
	sub := filepath.Join(projDir, "sub")
	if err := os.MkdirAll(sub, 0755); err != nil {
		t.Fatal(err)
	}
	if err := group.SaveProject(filepath.Join(projDir, group.ProjectFileName), &group.Project{
		Group: "modern",
		Tools: map[string]string{"node": "18"},
	}); err != nil {
		t.Fatal(err)
	}
	svc.getwd = func() (string, error) { return sub, nil }

	eff, proj, err := svc.EffectiveVersions()
	if err != nil {
		t.Fatalf("EffectiveVersions 失败: %v", err)
	}
	if proj == nil || proj.Group != "modern" || proj.File != filepath.Join(projDir, group.ProjectFileName) {
		t.Fatalf("ProjectView 异常: %+v", proj)
	}
	if eff["node"].Version != "18.20.0" || eff["node"].Source != "project" {
		t.Errorf("node 生效版本应来自项目 [tools]: %+v", eff["node"])
	}
	if eff["jdk"].Version != "21.0.10" || eff["jdk"].Source != "group:modern" {
		t.Errorf("jdk 生效版本应来自分组: %+v", eff["jdk"])
	}

	// Overview 应携带 groups 与 project
	ov, err := svc.Overview(context.Background())
	if err != nil {
		t.Fatalf("Overview 失败: %v", err)
	}
	if len(ov.Groups) != 1 || ov.Groups[0].Name != "modern" {
		t.Errorf("Overview.Groups = %+v", ov.Groups)
	}
	if ov.Project == nil || ov.Project.Group != "modern" || len(ov.Project.Entries) != 2 {
		t.Errorf("Overview.Project = %+v", ov.Project)
	}

	// 项目外的目录：仅全局
	svc.getwd = func() (string, error) { return home, nil }
	eff2, proj2, err := svc.EffectiveVersions()
	if err != nil {
		t.Fatal(err)
	}
	if proj2 != nil {
		t.Errorf("项目外目录不应有项目配置: %+v", proj2)
	}
	if eff2["node"].Version != "22.20.0" || eff2["node"].Source != "global" {
		t.Errorf("项目外应使用全局激活版本: %+v", eff2["node"])
	}
	_ = p
}

func TestGroupBind_WritesProjectFileAndKeepsTools(t *testing.T) {
	svc, home, _ := newGroupSandbox(t,
		[]string{"node/18.20.0", "node/22.20.0", "jdk/jdk-21.0.10"},
		map[string]string{"node": "22.20.0"},
	)
	if _, err := svc.GroupCreate("modern", map[string]string{"node": "22", "jdk": "21"}); err != nil {
		t.Fatal(err)
	}
	projDir := filepath.Join(home, "app")
	if err := os.MkdirAll(projDir, 0755); err != nil {
		t.Fatal(err)
	}
	// 已有 .dvm.toml 带 [tools]：绑定只设置 group，保留 tools
	if err := group.SaveProject(filepath.Join(projDir, group.ProjectFileName), &group.Project{
		Tools: map[string]string{"node": "18"},
	}); err != nil {
		t.Fatal(err)
	}
	svc.getwd = func() (string, error) { return projDir, nil }

	pv, err := svc.GroupBind("modern")
	if err != nil {
		t.Fatalf("GroupBind 失败: %v", err)
	}
	if pv == nil || pv.Group != "modern" || pv.Entries["node"].Source != "project" {
		t.Errorf("绑定后项目视图异常: %+v", pv)
	}
	if pv.Entries["jdk"].Source != "group:modern" {
		t.Errorf("jdk 应来自分组: %+v", pv.Entries["jdk"])
	}
	if _, err := svc.GroupBind("nope"); err == nil {
		t.Error("绑定不存在的分组应报错")
	}

	// 取消绑定：已有 [tools] 时保留 tools、只清 group
	if err := svc.GroupUnbind(); err != nil {
		t.Fatalf("GroupUnbind 失败: %v", err)
	}
	pv2, err := svc.ProjectContext()
	if err != nil || pv2 == nil {
		t.Fatalf("取消绑定后应保留含 [tools] 的项目文件: %v", err)
	}
	if pv2.Group != "" || pv2.Entries["node"].Source != "project" {
		t.Errorf("取消绑定后项目视图异常: %+v", pv2)
	}
	if _, hasJdk := pv2.Entries["jdk"]; hasJdk {
		t.Errorf("取消绑定后不应再有来自 group 的 jdk: %+v", pv2.Entries["jdk"])
	}

	// 无 [tools] 时取消绑定应删除 .dvm.toml
	plainDir := filepath.Join(home, "plain")
	if err := os.MkdirAll(plainDir, 0755); err != nil {
		t.Fatal(err)
	}
	svc.getwd = func() (string, error) { return plainDir, nil }
	if _, err := svc.GroupBind("modern"); err != nil {
		t.Fatal(err)
	}
	if err := svc.GroupUnbind(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(plainDir, group.ProjectFileName)); !os.IsNotExist(err) {
		t.Errorf(".dvm.toml 应已删除: err=%v", err)
	}

	// 绑定到任意指定目录（不影响当前目录）
	customDir := filepath.Join(home, "custom-web")
	if err := os.MkdirAll(customDir, 0755); err != nil {
		t.Fatal(err)
	}
	pv3, err := svc.GroupBindDir("modern", customDir)
	if err != nil {
		t.Fatalf("GroupBindDir 失败: %v", err)
	}
	if pv3 == nil || pv3.Dir != customDir || pv3.Group != "modern" {
		t.Errorf("GroupBindDir 视图异常: %+v", pv3)
	}
	if _, err := os.Stat(filepath.Join(customDir, group.ProjectFileName)); err != nil {
		t.Errorf("指定目录应写入 .dvm.toml: %v", err)
	}
	if _, err := svc.GroupBindDir("modern", filepath.Join(home, "no-such-dir")); err == nil {
		t.Error("绑定到不存在的目录应报错")
	}
}
