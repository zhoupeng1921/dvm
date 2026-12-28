// Package downloader 提供 HTTP 下载与 sha256/sha512 校验抽象。
//
// 所有下载 URL 均由调用方传入（来自 registry manifest 运行时数据），
// 本包绝不硬编码任何 URL（AI_RULES 规则 8）。
package downloader

import (
	"context"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// ProgressEvent 描述下载进度事件。
// 当 Kind == "data" 时，Written / Total 字段有效；
// Kind == "verify-skip" 表示未提供哈希，校验已跳过；
// Kind == "verify-ok" 表示哈希校验通过；
// Kind == "verify-fail" 表示哈希校验失败。
type ProgressEvent struct {
	Kind    string
	Written int64
	Total   int64
	Algo    string
	WantHex string
	GotHex  string
}

// ProgressCallback 接收安装过程中进度事件；调用方负责过滤/渲染。
// 实现必须幂等且无阻塞副作用；为 nil 表示忽略事件。
type ProgressCallback func(ev ProgressEvent)

// Downloader 负责下载文件并校验 checksum。
// 支持 sha256 与 sha512；未提供哈希时跳过校验（仍落盘），但发出 verify-skip 事件。
type Downloader interface {
	// Download 从 url 下载到 dest。
	// algo: "" / "sha256" → SHA-256；"sha512" → SHA-512；其他值返回错误。
	// checksumHex 为空则跳过校验，并通过 cb 发送 verify-skip 事件。
	// total（Content-Length）未知时传 -1，cb 中 Total 也会为 -1。
	Download(ctx context.Context, url, checksumHex, algo, dest string, cb ProgressCallback) error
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

// NewHash 根据 algo 返回对应的 hash.Hash；未传 algo 默认 sha256。
// 返回 (hash, normalizedAlgo, error)。normalizedAlgo 用于日志打印。
func NewHash(algo string) (hash.Hash, string, error) {
	switch strings.ToLower(strings.TrimSpace(algo)) {
	case "", "sha256":
		return sha256.New(), "sha256", nil
	case "sha512":
		return sha512.New(), "sha512", nil
	default:
		return nil, "", fmt.Errorf("不支持的 hash 算法: %q（仅支持 sha256, sha512）", algo)
	}
}

// VerifyFile 纯函数：对已存在的文件按指定算法做 hash 校验。
// checksumHex 为空时跳过，返回 skipped=true, err=nil。
// algo 为空默认 sha256。
func VerifyFile(path, checksumHex, algo string) (skipped bool, err error) {
	if strings.TrimSpace(checksumHex) == "" {
		return true, nil
	}
	h, normalized, err := NewHash(algo)
	if err != nil {
		return false, err
	}
	f, err := os.Open(path)
	if err != nil {
		return false, fmt.Errorf("打开文件失败: %w", err)
	}
	defer f.Close()
	if _, err := io.Copy(h, f); err != nil {
		return false, fmt.Errorf("读取文件失败: %w", err)
	}
	got := hex.EncodeToString(h.Sum(nil))
	if !strings.EqualFold(got, strings.TrimSpace(checksumHex)) {
		return false, fmt.Errorf("%s 校验失败: got %s, want %s", normalized, got, strings.TrimSpace(checksumHex))
	}
	return false, nil
}

const (
	progressMinInterval = 500 * time.Millisecond
	progressMinBytes    = 1024 * 1024 // 1 MiB
)

// 下载重试策略：TLS 握手超时 / 连接被重置 / 5xx 这类瞬时网络故障很常见
// （尤其 GitHub Release 直连），重试几次通常能成功，不必让用户手动重来。
const (
	downloadMaxAttempts    = 3
	downloadRetryBaseDelay = 1 * time.Second // 退避基数：1s、2s
)

// retryableError 标记"可以整次重来"的下载错误（网络/瞬时 5xx）。
// checksum 不匹配、本地写文件失败、4xx 等不可重试错误不包装它。
type retryableError struct{ err error }

func (e *retryableError) Error() string { return e.err.Error() }
func (e *retryableError) Unwrap() error { return e.err }

func retryablef(format string, args ...any) error {
	return &retryableError{err: fmt.Errorf(format, args...)}
}

// Download 流式下载到临时文件，校验 hash 后 rename 到 dest。
// cb 可以为 nil；否则会在每次下载阈值跨越时发出 ProgressEvent。
// 遇到可重试的网络错误时最多尝试 downloadMaxAttempts 次（指数退避）。
func (d *httpDownloader) Download(ctx context.Context, url, checksumHex, algo, dest string, cb ProgressCallback) error {
	var lastErr error
	for attempt := 1; attempt <= downloadMaxAttempts; attempt++ {
		err := d.downloadOnce(ctx, url, checksumHex, algo, dest, cb)
		if err == nil {
			return nil
		}
		var re *retryableError
		if !errors.As(err, &re) {
			return err
		}
		lastErr = err
		if attempt == downloadMaxAttempts {
			break
		}
		// 退避等待期间响应 ctx 取消
		delay := downloadRetryBaseDelay * time.Duration(1<<(attempt-1))
		select {
		case <-ctx.Done():
			return fmt.Errorf("下载被取消: %w", ctx.Err())
		case <-time.After(delay):
		}
	}
	return fmt.Errorf("%w（已重试 %d 次仍失败，可检查网络或设置 HTTPS_PROXY 走代理）", lastErr, downloadMaxAttempts)
}

// downloadOnce 执行一次完整下载尝试。
func (d *httpDownloader) downloadOnce(ctx context.Context, url, checksumHex, algo, dest string, cb ProgressCallback) error {
	send := func(ev ProgressEvent) {
		if cb == nil {
			return
		}
		defer func() { _ = recover() }() // 避免恶意 panicking cb 污染下载
		cb(ev)
	}
	resp, err := d.client.Get(ctx, url)
	if err != nil {
		return retryablef("下载失败: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		// 5xx / 408 / 429 视为瞬时故障可重试；其余 4xx 直接报错
		if resp.StatusCode >= 500 || resp.StatusCode == 408 || resp.StatusCode == 429 {
			return retryablef("下载失败: HTTP %d", resp.StatusCode)
		}
		return fmt.Errorf("下载失败: HTTP %d", resp.StatusCode)
	}

	h, _, err := NewHash(algo)
	if err != nil {
		return err
	}
	noVerify := strings.TrimSpace(checksumHex) == ""

	// 写入临时文件（同目录，保证 rename 同分区原子）。
	if err := os.MkdirAll(filepath.Dir(dest), 0755); err != nil {
		return fmt.Errorf("创建缓存目录失败: %w", err)
	}
	tmp, err := os.CreateTemp(filepath.Dir(dest), ".dvm-dl-*")
	if err != nil {
		return fmt.Errorf("创建临时文件失败: %w", err)
	}
	tmpPath := tmp.Name()
	cleanup := func() {
		tmp.Close()
		_ = os.Remove(tmpPath)
	}

	total := resp.ContentLength // -1 表示未知
	var written int64
	lastSend := time.Now()
	lastPercent := int64(-1)

	buf := make([]byte, 64*1024)
	for {
		if err := ctx.Err(); err != nil {
			cleanup()
			return fmt.Errorf("下载被取消: %w", err)
		}
		nr, rerr := resp.Body.Read(buf)
		if nr > 0 {
			if _, werr := tmp.Write(buf[:nr]); werr != nil {
				cleanup()
				return fmt.Errorf("写入临时文件失败: %w", werr)
			}
			// 若要求校验：同步写入 hasher（与 io.MultiWriter 等价，但便于细粒度控制）
			if !noVerify {
				if _, herr := h.Write(buf[:nr]); herr != nil {
					cleanup()
					return fmt.Errorf("hash 更新失败: %w", herr)
				}
			}
			written += int64(nr)

			// 进度回调：按 (字节阈值 || 时间阈值 || 百分比跳变) 发送，避免刷屏。
			var pct int64 = -1
			if total > 0 {
				pct = written * 100 / total
			}
			shouldSend := (written%progressMinBytes == 0) ||
				time.Since(lastSend) >= progressMinInterval ||
				(pct >= 0 && pct != lastPercent)
			if shouldSend && written > 0 {
				lastSend = time.Now()
				if pct >= 0 {
					lastPercent = pct
				}
				send(ProgressEvent{Kind: "data", Written: written, Total: total})
			}
		}
		if rerr != nil {
			if errors.Is(rerr, io.EOF) {
				break
			}
			cleanup()
			return retryablef("读取下载流失败: %w", rerr)
		}
	}
	if err := tmp.Close(); err != nil {
		cleanup()
		return fmt.Errorf("关闭临时文件失败: %w", err)
	}
	// 至少发一次 final（即使 total 未知），保证调用方知道下载完成。
	send(ProgressEvent{Kind: "data", Written: written, Total: total})

	if noVerify {
		send(ProgressEvent{Kind: "verify-skip"})
	} else {
		got := hex.EncodeToString(h.Sum(nil))
		want := strings.ToLower(strings.TrimSpace(checksumHex))
		if got != want {
			_ = os.Remove(tmpPath)
			send(ProgressEvent{Kind: "verify-fail", GotHex: got, WantHex: want})
			_, _, algoName, _ := func() (string, string, string, error) {
				a, n, e := NewHash(algo)
				_ = a
				return "", "", n, e
			}()
			return fmt.Errorf("%s 校验失败: got %s, want %s", algoName, got, want)
		}
		send(ProgressEvent{Kind: "verify-ok", GotHex: got, WantHex: want})
	}

	if err := os.Rename(tmpPath, dest); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("重命名失败: %w", err)
	}
	return nil
}
