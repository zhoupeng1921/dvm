// Package app 真实版本探测：在 Web 控制台展示每个已安装工具的"真实版本"
// （直接执行 java -version / mvn -v / go version 等命令拿到的实际输出），
// 方便用户核对当前生效的到底是哪个版本，而不是只看 DVM 记录的激活项。
package app

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	goruntime "runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"gitee.com/zhoushouyi/dvm/internal/registry"
	"gitee.com/zhoushouyi/dvm/internal/runtime"
	"gitee.com/zhoushouyi/dvm/internal/state"
)

// RealVersion 描述某个已安装工具的真实版本探测结果。
type RealVersion struct {
	Tool    string `json:"tool"`
	Version string `json:"version"` // DVM 选中的版本号（优先激活版本，其次最高版本）
	Active  bool   `json:"active"`
	Command string `json:"command"`          // 展示用检查命令，如 "java -version"
	Output  string `json:"output,omitempty"` // 实际输出的首行（过长截断）
	OK      bool   `json:"ok"`
	Error   string `json:"error,omitempty"`
}

// realVersionProbe 描述一个工具的版本探测方式。
type realVersionProbe struct {
	binCandidates []string // 相对工具安装根目录的可执行文件候选（兼容 Windows/Unix）
	args          []string
	display       string // 展示用命令，如 "java -version"
	timeout       time.Duration
}

// realVersionProbes 目前支持探测的工具与命令（与 README「检查当前各工具真实版本」一致）。
var realVersionProbes = map[string]realVersionProbe{
	"jdk":    {binCandidates: []string{"bin/java.exe", "bin/java"}, args: []string{"-version"}, display: "java -version", timeout: 10 * time.Second},
	"maven":  {binCandidates: []string{"bin/mvn.cmd", "bin/mvn"}, args: []string{"-v"}, display: "mvn -v", timeout: 20 * time.Second},
	"go":     {binCandidates: []string{"bin/go.exe", "bin/go"}, args: []string{"version"}, display: "go version", timeout: 10 * time.Second},
	"node":   {binCandidates: []string{"node.exe", "node"}, args: []string{"-v"}, display: "node -v", timeout: 10 * time.Second},
	"python": {binCandidates: []string{"python.exe", "python"}, args: []string{"--version"}, display: "python --version", timeout: 10 * time.Second},
	"php":    {binCandidates: []string{"php.exe", "php"}, args: []string{"-v"}, display: "php -v", timeout: 10 * time.Second},
}

// versionCmdRunner 抽象命令执行，默认走真实 exec；测试可替换为 fake。
type versionCmdRunner func(ctx context.Context, env []string, dir, bin string, args ...string) (string, error)

// RealVersions 逐个探测已安装工具的真实版本：
//   - 每个工具选一个版本：优先 state.json 里的激活版本，没有激活则取已安装的最高版本；
//   - 直接执行工具自带的 java -version / mvn -v / go version / node -v / python --version / php -v；
//   - 并发执行并汇总首行输出，供 Web 控制台「真实版本核对」展示。
//
// 只探测 realVersionProbes 中列出的工具（pip / yarn / pnpm 等没有独立可执行入口的跳过）。
func (s *Service) RealVersions(ctx context.Context) ([]RealVersion, error) {
	p, err := s.paths.Paths()
	if err != nil {
		return nil, fmt.Errorf("解析路径失败: %w", err)
	}
	items, err := runtime.NewManager(s.paths).ScanAll()
	if err != nil {
		return nil, fmt.Errorf("扫描运行时失败: %w", err)
	}
	st, _ := state.NewStore(p.StateFile).Load()
	active := map[string]string{}
	if st != nil {
		for tool, ver := range st.Active {
			if strings.TrimSpace(ver) != "" {
				active[tool] = ver
			}
		}
	}

	byTool := map[string][]runtime.Runtime{}
	for _, r := range items {
		if _, ok := realVersionProbes[r.Tool]; ok {
			byTool[r.Tool] = append(byTool[r.Tool], r)
		}
	}
	tools := make([]string, 0, len(byTool))
	for t := range byTool {
		tools = append(tools, t)
	}
	sort.Strings(tools)
	if len(tools) == 0 {
		return []RealVersion{}, nil
	}

	// jdk 的激活目录供 maven 复用：mvn 启动依赖 JAVA_HOME/PATH 里的 java。
	jdkDir := ""
	if rs := byTool["jdk"]; len(rs) > 0 {
		if chosen := pickRealVersionTarget(rs, active["jdk"]); chosen != nil {
			jdkDir = chosen.Path
		}
	}
	env := buildProbeEnv(os.Environ(), p.Shims, jdkDir)

	runner := s.cmdRunner
	if runner == nil {
		runner = runVersionCommand
	}

	results := make([]RealVersion, len(tools))
	var wg sync.WaitGroup
	for i, tool := range tools {
		target := pickRealVersionTarget(byTool[tool], active[tool])
		probe := realVersionProbes[tool]
		results[i] = RealVersion{
			Tool:    tool,
			Version: target.Version,
			Active:  active[tool] != "" && (active[tool] == target.Version || active[tool] == target.DirName),
			Command: probe.display,
		}
		wg.Add(1)
		go func(i int, target runtime.Runtime, probe realVersionProbe) {
			defer wg.Done()
			bin := findProbeBinary(target.Path, probe.binCandidates)
			if bin == "" {
				results[i].Error = "未找到可执行文件（" + strings.Join(probe.binCandidates, " / ") + "）"
				return
			}
			cctx, cancel := context.WithTimeout(ctx, probe.timeout)
			defer cancel()
			out, rerr := runner(cctx, env, target.Path, bin, probe.args...)
			if rerr != nil {
				msg := strings.TrimSpace(rerr.Error())
				if cctx.Err() == context.DeadlineExceeded {
					msg = "执行超时"
				}
				results[i].Error = msg
				results[i].Output = firstOutputLine(out)
				return
			}
			results[i].Output = firstOutputLine(out)
			if results[i].Output == "" {
				results[i].Error = "命令没有输出"
				return
			}
			results[i].OK = true
		}(i, *target, probe)
	}
	wg.Wait()
	return results, nil
}

