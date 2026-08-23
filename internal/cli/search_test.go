package cli

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"gitee.com/zhoushouyi/dvm/internal/registry"
	"gitee.com/zhoushouyi/dvm/internal/state"
	"gitee.com/zhoushouyi/dvm/internal/system"
)

func TestSearchCmd_Registered(t *testing.T) {
	sc := findCmd("search")
	if sc == nil {
		t.Fatal("root 缺少 search 子命令")
	}
	if sc.Flags().Lookup("install") == nil {
		t.Fatal("search 缺少 --install flag")
	}
}

// searchTestEnv 构造一个隔离的 fake home + 本地 provider 目录，避免触碰真实 ~/.dvm。
type searchTestEnv struct {
	home      string
	paths     system.DvmPaths
	resolver  system.PathsResolver
	regClient registry.Client
}

// newSearchTestEnv 创建含 jdk provider（17.0.12 / 21.0.8 / 23.0.1）的测试环境。
// provider YAML 使用当前平台 key，保证 FlattenProvider 能解析出条目。
func newSearchTestEnv(t *testing.T) *searchTestEnv {
	t.Helper()
	tmp := t.TempDir()
	home := filepath.Join(tmp, "home")
	paths := newDvmPathsForTest(t, home)
	provDir := filepath.Join(tmp, "providers")
	if err := os.MkdirAll(provDir, 0755); err != nil {
		t.Fatalf("mkdir providers: %v", err)
	}
	key := registry.PlatformKey(runtime.GOOS, runtime.GOARCH)
	yaml := fmt.Sprintf(`name: jdk
versions:
  "17.0.12":
    platform:
      %s:
        url: https://example.org/jdk-17.0.12.zip
        archive: zip
  "21.0.8":
    platform:
      %s:
        url: https://example.org/jdk-21.0.8.zip
        archive: zip
  "23.0.1":
    platform:
      %s:
        url: https://example.org/jdk-23.0.1.zip
        archive: zip
`, key, key, key)
	if err := os.WriteFile(filepath.Join(provDir, "jdk.yaml"), []byte(yaml), 0644); err != nil {
		t.Fatalf("write provider: %v", err)
	}
	resolver := system.NewPathsResolver(&fakeHome{home: home})
	return &searchTestEnv{
		home:      home,
		paths:     paths,
		resolver:  resolver,
		regClient: registry.NewAggregatorClient(registry.NewLocalProviderDirBackend(provDir)),
	}
}

func (e *searchTestEnv) installVersion(t *testing.T, version string) {
	t.Helper()
	dir := filepath.Join(e.paths.Runtimes, "jdk", version)
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatalf("mkdir runtime: %v", err)
	}
}

func (e *searchTestEnv) setActive(t *testing.T, version string) {
	t.Helper()
	if err := state.NewStore(e.paths.StateFile).Save(&state.State{Active: map[string]string{"jdk": version}}); err != nil {
		t.Fatalf("save state: %v", err)
	}
}

func TestExecuteSearch_Listing(t *testing.T) {
	env := newSearchTestEnv(t)
	env.installVersion(t, "17.0.12")
	env.installVersion(t, "21.0.8")
	env.setActive(t, "21.0.8")

	var buf bytes.Buffer
	err := executeSearch(&buf, context.Background(), env.resolver, env.paths, env.regClient,
		[]string{"jdk"}, strings.NewReader(""), false, 0)
	if err != nil {
		t.Fatalf("executeSearch err=%v", err)
	}
	out := buf.String()
	for _, want := range []string{
		"Available versions for jdk (3):",
		"VERSION", "STATUS", "SOURCE",
		"23.0.1", "available",
		"21.0.8", "installed*",
		"17.0.12", "installed",
		"Tip: add `-i`",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("输出缺少 %q:\n%s", want, out)
		}
	}
	// 顺序：新版在前（23.0.1 应出现在 21.0.8 之前）。
	if strings.Index(out, "23.0.1") > strings.Index(out, "21.0.8") {
		t.Errorf("版本未按降序排列:\n%s", out)
	}
}

