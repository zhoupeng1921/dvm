// Package installer 编排 DVM 运行时安装与卸载全流程：
//
//	Install:   registry.Resolve → downloader.Download → extractor.Extract → 扫描可执行文件 → 更新 binmap + 生成 shim
//	Uninstall: 检查激活状态 → 取消激活 → 删除目录 → 清理 binmap + shim（若该 tool 无其他版本）
//
// 所有依赖通过接口注入，便于测试用 fake 替身完全离线。
// 所有操作限于 ~/.dvm（规则 1），安装目标 runtimes/<tool>/<version>，
// 版本完全隔离（规则 3）。所有路径用 path/filepath 跨平台（规则 5）。
package installer

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"gitee.com/zhoushouyi/dvm/internal/binmap"
	"gitee.com/zhoushouyi/dvm/internal/downloader"
	"gitee.com/zhoushouyi/dvm/internal/extractor"
	"gitee.com/zhoushouyi/dvm/internal/registry"
	"gitee.com/zhoushouyi/dvm/internal/shim"
	"gitee.com/zhoushouyi/dvm/internal/state"
	"gitee.com/zhoushouyi/dvm/internal/system"
)

// ProgressFunc 是进度回调，用于输出阶段性文本状态行。
// 不返回错误，避免影响安装流程；调用方注入的 writer 决定输出位置。
type ProgressFunc func(format string, args ...any)

// Installer 编排安装与卸载流程。
type Installer interface {
	// Install 解析、下载、校验、解压并注册指定 tool@version。
	// 若该版本已安装，返回错误。
	// 任何步骤失败均回滚已创建的临时文件/目录。
	Install(ctx context.Context, tool, version string, progress ProgressFunc) error

	// Uninstall 删除指定 tool@version 的运行时。
	// 若该版本是当前激活版本，自动取消激活。
	// 若该 tool 无其他版本，清理对应的 binmap 映射与 shim。
	Uninstall(tool, version string, progress ProgressFunc) error
}

// defaultInstaller 是 Installer 的默认实现。
type defaultInstaller struct {
	registry         registry.Client
	downloader       downloader.Downloader
	extractorFactory func(archiveType string) (extractor.Extractor, error)
	paths            system.PathsResolver
	stateStore       state.Store
	binmapStore      binmap.Store
	shimManager      shim.Manager
}

// NewInstaller 创建 Installer。
// 依赖注入所有组件，便于测试用 fake 替身。
// shimManager/binmapStore 可为 nil（跳过对应步骤）。
func NewInstaller(
	reg registry.Client,
	dl downloader.Downloader,
	extractorFactory func(archiveType string) (extractor.Extractor, error),
	paths system.PathsResolver,
	stateStore state.Store,
	binmapStore binmap.Store,
	shimManager shim.Manager,
) Installer {
	return &defaultInstaller{
		registry:         reg,
		downloader:       dl,
		extractorFactory: extractorFactory,
		paths:            paths,
		stateStore:       stateStore,
		binmapStore:      binmapStore,
		shimManager:       shimManager,
	}
}

// progress 调用 progress 回调，若为 nil 则忽略。
func callProgress(p ProgressFunc, format string, args ...any) {
	if p == nil {
		return
	}
	p(format, args...)
}

