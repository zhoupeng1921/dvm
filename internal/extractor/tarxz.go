package extractor

import (
	"archive/tar"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/ulikunitz/xz"
)

// tarXzExtractor 解压 .tar.xz 归档（用途：rust 官方/镜像发行包）。
type tarXzExtractor struct{}

// Extract 解压 tar.xz 到 destDir。
// 安全：复用 tar.gz 的安全校验（tar slip 防护）。
func (e *tarXzExtractor) Extract(src, destDir string) error {
	f, err := os.Open(src)
	if err != nil {
		return fmt.Errorf("打开 tar.xz 失败: %w", err)
	}
	defer f.Close()

	xr, err := xz.NewReader(f)
	if err != nil {
		return fmt.Errorf("打开 xz 流失败: %w", err)
	}

	tr := tar.NewReader(xr)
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

var _ = filepath.Separator
