package cli

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"gitee.com/zhoushouyi/dvm/internal/installer"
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

func TestVersionCmd_IncludesBuildInfo(t *testing.T) {
	origC, origT := GitCommit, BuildTime
	GitCommit, BuildTime = "abc1234", "2026-12-30T08:00:00Z"
	defer func() { GitCommit, BuildTime = origC, origT }()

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
	if !strings.Contains(got, "commit abc1234") || !strings.Contains(got, "built 2026-12-30T08:00:00Z") {
		t.Errorf("输出 %q 未包含 commit/built 信息", got)
	}
}

func TestVersionCmd_PrintsVersion(t *testing.T) {
	orig := Version
	Version = "v0.2.0"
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
	want := "DVM v0.2.0"
	if !strings.Contains(got, want) {
		t.Errorf("输出 %q 未包含 %q", got, want)
	}
}

func TestRootCmd_HasAllSubcommands(t *testing.T) {
	cases := []string{"version", "init", "doctor", "list", "use", "current", "install", "uninstall", "registry", "shim", "env", "update", "self-update", "group", "project"}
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
	printRuntimes(&buf, nil, nil)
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
	printRuntimes(&buf, items, map[string]string{})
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
	printRuntimes(&buf, items, map[string]string{"jdk": "21"})
	got := buf.String()
	if strings.Contains(got, "├──") {
		t.Errorf("单版本不应有 ├── 分支, 输出: %q", got)
	}
	if !strings.Contains(got, "└──21") {
		t.Errorf("单版本应有 └──21, 输出: %q", got)
	}
}


func TestPrintRuntimes_MarksActiveVersion(t *testing.T) {
	items := []runtime.Runtime{
		{Tool: "jdk", Version: "17", DirName: "17", Path: "/x/jdk/17"},
		{Tool: "jdk", Version: "21", DirName: "21", Path: "/x/jdk/21"},
		{Tool: "go", Version: "1.24.3", DirName: "1.24.3", Path: "/x/go/1.24.3"}, // 未激活工具
	}
	active := map[string]string{"jdk": "21"}
	var buf bytes.Buffer
	printRuntimes(&buf, items, active)
	got := buf.String()

	if !strings.Contains(got, "└──21 *") {
		t.Errorf("激活版本应标记为 '└──21 *', 输出: %q", got)
	}
	if strings.Contains(got, "17 *") {
		t.Errorf("未激活版本不应带 '*' 标记, 输出: %q", got)
	}
	if !strings.Contains(got, "1.24.3") || strings.Contains(got, "1.24.3 *") {
		t.Errorf("未激活工具版本不应带 '*' 标记, 输出: %q", got)
	}
	if !strings.Contains(got, "* = currently in use (dvm use)") {
		t.Errorf("有标记时应打印说明 'currently in use', 输出: %q", got)
	}
}

func TestPrintRuntimes_NoMarkLegendWhenNothingActive(t *testing.T) {
	items := []runtime.Runtime{
		{Tool: "jdk", Version: "17", DirName: "17", Path: "/x/jdk/17"},
	}
	var buf bytes.Buffer
	printRuntimes(&buf, items, map[string]string{})
	got := buf.String()
	if strings.Contains(got, "currently in use") {
		t.Errorf("无激活版本时不应打印 '*' 说明, 输出: %q", got)
	}
}
func TestUpdateCmd_HasForceFlag(t *testing.T) {
	uc := findCmd("update")
	if uc == nil {
		t.Fatal("未找到 update 命令")
	}
	ff := uc.Flags().Lookup("force")
	if ff == nil {
		t.Fatal("update 命令应有 --force flag")
	}
	if sf := uc.Flags().ShorthandLookup("f"); sf == nil {
		t.Error("update --force 应有短名称 -f")
	}
	cf := uc.Flags().Lookup("check")
	if cf == nil {
		t.Fatal("update 命令应有 --check flag")
	}
	if sf := uc.Flags().ShorthandLookup("c"); sf == nil {
		t.Error("update --check 应有短名称 -c")
	}
}