// Install 执行安装全流程。
func (i *defaultInstaller) Install(ctx context.Context, tool, version string, progress ProgressFunc) error {
	p, err := i.paths.Paths()
	if err != nil {
		return fmt.Errorf("解析路径失败: %w", err)
	}

	// 规则 2/3：目标目录 runtimes/<tool>/<version>，版本完全隔离。
	targetDir := p.RuntimePath(tool, version)

	// 已安装则报错（避免覆盖既有版本）。
	if exists, err := isDir(targetDir); err != nil {
		return fmt.Errorf("检查已安装失败: %w", err)
	} else if exists {
		return fmt.Errorf("%s@%s 已安装", tool, version)
	}

	callProgress(progress, "解析元数据: %s@%s", tool, version)
	rv, err := i.registry.Resolve(ctx, tool, version)
	if err != nil {
		return fmt.Errorf("解析元数据失败: %w", err)
	}

	// 下载到 cache 目录。文件名形如 <tool>-<version>.<ext>。
	cacheFile := filepath.Join(p.Cache, fmt.Sprintf("%s-%s.%s", tool, version, archiveExt(rv.Archive)))
	if err := os.MkdirAll(p.Cache, 0755); err != nil {
		return fmt.Errorf("创建 cache 目录失败: %w", err)
	}

	callProgress(progress, "下载: %s", rv.URL)
	if err := i.downloader.Download(ctx, rv.URL, rv.SHA256, cacheFile); err != nil {
		_ = os.Remove(cacheFile)
		return fmt.Errorf("下载失败: %w", err)
	}

	// 选择 extractor。
	ext, err := i.extractorFactory(rv.Archive)
	if err != nil {
		_ = os.Remove(cacheFile)
		return fmt.Errorf("选择解压器失败: %w", err)
	}

	// 创建目标目录（解压前确保存在）。
	if err := os.MkdirAll(targetDir, 0755); err != nil {
		_ = os.Remove(cacheFile)
		return fmt.Errorf("创建目标目录失败: %w", err)
	}

	callProgress(progress, "解压到: %s", targetDir)
	if err := ext.Extract(cacheFile, targetDir); err != nil {
		// 回滚：删除目标目录与 cache 文件。
		_ = os.RemoveAll(targetDir)
		_ = os.Remove(cacheFile)
		return fmt.Errorf("解压失败: %w", err)
	}

	callProgress(progress, "完成: %s@%s 安装于 %s", tool, version, targetDir)

	// 安装成功后：扫描可执行文件 → 更新 binmap → 生成 shim（AI_RULES 规则 4）。
	// 失败仅 warn 不阻断安装（降级处理）。
	i.registerExecutables(p, tool, version, targetDir, progress)
	return nil
}

// Uninstall 删除指定 tool@version 的运行时。
func (i *defaultInstaller) Uninstall(tool, version string, progress ProgressFunc) error {
	p, err := i.paths.Paths()
	if err != nil {
		return fmt.Errorf("解析路径失败: %w", err)
	}
	targetDir := p.RuntimePath(tool, version)

	// 检查是否安装。
	exists, err := isDir(targetDir)
	if err != nil {
		return fmt.Errorf("检查目录失败: %w", err)
	}
	if !exists {
		return fmt.Errorf("%s@%s 未安装", tool, version)
	}

	// 若为当前激活版本，自动取消激活。
	if i.stateStore != nil {
		st, err := i.stateStore.Load()
		if err != nil {
			return fmt.Errorf("加载 state 失败: %w", err)
		}
		if state.GetActive(st, tool) == version {
			callProgress(progress, "取消激活: %s@%s", tool, version)
			newSt := state.SetActive(st, tool, "")
			if err := i.stateStore.Save(newSt); err != nil {
				return fmt.Errorf("保存 state 失败: %w", err)
			}
		}
	}

	// 删除运行时目录。
	callProgress(progress, "删除: %s", targetDir)
	if err := os.RemoveAll(targetDir); err != nil {
		return fmt.Errorf("删除目录失败: %w", err)
	}

	// 检查该 tool 是否还有其他版本安装。
	toolDir := filepath.Join(p.Runtimes, tool)
	hasOther, err := hasSubdirectory(toolDir)
	if err != nil {
		callProgress(progress, "警告: 检查其他版本失败: %v", err)
		hasOther = false
	}

	if !hasOther {
		// 无其他版本：清理 binmap 与 shim。
		i.cleanupTool(tool, p, progress)
	} else {
		callProgress(progress, "保留 shim/binmap: %s 仍有其他版本", tool)
	}

	callProgress(progress, "完成: %s@%s 已卸载", tool, version)
	return nil
}

// registerExecutables 扫描运行时目录下的可执行文件，更新 binmap 并生成 shim。
// 失败仅 warn 不阻断安装。
func (i *defaultInstaller) registerExecutables(p system.DvmPaths, tool, version, targetDir string, progress ProgressFunc) {
	execNames, err := scanExecutables(targetDir)
	if err != nil {
		callProgress(progress, "警告: 扫描可执行文件失败: %v", err)
		return
	}
	if len(execNames) == 0 {
		callProgress(progress, "警告: 未在 %s 找到可执行文件", targetDir)
		return
	}

	// 更新 binmap。
	if i.binmapStore != nil {
		bm, err := i.binmapStore.Load()
		if err != nil {
			callProgress(progress, "警告: 加载 binmap 失败: %v", err)
		} else {
			for _, execName := range execNames {
				bm = binmap.Add(bm, execName, tool)
			}
			if err := i.binmapStore.Save(bm); err != nil {
				callProgress(progress, "警告: 保存 binmap 失败: %v", err)
			}
		}
	}

	// 为每个可执行文件生成 shim。
	if i.shimManager != nil {
		for _, execName := range execNames {
			callProgress(progress, "生成 shim: %s", execName)
			if err := i.shimManager.Generate(execName); err != nil {
				callProgress(progress, "警告: 生成 shim %s 失败: %v", execName, err)
			}
		}
	}
}

