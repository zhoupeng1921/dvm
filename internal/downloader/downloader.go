package downloader

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

// Downloader 负责下载文件并校验 sha256。
type Downloader interface {
	// Download 下载 url 内容到 dest 路径，并校验 sha256。
	// 校验失败返回错误并删除 dest。
	// dest 父目录必须已存在（由调用方保证）。
	Download(ctx context.Context, url, sha256Hex, dest string) error
}

// httpDownloader 是 Downloader 的默认实现。
type httpDownloader struct {
	client HTTPClient
}

// NewDownloader 创建 Downloader。
// 依赖注入 HTTPClient，便于测试用 httptest 替身。
func NewDownloader(client HTTPClient) Downloader {
	return &httpDownloader{client: client}
}

// Download 流式下载到临时文件，校验 sha256 后 rename 到 dest。
// 失败时清理临时文件，避免半写入状态。
func (d *httpDownloader) Download(ctx context.Context, url, sha256Hex, dest string) error {
	resp, err := d.client.Get(ctx, url)
	if err != nil {
		return fmt.Errorf("下载失败: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("下载失败: HTTP %d", resp.StatusCode)
	}

	// 写入临时文件（同目录，保证 rename 同分区原子）。
	tmp, err := os.CreateTemp(filepath.Dir(dest), ".dvm-dl-*")
	if err != nil {
		return fmt.Errorf("创建临时文件失败: %w", err)
	}
	tmpPath := tmp.Name()
	cleanup := func() {
		tmp.Close()
		_ = os.Remove(tmpPath)
	}

	hasher := sha256.New()
	// 同时写入文件与 hasher：io.MultiWriter 保证流式校验，不重复读。
	if _, err := io.Copy(io.MultiWriter(tmp, hasher), resp.Body); err != nil {
		cleanup()
		return fmt.Errorf("写入失败: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("关闭临时文件失败: %w", err)
	}

	// sha256 校验。
	got := hex.EncodeToString(hasher.Sum(nil))
	if got != sha256Hex {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("sha256 校验失败: got %s, want %s", got, sha256Hex)
	}

	// 原子替换到 dest。
	if err := os.Rename(tmpPath, dest); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("重命名失败: %w", err)
	}
	return nil
}