// pickRealVersionTarget 选出要探测的版本：优先激活版本（Version 或目录名匹配），否则取最高版本。
func pickRealVersionTarget(rs []runtime.Runtime, activeVer string) *runtime.Runtime {
	if len(rs) == 0 {
		return nil
	}
	if activeVer != "" {
		for i := range rs {
			if rs[i].Version == activeVer || rs[i].DirName == activeVer {
				return &rs[i]
			}
		}
	}
	best := &rs[0]
	for i := 1; i < len(rs); i++ {
		if registry.CompareVersion(rs[i].Version, best.Version) > 0 {
			best = &rs[i]
		}
	}
	return best
}

// findProbeBinary 在安装根目录下寻找第一个存在的可执行文件候选。
func findProbeBinary(root string, candidates []string) string {
	for _, c := range candidates {
		full := filepath.Join(root, filepath.FromSlash(c))
		if info, err := os.Stat(full); err == nil && !info.IsDir() {
			return full
		}
	}
	return ""
}

// buildProbeEnv 生成探测命令的环境变量：把 jdk/bin 与 shims 放到 PATH 最前，
// 并在探测 mvn 等依赖 java 的命令时注入 JAVA_HOME。
func buildProbeEnv(base []string, shimsDir, jdkDir string) []string {
	var extra []string
	javaHome := ""
	if jdkDir != "" {
		extra = append(extra, filepath.Join(jdkDir, "bin"))
		javaHome = jdkDir
	}
	if shimsDir != "" {
		extra = append(extra, shimsDir)
	}
	out := make([]string, 0, len(base)+2)
	pathSet := false
	for _, kv := range base {
		key := kv
		if idx := strings.IndexByte(kv, '='); idx >= 0 {
			key = kv[:idx]
		}
		if strings.EqualFold(key, "PATH") {
			val := ""
			if idx := strings.IndexByte(kv, '='); idx >= 0 {
				val = kv[idx+1:]
			}
			if val != "" {
				extra = append(extra, val)
			}
			out = append(out, key+"="+strings.Join(extra, string(os.PathListSeparator)))
			pathSet = true
			continue
		}
		if javaHome != "" && strings.EqualFold(key, "JAVA_HOME") {
			continue // 后续统一覆盖为激活 jdk 目录
		}
		out = append(out, kv)
	}
	if !pathSet {
		out = append(out, "PATH="+strings.Join(extra, string(os.PathListSeparator)))
	}
	if javaHome != "" {
		out = append(out, "JAVA_HOME="+javaHome)
	}
	return out
}

// firstOutputLine 取命令输出的第一个非空行并截断过长内容。
func firstOutputLine(out string) string {
	for _, line := range strings.Split(strings.ReplaceAll(out, "\r\n", "\n"), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		r := []rune(line)
		if len(r) > 160 {
			return string(r[:160]) + "…"
		}
		return line
	}
	return ""
}

// runVersionCommand 真实执行探测命令；Windows 下 .cmd/.bat（如 mvn.cmd）需经 cmd.exe 启动。
func runVersionCommand(ctx context.Context, env []string, dir, bin string, args ...string) (string, error) {
	var cmd *exec.Cmd
	lower := strings.ToLower(bin)
	if goruntime.GOOS == "windows" && (strings.HasSuffix(lower, ".cmd") || strings.HasSuffix(lower, ".bat")) {
		if strings.ContainsAny(bin, " \t") {
			line := "\"" + bin + "\""
			if len(args) > 0 {
				line += " " + strings.Join(args, " ")
			}
			cmd = exec.CommandContext(ctx, "cmd.exe", "/C", "\""+line+"\"")
		} else {
			cmd = exec.CommandContext(ctx, "cmd.exe", append([]string{"/C", bin}, args...)...)
		}
	} else {
		cmd = exec.CommandContext(ctx, bin, args...)
	}
	cmd.Dir = dir
	cmd.Env = env
	var buf bytes.Buffer
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	err := cmd.Run()
	out := buf.String()
	if err != nil {
		return out, err
	}
	return out, nil
}
