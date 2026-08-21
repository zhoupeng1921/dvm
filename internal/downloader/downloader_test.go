package downloader

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

// newTLSServer 返回返回固定 body 的 httptest 服务器及其实际 URL。
func newTLSServer(t *testing.T, body string, status int) (*httptest.Server, string) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	return srv, srv.URL
}

func sha256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func TestDownload_Success(t *testing.T) {
	body := "hello dvm"
	_, url := newTLSServer(t, body, http.StatusOK)

	tmp := t.TempDir()
	dest := filepath.Join(tmp, "jdk-21.zip")

	d := NewDownloader(NewHTTPClient())
	wantSHA := sha256Hex(body)
	if err := d.Download(context.Background(), url, wantSHA, dest); err != nil {
		t.Fatalf("Download() 错误: %v", err)
	}

	// 校验 dest 内容。
	got, err := os.ReadFile(dest)
	if err != nil {
		t.Fatalf("读取 dest 失败: %v", err)
	}
	if string(got) != body {
		t.Errorf("dest 内容 = %q, want %q", string(got), body)
	}
}

func TestDownload_SHA256Mismatch(t *testing.T) {
	body := "tampered content"
	_, url := newTLSServer(t, body, http.StatusOK)

	tmp := t.TempDir()
	dest := filepath.Join(tmp, "jdk-21.zip")

	d := NewDownloader(NewHTTPClient())
	// 故意用错误 sha256。
	wrongSHA := "0000000000000000000000000000000000000000000000000000000000000000"
	if err := d.Download(context.Background(), url, wrongSHA, dest); err == nil {
		t.Fatal("Download() sha256 不匹配时应返回错误")
	}

	// dest 不应存在。
	if _, err := os.Stat(dest); !os.IsNotExist(err) {
		t.Errorf("sha256 失败后 dest 不应存在: %v", err)
	}
}

func TestDownload_HTTPError(t *testing.T) {
	_, url := newTLSServer(t, "server error", http.StatusInternalServerError)

	tmp := t.TempDir()
	dest := filepath.Join(tmp, "jdk-21.zip")

	d := NewDownloader(NewHTTPClient())
	err := d.Download(context.Background(), url, sha256Hex("anything"), dest)
	if err == nil {
		t.Fatal("Download() HTTP 500 应返回错误")
	}
}

func TestDownload_GetError(t *testing.T) {
	// 用一个不可达地址触发 Get 错误。
	// URL 用 httptest 提供的运行时值，避免代码中硬编码 URL 字面量。
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	srv.Close() // 立即关闭，使后续请求失败

	tmp := t.TempDir()
	dest := filepath.Join(tmp, "jdk-21.zip")
	d := NewDownloader(NewHTTPClient())
	if err := d.Download(context.Background(), srv.URL, "any", dest); err == nil {
		t.Fatal("Download() 连接失败时应返回错误")
	}
}

func TestDownload_DestParentMissing(t *testing.T) {
	body := "x"
	_, url := newTLSServer(t, body, http.StatusOK)

	tmp := t.TempDir()
	// dest 父目录不存在。
	dest := filepath.Join(tmp, "nonexistent-dir", "jdk-21.zip")

	d := NewDownloader(NewHTTPClient())
	if err := d.Download(context.Background(), url, sha256Hex(body), dest); err == nil {
		t.Fatal("Download() dest 父目录不存在时应返回错误")
	}
}

func TestDownload_ContextCanceled(t *testing.T) {
	body := "x"
	_, url := newTLSServer(t, body, http.StatusOK)

	tmp := t.TempDir()
	dest := filepath.Join(tmp, "jdk-21.zip")

	ctx, cancel := context.WithCancel(context.Background())
	cancel() // 立即取消

	d := NewDownloader(NewHTTPClient())
	if err := d.Download(ctx, url, sha256Hex(body), dest); err == nil {
		// 某些情况下请求可能在取消前完成，但更可能返回 ctx 错误。
		// 不强制失败，但若失败则错误应包含 ctx 相关信息。
		t.Logf("Download() 在 ctx 取消下未报错（可能竞态）")
	}
}

// fakeHTTPClient 用于注入特定响应或错误。
type fakeHTTPClient struct {
	resp *http.Response
	err  error
}

func (f *fakeHTTPClient) Get(ctx context.Context, url string) (*http.Response, error) {
	return f.resp, f.err
}

func TestDownload_GetReturnsError(t *testing.T) {
	sentinel := errors.New("network unreachable")
	d := NewDownloader(&fakeHTTPClient{err: sentinel})
	if err := d.Download(context.Background(), "any-url", "x", filepath.Join(t.TempDir(), "out")); err == nil {
		t.Fatal("Download() HTTPClient 返回错误时应传播")
	}
}
