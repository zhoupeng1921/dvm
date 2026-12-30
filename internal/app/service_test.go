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
	"gitee.com/zhoushouyi/dvm/internal/runtime"
	"gitee.com/zhoushouyi/dvm/internal/system"
)

// fakeHome 实现 system.HomeResolver，指向临时目录，避免测试触碰真实 ~/.dvm。
type fakeHome struct{ dir string }

func (f fakeHome) HomeDir() (string, error) { return f.dir, nil }

// fakeRegistry 实现 registry.Client，供 AvailableVersions / Install 测试使用。
type fakeRegistry struct {
	manifest  *registry.Manifest
	resolveRV *registry.RuntimeVersion
	resolveEr error
}

func (f *fakeRegistry) Fetch(_ context.Context) (*registry.Manifest, error) {
	return f.manifest, nil
}

func (f *fakeRegistry) FetchForTool(_ context.Context, _ string) (*registry.Manifest, error) {
	return f.manifest, nil
}

func (f *fakeRegistry) Resolve(_ context.Context, _, _ string) (*registry.RuntimeVersion, error) {
	if f.resolveEr != nil {
		return nil, f.resolveEr
	}
	return f.resolveRV, nil
}

func (f *fakeRegistry) LatestVersions(_ context.Context, _ string) ([]string, error) {
	return nil, nil
}

func TestResolveInstalledVersion(t *testing.T) {
	candidates := []runtime.Runtime{
		{Tool: "jdk", Version: "17.0.8", DirName: "17.0.8"},
		{Tool: "jdk", Version: "17.0.10", DirName: "17.0.10"},
		{Tool: "jdk", Version: "21.0.10", DirName: "jdk-21.0.10"},
		{Tool: "jdk", Version: "21.0.11", DirName: "21.0.11"},
	}
	cases := []struct {
		name    string
		tool    string
		version string
		want    string
		wantErr bool
	}{
		{"exact version", "jdk", "21.0.10", "21.0.10", false},
		{"exact dirName", "jdk", "jdk-21.0.10", "21.0.10", false},
		{"prefix picks highest", "jdk", "17", "17.0.10", false},
		{"prefix picks highest 21", "jdk", "21", "21.0.11", false},
		{"no match", "jdk", "8", "", true},
		{"tool not installed", "maven", "3", "", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ResolveInstalledVersion(candidates, tc.tool, tc.version)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("期望报错，实际得到 %q", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("意外报错: %v", err)
			}
			if got != tc.want {
				t.Errorf("ResolveInstalledVersion = %q, want %q", got, tc.want)
			}
		})
	}
}

// newSandbox 在临时目录下准备 ~/.dvm 布局，返回 fakeHome 与服务实例。
func newSandbox(t *testing.T, dirs []string, stateJSON string) *Service {
	t.Helper()
	home := t.TempDir()
	for _, d := range dirs {
		if err := os.MkdirAll(filepath.Join(home, ".dvm", "runtimes", filepath.FromSlash(d)), 0755); err != nil {
			t.Fatalf("创建目录失败: %v", err)
		}
	}
	if stateJSON != "" {
		if err := os.WriteFile(filepath.Join(home, ".dvm", "state.json"), []byte(stateJSON), 0644); err != nil {
			t.Fatalf("写入 state.json 失败: %v", err)
		}
	}
	return New(system.NewPathsResolver(fakeHome{dir: home}), nil, nil)
}