func TestExecuteSearch_FilterPrefix(t *testing.T) {
	env := newSearchTestEnv(t)
	var buf bytes.Buffer
	err := executeSearch(&buf, context.Background(), env.resolver, env.paths, env.regClient,
		[]string{"jdk", "21"}, strings.NewReader(""), false, 0)
	if err != nil {
		t.Fatalf("err=%v", err)
	}
	out := buf.String()
	if !strings.Contains(out, "Available versions for jdk (1):") || !strings.Contains(out, "21.0.8") {
		t.Errorf("前缀过滤输出不对:\n%s", out)
	}
	if strings.Contains(out, "23.0.1") || strings.Contains(out, "17.0.12") {
		t.Errorf("前缀过滤应排除其它版本:\n%s", out)
	}
}

func TestExecuteSearch_Limit(t *testing.T) {
	env := newSearchTestEnv(t)
	var buf bytes.Buffer
	err := executeSearch(&buf, context.Background(), env.resolver, env.paths, env.regClient,
		[]string{"jdk"}, strings.NewReader(""), false, 2)
	if err != nil {
		t.Fatalf("err=%v", err)
	}
	out := buf.String()
	if !strings.Contains(out, "Available versions for jdk (2):") || !strings.Contains(out, "23.0.1") || !strings.Contains(out, "21.0.8") {
		t.Errorf("limit ????:\n%s", out)
	}
	if strings.Contains(out, "17.0.12") {
		t.Errorf("limit ??? 17.0.12:\n%s", out)
	}
}
func TestExecuteSearch_FilterMinVersion(t *testing.T) {
	env := newSearchTestEnv(t)
	var buf bytes.Buffer
	err := executeSearch(&buf, context.Background(), env.resolver, env.paths, env.regClient,
		[]string{"jdk", ">=21"}, strings.NewReader(""), false, 0)
	if err != nil {
		t.Fatalf("err=%v", err)
	}
	out := buf.String()
	if !strings.Contains(out, "Available versions for jdk (2):") || !strings.Contains(out, "23.0.1") || !strings.Contains(out, "21.0.8") {
		t.Errorf(">= ??????:\n%s", out)
	}
	if strings.Contains(out, "17.0.12") {
		t.Errorf(">= ????? 17.0.12:\n%s", out)
	}
}

func TestExecuteSearch_NoMatch(t *testing.T) {
	env := newSearchTestEnv(t)
	var buf bytes.Buffer
	err := executeSearch(&buf, context.Background(), env.resolver, env.paths, env.regClient,
		[]string{"jdk", "9"}, strings.NewReader(""), false, 0)
	if err != nil {
		t.Fatalf("err=%v", err)
	}
	if !strings.Contains(buf.String(), `No versions found for jdk matching "9".`) {
		t.Errorf("无匹配输出不对:\n%s", buf.String())
	}
}

func TestExecuteSearch_InstallSingle(t *testing.T) {
	env := newSearchTestEnv(t)
	called := ""
	orig := searchInstaller
	searchInstaller = func(_ context.Context, out io.Writer, _ system.PathsResolver, _ system.DvmPaths,
		_ registry.Client, tool, chosen string) error {
		called = tool + "@" + chosen
		fmt.Fprintf(out, "FAKE-INSTALL %s@%s\n", tool, chosen)
		return nil
	}
	defer func() { searchInstaller = orig }()

	var buf bytes.Buffer
	err := executeSearch(&buf, context.Background(), env.resolver, env.paths, env.regClient,
		[]string{"jdk", "21.0.8"}, strings.NewReader(""), true, 0)
	if err != nil {
		t.Fatalf("err=%v", err)
	}
	if called != "jdk@21.0.8" {
		t.Errorf("唯一匹配应直接安装, called=%q", called)
	}
	if !strings.Contains(buf.String(), "FAKE-INSTALL jdk@21.0.8") {
		t.Errorf("输出缺少安装调用:\n%s", buf.String())
	}
}

