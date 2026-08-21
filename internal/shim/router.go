package shim

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"

	"gitee.com/zhoushouyi/dvm/internal/state"
	"gitee.com/zhoushouyi/dvm/internal/system"
)

// ExecFunc 执行目标二进制并返回退出码与错误。
// 抽象为函数类型，便于测试注入 fake 替身，避免真实 exec 替换测试进程。
// 返回的 int 为退出码（供 main.go 透传给 os.Exit）。
type ExecFunc func(path string, args []string) (int, error)

// Router 在 shim 模式下解析 tool 名并路由到激活版本的可执行文件。
type Router interface {
	// Route 执行路由。
	// progName 是 os.Args[0] 的 basename（可能带 .exe 后缀）。
	// args 是原命令行参数（不含 progName）。
	// 返回退出码（0 表示成功）与错误。
	Route(progName string, args []string) (int, error)
}

// defaultRouter 是 Router 的默认实现。
type defaultRouter struct {
	paths system.PathsResolver
	store state.Store
	exec  ExecFunc
}

// NewRouter 创建 Router。
// 依赖注入 paths/store/exec，便于测试用 fake 替身。
// exec 为 nil 时使用默认实现（syscall.Exec on Unix, exec.Command on Windows）。
func NewRouter(paths system.PathsResolver, store state.Store, exec ExecFunc) Router {
	if exec == nil {
		exec = defaultExec
	}
	return &defaultRouter{paths: paths, store: store, exec: exec}
}

// Route 执行 shim 路由。
func (r *defaultRouter) Route(progName string, args []string) (int, error) {
	tool := stripExeExt(filepath.Base(progName))
	if tool == "" {
		return 1, fmt.Errorf("无法解析 tool 名: %s", progName)
	}

	p, err := r.paths.Paths()
	if err != nil {
		return 1, fmt.Errorf("解析 DVM 路径失败: %w", err)
	}

	st, err := r.store.Load()
	if err != nil {
		return 1, fmt.Errorf("加载 state 失败: %w", err)
	}
	version := state.GetActive(st, tool)
	if version == "" {
		return 1, fmt.Errorf("%s 未激活，请运行: dvm use %s@<version>", tool, tool)
	}

	binPath, err := findRuntimeBinary(p, tool, version)
	if err != nil {
		return 1, err
	}
	return r.exec(binPath, args)
}

// findRuntimeBinary 在 runtimes/<tool>/<version>/ 下查找可执行文件。
// 查找顺序：先 <root>/<tool>[.exe]，再 <root>/bin/<tool>[.exe]。
// 找不到返回错误。
func findRuntimeBinary(p system.DvmPaths, tool, version string) (string, error) {
	root := p.RuntimePath(tool, version)
	candidates := candidateBinaryPaths(root, tool)
	for _, c := range candidates {
		info, err := os.Stat(c)
		if err != nil {
			continue
		}
		if info.IsDir() {
			continue
		}
		// Unix 上校验可执行位；Windows 上文件存在即可（PATHEXT 由 shell 处理）。
		if runtime.GOOS != "windows" && info.Mode()&0o111 == 0 {
			continue
		}
		return c, nil
	}
	return "", fmt.Errorf("未在 %s 找到可执行文件 %s", root, tool)
}

// candidateBinaryPaths 返回候选可执行文件路径（按优先级排序）。
func candidateBinaryPaths(root, tool string) []string {
	name := tool
	if runtime.GOOS == "windows" {
		name = tool + ".exe"
	}
	return []string{
		filepath.Join(root, name),
		filepath.Join(root, "bin", name),
	}
}

// defaultExec 是 ExecFunc 的默认实现。
// Unix 用 exec.Command 透传 stdio（syscall.Exec 在 Go 运行时下不够稳健）。
// Windows 同样用 exec.Command。
// 返回进程退出码。
func defaultExec(path string, args []string) (int, error) {
	cmd := exec.Command(path, args...)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			return exitErr.ExitCode(), nil
		}
		return 1, err
	}
	return 0, nil
}