// TestUpdateCheck_ExitCodeSentinel 验证：
//  1. ErrHasUpgrades 哨兵可被 errors.Is 匹配，空 Error 消息不打印到 stderr；
//  2. 模拟 runUpdateCheck 的返回逻辑：有可升级项时应当返回 ErrHasUpgrades 哨兵（exitcode=1），
//     全部最新时返回 nil（exitcode=0）。
func TestUpdateCheck_ExitCodeSentinel(t *testing.T) {
	if ErrHasUpgrades == nil {
		t.Fatal("ErrHasUpgrades 哨兵未定义")
	}
	if errors.Is(fmt.Errorf("wrapped: %w", ErrHasUpgrades), ErrHasUpgrades) != true {
		t.Error("ErrHasUpgrades 应能被 errors.Is 匹配（支持包装）")
	}
	if ErrHasUpgrades.Error() != "" {
		t.Errorf("ErrHasUpgrades.Error() 应为空串（被 Execute 吞掉不打印）, got %q", ErrHasUpgrades.Error())
	}

	// 模拟 runUpdateCheck 的两种返回分支：rows == 0 → nil，rows > 0 → ErrHasUpgrades。
	if got := simulateRunUpdateCheckReturn(0); got != nil {
		t.Errorf("0 行可升级应返回 nil, got=%v", got)
	}
	if got := simulateRunUpdateCheckReturn(2); !errors.Is(got, ErrHasUpgrades) {
		t.Errorf("N 行可升级应返回 ErrHasUpgrades 哨兵, got=%v", got)
	}
}

// simulateRunUpdateCheckReturn 复刻 runUpdateCheck 底部的 rows 数量 → 返回 err 逻辑，用于退出码分支断言。
func simulateRunUpdateCheckReturn(rows int) error {
	if rows == 0 {
		return nil
	}
	return ErrHasUpgrades
}

// -----------------------------------------------------------------------
// Phase 6: clean + prune 命令注册/参数/哨兵断言
// -----------------------------------------------------------------------

func TestRootCmd_HasCleanPrune(t *testing.T) {
	for _, use := range []string{"clean", "prune"} {
		if findCmd(use) == nil {
			t.Errorf("root 缺少子命令: %s", use)
		}
	}
}

func TestCleanCmd_HasSubcommandsAndForce(t *testing.T) {
	cc := findCmd("clean")
	if cc == nil {
		t.Fatal("未找到 clean 命令组")
	}
	for _, sub := range []string{"cache", "shims", "binmap", "all"} {
		s := findCmdIn(cc, sub)
		if s == nil {
			t.Fatalf("clean 缺少子命令: %s", sub)
		}
		if ff := s.Flags().Lookup("force"); ff == nil {
			t.Errorf("clean %s 应有 --force flag", sub)
		}
		if sf := s.Flags().ShorthandLookup("f"); sf == nil {
			t.Errorf("clean %s --force 应有短名 -f", sub)
		}
	}
}

func TestCleanCmd_NothingCleanedSentinel(t *testing.T) {
	if ErrNothingCleaned == nil {
		t.Fatal("ErrNothingCleaned 哨兵未定义")
	}
	if ErrNothingCleaned.Error() != "" {
		t.Errorf("ErrNothingCleaned.Error() 应为空串（不被 Execute 打印）, got=%q", ErrNothingCleaned.Error())
	}
}

// TestCleanCache_DryRun_NoArgs 保证 `dvm clean cache` 能执行（无 force 应是 dry-run）。
// 用 t.Setenv 临时设置 HOME/USERPROFILE 到 t.TempDir 隔离，不修改真实环境。
func TestCleanCache_DryRun_NoArgs(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)
	var buf bytes.Buffer
	cmd, _, err := rootCmd.Find([]string{"clean", "cache"})
	if err != nil {
		t.Fatalf("Find clean cache 错误: %v", err)
	}
	cmd.SetOut(&buf)
	// RunE 不接受 nil args；这里用空切片。即使 cache/ 下没文件，报告也应含 DRY-RUN + (nothing to do)。
	_ = cmd.RunE(cmd, []string{})
	got := buf.String()
	if !strings.Contains(got, "DRY-RUN") {
		t.Errorf("dry-run 应包含 'DRY-RUN', got=%q", got)
	}
	if strings.Contains(got, "APPLIED") {
		t.Errorf("dry-run 不应包含 APPLIED, got=%q", got)
	}
}

