package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gitee.com/zhoushouyi/dvm/internal/installer"
	"gitee.com/zhoushouyi/dvm/internal/registry"
	"gitee.com/zhoushouyi/dvm/internal/system"
)

// fakeMaintInstaller 实现 Prune / CheckUpdates / Update，用于维护中心服务层测试。
type fakeMaintInstaller struct {
	installer.Installer

	prunePlan   *installer.PrunePlan
	pruneErr    error
	pruneCalled bool
	pruneSpec   string
	pruneAll    bool
	pruneKeep   int
	pruneForce  bool

	checkRows []installer.UpdateCheckRow
	checkErr  error
	checkTool string

	updateVer   string
	updateErr   error
	updateSpec  string
	updateForce bool
}

func (f *fakeMaintInstaller) Prune(_ context.Context, spec string, all bool, keep int, force bool, _ installer.ProgressFunc) (*installer.PrunePlan, error) {
	f.pruneCalled = true
	f.pruneSpec, f.pruneAll, f.pruneKeep, f.pruneForce = spec, all, keep, force
	if f.pruneErr != nil {
		return f.prunePlan, f.pruneErr
	}
	return f.prunePlan, nil
}

func (f *fakeMaintInstaller) CheckUpdates(_ context.Context, toolFilter string) ([]installer.UpdateCheckRow, error) {
	f.checkTool = toolFilter
	if f.checkErr != nil {
		return nil, f.checkErr
	}
	return f.checkRows, nil
}

func (f *fakeMaintInstaller) Update(_ context.Context, spec string, force bool, _ installer.ProgressFunc) (string, error) {
	f.updateSpec, f.updateForce = spec, force
	if f.updateErr != nil {
		return "", f.updateErr
	}
	return f.updateVer, nil
}

func TestDoctor_ReportsOKAndMissingConfig(t *testing.T) {
	home := t.TempDir()
	dvmRoot := filepath.Join(home, ".dvm")
	for _, sub := range []string{"runtimes", "shims", "cache"} {
		if err := os.MkdirAll(filepath.Join(dvmRoot, sub), 0755); err != nil {
			t.Fatal(err)
		}
	}
	svc := New(system.NewPathsResolver(fakeHome{dir: home}), nil, nil)

	rep, err := svc.Doctor()
	if err != nil {
		t.Fatalf("Doctor 失败: %v", err)
	}
	if rep.OK {
		t.Error("缺少 config.toml 时 OK 应为 false")
	}
	if len(rep.Items) == 0 {
		t.Fatal("Doctor 未返回任何检查项")
	}
	byName := map[string]DoctorItem{}
	for _, it := range rep.Items {
		byName[it.Name] = it
	}
	if it := byName["root directory"]; !it.OK {
		t.Errorf("root directory 应为 OK: %+v", it)
	}
	if it := byName["config file"]; it.OK {
		t.Errorf("缺 config.toml 时 config file 应为 FAIL: %+v", it)
	}

	// 补上 config.toml 后全部通过
	if err := os.WriteFile(filepath.Join(dvmRoot, "config.toml"), []byte("[registry]\n"), 0644); err != nil {
		t.Fatal(err)
	}
	rep2, err := svc.Doctor()
	if err != nil {
		t.Fatalf("Doctor 第二次失败: %v", err)
	}
	if !rep2.OK {
		t.Errorf("环境完整时 OK 应为 true: %+v", rep2.Items)
	}
	for _, it := range rep2.Items {
		if !it.OK {
			t.Errorf("检查项未通过: %+v", it)
		}
	}
}

func TestClean_DryRunThenApply(t *testing.T) {
	home := t.TempDir()
	cacheDir := filepath.Join(home, ".dvm", "cache")
	if err := os.MkdirAll(cacheDir, 0755); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(cacheDir, "apache-maven-3.9.16.zip")
	if err := os.WriteFile(file, []byte("zip"), 0644); err != nil {
		t.Fatal(err)
	}
	svc := New(system.NewPathsResolver(fakeHome{dir: home}), nil, nil)

	// dry-run：返回清单但不删文件
	rep, err := svc.Clean("cache", false)
	if err != nil {
		t.Fatalf("Clean(dry-run) 失败: %v", err)
	}
	if rep.Applied || rep.Summary != 1 || len(rep.Items) != 1 {
		t.Fatalf("dry-run 报告异常: %+v", rep)
	}
	if !strings.Contains(rep.Items[0].Display, "cache: apache-maven-3.9.16.zip") {
		t.Errorf("Display = %q", rep.Items[0].Display)
	}
	if _, err := os.Stat(file); err != nil {
		t.Errorf("dry-run 不应删除文件: %v", err)
	}

	// apply：真正删除，目录保留
	rep2, err := svc.Clean("cache", true)
	if err != nil {
		t.Fatalf("Clean(apply) 失败: %v", err)
	}
	if !rep2.Applied || rep2.Summary != 1 {
		t.Errorf("apply 报告异常: %+v", rep2)
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Errorf("apply 后缓存文件应被删除: %v", err)
	}
	if st, err := os.Stat(cacheDir); err != nil || !st.IsDir() {
		t.Errorf("apply 后 cache 目录应保留: %v", err)
	}

	// 再次清理无事可做
	rep3, err := svc.Clean("cache", true)
	if err != nil || rep3.Summary != 0 {
		t.Errorf("空 cache 清理 = %+v, err=%v", rep3, err)
	}

	// 空目标 / 未知目标报错
	if _, err := svc.Clean("", false); err == nil {
		t.Error("空目标应报错")
	}
	if _, err := svc.Clean("nosuch", false); err == nil {
		t.Error("未知目标应报错")
	}
}

