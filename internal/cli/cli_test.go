package cli

import (
	"bytes"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"gitee.com/zhoushouyi/dvm/internal/runtime"
)

// findCmd 在 root 树中查找指定 use 名称的命令。
// Use 字段可能形如 "use tool@version"，比较时仅取第一个空格前的命令名。
func findCmd(use string) *cobra.Command {
	return findCmdIn(rootCmd, use)
}

func findCmdIn(root *cobra.Command, use string) *cobra.Command {
	for _, c := range root.Commands() {
		name := c.Name()
		if name == use {
			return c
		}
	}
	return nil
}

func TestVersionCmd_PrintsVersion(t *testing.T) {
	orig := Version
	Version = "v0.1.0"
	defer func() { Version = orig }()

	var buf bytes.Buffer
	c := findCmd("version")
	if c == nil {
		t.Fatal("未找到 version 命令")
	}
	c.SetOut(&buf)
	if err := c.RunE(c, nil); err != nil {
		t.Fatalf("RunE 失败: %v", err)
	}
	got := buf.String()
	want := "DVM v0.1.0"
	if !strings.Contains(got, want) {
		t.Errorf("输出 %q 未包含 %q", got, want)
	}
}

func TestRootCmd_HasAllSubcommands(t *testing.T) {
	cases := []string{"version", "init", "doctor", "list", "use", "current", "install", "uninstall", "registry", "shim", "env"}
	for _, use := range cases {
		if findCmd(use) == nil {
			t.Errorf("root 缺少子命令: %s", use)
		}
	}
}

func TestRegistryCmd_HasSubcommands(t *testing.T) {
	reg := findCmd("registry")
	if reg == nil {
		t.Fatal("未找到 registry 命令组")
	}
	cases := []string{"set", "get", "list"}
	for _, use := range cases {
		if findCmdIn(reg, use) == nil {
			t.Errorf("registry 缺少子命令: %s", use)
		}
	}
}

func TestShimCmd_HasSubcommands(t *testing.T) {
	sc := findCmd("shim")
	if sc == nil {
		t.Fatal("未找到 shim 命令组")
	}
	cases := []string{"list", "remove"}
	for _, use := range cases {
		if findCmdIn(sc, use) == nil {
			t.Errorf("shim 缺少子命令: %s", use)
		}
	}
}

func TestPathSnippetForShell(t *testing.T) {
	shimsDir := "/home/user/.dvm/shims"
	tests := []struct {
		name     string
		shell    string
		contains string
		wantErr  bool
	}{
		{"bash", "bash", `export PATH="` + shimsDir + `:$PATH"`, false},
		{"zsh", "zsh", `export PATH="` + shimsDir + `:$PATH"`, false},
		{"powershell", "powershell", "$env:PATH =", false},
		{"empty", "", "", true},
		{"unsupported", "fish", "", true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := pathSnippetForShell(tc.shell, shimsDir)
			if tc.wantErr {
				if err == nil {
					t.Errorf("pathSnippetForShell(%q) 期望错误，但返回 %q", tc.shell, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("pathSnippetForShell(%q) 错误: %v", tc.shell, err)
			}
			if !strings.Contains(got, tc.contains) {
				t.Errorf("pathSnippetForShell(%q) = %q, 未包含 %q", tc.shell, got, tc.contains)
			}
		})
	}
}

func TestJoinVersions(t *testing.T) {
	tests := []struct {
		name     string
		versions []string
		want     string
	}{
		{"empty", nil, ""},
		{"single", []string{"21"}, "21"},
		{"multiple", []string{"17", "21", "3.12"}, "17, 21, 3.12"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := joinVersions(tc.versions); got != tc.want {
				t.Errorf("joinVersions(%v) = %q, want %q", tc.versions, got, tc.want)
			}
		})
	}
}

func TestPrintInstallProgress(t *testing.T) {
	var buf bytes.Buffer
	printInstallProgress(&buf, "test %s", "arg")
	got := buf.String()
	if !strings.Contains(got, "test arg") {
		t.Errorf("printInstallProgress 输出 %q 未包含 'test arg'", got)
	}
	if !strings.HasSuffix(got, "\n") {
		t.Errorf("printInstallProgress 应以换行结尾, 输出: %q", got)
	}
}

func TestRootCmd_DefaultRunsHelp(t *testing.T) {
	// 不带子命令时应返回 nil（执行 Help）。
	if err := rootCmd.RunE(rootCmd, nil); err != nil {
		t.Errorf("rootCmd 默认 RunE 返回错误: %v", err)
	}
}

func TestPrintRuntimes_Empty(t *testing.T) {
	var buf bytes.Buffer
	printRuntimes(&buf, nil)
	got := buf.String()
	if !strings.Contains(got, "No runtimes installed.") {
		t.Errorf("空列表应提示 No runtimes installed., 输出: %q", got)
	}
}

func TestPrintRuntimes_TreeFormat(t *testing.T) {
	items := []runtime.Runtime{
		{Tool: "jdk", Version: "17", Path: "/x/jdk/17"},
		{Tool: "jdk", Version: "21", Path: "/x/jdk/21"},
		{Tool: "python", Version: "3.12", Path: "/x/python/3.12"},
	}
	var buf bytes.Buffer
	printRuntimes(&buf, items)
	got := buf.String()

	// 校验关键字段。
	if !strings.Contains(got, "Installed:") {
		t.Errorf("输出应包含 'Installed:', 实际: %q", got)
	}
	if !strings.Contains(got, "jdk") {
		t.Errorf("输出应包含 'jdk', 实际: %q", got)
	}
	if !strings.Contains(got, "python") {
		t.Errorf("输出应包含 'python', 实际: %q", got)
	}
	if !strings.Contains(got, "├──17") {
		t.Errorf("输出应包含 '├──17' (非末项), 实际: %q", got)
	}
	if !strings.Contains(got, "└──21") {
		t.Errorf("输出应包含 '└──21' (末项), 实际: %q", got)
	}
	// 工具应按字母序：jdk 在 python 之前。
	jdkIdx := strings.Index(got, "jdk")
	pyIdx := strings.Index(got, "python")
	if jdkIdx < 0 || pyIdx < 0 || jdkIdx > pyIdx {
		t.Errorf("jdk 应出现在 python 之前, jdkIdx=%d pyIdx=%d", jdkIdx, pyIdx)
	}
	// 版本应按字母序：17 在 21 之前。
	idx17 := strings.Index(got, "17")
	idx21 := strings.Index(got, "21")
	if idx17 < 0 || idx21 < 0 || idx17 > idx21 {
		t.Errorf("版本 17 应出现在 21 之前, 17Idx=%d 21Idx=%d", idx17, idx21)
	}
}

func TestPrintRuntimes_SingleVersionNoMiddleBranch(t *testing.T) {
	// 仅一个版本时应使用 └── 而非 ├──。
	items := []runtime.Runtime{
		{Tool: "jdk", Version: "21", Path: "/x/jdk/21"},
	}
	var buf bytes.Buffer
	printRuntimes(&buf, items)
	got := buf.String()
	if strings.Contains(got, "├──") {
		t.Errorf("单版本不应有 ├── 分支, 输出: %q", got)
	}
	if !strings.Contains(got, "└──21") {
		t.Errorf("单版本应有 └──21, 输出: %q", got)
	}
}
