package registry

import (
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// windowsOr 返回 Windows / 其它平台下的两套期望值。
func windowsOr(win, other string) string {
	if runtime.GOOS == "windows" {
		return win
	}
	return other
}

// TestFileURLToPath_Forms 覆盖 file:// URL 的常见形式。
func TestFileURLToPath_Forms(t *testing.T) {
	sep := string(filepath.Separator)
	cases := []struct {
		raw  string
		want string
	}{
		// Windows 标准 file URL（本 bug 的触发形式）。
		{"file:///G:/dvm-providers", windowsOr("G:"+sep+"dvm-providers", "/G:/dvm-providers")},
		// Unix 绝对路径。
		{"file:///opt/dvm/registry", windowsOr("opt"+sep+"dvm"+sep+"registry", "/opt/dvm/registry")},
		// UNC 共享：file://server/share → \\server\share。
		{"file://server/share/path", filepath.FromSlash("//server/share/path")},
	}
	if runtime.GOOS == "windows" {
		// 反斜杠非标准形式：url.Parse 失败，走兜底去前缀（仅 Windows 有语义）。
		cases = append(cases, struct{ raw, want string }{"file://C:\\dvm-providers", "C:" + sep + "dvm-providers"})
	}
	for _, c := range cases {
		if got := fileURLToPath(c.raw); got != c.want {
			t.Errorf("fileURLToPath(%q)=%q want %q", c.raw, got, c.want)
		}
	}
}

// TestFileURLToPath_WindowsDriveNotJoinedToBase 回归：file:///G:/... 曾被误拼到 baseDir
// （表现为读取 ~/.dvm/G:\dvm-providers 失败）。现在必须解析为绝对盘符路径。
func TestFileURLToPath_WindowsDriveNotJoinedToBase(t *testing.T) {
	base := t.TempDir()
	res := absPath(base, fileURLToPath("file:///G:/dvm-providers"))
	if !filepath.IsAbs(res) {
		t.Fatalf("盘符 file URL 结果应为绝对路径, got=%q", res)
	}
	if strings.HasPrefix(strings.ToLower(res), strings.ToLower(base)) {
		t.Fatalf("盘符 file URL 不应拼接到 baseDir, got=%q base=%q", res, base)
	}
	if runtime.GOOS == "windows" {
		want := "G:" + string(filepath.Separator) + "dvm-providers"
		if !strings.EqualFold(res, want) {
			t.Errorf("got=%q want=%q", res, want)
		}
	}
}
