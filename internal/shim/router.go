package shim

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"

	"gitee.com/zhoushouyi/dvm/internal/binmap"
	"gitee.com/zhoushouyi/dvm/internal/state"
	"gitee.com/zhoushouyi/dvm/internal/system"
)

// ExecFunc 执行目标二进制并返回退出码与错误。
// 抽象为函数类型，便于测试注入 fake 替身，避免真实 exec 替换测试进程。
// 返回的 int 为退出码（供 main.go 透传给 os.Exit）。
type ExecFunc func(path string, args []string) (int, error)

// Router 在 shim 模式下解析可执行文件名并路由到激活版本的可执行文件。
type Router interface {
	// Route 执行路由。
	// progName 是 os.Args[0] 的 basename（可能带 .exe 后缀）。
	// args 是原命令行参数（不含 progName）。
	// 返回退出码（0 表示成功）与错误。
	Route(progName string, args []string) (int, error)
}

// defaultRouter 是 Router 的默认实现。
type defaultRouter struct {
	paths    system.PathsResolver
	store    state.Store
	binmap   binmap.Store
	exec     ExecFunc
}

// NewRouter 创建 Router。
// 依赖注入 paths/store/binmap/exec，便于测试用 fake 替身。
// binmap 用于将可执行文件名（如 java）反查到 tool 名（如 jdk）。
// exec 为 nil 时使用默认实现。
func NewRouter(paths system.PathsResolver, store state.Store, bm binmap.Store, exec ExecFunc) Router {
	if exec == nil {
		exec = defaultExec
	}
	return &defaultRouter{paths: paths, store: store, binmap: bm, exec: exec}
}

// Route 执行 shim 路由。
//
// 流程：
//  1. progName → stripExeExt → execName（如 java.exe → java）
//  2. 查 binmap 得 tool（如 java → jdk）；未命中则 fallback 用 execName 作 tool（兼容 python）
//  3. 查 state 得 tool 的激活版本
//  4. 在 runtimes/<tool>/<version>/ 下查找名为 execName 的可执行文件
//  5. exec 进程替换
func (r *defaultRouter) Route(progName string, args []string) (int, error) {
	execName := stripExeExt(filepath.Base(progName))
	if execName == "" {
		return 1, fmt.Errorf("无法解析可执行文件名: %s", progName)
	}

	p, err := r.paths.Paths()
	if err != nil {
		return 1, fmt.Errorf("解析 DVM 路径失败: %w", err)
	}

	// 查 binmap 得 tool；未命中 fallback 用 execName 作 tool（兼容 tool=exe 的情况）。
	tool := execName
	if r.binmap != nil {
		bm, err := r.binmap.Load()
		if err != nil {
			return 1, fmt.Errorf("加载 binmap 失败: %w", err)
		}
		if mapped := binmap.Lookup(bm, execName); mapped != "" {
			tool = mapped
		}
	}

	st, err := r.store.Load()
	if err != nil {
		return 1, fmt.Errorf("加载 state 失败: %w", err)
	}
	version := state.GetActive(st, tool)
	if version == "" {
		return 1, fmt.Errorf("%s 未激活，请运行: dvm use %s@<version>", tool, tool)
	}

	binPath, err := findRuntimeBinary(p, tool, version, execName)
	if err != nil {
		return 1, err
	}
	return r.exec(binPath, args)
}

// findRuntimeBinary 在 runtimes/<tool>/<version>/ 下查找名为 execName 的可执行文件。
// 查找顺序：先 <root>/<execName>[.exe]，再 <root>/bin/<execName>[.exe]。
// 找不到返回错误。
func findRuntimeBinary(p system.DvmPaths, tool, version, execName string) (string, error) {
	root := p.RuntimePath(tool, version)
	candidates := candidateBinaryPaths(root, execName)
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
	return "", fmt.Errorf("未在 %s 找到可执行文件 %s", root, execName)
}

// candidateBinaryPaths 返回候选可执行文件路径（按优先级排序）。
func candidateBinaryPaths(root, execName string) []string {
	name := execName
	if runtime.GOOS == "windows" {
		name = execName + ".exe"
	}
	return []string{
		filepath.Join(root, name),
		filepath.Join(root, "bin", name),
	}
}

// defaultExec 是 ExecFunc 的默认实现。
// 用 exec.Command 透传 stdio（syscall.Exec 在 Go 运行时下不够稳健）。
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