func TestPrune_ValidatesParams(t *testing.T) {
	svc := newSandbox(t, nil, "")
	fi := &fakeMaintInstaller{}
	svc.installerFactory = func(system.DvmPaths, registry.Client) installer.Installer { return fi }

	cases := []struct {
		name string
		tool string
		all  bool
		keep int
	}{
		{"未指定工具且非全部", "", false, 2},
		{"工具与全部同时指定", "maven", true, 2},
		{"保留数量为 0", "maven", false, 0},
		{"工具含路径分隔符", "maven/../x", false, 2},
		{"工具含 ..", "..", false, 2},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := svc.Prune(context.Background(), tc.tool, tc.all, tc.keep, false, nil); err == nil {
				t.Errorf("期望报错，实际通过")
			}
		})
	}
	if fi.pruneCalled {
		t.Error("参数校验失败时不应调用 installer.Prune")
	}
}

func TestPrune_ReportsSortedAndPassesParams(t *testing.T) {
	fi := &fakeMaintInstaller{prunePlan: &installer.PrunePlan{
		Removed: []installer.PruneVersion{
			{Tool: "maven", Version: "3.8.9", Reason: "removed"},
			{Tool: "go", Version: "1.21.0", Reason: "removed"},
		},
		Kept: []installer.PruneVersion{
			{Tool: "maven", Version: "3.9.16", Reason: "active protected"},
		},
	}}
	svc := newSandbox(t, nil, "")
	svc.installerFactory = func(system.DvmPaths, registry.Client) installer.Installer { return fi }

	rep, err := svc.Prune(context.Background(), "maven", false, 3, false, nil)
	if err != nil {
		t.Fatalf("Prune 失败: %v", err)
	}
	if fi.pruneSpec != "maven" || fi.pruneAll || fi.pruneKeep != 3 || fi.pruneForce {
		t.Errorf("透传给 installer 的参数异常: spec=%q all=%v keep=%d force=%v",
			fi.pruneSpec, fi.pruneAll, fi.pruneKeep, fi.pruneForce)
	}
	if rep.Applied {
		t.Error("dry-run 时 Applied 应为 false")
	}
	if len(rep.Removed) != 2 || rep.Removed[0].Tool != "go" || rep.Removed[1].Tool != "maven" {
		t.Errorf("Removed 未按 tool 升序排序: %+v", rep.Removed)
	}
	if len(rep.Kept) != 1 || rep.Kept[0].Reason != "active protected" {
		t.Errorf("Kept = %+v", rep.Kept)
	}

	// apply + all：force=true / all=true 透传
	rep2, err := svc.Prune(context.Background(), "", true, 2, true, nil)
	if err != nil {
		t.Fatalf("Prune all/apply 失败: %v", err)
	}
	if !fi.pruneAll || !fi.pruneForce || !rep2.Applied {
		t.Errorf("all/apply 透传异常: all=%v force=%v applied=%v", fi.pruneAll, fi.pruneForce, rep2.Applied)
	}

	// 空计划：切片应为非 nil 空（JSON 输出 [] 而不是 null）
	fi.prunePlan = &installer.PrunePlan{}
	rep3, err := svc.Prune(context.Background(), "", true, 2, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if rep3.Removed == nil || rep3.Kept == nil || len(rep3.Removed) != 0 || len(rep3.Kept) != 0 {
		t.Errorf("空计划应返回非 nil 空切片: %+v", rep3)
	}

	// installer 报错：无 plan 时返回 nil, err；有 plan 时带回部分结果
	fi.prunePlan = nil
	fi.pruneErr = errors.New("扫描失败")
	if _, err := svc.Prune(context.Background(), "", true, 2, false, nil); err == nil {
		t.Error("期望返回 installer 的错误")
	}
}

func TestUpdateCheck_MapsRows(t *testing.T) {
	fi := &fakeMaintInstaller{checkRows: []installer.UpdateCheckRow{{
		Tool: "jdk", Installed: "21.0.10, 17.0.12", Active: "21.0.10", Latest: "21.0.12", Upgradable: true,
	}}}
	svc := newSandbox(t, nil, "")
	svc.installerFactory = func(system.DvmPaths, registry.Client) installer.Installer { return fi }

	rep, err := svc.UpdateCheck(context.Background(), "jdk")
	if err != nil {
		t.Fatalf("UpdateCheck 失败: %v", err)
	}
	if fi.checkTool != "jdk" {
		t.Errorf("toolFilter = %q, want jdk", fi.checkTool)
	}
	if len(rep.Rows) != 1 {
		t.Fatalf("Rows = %+v", rep.Rows)
	}
	row := rep.Rows[0]
	if row.Tool != "jdk" || row.Installed != "21.0.10, 17.0.12" || row.Active != "21.0.10" || row.Latest != "21.0.12" {
		t.Errorf("行内容不符: %+v", row)
	}

	// 无更新时返回非 nil 空切片
	fi.checkRows = nil
	rep2, err := svc.UpdateCheck(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	if rep2.Rows == nil || len(rep2.Rows) != 0 {
		t.Errorf("空 rows 应为非 nil 空切片: %+v", rep2)
	}

	// 非法 tool 直接拒绝
	if _, err := svc.UpdateCheck(context.Background(), "jdk/../x"); err == nil {
		t.Error("含路径分隔符的 tool 应被拒绝")
	}
}

func TestUpdate_StatusAndPrevActive(t *testing.T) {
	setup := func(dirs []string, stateJSON string, fi *fakeMaintInstaller) *Service {
		svc := newSandbox(t, dirs, stateJSON)
		svc.installerFactory = func(system.DvmPaths, registry.Client) installer.Installer { return fi }
		return svc
	}

	// 升级：原激活 3.8.9 → 装 3.9.16
	fi := &fakeMaintInstaller{updateVer: "3.9.16"}
	svc := setup([]string{"maven/3.8.9"}, `{"active":{"maven":"3.8.9"}}`, fi)
	var lines []string
	res, err := svc.Update(context.Background(), "maven", false, func(s string) { lines = append(lines, s) })
	if err != nil {
		t.Fatalf("Update 失败: %v", err)
	}
	if fi.updateSpec != "maven" || fi.updateForce {
		t.Errorf("透传参数异常: spec=%q force=%v", fi.updateSpec, fi.updateForce)
	}
	if res.Status != "updated" || res.PrevActive != "3.8.9" || res.Version != "3.9.16" || res.Tool != "maven" {
		t.Errorf("结果异常: %+v", res)
	}
	joined := strings.Join(lines, "\n")
	if !strings.Contains(joined, "Updating: maven") || !strings.Contains(joined, "Updated: maven  3.9.16 (from 3.8.9)") {
		t.Errorf("进度文本异常:\n%s", joined)
	}

	// 已是最新：目标版本 == 当前激活
	fi2 := &fakeMaintInstaller{updateVer: "3.9.16"}
	svc2 := setup([]string{"maven/3.9.16"}, `{"active":{"maven":"3.9.16"}}`, fi2)
	res2, err := svc2.Update(context.Background(), "maven@3.9.16", false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res2.Status != "up-to-date" || res2.Tool != "maven" {
		t.Errorf("up-to-date 结果异常: %+v", res2)
	}

	// 强制重装
	fi3 := &fakeMaintInstaller{updateVer: "3.9.16"}
	svc3 := setup([]string{"maven/3.9.16"}, `{"active":{"maven":"3.9.16"}}`, fi3)
	res3, err := svc3.Update(context.Background(), "maven", true, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res3.Status != "reinstalled" || !fi3.updateForce {
		t.Errorf("reinstalled 结果异常: %+v force=%v", res3, fi3.updateForce)
	}

	// 参数校验与错误透传
	if _, err := svc.Update(context.Background(), "", false, nil); err == nil {
		t.Error("空 spec 应报错")
	}
	if _, err := svc.Update(context.Background(), "maven/../x", false, nil); err == nil {
		t.Error("含路径分隔符 spec 应报错")
	}
	if _, err := svc.Update(context.Background(), "@3.9.16", false, nil); err == nil {
		t.Error("缺少工具名的 spec 应报错")
	}
	fi4 := &fakeMaintInstaller{updateErr: errors.New("读取 registry 最新版本失败: 无网络")}
	svc4 := setup(nil, "", fi4)
	if _, err := svc4.Update(context.Background(), "jdk", false, nil); err == nil || !strings.Contains(err.Error(), "无网络") {
		t.Errorf("错误未透传: %v", err)
	}
}
