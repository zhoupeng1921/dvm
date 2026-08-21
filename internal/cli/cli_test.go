package cli

import (
	"bytes"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

// findCmd 在 root 树中查找指定 use 名称的命令。
func findCmd(use string) *cobra.Command {
	return findCmdIn(rootCmd, use)
}

func findCmdIn(root *cobra.Command, use string) *cobra.Command {
	for _, c := range root.Commands() {
		if c.Use == use {
			return c
		}
	}
	return nil
}

func TestVersionCmd_PrintsVersion(t *testing.T) {
	// 通过 ldflags 注入路径未触发时使用默认值，临时覆盖以断言。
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

func TestRootCmd_HasSubcommands(t *testing.T) {
	cases := []string{"version", "init", "doctor"}
	for _, use := range cases {
		if findCmd(use) == nil {
			t.Errorf("root 缺少子命令: %s", use)
		}
	}
}

func TestRootCmd_DefaultRunsHelp(t *testing.T) {
	// 不带子命令时应返回 nil（执行 Help）。
	if err := rootCmd.RunE(rootCmd, nil); err != nil {
		t.Errorf("rootCmd 默认 RunE 返回错误: %v", err)
	}
}