func TestExecuteSearch_InstallInteractive(t *testing.T) {
	env := newSearchTestEnv(t)
	called := ""
	orig := searchInstaller
	searchInstaller = func(_ context.Context, _ io.Writer, _ system.PathsResolver, _ system.DvmPaths,
		_ registry.Client, tool, chosen string) error {
		called = tool + "@" + chosen
		return nil
	}
	defer func() { searchInstaller = orig }()

	var buf bytes.Buffer
	// 前缀 "2" 匹配 23.0.1 与 21.0.8（降序 23.0.1, 21.0.8）；输入 2 → 21.0.8。
	err := executeSearch(&buf, context.Background(), env.resolver, env.paths, env.regClient,
		[]string{"jdk", "2"}, strings.NewReader("2\n"), true, 0)
	if err != nil {
		t.Fatalf("err=%v", err)
	}
	if called != "jdk@21.0.8" {
		t.Errorf("交互选择错误, called=%q", called)
	}
	if !strings.Contains(buf.String(), "Select a version to install") {
		t.Errorf("缺少交互提示:\n%s", buf.String())
	}
}

func TestExecuteSearch_InstallCancel(t *testing.T) {
	env := newSearchTestEnv(t)
	called := false
	orig := searchInstaller
	searchInstaller = func(_ context.Context, _ io.Writer, _ system.PathsResolver, _ system.DvmPaths,
		_ registry.Client, tool, chosen string) error {
		called = true
		return nil
	}
	defer func() { searchInstaller = orig }()

	var buf bytes.Buffer
	err := executeSearch(&buf, context.Background(), env.resolver, env.paths, env.regClient,
		[]string{"jdk"}, strings.NewReader("\n"), true, 0)
	if err != nil {
		t.Fatalf("err=%v", err)
	}
	if called {
		t.Error("空输入应取消安装")
	}
	if !strings.Contains(buf.String(), "Cancelled.") {
		t.Errorf("缺少取消提示:\n%s", buf.String())
	}
}

func TestExecuteSearchAll(t *testing.T) {
	env := newSearchTestEnv(t)
	var buf bytes.Buffer
	err := executeSearchAll(&buf, context.Background(), env.regClient)
	if err != nil {
		t.Fatalf("err=%v", err)
	}
	out := buf.String()
	for _, want := range []string{"Available tools:", "jdk", "3 version(s), latest=23.0.1"} {
		if !strings.Contains(out, want) {
			t.Errorf("输出缺少 %q:\n%s", want, out)
		}
	}
}

func TestChooseSearchVersion(t *testing.T) {
	versions := []string{"23.0.1", "21.0.8", "17.0.12"}
	t.Run("single auto pick", func(t *testing.T) {
		got, cancel, err := chooseSearchVersion(&bytes.Buffer{}, strings.NewReader(""), []string{"21.0.8"})
		if err != nil || cancel || got != "21.0.8" {
			t.Errorf("got=%q cancel=%v err=%v", got, cancel, err)
		}
	})
	t.Run("interactive valid", func(t *testing.T) {
		got, cancel, err := chooseSearchVersion(&bytes.Buffer{}, strings.NewReader("2\n"), versions)
		if err != nil || cancel || got != "21.0.8" {
			t.Errorf("got=%q cancel=%v err=%v", got, cancel, err)
		}
	})
	t.Run("empty cancels", func(t *testing.T) {
		_, cancel, err := chooseSearchVersion(&bytes.Buffer{}, strings.NewReader("\n"), versions)
		if err != nil || !cancel {
			t.Errorf("cancel=%v err=%v", cancel, err)
		}
	})
	t.Run("EOF cancels", func(t *testing.T) {
		_, cancel, err := chooseSearchVersion(&bytes.Buffer{}, strings.NewReader(""), versions)
		if err != nil || !cancel {
			t.Errorf("cancel=%v err=%v", cancel, err)
		}
	})
	t.Run("invalid number", func(t *testing.T) {
		_, _, err := chooseSearchVersion(&bytes.Buffer{}, strings.NewReader("abc\n"), versions)
		if err == nil {
			t.Error("非法输入应报错")
		}
	})
	t.Run("out of range", func(t *testing.T) {
		_, _, err := chooseSearchVersion(&bytes.Buffer{}, strings.NewReader("99\n"), versions)
		if err == nil {
			t.Error("越界序号应报错")
		}
	})
	t.Run("empty list errors", func(t *testing.T) {
		_, _, err := chooseSearchVersion(&bytes.Buffer{}, strings.NewReader(""), nil)
		if err == nil {
			t.Error("空列表应报错")
		}
	})
}

