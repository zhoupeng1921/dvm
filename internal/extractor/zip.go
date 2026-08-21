package extractor

import (
	"archive/zip"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// zipExtractor 解压 .zip 归档。
type zipExtractor struct{}

// Extract 解压 zip 到 destDir。
// 安全：拒绝绝对路径与 `..` 路径条目（zip slip 防护）。
func (e *zipExtractor) Extract(src, destDir string) error {
	r, err := zip.OpenReader(src)
	if err != nil {
		return fmt.Errorf("打开 zip 失败: %w", err)
	}
	defer r.Close()

	for _, f := range r.File {
		if err := extractZipFile(f, destDir); err != nil {
			return err
		}
	}
	return nil
}

func extractZipFile(f *zip.File, destDir string) error {
	// 清理路径并校验未越权 destDir。
	target, err := sanitizeExtractPath(f.Name, destDir)
	if err != nil {
		return err
	}

	if f.FileInfo().IsDir() {
		return os.MkdirAll(target, 0755)
	}
	if err := os.MkdirAll(filepath.Dir(target), 0755); err != nil {
		return fmt.Errorf("创建父目录失败: %w", err)
	}

	rc, err := f.Open()
	if err != nil {
		return fmt.Errorf("打开 zip 条目失败: %w", err)
	}
	defer rc.Close()

	out, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0644)
	if err != nil {
		return fmt.Errorf("创建文件失败: %w", err)
	}
	defer out.Close()

	if _, err := io.Copy(out, rc); err != nil {
		return fmt.Errorf("写入文件失败: %w", err)
	}
	return nil
}

// sanitizeExtractPath 校验条目路径不会越权 destDir，返回绝对目标路径。
// 防御 zip slip：拒绝绝对路径、.. 路径跳转。
func sanitizeExtractPath(name, destDir string) (string, error) {
	// 拒绝 Unix 风格绝对路径（跨平台一致：name 原文以 / 开头）。
	if strings.HasPrefix(name, "/") {
		return "", fmt.Errorf("拒绝绝对路径条目: %s", name)
	}
	// 将 zip 中可能使用的 / 转换为平台分隔符。
	cleanName := filepath.FromSlash(name)
	if filepath.IsAbs(cleanName) {
		return "", fmt.Errorf("拒绝绝对路径条目: %s", name)
	}
	// 拼接 destDir 后清理并校验仍在 destDir 之下。
	target := filepath.Join(destDir, cleanName)
	absDest, err := filepath.Abs(destDir)
	if err != nil {
		return "", err
	}
	absTarget, err := filepath.Abs(target)
	if err != nil {
		return "", err
	}
	if !strings.HasPrefix(absTarget, absDest+string(filepath.Separator)) && absTarget != absDest {
		return "", fmt.Errorf("拒绝越权路径条目: %s", name)
	}
	return target, nil
}
