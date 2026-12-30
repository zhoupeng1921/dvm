package shim

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"gitee.com/zhoushouyi/dvm/internal/binmap"
	"gitee.com/zhoushouyi/dvm/internal/group"
	runtimelib "gitee.com/zhoushouyi/dvm/internal/runtime"
	"gitee.com/zhoushouyi/dvm/internal/state"
	"gitee.com/zhoushouyi/dvm/internal/system"
)

// getwd 包装 os.Getwd，便于测试注入项目目录（不改变进程真实工作目录）。
var getwd = os.Getwd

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
	paths  system.PathsResolver
	store  state.Store
	binmap binmap.Store
	exec   ExecFunc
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

	// 项目级自动切换：从当前目录向上查找最近的 .dvm.toml，
	// 命中则优先使用项目配置（[tools] > 引用的分组 > 全局 state.json）。
	if wd, werr := getwd(); werr == nil {
		ctx, cerr := group.LoadContext(wd, p.GroupsPath())
		if cerr != nil {
			fmt.Fprintf(os.Stderr, "dvm: 忽略项目配置 .dvm.toml（解析失败）: %v\n", cerr)
		} else if ctx != nil {
			for _, w := range ctx.Warnings {
				fmt.Fprintf(os.Stderr, "dvm: 项目配置 %s: %s\n", ctx.File, w)
			}
			if e, ok := ctx.Entries[tool]; ok {
				if resolved, rerr := group.ResolveVersion(p, tool, e.Version); rerr == nil {
					version = resolved
				} else if version != "" {
					fmt.Fprintf(os.Stderr, "dvm: 项目配置指定 %s@%s 未安装（%s），回退全局激活版本 %s\n", tool, e.Version, ctx.File, version)
				} else {
					return 1, fmt.Errorf("项目配置 %s 指定 %s@%s 未安装，请先运行: dvm install %s@%s", ctx.File, tool, e.Version, tool, e.Version)
				}
			}
		}
	}

	if version == "" {
		return 1, fmt.Errorf("%s 未激活，请运行: dvm use %s@<version>", tool, tool)
	}

	binPath, err := findRuntimeBinary(p, tool, version, execName)
	if err != nil {
		return 1, err
	}
	return r.exec(binPath, args)
}

// findRuntimeBinary 在 runtimes 下查找名为 execName 的可执行文件。
// 查找顺序：
//  1. 标准目录 p.RuntimePath(tool, version) 下先找 <execName>[.exe] / bin/<execName>[.exe]（dvm install 产物）。
//  2. 若找不到，回退扫描该 tool 下全部已安装版本，按"规范化 Version == version"找到真实 Path，
//     再重复上述候选路径搜索（兼容手动解压的 <tool>-<version> 前缀目录名）。
//
// 双通道语义与 runtime.Manager.Exists 保持一致。
func findRuntimeBinary(p system.DvmPaths, tool, version, execName string) (string, error) {
	roots := make([]string, 0, 2)
	roots = append(roots, p.RuntimePath(tool, version))

	// 回退：扫描已安装 runtimes，用规范化 Version 或 DirName 找到真实路径。
	if mgr := runtimelib.NewManager(newStaticPathsResolver(p)); mgr != nil {
		if list, err := mgr.Scan(tool); err == nil {
			for _, r := range list {
				if r.Version == version || r.DirName == version {
					if r.Path != roots[0] {
						roots = append(roots, r.Path)
					}
					break
				}
			}
		}
	}

	for _, root := range roots {
		candidates := candidateBinaryPaths(root, execName)
		for _, c := range candidates {
			info, err := os.Stat(c)
			if err != nil {
				continue
			}
			if info.IsDir() {
				continue
			}
			if runtime.GOOS != "windows" && info.Mode()&0o111 == 0 {
				continue
			}
			return c, nil
		}
	}
	return "", fmt.Errorf("未在 %s 找到可执行文件 %s", roots[0], execName)
}

// staticPathsResolver 把现成的 DvmPaths 包一层，供 runtime.Manager 使用。
// shim 路由本身已经拿到 DvmPaths，不需要再走 HomeResolver。
type staticPathsResolver struct {
	paths system.DvmPaths
}

func newStaticPathsResolver(p system.DvmPaths) system.PathsResolver {
	return &staticPathsResolver{paths: p}
}

func (r *staticPathsResolver) Paths() (system.DvmPaths, error) {
	return r.paths, nil
}

// candidateBinaryPaths 返回候选可执行文件路径（按优先级排序）。
//
// 查找范围：
//   - 根目录 与 bin/ 子目录（两种常见发布布局）
//   - Windows 上按优先级依次尝试：<execName>.exe（PE）→ <execName>.cmd（批处理）
//     → <execName>.bat（旧批处理）→ 原始名（兼容 zip 里带了无扩展名脚本的情况）
//   - Unix 上先用原始名（可执行位），再补一次带 .exe（偶发的 Windows 残留命名）
//
// 这样 mvn / gradlew / python 等脚本（.cmd / .bat / extensionless）
// 都能在 runtimes/<tool>/<version>/bin/ 下正确命中，解决
// 「mvn.cmd 存在但路由报找不到 mvn」的问题。
func candidateBinaryPaths(root, execName string) []string {
	var bases []string
	if runtime.GOOS == "windows" {
		bases = []string{
			execName + ".exe",
			execName + ".cmd",
			execName + ".bat",
			execName + ".js",
			execName + ".cjs",
			execName + ".mjs",
			execName,
		}
	} else {
		bases = []string{
			execName,
			execName + ".exe",
		}
	}
	// 先搜索根目录，再搜索 bin/；每个目录内按 bases 优先级。
	result := make([]string, 0, len(bases)*2)
	for _, b := range bases {
		result = append(result, filepath.Join(root, b))
	}
	for _, b := range bases {
		result = append(result, filepath.Join(root, "bin", b))
	}
	return result
}

// defaultExec 是 ExecFunc 的默认实现。
// 用 exec.Command 透传 stdio（syscall.Exec 在 Go 运行时下不够稳健）。
// Windows 上对 .cmd / .bat 批处理走 "cmd.exe /c" 启动，因为它们不是 PE 文件，
// 直接 CreateProcess 会报 %1 is not a valid Win32 application。
// 返回进程退出码。
func defaultExec(path string, args []string) (int, error) {
	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		lower := strings.ToLower(path)
		if strings.HasSuffix(lower, ".cmd") || strings.HasSuffix(lower, ".bat") {
			// /C 执行并退出；把原 path 和原 args 作为一条完整命令拼接在 /C 后面，
			// 批处理自身会处理参数（比如 mvn.cmd -version 里的 -version）。
			full := make([]string, 0, len(args)+3)
			full = append(full, "/D", "/E:ON", "/V:OFF", "/C", path)
			full = append(full, args...)
			cmd = exec.Command("cmd.exe", full...)
		} else if strings.HasSuffix(lower, ".js") || strings.HasSuffix(lower, ".cjs") || strings.HasSuffix(lower, ".mjs") {
			// yarn/pnpm 是 Node 脚本：用 node 解释器启动（通过 PATH 找到 node shim）。
			full := make([]string, 0, len(args)+2)
			full = append(full, path)
			full = append(full, args...)
			cmd = exec.Command("node", full...)
		} else {
			cmd = exec.Command(path, args...)
		}
	} else {
		cmd = exec.Command(path, args...)
	}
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
