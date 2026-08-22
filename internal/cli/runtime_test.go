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
	for _, tool := range []string{"node", "go", "python", "rust"} {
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

func TestRuntimeCmd_UnknownToolRejected(t *testing.T) {
	out, err := runRuntimeTestCmd(t, "cobol", "mirror", "list")
	if err == nil {
		t.Fatalf("未知工具应报错: %s", out)
	}
}
