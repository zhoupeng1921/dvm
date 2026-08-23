package system

import (
	"os"
	"path/filepath"
	"testing"

	"gitee.com/zhoushouyi/dvm/internal/config"
)

// fakeLoader 是 config.Loader 的测试替身，记录调用。
type fakeLoader struct {
	savedFile string
	savedCfg  *config.Config
	loadErr   error
}

func (f *fakeLoader) Load(configFile string) (*config.Config, error) {
	return nil, f.loadErr
}

func (f *fakeLoader) Save(configFile string, cfg *config.Config) error {
	f.savedFile = configFile
	f.savedCfg = cfg
	return nil
}

func TestPathInitializer_Init(t *testing.T) {
	tmp := t.TempDir()
	home := &fakeHomeResolver{home: tmp}
	paths := NewPathsResolver(home)
	loader := &fakeLoader{}
	init := NewInitializer(paths, loader)

	if err := init.Init(); err != nil {
		t.Fatalf("Init() 第一次失败: %v", err)
	}

	p, _ := paths.Paths()

	// 校验四个目录均存在。
	for _, dir := range []string{p.Root, p.Runtimes, p.Shims, p.Cache, p.Registry} {
		info, err := os.Stat(dir)
		if err != nil {
			t.Errorf("目录未创建: %s: %v", dir, err)
			continue
		}
		if !info.IsDir() {
			t.Errorf("不是目录: %s", dir)
		}
	}

	// 校验 loader 被调用且目标为 ConfigFile。
	if loader.savedFile != p.ConfigFile {
		t.Errorf("loader.Save 收到文件 %q, want %q", loader.savedFile, p.ConfigFile)
	}
	if loader.savedCfg == nil {
		t.Error("loader.Save 未收到配置对象")
	} else if loader.savedCfg.Paths.Runtimes != "runtimes" {
		t.Errorf("loader.Save 收到 Runtimes = %q, want %q", loader.savedCfg.Paths.Runtimes, "runtimes")
	}

	// 校验幂等：再次 Init 不应报错。
	if err := init.Init(); err != nil {
		t.Fatalf("Init() 第二次失败（应幂等）: %v", err)
	}
}

func TestPathInitializer_InitHomeError(t *testing.T) {
	home := &fakeHomeResolver{err: errSentinel}
	paths := NewPathsResolver(home)
	init := NewInitializer(paths, &fakeLoader{})
	if err := init.Init(); err == nil {
		t.Fatal("Init() 期望返回错误，但返回 nil")
	}
}

func TestPathInitializer_PathsError(t *testing.T) {
	// 通过构造一个非法的 paths resolver 触发 Paths 错误：
	// 复用 fakeHomeResolver，err 为 nil 但 home 为空字符串不会触发错误，
	// 这里直接使用 home error 已覆盖路径解析失败场景。
	tmp := t.TempDir()
	home := &fakeHomeResolver{home: tmp}
	paths := NewPathsResolver(home)
	// 注入一个会失败的 loader：通过覆盖 Save 实现（这里我们直接测试 paths 路径解析 OK 但 loader 失败）。
	failingLoader := &failingFakeLoader{}
	init := NewInitializer(paths, failingLoader)
	if err := init.Init(); err == nil {
		t.Fatal("Init() 期望 loader 错误，但返回 nil")
	}
}

// failingFakeLoader 始终返回错误。
type failingFakeLoader struct{}

func (f *failingFakeLoader) Load(configFile string) (*config.Config, error) {
	return nil, errSentinel
}

func (f *failingFakeLoader) Save(configFile string, cfg *config.Config) error {
	// 创建目录但故意写配置失败：将 configFile 指向一个不可写的位置。
	return errSentinel
}

func TestPathInitializer_CreatesNestedDirs(t *testing.T) {
	// 校验当 home 是深嵌套临时目录时 Init 仍能创建 .dvm。
	tmp := t.TempDir()
	home := filepath.Join(tmp, "a", "b", "c")
	homeResolver := &fakeHomeResolver{home: home}
	paths := NewPathsResolver(homeResolver)
	loader := config.NewLoader()
	init := NewInitializer(paths, loader)

	if err := init.Init(); err != nil {
		t.Fatalf("Init() 失败: %v", err)
	}
	p, _ := paths.Paths()
	if _, err := os.Stat(p.Root); err != nil {
		t.Errorf("根目录未创建: %v", err)
	}
}
