package cli

import (
	"reflect"
	"testing"
)

func TestGroupCmd_HasSubcommands(t *testing.T) {
	g := findCmd("group")
	if g == nil {
		t.Fatal("未找到 group 命令组")
	}
	for _, use := range []string{"list", "create", "save", "use", "remove"} {
		if findCmdIn(g, use) == nil {
			t.Errorf("group 缺少子命令: %s", use)
		}
	}
}

func TestProjectCmd_HasSubcommands(t *testing.T) {
	p := findCmd("project")
	if p == nil {
		t.Fatal("未找到 project 命令组")
	}
	for _, use := range []string{"add", "save", "list", "use", "remove", "bind", "unbind", "init", "show"} {
		if findCmdIn(p, use) == nil {
			t.Errorf("project 缺少子命令: %s", use)
		}
	}
}

func TestParseToolSpecs(t *testing.T) {
	got, err := parseToolSpecs([]string{"node@22", "jdk@21", "node@18"})
	if err != nil {
		t.Fatalf("parseToolSpecs 失败: %v", err)
	}
	want := map[string]string{"node": "18", "jdk": "21"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("parseToolSpecs = %v, want %v", got, want)
	}
	if _, err := parseToolSpecs(nil); err == nil {
		t.Error("空参数应报错")
	}
	if _, err := parseToolSpecs([]string{"node"}); err == nil {
		t.Error("缺少 @version 应报错")
	}
}

func TestFormatToolSpecs(t *testing.T) {
	got := formatToolSpecs(map[string]string{"node": "22", "jdk": "21"})
	if got != "jdk@21 node@22" {
		t.Errorf("formatToolSpecs = %q, want %q", got, "jdk@21 node@22")
	}
}