func TestPruneCmd_Flags(t *testing.T) {
	pc := findCmd("prune")
	if pc == nil {
		t.Fatal("未找到 prune 命令")
	}
	want := []struct {
		name  string
		short string
	}{
		{"all", "a"},
		{"keep", "k"},
		{"force", "f"},
	}
	for _, w := range want {
		f := pc.Flags().Lookup(w.name)
		if f == nil {
			t.Errorf("prune 应有 --%s", w.name)
			continue
		}
		if pc.Flags().ShorthandLookup(w.short) == nil {
			t.Errorf("prune --%s 应有短名 -%s", w.name, w.short)
		}
	}
}

// TestPruneCmd_ArgsValidation 断言 Args 分支。
func TestPruneCmd_ArgsValidation(t *testing.T) {
	pc := findCmd("prune")
	if pc == nil {
		t.Fatal("未找到 prune")
	}
	pc.SetArgs([]string{})
	// 模拟 args=[] 且 all=false：应报错"必须 --all"
	_ = pc.ParseFlags(nil)
	allFlag := pc.Flags().Lookup("all")
	allFlag.Value.Set("false")
	if err := pc.Args(pc, []string{}); err == nil {
		t.Error("无参且 --all=false 应返回参数错误")
	}
	// 模拟同时给 <tool> + --all：冲突。
	allFlag.Value.Set("true")
	if err := pc.Args(pc, []string{"jdk"}); err == nil {
		t.Error("同时指定 tool 与 --all 应报错冲突")
	}
	// 2+ 参数：报错。
	allFlag.Value.Set("false")
	if err := pc.Args(pc, []string{"jdk", "python"}); err == nil {
		t.Error("2+ 参数应报错")
	}
	// 仅 <tool>：合法。
	if err := pc.Args(pc, []string{"jdk"}); err != nil {
		t.Errorf("仅 <tool> 应合法, err=%v", err)
	}
	// --all：合法。
	allFlag.Value.Set("true")
	if err := pc.Args(pc, []string{}); err != nil {
		t.Errorf("仅 --all 应合法, err=%v", err)
	}
}

// TestPrune_RenderPlan_Smoke 直接对 renderPrunePlan 做 smoke：输出含 removed + kept + applied mode。
func TestPrune_RenderPlan_Smoke(t *testing.T) {
	plan := &installer.PrunePlan{
		Removed: []installer.PruneVersion{
			{Tool: "jdk", Version: "11"},
		},
		Kept: []installer.PruneVersion{
			{Tool: "jdk", Version: "17", Reason: "kept-latest"},
			{Tool: "jdk", Version: "21", Reason: "active protected"},
		},
	}
	var buf bytes.Buffer
	renderPrunePlan(&buf, plan, true)
	got := buf.String()
	for _, w := range []string{"APPLIED", "REMOVED", "jdk@11", "KEPT", "active protected", "kept-latest", "Summary: removed=1  kept=2"} {
		if !strings.Contains(got, w) {
			t.Errorf("报告应包含 %q, 输出: %q", w, got)
		}
	}
}

// TestVersionLess_Smoke 基本的版本排序烟测。
func TestVersionLess_Smoke(t *testing.T) {
	if !versionLess("11", "17") {
		t.Error("11 < 17 应成立")
	}
	if !versionLess("2.9", "2.10") {
		t.Error("2.9 < 2.10 应成立（数字序）")
	}
	if versionLess("21", "11") {
		t.Error("21 < 11 不应成立")
	}
}