func TestOverview_ListsInstalledWithActive(t *testing.T) {
	svc := newSandbox(t,
		[]string{"jdk/21.0.10", "jdk/17.0.12", "maven/3.9.16"},
		`{"active":{"jdk":"21.0.10"}}`,
	)

	ov, err := svc.Overview(context.Background())
	if err != nil {
		t.Fatalf("Overview 失败: %v", err)
	}
	if len(ov.Tools) != 2 {
		t.Fatalf("工具数量 = %d, want 2", len(ov.Tools))
	}
	if ov.Tools[0].Tool != "jdk" || ov.Tools[1].Tool != "maven" {
		t.Errorf("工具排序不符: %+v", ov.Tools)
	}
	jdk := ov.Tools[0]
	if jdk.Active != "21.0.10" {
		t.Errorf("jdk active = %q, want 21.0.10", jdk.Active)
	}
	if len(jdk.Versions) != 2 {
		t.Fatalf("jdk 版本数 = %d, want 2", len(jdk.Versions))
	}
	// 版本按降序排列，最新在前。
	if jdk.Versions[0].Version != "21.0.10" || !jdk.Versions[0].Active {
		t.Errorf("jdk 首条版本 = %+v, want 21.0.10 active", jdk.Versions[0])
	}
	if jdk.Versions[1].Version != "17.0.12" || jdk.Versions[1].Active {
		t.Errorf("jdk 次条版本 = %+v, want 17.0.12 inactive", jdk.Versions[1])
	}
	if ov.Active["jdk"] != "21.0.10" {
		t.Errorf("active 映射 = %v", ov.Active)
	}
}

func TestUse_ResolvesPrefixAndPersistsState(t *testing.T) {
	svc := newSandbox(t, []string{"maven/3.9.16", "maven/3.8.9"}, "")

	res, err := svc.Use(context.Background(), "maven", "3")
	if err != nil {
		t.Fatalf("Use 失败: %v", err)
	}
	if res.Resolved != "3.9.16" {
		t.Fatalf("Resolved = %q, want 3.9.16（前缀取最高版本）", res.Resolved)
	}

	ov, err := svc.Overview(context.Background())
	if err != nil {
		t.Fatalf("Overview 失败: %v", err)
	}
	if ov.Active["maven"] != "3.9.16" {
		t.Errorf("state 未持久化激活版本: %v", ov.Active)
	}
}

func TestUse_RejectsUnsafeInput(t *testing.T) {
	svc := newSandbox(t, nil, "")
	if _, err := svc.Use(context.Background(), "maven", "3/../evil"); err == nil {
		t.Error("含路径分隔符的 version 应被拒绝")
	}
	if _, err := svc.Use(context.Background(), "", "3"); err == nil {
		t.Error("空 tool 应被拒绝")
	}
}

func TestAvailableVersions_FiltersAndMarksStatus(t *testing.T) {
	svc := newSandbox(t, []string{"maven/3.9.16"}, `{"active":{"maven":"3.9.16"}}`)
	svc.WithRegistry(&fakeRegistry{manifest: &registry.Manifest{Runtimes: []registry.RuntimeVersion{
		{Tool: "maven", Version: "3.8.9", ProviderFile: "/tmp/providers/maven.yaml"},
		{Tool: "maven", Version: "3.9.16", ProviderFile: "/tmp/providers/maven.yaml"},
		{Tool: "maven", Version: "3.10.0", ProviderFile: "/tmp/providers/maven.yaml"},
	}}})

	all, err := svc.AvailableVersions(context.Background(), "maven", "")
	if err != nil {
		t.Fatalf("AvailableVersions 失败: %v", err)
	}
	if all.Total != 3 || len(all.Versions) != 3 {
		t.Fatalf("期望 3 个版本，实际 total=%d len=%d", all.Total, len(all.Versions))
	}
	// 降序：3.10.0 > 3.9.16 > 3.8.9
	if all.Versions[0].Version != "3.10.0" {
		t.Errorf("首条版本 = %q, want 3.10.0", all.Versions[0].Version)
	}
	if all.Versions[1].Status != "installed*" {
		t.Errorf("3.9.16 状态 = %q, want installed*", all.Versions[1].Status)
	}
	if all.Versions[2].Status != "available" {
		t.Errorf("3.8.9 状态 = %q, want available", all.Versions[2].Status)
	}
	if all.Versions[1].Source != "maven.yaml" {
		t.Errorf("Source 应缩写为文件名，实际 %q", all.Versions[1].Source)
	}

	// 前缀过滤
	filtered, err := svc.AvailableVersions(context.Background(), "maven", "3.9")
	if err != nil {
		t.Fatalf("AvailableVersions(前缀) 失败: %v", err)
	}
	if filtered.Total != 1 || filtered.Versions[0].Version != "3.9.16" {
		t.Errorf("前缀 3.9 过滤结果 = %+v", filtered.Versions)
	}

	// 下限过滤
	lower, err := svc.AvailableVersions(context.Background(), "maven", ">=3.9.16")
	if err != nil {
		t.Fatalf("AvailableVersions(下限) 失败: %v", err)
	}
	if lower.Total != 2 {
		t.Errorf(">=3.9.16 应有 2 个版本，实际 %d", lower.Total)
	}

	// 前缀无命中时退化为包含匹配：输入中间片段 "9.1" 命中 3.9.16
	contains, err := svc.AvailableVersions(context.Background(), "maven", "9.1")
	if err != nil {
		t.Fatalf("AvailableVersions(包含) 失败: %v", err)
	}
	if contains.Total != 1 || len(contains.Versions) != 1 || contains.Versions[0].Version != "3.9.16" {
		t.Errorf("包含匹配 9.1 结果 = %+v", contains.Versions)
	}
}

