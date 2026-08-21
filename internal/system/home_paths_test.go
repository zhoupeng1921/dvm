package system

import (
	"path/filepath"
	"testing"
)

// fakeHomeResolver 是 HomeResolver 的测试替身。
type fakeHomeResolver struct {
	home string
	err  error
}

func (f *fakeHomeResolver) HomeDir() (string, error) {
	if f.err != nil {
		return "", f.err
	}
	return f.home, nil
}

func TestOSHomeResolver_HomeDirReturnsClean(t *testing.T) {
	r := NewOSHomeResolver()
	// 真实环境下应返回非空主目录。
	got, err := r.HomeDir()
	if err != nil {
		t.Fatalf("HomeDir() 错误: %v", err)
	}
	if got == "" {
		t.Error("HomeDir() 返回空字符串")
	}
	// 路径应已规范化（无多余分隔符）。
	if got != filepath.Clean(got) {
		t.Errorf("HomeDir() 未规范化: %q", got)
	}
}

func TestHomePathsResolver_Paths(t *testing.T) {
	// 期望值使用 filepath.Join 构造以匹配当前平台分隔符。
	tests := []struct {
		name string
		home string
	}{
		{"unix", "/home/user"},
		{"windows", `C:\Users\user`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := NewPathsResolver(&fakeHomeResolver{home: tt.home})
			p, err := r.Paths()
			if err != nil {
				t.Fatalf("Paths() 错误: %v", err)
			}
			wantRoot := filepath.Join(tt.home, ".dvm")
		wantRuntimes := filepath.Join(wantRoot, "runtimes")
		wantShims := filepath.Join(wantRoot, "shims")
		wantCache := filepath.Join(wantRoot, "cache")
		wantCfg := filepath.Join(wantRoot, "config.toml")
		wantState := filepath.Join(wantRoot, "state.json")
		wantBinMap := filepath.Join(wantRoot, "binmap.json")
		if p.Root != wantRoot {
			t.Errorf("Root = %q, want %q", p.Root, wantRoot)
		}
		if p.Runtimes != wantRuntimes {
			t.Errorf("Runtimes = %q, want %q", p.Runtimes, wantRuntimes)
		}
		if p.Shims != wantShims {
			t.Errorf("Shims = %q, want %q", p.Shims, wantShims)
		}
		if p.Cache != wantCache {
			t.Errorf("Cache = %q, want %q", p.Cache, wantCache)
		}
		if p.ConfigFile != wantCfg {
			t.Errorf("ConfigFile = %q, want %q", p.ConfigFile, wantCfg)
		}
		if p.StateFile != wantState {
			t.Errorf("StateFile = %q, want %q", p.StateFile, wantState)
		}
		if p.BinMapFile != wantBinMap {
			t.Errorf("BinMapFile = %q, want %q", p.BinMapFile, wantBinMap)
		}
		// RuntimePath 方法应返回 runtimes/<tool>/<version>。
		wantRuntimePath := filepath.Join(wantRuntimes, "jdk", "21")
		if got := p.RuntimePath("jdk", "21"); got != wantRuntimePath {
			t.Errorf("RuntimePath(jdk,21) = %q, want %q", got, wantRuntimePath)
		}
			// 子目录均应位于 Root 之下。
			if filepath.Dir(p.Runtimes) != p.Root {
				t.Errorf("Runtimes 父目录 %q != Root %q", filepath.Dir(p.Runtimes), p.Root)
			}
			if filepath.Dir(p.Shims) != p.Root {
				t.Errorf("Shims 父目录 %q != Root %q", filepath.Dir(p.Shims), p.Root)
			}
			if filepath.Dir(p.Cache) != p.Root {
				t.Errorf("Cache 父目录 %q != Root %q", filepath.Dir(p.Cache), p.Root)
			}
			if filepath.Dir(p.ConfigFile) != p.Root {
				t.Errorf("ConfigFile 父目录 %q != Root %q", filepath.Dir(p.ConfigFile), p.Root)
			}
		})
	}
}

func TestHomePathsResolver_HomeError(t *testing.T) {
	r := NewPathsResolver(&fakeHomeResolver{err: errSentinel})
	if _, err := r.Paths(); err != errSentinel {
		t.Errorf("Paths() 错误 = %v, want %v", err, errSentinel)
	}
}
