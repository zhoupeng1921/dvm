package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeStub 在沙盒 runtimes 下写入占位可执行文件，供 findProbeBinary 命中。
func writeStub(t *testing.T, root, rel string) {
	t.Helper()
	full := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0755); err != nil {
		t.Fatalf("创建目录失败: %v", err)
	}
	if err := os.WriteFile(full, []byte("stub"), 0755); err != nil {
		t.Fatalf("写入占位文件失败: %v", err)
	}
}

func TestRealVersions_ProbesActiveAndSkipsUnsupported(t *testing.T) {
	svc := newSandbox(t,
		[]string{"jdk/21.0.10", "jdk/17.0.12", "maven/3.9.16", "maven/3.8.9", "go/1.24.3", "pip/26.2.1"},
		`{"active":{"jdk":"21.0.10","maven":"3.9.16"}}`,
	)
	p, err := svc.paths.Paths()
	if err != nil {
		t.Fatalf("Paths: %v", err)
	}
	for _, rel := range []string{"jdk/21.0.10/bin/java.exe", "maven/3.9.16/bin/mvn.cmd", "go/1.24.3/bin/go.exe"} {
		writeStub(t, p.Runtimes, rel)
	}
	svc.cmdRunner = func(_ context.Context, env []string, dir, bin string, _ ...string) (string, error) {
		switch filepath.Base(bin) {
		case "java.exe":
			return "openjdk version \"21.0.10\" 2026-01-01\nOpenJDK Runtime Environment\n", nil
		case "mvn.cmd":
			// mvn -v 启动依赖 JAVA_HOME/PATH 里的 java，顺便验证注入。
			foundJavaHome := false
			for _, kv := range env {
				if strings.HasPrefix(kv, "JAVA_HOME=") && strings.Contains(kv, "21.0.10") {
					foundJavaHome = true
				}
			}
			if !foundJavaHome {
				return "", errors.New("缺少激活 jdk 的 JAVA_HOME")
			}
			return "\nApache Maven 3.9.16 (abc1234)\nMaven home: ...\n", nil
		case "go.exe":
			return "go version go1.24.3 windows/amd64\n", nil
		}
		return "", errors.New("unexpected bin: " + bin)
	}

	items, err := svc.RealVersions(context.Background())
	if err != nil {
		t.Fatalf("RealVersions: %v", err)
	}
	// pip 没有可执行入口，不在探测列表中 → 跳过。
	if len(items) != 3 {
		t.Fatalf("items len = %d, want 3 (go/jdk/maven), got %+v", len(items), items)
	}
	if items[0].Tool != "go" || items[1].Tool != "jdk" || items[2].Tool != "maven" {
		t.Fatalf("工具排序错: %+v", items)
	}
	byTool := map[string]RealVersion{}
	for _, it := range items {
		byTool[it.Tool] = it
	}
	jdk := byTool["jdk"]
	if !jdk.Active || jdk.Version != "21.0.10" || jdk.Command != "java -version" || !jdk.OK {
		t.Errorf("jdk 探测结果异常: %+v", jdk)
	}
	if !strings.Contains(jdk.Output, "openjdk version") {
		t.Errorf("jdk output = %q", jdk.Output)
	}
	mvn := byTool["maven"]
	if mvn.Command != "mvn -v" || !mvn.OK || mvn.Output != "Apache Maven 3.9.16 (abc1234)" {
		t.Errorf("maven 探测结果异常: %+v", mvn)
	}
	goItem := byTool["go"]
	if goItem.Active || goItem.Version != "1.24.3" || goItem.Command != "go version" || !goItem.OK {
		t.Errorf("go 探测结果异常: %+v", goItem)
	}
}

func TestRealVersions_FallbackHighestAndError(t *testing.T) {
	// 无激活版本 → 取最高版本 3.9.16；命令失败时返回错误信息但不影响整个接口。
	svc := newSandbox(t, []string{"maven/3.9.16", "maven/3.8.9"}, "")
	p, err := svc.paths.Paths()
	if err != nil {
		t.Fatalf("Paths: %v", err)
	}
	writeStub(t, p.Runtimes, "maven/3.9.16/bin/mvn.cmd")
	svc.cmdRunner = func(_ context.Context, _ []string, _, bin string, _ ...string) (string, error) {
		return "", errors.New("boom")
	}
	items, err := svc.RealVersions(context.Background())
	if err != nil {
		t.Fatalf("RealVersions: %v", err)
	}
	if len(items) != 1 {
		t.Fatalf("items len = %d, want 1", len(items))
	}
	it := items[0]
	if it.Version != "3.9.16" {
		t.Errorf("未激活时应取最高版本 3.9.16, got %q", it.Version)
	}
	if it.OK || it.Error == "" {
		t.Errorf("命令失败时应 OK=false 且带 Error: %+v", it)
	}
}

func TestFirstOutputLine(t *testing.T) {
	if got := firstOutputLine("\r\n  first line  \nsecond\n"); got != "first line" {
		t.Errorf("firstOutputLine = %q", got)
	}
	if got := firstOutputLine("   \n\n"); got != "" {
		t.Errorf("空输出应返回空串, got %q", got)
	}
}
