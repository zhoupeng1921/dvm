package shim

import (
	"os"
	"path/filepath"
	"testing"

	"gitee.com/zhoushouyi/dvm/internal/group"
	"gitee.com/zhoushouyi/dvm/internal/state"
)

func withGetwd(t *testing.T, dir string) {
	t.Helper()
	orig := getwd
	getwd = func() (string, error) { return dir, nil }
	t.Cleanup(func() { getwd = orig })
}

func writeProjectFile(t *testing.T, dir string, proj *group.Project) {
	t.Helper()
	if err := group.SaveProject(filepath.Join(dir, group.ProjectFileName), proj); err != nil {
		t.Fatalf("SaveProject 失败: %v", err)
	}
}

func TestRouter_ProjectToolsOverride(t *testing.T) {
	st := &state.State{Active: map[string]string{"java": "21"}}
	r, p, fe := newTestRouter(t, &fakeStore{st: st}, nil)
	createRuntimeBinary(t, p, "java", "21", true)
	want := createRuntimeBinary(t, p, "java", "17", true)

	projDir := t.TempDir()
	sub := filepath.Join(projDir, "src", "main")
	if err := os.MkdirAll(sub, 0755); err != nil {
		t.Fatal(err)
	}
	writeProjectFile(t, projDir, &group.Project{Tools: map[string]string{"java": "17"}})
	withGetwd(t, sub)

	if _, err := r.Route("java", []string{"-version"}); err != nil {
		t.Fatalf("Route 失败: %v", err)
	}
	if fe.calledPath != want {
		t.Errorf("exec path = %q, want %q（应使用项目 .dvm.toml 指定的 17）", fe.calledPath, want)
	}
}

func TestRouter_ProjectGroupOverride(t *testing.T) {
	st := &state.State{Active: map[string]string{"java": "21"}}
	r, p, fe := newTestRouter(t, &fakeStore{st: st}, nil)
	createRuntimeBinary(t, p, "java", "21", true)
	want := createRuntimeBinary(t, p, "java", "17", true)

	gf := &group.File{}
	if err := group.Set(gf, "web", map[string]string{"java": "17"}); err != nil {
		t.Fatal(err)
	}
	if err := group.NewStore(p.GroupsPath()).Save(gf); err != nil {
		t.Fatal(err)
	}
	projDir := t.TempDir()
	writeProjectFile(t, projDir, &group.Project{Group: "web"})
	withGetwd(t, projDir)

	if _, err := r.Route("java", nil); err != nil {
		t.Fatalf("Route 失败: %v", err)
	}
	if fe.calledPath != want {
		t.Errorf("exec path = %q, want %q（应使用分组 web 指定的 17）", fe.calledPath, want)
	}
}

func TestRouter_ProjectWorksWithoutGlobalActive(t *testing.T) {
	r, p, fe := newTestRouter(t, &fakeStore{}, nil)
	want := createRuntimeBinary(t, p, "java", "17", true)

	projDir := t.TempDir()
	writeProjectFile(t, projDir, &group.Project{Tools: map[string]string{"java": "17"}})
	withGetwd(t, projDir)

	if _, err := r.Route("java", nil); err != nil {
		t.Fatalf("全局未激活但项目指定版本时应可路由: %v", err)
	}
	if fe.calledPath != want {
		t.Errorf("exec path = %q, want %q", fe.calledPath, want)
	}
}

func TestRouter_ProjectMissingVersionFallsBackToGlobal(t *testing.T) {
	st := &state.State{Active: map[string]string{"java": "21"}}
	r, p, fe := newTestRouter(t, &fakeStore{st: st}, nil)
	wantGlobal := createRuntimeBinary(t, p, "java", "21", true)

	projDir := t.TempDir()
	writeProjectFile(t, projDir, &group.Project{Tools: map[string]string{"java": "99"}})
	withGetwd(t, projDir)

	if _, err := r.Route("java", nil); err != nil {
		t.Fatalf("项目版本未安装时应回退全局而非报错: %v", err)
	}
	if fe.calledPath != wantGlobal {
		t.Errorf("exec path = %q, want %q（回退全局 21）", fe.calledPath, wantGlobal)
	}
}

func TestRouter_MalformedProjectFallsBackToGlobal(t *testing.T) {
	st := &state.State{Active: map[string]string{"java": "21"}}
	r, p, fe := newTestRouter(t, &fakeStore{st: st}, nil)
	want := createRuntimeBinary(t, p, "java", "21", true)

	projDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(projDir, group.ProjectFileName), []byte("group = [broken"), 0644); err != nil {
		t.Fatal(err)
	}
	withGetwd(t, projDir)

	if _, err := r.Route("java", nil); err != nil {
		t.Fatalf("损坏的项目配置不应中断 shim 路由: %v", err)
	}
	if fe.calledPath != want {
		t.Errorf("exec path = %q, want %q", fe.calledPath, want)
	}
}
