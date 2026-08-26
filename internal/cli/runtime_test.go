package cli

import (
	"bytes"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

// runRuntimeTestCmd 用独立 cobra root 执行 <tool> 子命令，避免触碰真实 HOME/config。
func runRuntimeTestCmd(t *testing.T, args ...string) (string, error) {
	t.Helper()
	root := &cobra.Command{Use: "dvm"}
	for _, tool := range []string{"node", "go", "python", "rust", "php", "pip"} {
		root.AddCommand(newRuntimeCmd(tool))
	}
	root.SetArgs(args)
	var buf bytes.Buffer
	root.SetOut(&buf)
	root.SetErr(&buf)
	err := root.Execute()
	return buf.String(), err
}

func TestRuntimeCmd_MirrorListShowsTuna(t *testing.T) {
	out, err := runRuntimeTestCmd(t, "node", "mirror", "list")
	if err != nil {
		t.Fatalf("node mirror list: %v", err)
	}
	if !strings.Contains(out, "tuna") {
		t.Errorf("mirror list 应包含 tuna 预设，got:\n%s", out)
	}
	if !strings.Contains(out, "nodejs-release") {
		t.Errorf("mirror list 应显示 TUNA node 基地址，got:\n%s", out)
	}
}

func TestRuntimeCmd_PHPAndPipRegistered(t *testing.T) {
	for _, tool := range []string{"php", "pip"} {
		cmd := findCmd(tool)
		if cmd == nil {
			t.Fatalf("root 缺少 %s 命令组", tool)
		}
		if findCmdIn(cmd, "api") == nil || findCmdIn(cmd, "download") == nil || findCmdIn(cmd, "mirror") == nil {
			t.Errorf("%s 命令组应包含 api/download/mirror 子命令", tool)
		}
	}
}

func TestRuntimeCmd_PHPMirrorList(t *testing.T) {
	out, err := runRuntimeTestCmd(t, "php", "mirror", "list")
	if err != nil {
		t.Fatalf("php mirror list: %v", err)
	}
	if !strings.Contains(out, "windows") {
		t.Errorf("php mirror list 应包含 windows 预设, got:\n%s", out)
	}
}

func TestRuntimeCmd_PipMirrorList(t *testing.T) {
	out, err := runRuntimeTestCmd(t, "pip", "mirror", "list")
	if err != nil {
		t.Fatalf("pip mirror list: %v", err)
	}
	if !strings.Contains(out, "aliyun") || !strings.Contains(out, "tuna") {
		t.Errorf("pip mirror list 应包含 aliyun/tuna 预设, got:\n%s", out)
	}
}

func TestRuntimeCmd_UnknownToolRejected(t *testing.T) {
	out, err := runRuntimeTestCmd(t, "cobol", "mirror", "list")
	if err == nil {
		t.Fatalf("未知工具应报错: %s", out)
	}
}
