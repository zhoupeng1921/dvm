package registry

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// projectRegistryDir 返回项目仓库根下的 registry/ 目录（本文件在 internal/registry，所以上两级）。
func projectRegistryDir(t *testing.T) string {
	t.Helper()
	_, thisFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("无法定位当前测试文件路径")
	}
	// thisFile = .../DVM/internal/registry/schema_yaml_providers_test.go → 向上两级到仓库根
	return filepath.Clean(filepath.Join(filepath.Dir(thisFile), "..", "..", "registry"))
}

// TestRegistryDir_HasAllSevenProviders 验证 5 份 YAML 文件都存在。
func TestRegistryDir_HasAllProviders(t *testing.T) {
	dir := projectRegistryDir(t)
	cases := []string{"jdk.yaml", "maven.yaml", "go.yaml", "python.yaml", "node.yaml", "php.yaml", "pip.yaml", "uv.yaml"}
	for _, name := range cases {
		abs := filepath.Join(dir, name)
		if _, err := os.Stat(abs); err != nil {
			t.Errorf("缺少 provider 文件: %s", abs)
		}
	}
}

// TestRegistryYAMLs_ParseAndFlattenWindows 对 5 份 YAML 执行 ParseProviderYAML 后
// 再执行 FlattenProvider(platform=windows-x64)，确保至少有 1 条有效 RuntimeVersion，
// 且 URL、Archive、Bin 非空。这保证 Windows 用户 `dvm install xxx@<ver>` 能命中。
func TestRegistryYAMLs_ParseAndFlattenWindows(t *testing.T) {
	dir := projectRegistryDir(t)
	cases := []struct {
		file string
		tool string
	}{
		{"jdk.yaml", "jdk"},
		{"maven.yaml", "maven"},
		{"go.yaml", "go"},
		{"python.yaml", "python"},
		{"node.yaml", "node"},
		{"php.yaml", "php"},
		{"pip.yaml", "pip"},
		{"uv.yaml", "uv"},
	}
	for _, tc := range cases {
		t.Run(tc.file, func(t *testing.T) {
			abs := filepath.Join(dir, tc.file)
			data, err := os.ReadFile(abs)
			if err != nil {
				t.Fatalf("读取失败: %v", err)
			}
			doc, err := ParseProviderYAML(bytes.NewReader(data))
			if err != nil {
				t.Fatalf("ParseProviderYAML 失败: %v", err)
			}
			if doc.Name != tc.tool {
				t.Errorf("name 字段错: got %q, want %q", doc.Name, tc.tool)
			}
			if len(doc.Versions) == 0 {
				t.Fatalf("没有任何 version 条目")
			}
			items := FlattenProvider(doc, tc.tool, "windows-x64", abs)
			if len(items) == 0 {
				t.Fatalf("windows-x64 没有任何可安装条目（versions keys=%v）", docVersionKeys(doc))
			}
			for _, it := range items {
				if it.Tool != tc.tool {
					t.Errorf("Tool 错: %+v", it)
				}
				if it.Version == "" {
					t.Errorf("Version 空: %+v", it)
				}
				if it.URL == "" {
					t.Errorf("URL 空: %+v", it)
				}
				if it.Archive == "" {
					t.Errorf("Archive 空: %+v", it)
				}
				// pip 的 wheel 只有 pip/ 包、没有可执行入口，Bin 允许留空（installer 自动扫描兜底）。
				if tc.file != "pip.yaml" && len(it.Bin) == 0 {
					t.Errorf("Bin 列表为空 (version=%s)", it.Version)
				}
			}
		})
	}
}

// TestRegistryYAMLs_NoLocalhostOrFileURL 确保 provider 中没有 file://、localhost
// 或 127.0.0.1 这类明显不应出现在公共 provider 里的地址。
func TestRegistryYAMLs_NoLocalhostOrFileURL(t *testing.T) {
	dir := projectRegistryDir(t)
	cases := []string{"jdk.yaml", "maven.yaml", "go.yaml", "python.yaml", "node.yaml", "php.yaml", "pip.yaml", "uv.yaml"}
	for _, name := range cases {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatalf("读取 %s 失败: %v", name, err)
		}
		doc, err := ParseProviderYAML(bytes.NewReader(data))
		if err != nil {
			t.Fatalf("解析 %s 失败: %v", name, err)
		}
		items := append(append(
			FlattenProvider(doc, doc.Name, "windows-x64", name),
			FlattenProvider(doc, doc.Name, "linux-x64", name)...),
			FlattenProvider(doc, doc.Name, "darwin-x64", name)...)
		for _, it := range items {
			if containsAny(it.URL, "file://", "localhost", "127.0.0.1") {
				t.Errorf("%s 版本 %s URL 含本地占位: %s", name, it.Version, it.URL)
			}
			if !hasScheme(it.URL) {
				t.Errorf("%s 版本 %s URL 缺少 http(s) 前缀: %s", name, it.Version, it.URL)
			}
		}
	}
}

// ------------------------ small helpers ------------------------

func docVersionKeys(doc *ProviderDoc) []string {
	if doc == nil {
		return nil
	}
	out := make([]string, 0, len(doc.Versions))
	for k := range doc.Versions {
		out = append(out, k)
	}
	return out
}

func containsAny(s string, needles ...string) bool {
	for _, n := range needles {
		if len(n) > 0 && strings.Index(s, n) >= 0 {
			return true
		}
	}
	return false
}

func hasScheme(u string) bool {
	return strings.HasPrefix(u, "http://") || strings.HasPrefix(u, "https://")
}
