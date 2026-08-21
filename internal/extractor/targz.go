package extractor

import (
	"archive/tar"
	"compress/gzip"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

// tarGzExtractor 解压 .tar.gz 归档。
type tarGzExtractor struct{}

// Extract 解压 tar.gz 到 destDir。
// 安全：拒绝绝对路径与 `..` 路径条目（tar slip 防护），复用 zip 包的 sanitizeExtractPath。
func (e *tarGzExtractor) Extract(src, destDir string) error {
	f, err := os.Open(src)
	if err != nil {
		return fmt.Errorf("打开 tar.gz 失败: %w", err)
	}
	defer f.Close()

	gz, err := gzip.NewReader(f)
	if err != nil {
		return fmt.Errorf("打开 gzip 失败: %w", err)
	}
	defer gz.Close()

	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return fmt.Errorf("读取 tar 条目失败: %w", err)
		}
		if err := extractTarEntry(hdr, tr, destDir); err != nil {
			return err
		}
	}
	return nil
}

func extractTarEntry(hdr *tar.Header, r io.Reader, destDir string) error {
	target, err := sanitizeExtractPath(hdr.Name, destDir)
	if err != nil {
		return err
	}

	switch hdr.Typeflag {
	case tar.TypeDir:
		return os.MkdirAll(target, os.FileMode(hdr.Mode)&0777)
	case tar.TypeReg, tar.TypeRegA:
		if err := os.MkdirAll(filepath.Dir(target), 0755); err != nil {
			return fmt.Errorf("创建父目录失败: %w", err)
		}
		out, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, os.FileMode(hdr.Mode)&0777)
		if err != nil {
			return fmt.Errorf("创建文件失败: %w", err)
		}
		defer out.Close()
		if _, err := io.Copy(out, r); err != nil {
			return fmt.Errorf("写入文件失败: %w", err)
		}
		return nil
	case tar.TypeSymlink:
		// 出于安全考虑，v0.2 不支持符号链接条目。
		return fmt.Errorf("拒绝符号链接条目: %s", hdr.Name)
	default:
		// 其他类型（硬链接、设备、FIFO 等）一律拒绝。
		return fmt.Errorf("不支持的 tar 条目类型 %d: %s", hdr.Typeflag, hdr.Name)
	}
}