// TestAvailableTools_LocalProviderScanNoNetwork 覆盖"工具选择器不联网"的约束：
// 只配置本地 provider 目录时，AvailableTools 必须能立刻给出工具与版本概览，
// 且不触发任何远程实时源请求（本用例未注入 fake registry，一旦实现改成联网 Fetch
// 就会因为真实网络/超时导致断言失败）。
func TestAvailableTools_LocalProviderScanNoNetwork(t *testing.T) {
	home := t.TempDir()
	dvmRoot := filepath.Join(home, ".dvm")
	provDir := filepath.Join(dvmRoot, "providers")
	if err := os.MkdirAll(provDir, 0755); err != nil {
		t.Fatalf("创建 providers 目录失败: %v", err)
	}
	providerYAML := `
name: maven
versions:
  "3.9.16":
    platform:
      windows-x64:
        url: https://example.invalid/maven-3.9.16.zip
  "3.8.9":
    platform:
      windows-x64:
        url: https://example.invalid/maven-3.8.9.zip
`
	if err := os.WriteFile(filepath.Join(provDir, "maven.yaml"), []byte(providerYAML), 0644); err != nil {
		t.Fatalf("写入 maven.yaml 失败: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(dvmRoot, "runtimes", "maven", "3.9.16"), 0755); err != nil {
		t.Fatalf("创建 runtime 目录失败: %v", err)
	}
	cfg := "[registry]\nprovider_paths = ['providers']\njdk_api = ''\n"
	if err := os.WriteFile(filepath.Join(dvmRoot, "config.toml"), []byte(cfg), 0644); err != nil {
		t.Fatalf("写入 config.toml 失败: %v", err)
	}

	svc := New(system.NewPathsResolver(fakeHome{dir: home}), nil, nil)
	tools, err := svc.AvailableTools(context.Background())
	if err != nil {
		t.Fatalf("AvailableTools 失败: %v", err)
	}

	var maven *ToolAvailability
	for i := range tools {
		if tools[i].Tool == "maven" {
			maven = &tools[i]
		}
		// jdk_api 已关闭且无 jdk.yaml，jdk 不应凭空出现
		if tools[i].Tool == "jdk" {
			t.Errorf("jdk_api 关闭时不应出现 jdk: %+v", tools[i])
		}
	}
	if maven == nil {
		t.Fatalf("工具列表缺少 maven: %+v", tools)
	}
	if maven.VersionCount != 2 || maven.Latest != "3.9.16" {
		t.Errorf("maven 概览 = %+v, want count=2 latest=3.9.16", *maven)
	}
	if maven.InstalledCount != 1 {
		t.Errorf("maven 已安装数量 = %d, want 1", maven.InstalledCount)
	}
	for i := 1; i < len(tools); i++ {
		if tools[i-1].Tool > tools[i].Tool {
			t.Errorf("工具列表未按名称排序: %s > %s", tools[i-1].Tool, tools[i].Tool)
		}
	}
}

func TestInstall_ResolveErrorIsWrapped(t *testing.T) {
	svc := newSandbox(t, nil, "")
	svc.WithRegistry(&fakeRegistry{resolveEr: errors.New("manifest 中未找到 maven@9")})

	_, err := svc.Install(context.Background(), "maven", "9", nil)
	if err == nil {
		t.Fatal("期望报错")
	}
	if !strings.Contains(err.Error(), "解析元数据失败") {
		t.Errorf("错误信息未包装解析语义: %v", err)
	}
}

func TestOverview_HealsGhostActive(t *testing.T) {
	svc := newSandbox(t,
		[]string{"maven/apache-maven-3.9.8", "maven/apache-maven-3.8.3", "jdk/21.0.10"},
		`{"active":{"maven":"3.9.16","jdk":"21.0.10"}}`,
	)
	ov, err := svc.Overview(context.Background())
	if err != nil {
		t.Fatalf("Overview 失败: %v", err)
	}
	if len(ov.Fixes) != 1 {
		t.Fatalf("fixes = %+v, want 1", ov.Fixes)
	}
	fx := ov.Fixes[0]
	if fx.Tool != "maven" || fx.Version != "3.9.16" || fx.Action != "cleared" {
		t.Errorf("fix = %+v", fx)
	}
	if _, ok := ov.Active["maven"]; ok {
		t.Error("maven 应在自愈后不再是激活状态")
	}
	if ov.Active["jdk"] != "21.0.10" {
		t.Error("健康的 jdk 激活项不应被清除")
	}

	// 磁盘上的 state.json 应已写回（幽灵版本被移除、健康项保留）
	p, _ := svc.paths.Paths()
	raw, _ := os.ReadFile(p.StateFile)
	if strings.Contains(string(raw), "3.9.16") {
		t.Errorf("state.json 仍含幽灵版本: %s", raw)
	}
	if !strings.Contains(string(raw), "21.0.10") {
		t.Errorf("state.json 丢失健康激活项: %s", raw)
	}

	// 第二次 Overview 不再报告修复（幂等）
	ov2, err := svc.Overview(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(ov2.Fixes) != 0 {
		t.Errorf("第二次仍报告 fixes: %+v", ov2.Fixes)
	}
	var mvn *ToolView
	for i := range ov2.Tools {
		if ov2.Tools[i].Tool == "maven" {
			mvn = &ov2.Tools[i]
		}
	}
	if mvn == nil || len(mvn.Versions) != 2 || mvn.Active != "" {
		t.Errorf("maven 视图异常: %+v", mvn)
	}
}

func TestReconcileState_Standalone(t *testing.T) {
	svc := newSandbox(t, []string{"go/1.24.3"}, `{"active":{"go":"1.24.3","python":"3.13.0"}}`)
	fixes, err := svc.ReconcileState()
	if err != nil {
		t.Fatalf("ReconcileState 失败: %v", err)
	}
	if len(fixes) != 1 || fixes[0].Tool != "python" {
		t.Fatalf("fixes = %+v", fixes)
	}
	p, _ := svc.paths.Paths()
	raw, _ := os.ReadFile(p.StateFile)
	if strings.Contains(string(raw), "python") || !strings.Contains(string(raw), "1.24.3") {
		t.Errorf("state.json 内容异常: %s", raw)
	}
	// 无事可做时返回空且不报错
	fixes2, err := svc.ReconcileState()
	if err != nil || len(fixes2) != 0 {
		t.Errorf("第二次 ReconcileState = %+v, err=%v", fixes2, err)
	}
}

func TestMirrorOptions_PresetsAndOfficial(t *testing.T) {
	svc := newSandbox(t, nil, "")

	// go 有内置阿里云/中科大镜像
	st, err := svc.MirrorOptions("go")
	if err != nil {
		t.Fatalf("MirrorOptions(go) 失败: %v", err)
	}
	if st.Current != "official" {
		t.Errorf("默认应为 official，实际 %q", st.Current)
	}
	got := map[string]bool{}
	for _, o := range st.Options {
		got[o.Value] = true
	}
	for _, want := range []string{"official", "aliyun", "ustc"} {
		if !got[want] {
			t.Errorf("go 缺少下载源预设 %q（现有 %v）", want, got)
		}
	}
	// 官方源必须排第一
	if len(st.Options) == 0 || st.Options[0].Value != "official" {
		t.Errorf("首项应为 official: %+v", st.Options)
	}
	// 除官方源外按名字升序
	for i := 2; i < len(st.Options); i++ {
		if st.Options[i-1].Value > st.Options[i].Value {
			t.Errorf("镜像选项未排序: %v", st.Options)
		}
	}

	// jdk 使用 adoptium 镜像预设（tuna），另提供 Oracle CDN 作为国内可直连的替代分发
	jdkState, err := svc.MirrorOptions("jdk")
	if err != nil {
		t.Fatalf("MirrorOptions(jdk) 失败: %v", err)
	}
	hasTuna, hasOracle := false, false
	for _, o := range jdkState.Options {
		if o.Value == "tuna" {
			hasTuna = true
		}
		if o.Value == "oracle" {
			hasOracle = true
		}
	}
	if !hasTuna {
		t.Errorf("jdk 缺少 tuna 预设: %+v", jdkState.Options)
	}
	if !hasOracle {
		t.Errorf("jdk 缺少 oracle 源: %+v", jdkState.Options)
	}

	// maven 已内置国内 Apache 镜像可选（阿里云 / 清华 / 华为云，均已探测可用）
	mvnState, err := svc.MirrorOptions("maven")
	if err != nil {
		t.Fatalf("MirrorOptions(maven) 失败: %v", err)
	}
	mvnGot := map[string]bool{}
	for _, o := range mvnState.Options {
		mvnGot[o.Value] = true
	}
	for _, want := range []string{"official", "aliyun", "tuna", "huaweicloud"} {
		if !mvnGot[want] {
			t.Errorf("maven 缺少下载源预设 %q（现有 %v）", want, mvnGot)
		}
	}
	if mvnState.Hint != "" {
		t.Errorf("maven 已有可选镜像，不应再提示无镜像: %q", mvnState.Hint)
	}
}

func TestSetMirror_PersistsAndValidates(t *testing.T) {
	home := t.TempDir()
	dvmRoot := filepath.Join(home, ".dvm")
	if err := os.MkdirAll(dvmRoot, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dvmRoot, "config.toml"), []byte("[registry]\nprovider_paths = ['registry']\n"), 0644); err != nil {
		t.Fatal(err)
	}
	svc := New(system.NewPathsResolver(fakeHome{dir: home}), nil, nil)

	if err := svc.SetMirror("go", "aliyun"); err != nil {
		t.Fatalf("SetMirror(go, aliyun) 失败: %v", err)
	}
	if err := svc.SetMirror("jdk", "tuna"); err != nil {
		t.Fatalf("SetMirror(jdk, tuna) 失败: %v", err)
	}

	// 重新读取应看到持久化结果（说明写进了 config.toml）
	st, err := svc.MirrorOptions("go")
	if err != nil {
		t.Fatal(err)
	}
	if st.Current != "aliyun" {
		t.Errorf("go 当前下载源 = %q, want aliyun", st.Current)
	}
	stJ, err := svc.MirrorOptions("jdk")
	if err != nil {
		t.Fatal(err)
	}
	if stJ.Current != "tuna" {
		t.Errorf("jdk 当前下载源 = %q, want tuna", stJ.Current)
	}

	// 配置文件里应能直接看到 runtime_download / jdk_download
	raw, err := os.ReadFile(filepath.Join(dvmRoot, "config.toml"))
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	for _, want := range []string{"aliyun", "tuna"} {
		if !strings.Contains(text, want) {
			t.Errorf("config.toml 未写入 %q:\n%s", want, text)
		}
	}

	// jdk 切换到 Oracle CDN（国内可直连的替代分发）
	if err := svc.SetMirror("jdk", "oracle"); err != nil {
		t.Fatalf("SetMirror(jdk, oracle) 失败: %v", err)
	}
	stOracle, err := svc.MirrorOptions("jdk")
	if err != nil {
		t.Fatal(err)
	}
	if stOracle.Current != "oracle" {
		t.Errorf("jdk 当前下载源 = %q, want oracle", stOracle.Current)
	}
	raw, _ = os.ReadFile(filepath.Join(dvmRoot, "config.toml"))
	if !strings.Contains(string(raw), "oracle") {
		t.Errorf("config.toml 未写入 oracle:\n%s", raw)
	}

	// 切回 official 应清除镜像选择
	if err := svc.SetMirror("go", "official"); err != nil {
		t.Fatalf("SetMirror(go, official) 失败: %v", err)
	}
	st, _ = svc.MirrorOptions("go")
	if st.Current != "official" {
		t.Errorf("切回官方后 Current = %q", st.Current)
	}

	// 未知镜像应报错且不落盘
	if err := svc.SetMirror("go", "nosuch"); err == nil {
		t.Error("未知镜像应报错")
	}
}

// fakeInstaller 只实现 Install，其余方法嵌入接口占位（本组用例不会调到）。
type fakeInstaller struct {
	installer.Installer
	fail  bool
	calls int
}

func (f *fakeInstaller) Install(_ context.Context, _, _ string, _ installer.ProgressFunc) error {
	f.calls++
	if f.fail {
		return errors.New("下载失败: HTTP 404")
	}
	return nil
}

func TestInstall_MirrorFailureFallsBackToOfficial(t *testing.T) {
	home := t.TempDir()
	dvmRoot := filepath.Join(home, ".dvm")
	if err := os.MkdirAll(dvmRoot, 0755); err != nil {
		t.Fatal(err)
	}
	cfgText := "[registry]\nprovider_paths = []\njdk_download = 'tuna'\n"
	if err := os.WriteFile(filepath.Join(dvmRoot, "config.toml"), []byte(cfgText), 0644); err != nil {
		t.Fatal(err)
	}
	fr := &fakeRegistry{resolveRV: &registry.RuntimeVersion{Version: "21.0.10"}}
	svc := New(system.NewPathsResolver(fakeHome{dir: home}), nil, nil).WithRegistry(fr)

	attempts := 0
	svc.installerFactory = func(_ system.DvmPaths, _ registry.Client) installer.Installer {
		attempts++
		return &fakeInstaller{fail: attempts == 1} // 第一次（镜像）失败，第二次（官方）成功
	}

	var lines []string
	res, err := svc.Install(context.Background(), "jdk", "21.0.10", func(s string) { lines = append(lines, s) })
	if err != nil {
		t.Fatalf("镜像失败后应回退官方源成功，实际报错: %v", err)
	}
	if attempts != 2 {
		t.Errorf("installer 调用次数 = %d, want 2（镜像一次 + 官方一次）", attempts)
	}
	if res.Resolved != "21.0.10" {
		t.Errorf("Resolved = %q", res.Resolved)
	}
	joined := strings.Join(lines, "\n")
	if !strings.Contains(joined, "改用官方源重试") {
		t.Errorf("进度里应提示回退官方源:\n%s", joined)
	}
	// 回退只在内存里改配置，不得把用户选的镜像从 config.toml 抹掉
	raw, _ := os.ReadFile(filepath.Join(dvmRoot, "config.toml"))
	if !strings.Contains(string(raw), "tuna") {
		t.Errorf("config.toml 不应被回退逻辑改写:\n%s", raw)
	}
}

func TestInstall_NoMirrorNoFallback(t *testing.T) {
	fr := &fakeRegistry{resolveRV: &registry.RuntimeVersion{Version: "3.9.16"}}
	svc := newSandbox(t, nil, "").WithRegistry(fr)

	attempts := 0
	svc.installerFactory = func(_ system.DvmPaths, _ registry.Client) installer.Installer {
		attempts++
		return &fakeInstaller{fail: true}
	}
	_, err := svc.Install(context.Background(), "maven", "3", nil)
	if err == nil {
		t.Fatal("期望安装失败")
	}
	if attempts != 1 {
		t.Errorf("未配置镜像时不应重试，installer 调用次数 = %d", attempts)
	}
}