func TestMatchSearchVersion(t *testing.T) {
	cases := []struct {
		tool, want, version, query string
		wantMatch                  bool
	}{
		{"jdk", "jdk", "21.0.8", "", true},
		{"jdk", "JDK", "21.0.8", "", true},
		{"jdk", "node", "21.0.8", "", false},
		{"jdk", "jdk", "21.0.8", "21", true},
		{"jdk", "jdk", "21.0.8", "21.0", true},
		{"jdk", "jdk", "21.0.8", "2", true},
		{"jdk", "jdk", "21.0.8", "3", false},
		{"jdk", "jdk", "17.0.12", "21", false},
		{"jdk", "jdk", "21.0.8", "21.0.8", true},
	}
	for _, c := range cases {
		if got := matchSearchVersion(c.tool, c.want, c.version, c.query); got != c.wantMatch {
			t.Errorf("matchSearchVersion(%q,%q,%q,%q)=%v want %v", c.tool, c.want, c.version, c.query, got, c.wantMatch)
		}
	}
}

func TestSortVersionsDesc(t *testing.T) {
	in := []string{"21.0.8", "17.0.12", "21.0.10", "23.0.1"}
	sortVersionsDesc(in)
	want := []string{"23.0.1", "21.0.10", "21.0.8", "17.0.12"}
	for i := range want {
		if in[i] != want[i] {
			t.Fatalf("sortVersionsDesc=%v want %v", in, want)
		}
	}
}

func TestDedupVersions(t *testing.T) {
	in := []string{"21.0.8", "21.0.8", "17.0.12", "21.0.8"}
	got := dedupVersions(in)
	if len(got) != 2 || got[0] != "21.0.8" || got[1] != "17.0.12" {
		t.Errorf("dedupVersions=%v", got)
	}
}

func TestShortSource(t *testing.T) {
	cases := []struct {
		in, want string
	}{
		{"", "-"},
		{"jdk.yaml", "jdk.yaml"},
		{"C:\\providers\\jdk.yaml", "jdk.yaml"},
		{"/opt/providers/jdk.yaml", "jdk.yaml"},
		{"https://ex/providers/jdk.yaml", "https://ex/providers/jdk.yaml"},
	}
	for _, c := range cases {
		if got := shortSource(c.in); got != c.want {
			t.Errorf("shortSource(%q)=%q want %q", c.in, got, c.want)
		}
	}
}

func TestPrintSearchResults(t *testing.T) {
	var buf bytes.Buffer
	printSearchResults(&buf, "jdk", []string{"23.0.1", "21.0.8", "17.0.12"},
		map[string]string{"23.0.1": "jdk.yaml", "21.0.8": "jdk.yaml", "17.0.12": "jdk.yaml"},
		map[string]bool{"21.0.8": true, "17.0.12": true}, "21.0.8")
	out := buf.String()
	for _, want := range []string{
		"Available versions for jdk (3):",
		"VERSION", "STATUS", "SOURCE",
		"23.0.1", "available",
		"21.0.8", "installed*",
		"17.0.12", "installed",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("输出缺少 %q:\n%s", want, out)
		}
	}
}