// cleanupTool 清理指定 tool 的 binmap 映射与 shim。
// 在清理 binmap 前先获取可执行文件列表，用于删除对应 shim。
func (i *defaultInstaller) cleanupTool(tool string, p system.DvmPaths, progress ProgressFunc) {
	// 先读 binmap 获取该 tool 的可执行文件列表（用于清理 shim）。
	var execNames []string
	if i.binmapStore != nil {
		bm, err := i.binmapStore.Load()
		if err != nil {
			callProgress(progress, "警告: 加载 binmap 失败: %v", err)
		} else {
			execNames = binmap.ExecNames(bm, tool)
			// 清理 binmap：移除该 tool 的所有映射。
			newBm := binmap.RemoveByTool(bm, tool)
			if err := i.binmapStore.Save(newBm); err != nil {
				callProgress(progress, "警告: 保存 binmap 失败: %v", err)
			}
		}
	}
	// 清理 shim：删除该 tool 的所有可执行文件对应 shim。
	if i.shimManager != nil {
		for _, execName := range execNames {
			if err := i.shimManager.Remove(execName); err != nil {
				callProgress(progress, "警告: 删除 shim %s 失败: %v", execName, err)
			}
		}
	}
}

// scanExecutables 扫描目录下的可执行文件，返回可执行文件名列表（去扩展名）。
// 扫描范围：根目录直接子文件 + bin/ 子目录文件。
// 跨平台：Unix 校验可执行位；Windows 取 .exe/.bat/.cmd 后缀。
// 特殊处理：bin/ 目录下的文件直接视为可执行文件（bin/ 的语义就是存放可执行文件，
// 避免 zip 解压丢失权限位导致 Unix 上漏识别）。
func scanExecutables(dir string) ([]string, error) {
	var result []string
	seen := make(map[string]struct{})

	add := func(name string, skipExecCheck bool, mode os.FileMode) {
		execName := stripExecExt(name)
		if execName == "" || execName == "." {
			return
		}
		if !skipExecCheck && !isExecutable(name, mode) {
			return
		}
		if _, ok := seen[execName]; ok {
			return
		}
		seen[execName] = struct{}{}
		result = append(result, execName)
	}

	// 扫描根目录直接子文件（检查可执行位/后缀）。
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("扫描目录失败: %w", err)
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		add(e.Name(), false, info.Mode())
	}

	// 扫描 bin/ 子目录（直接视为可执行文件）。
	binDir := filepath.Join(dir, "bin")
	binEntries, err := os.ReadDir(binDir)
	if err == nil {
		for _, e := range binEntries {
			if e.IsDir() {
				continue
			}
			info, err := e.Info()
			if err != nil {
				continue
			}
			add(e.Name(), true, info.Mode())
		}
	}

	return result, nil
}

// isExecutable 判断文件是否为可执行文件。
// Unix：校验可执行位。Windows：校验 .exe/.bat/.cmd 后缀。
func isExecutable(name string, mode os.FileMode) bool {
	if runtime.GOOS == "windows" {
		lower := strings.ToLower(name)
		for _, ext := range []string{".exe", ".bat", ".cmd"} {
			if strings.HasSuffix(lower, ext) {
				return true
			}
		}
		return false
	}
	return mode&0o111 != 0
}

// stripExecExt 去掉可执行文件扩展名，返回可执行文件名。
func stripExecExt(name string) string {
	if runtime.GOOS == "windows" {
		lower := strings.ToLower(name)
		for _, ext := range []string{".exe", ".bat", ".cmd"} {
			if strings.HasSuffix(lower, ext) {
				return name[:len(name)-len(ext)]
			}
		}
	}
	return name
}

// hasSubdirectory 报告 dir 是否包含至少一个子目录。
func hasSubdirectory(dir string) (bool, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, err
	}
	for _, e := range entries {
		if e.IsDir() {
			return true, nil
		}
	}
	return false, nil
}

// archiveExt 将 archive type 映射为文件扩展名。
// 例如 "zip" → "zip"，"tar.gz" → "tar.gz"。
func archiveExt(archive string) string {
	return strings.TrimPrefix(archive, ".")
}

// isDir 报告 path 是否为已存在的目录。
func isDir(path string) (bool, error) {
	info, err := os.Stat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, err
	}
	return info.IsDir(), nil
}
