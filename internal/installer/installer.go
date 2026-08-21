// Package installer 编排 DVM 运行时安装全流程：
//
//	registry.Resolve → downloader.Download → extractor.Extract → 验证安装目录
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
	"strings"

	"gitee.com/zhoushouyi/dvm/internal/downloader"
	"gitee.com/zhoushouyi/dvm/internal/extractor"
	"gitee.com/zhoushouyi/dvm/internal/registry"
	"gitee.com/zhoushouyi/dvm/internal/shim"
	"gitee.com/zhoushouyi/dvm/internal/system"
)

// ProgressFunc 是进度回调，用于输出阶段性文本状态行。
// 不返回错误，避免影响安装流程；调用方注入的 writer 决定输出位置。
type ProgressFunc func(format string, args ...any)

// Installer 编排安装流程。
type Installer interface {
	// Install 解析、下载、校验、解压并注册指定 tool@version。
	// 若该版本已安装，返回错误。
	// 任何步骤失败均回滚已创建的临时文件/目录。
	Install(ctx context.Context, tool, version string, progress ProgressFunc) error
}

// defaultInstaller 是 Installer 的默认实现。
type defaultInstaller struct {
	registry   registry.Client
	downloader downloader.Downloader
	// extractorFactory 按 archive type 返回 Extractor；抽象为函数便于注入 fake。
	extractorFactory func(archiveType string) (extractor.Extractor, error)
	paths            system.PathsResolver
	// shimManager 可选；非 nil 时安装成功后自动生成 shim（AI_RULES 规则 4）。
	shimManager shim.Manager
}

// NewInstaller 创建 Installer。
// 依赖注入所有组件，便于测试用 fake 替身。
// shimManager 可为 nil（不生成 shim）。
func NewInstaller(
	reg registry.Client,
	dl downloader.Downloader,
	extractorFactory func(archiveType string) (extractor.Extractor, error),
	paths system.PathsResolver,
	shimManager shim.Manager,
) Installer {
	return &defaultInstaller{
		registry:        reg,
		downloader:      dl,
		extractorFactory: extractorFactory,
		paths:           paths,
		shimManager:     shimManager,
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

	// 安装成功后自动生成 shim（AI_RULES 规则 4）。
	// shimManager 为 nil 时跳过；生成失败仅 warn 不阻断安装（降级处理）。
	if i.shimManager != nil {
		callProgress(progress, "生成 shim: %s", tool)
		if err := i.shimManager.Generate(tool); err != nil {
			callProgress(progress, "警告: 生成 shim 失败: %v", err)
		}
	}
	return nil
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
