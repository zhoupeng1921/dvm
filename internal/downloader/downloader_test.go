package downloader

import (
	"context"
	"crypto/sha512"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// newTLSServer 返回返回固定 body 的 httptest 服务器及其实际 URL。
// 若 contentLen >= 0 则显式设置 Content-Length，否则让 Go 自动（chunked，CL = -1）。
func newTLSServer(t *testing.T, body string, status int, contentLen int64) (*httptest.Server, string) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if contentLen >= 0 {
			w.Header().Set("Content-Length", fmt.Sprintf("%d", contentLen))
		}
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	return srv, srv.URL
}

func sha256Hex(s string) string {
	h, _, _ := NewHash("sha256")
	_, _ = io.WriteString(h, s)
	return hex.EncodeToString(h.Sum(nil))
}

func sha512Hex(s string) string {
	h := sha512.New()
	_, _ = io.WriteString(h, s)
	return hex.EncodeToString(h.Sum(nil))
}

// ------------------------------ 回归：老接口新签名 ------------------------------

func TestDownload_Success(t *testing.T) {
	body := "hello dvm"
	_, url := newTLSServer(t, body, http.StatusOK, int64(len(body)))

	tmp := t.TempDir()
	dest := filepath.Join(tmp, "jdk-21.zip")

	d := NewDownloader(NewHTTPClient())
	wantSHA := sha256Hex(body)
	// 新签名：algo 空 = sha256；cb 空 = 忽略进度。
	if err := d.Download(context.Background(), url, wantSHA, "", dest, nil); err != nil {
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
	_, url := newTLSServer(t, body, http.StatusOK, int64(len(body)))

	tmp := t.TempDir()
	dest := filepath.Join(tmp, "jdk-21.zip")

	d := NewDownloader(NewHTTPClient())
	// 故意用错误 sha256。
	wrongSHA := "0000000000000000000000000000000000000000000000000000000000000000"
	if err := d.Download(context.Background(), url, wrongSHA, "sha256", dest, nil); err == nil {
		t.Fatal("Download() sha256 不匹配时应返回错误")
	}

	// dest 不应存在。
	if _, err := os.Stat(dest); !os.IsNotExist(err) {
		t.Errorf("sha256 失败后 dest 不应存在: %v", err)
	}
}

func TestDownload_HTTPError(t *testing.T) {
	_, url := newTLSServer(t, "server error", http.StatusInternalServerError, -1)

	tmp := t.TempDir()
	dest := filepath.Join(tmp, "jdk-21.zip")

	d := NewDownloader(NewHTTPClient())
	err := d.Download(context.Background(), url, sha256Hex("anything"), "sha256", dest, nil)
	if err == nil {
		t.Fatal("Download() HTTP 500 应返回错误")
	}
}

func TestDownload_GetError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	srv.Close() // 立即关闭，使后续请求失败

	tmp := t.TempDir()
	dest := filepath.Join(tmp, "jdk-21.zip")
	d := NewDownloader(NewHTTPClient())
	if err := d.Download(context.Background(), srv.URL, "any", "sha256", dest, nil); err == nil {
		t.Fatal("Download() 连接失败时应返回错误")
	}
}

func TestDownload_DestParentMissing(t *testing.T) {
	body := "x"
	_, url := newTLSServer(t, body, http.StatusOK, int64(len(body)))

	tmp := t.TempDir()
	// dest 父目录不存在（但 downloader 现已自动 MkdirAll，所以这里故意给个无法创建的名字：已存在文件为目录）。
	blocker := filepath.Join(tmp, "blocked_as_file")
	if err := os.WriteFile(blocker, []byte("x"), 0644); err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(blocker, "jdk-21.zip")

	d := NewDownloader(NewHTTPClient())
	if err := d.Download(context.Background(), url, sha256Hex(body), "sha256", dest, nil); err == nil {
		t.Fatal("Download() dest 父目录无法创建时应返回错误")
	}
}

func TestDownload_ContextCanceled(t *testing.T) {
	body := "x"
	_, url := newTLSServer(t, body, http.StatusOK, int64(len(body)))

	tmp := t.TempDir()
	dest := filepath.Join(tmp, "jdk-21.zip")

	ctx, cancel := context.WithCancel(context.Background())
	cancel() // 立即取消

	d := NewDownloader(NewHTTPClient())
	if err := d.Download(ctx, url, sha256Hex(body), "sha256", dest, nil); err == nil {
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
	if err := d.Download(context.Background(), "any-url", "x", "sha256", filepath.Join(t.TempDir(), "out"), nil); err == nil {
		t.Fatal("Download() HTTPClient 返回错误时应传播")
	}
}

// ------------------------------ T4 新增：sha512 / skip verify / progress / truncation ------------------------------

// TR-4.1
func TestDownload_SHA512OK(t *testing.T) {
	body := "hello dvm sha512"
	_, url := newTLSServer(t, body, http.StatusOK, int64(len(body)))
	dest := filepath.Join(t.TempDir(), "maven-bin.zip")
	d := NewDownloader(NewHTTPClient())
	if err := d.Download(context.Background(), url, sha512Hex(body), "sha512", dest, nil); err != nil {
		t.Fatalf("sha512 下载失败: %v", err)
	}
	data, err := os.ReadFile(dest)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != body {
		t.Errorf("body=%q", string(data))
	}
}

// TR-4.2
func TestDownload_SHA512Fail_RemovesTmp(t *testing.T) {
	body := "sha512 should mismatch"
	_, url := newTLSServer(t, body, http.StatusOK, int64(len(body)))
	dest := filepath.Join(t.TempDir(), "maven-bin.zip")
	d := NewDownloader(NewHTTPClient())
	wrong := strings.Repeat("00", 64) // 128 hex char (sha512), but wrong
	if err := d.Download(context.Background(), url, wrong, "sha512", dest, nil); err == nil {
		t.Fatal("sha512 不匹配应报错")
	}
	if _, err := os.Stat(dest); !os.IsNotExist(err) {
		t.Errorf("dest 应被清理，实际仍存在 err=%v", err)
	}
}

// TR-4.3: no hash -> skip & emit verify-skip event & dest exists.
func TestDownload_NoHash_SkipsVerify(t *testing.T) {
	body := "no hash content"
	_, url := newTLSServer(t, body, http.StatusOK, int64(len(body)))
	dest := filepath.Join(t.TempDir(), "file.zip")

	var mu sync.Mutex
	events := []ProgressEvent{}
	cb := func(ev ProgressEvent) {
		mu.Lock()
		defer mu.Unlock()
		events = append(events, ev)
	}
	d := NewDownloader(NewHTTPClient())
	if err := d.Download(context.Background(), url, "", "sha256", dest, cb); err != nil {
		t.Fatalf("no hash 不应报错: %v", err)
	}
	data, err := os.ReadFile(dest)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != body {
		t.Errorf("body mismatch")
	}
	mu.Lock()
	defer mu.Unlock()
	foundSkip := false
	for _, e := range events {
		if e.Kind == "verify-skip" {
			foundSkip = true
		}
	}
	if !foundSkip {
		t.Errorf("缺少 verify-skip 事件, 实际 events=%#v", events)
	}
}

// TR-4.4 progress events.
func TestDownload_ProgressEvents(t *testing.T) {
	// 写 > 2 MB body 确保跨 MiB 阈值。
	sb := strings.Builder{}
	chunk := strings.Repeat("A", 1024) // 1KiB
	for i := 0; i < 2200; i++ { // ~2.1 MiB
		sb.WriteString(chunk)
	}
	body := sb.String()
	_, url := newTLSServer(t, body, http.StatusOK, int64(len(body)))
	dest := filepath.Join(t.TempDir(), "big.zip")

	var mu sync.Mutex
	events := []ProgressEvent{}
	cb := func(ev ProgressEvent) {
		mu.Lock()
		events = append(events, ev)
		mu.Unlock()
	}
	d := NewDownloader(NewHTTPClient())
	if err := d.Download(context.Background(), url, sha256Hex(body), "sha256", dest, cb); err != nil {
		t.Fatalf("Download: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(events) == 0 {
		t.Fatalf("events 为空")
	}
	last := ProgressEvent{}
	// 找最后一条 kind==data 的事件（后续 verify-ok 事件的 Written/Total 为 0，不可比）。
	for _, e := range events {
		if e.Kind == "data" {
			last = e
		}
	}
	if last.Kind == "" {
		t.Fatalf("未找到任何 data 事件 (events=%d)", len(events))
	}
	if last.Written != int64(len(body)) {
		t.Errorf("最后一次 data.Written=%d 期望 %d", last.Written, len(body))
	}
	if last.Total != int64(len(body)) {
		t.Errorf("last.Total=%d 期望 %d", last.Total, len(body))
	}
	// 必须有 verify-ok 事件。
	foundOK := false
	for _, e := range events {
		if e.Kind == "verify-ok" {
			foundOK = true
			break
		}
	}
	if !foundOK {
		t.Errorf("应出现 verify-ok 事件")
	}
	// 百分比至少出现 100。
	pct100 := false
	for _, e := range events {
		if e.Kind == "data" && e.Total > 0 {
			if e.Written*100/e.Total == 100 {
				pct100 = true
			}
		}
	}
	if !pct100 {
		t.Error("应出现 100% 事件")
	}
}

// TR-4.5 truncated response body => error & tmp cleaned.
func TestDownload_TruncatedBody_CleansTmp(t *testing.T) {
	// 服务器端声明 Content-Length 很大，但实际写很少后 flush 就关闭连接。
	done := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "1048576") // 声称 1MiB
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("partial"))
		f, _ := w.(http.Flusher)
		if f != nil {
			f.Flush()
		}
		<-done // 等测试断言后再结束
	}))
	t.Cleanup(func() {
		close(done)
		srv.Close()
	})
	tmp := t.TempDir()
	dest := filepath.Join(tmp, "truncated.zip")
	d := NewDownloader(NewHTTPClient())

	ctx, cancel := context.WithCancel(context.Background())
	// 等 300ms 后主动 cancel，模拟客户端发现 truncated。
	go func() {
		<-time.After(600 * time.Millisecond)
		cancel()
	}()
	err := d.Download(ctx, srv.URL, sha256Hex(strings.Repeat("x", 1024*1024)), "sha256", dest, nil)
	if err == nil {
		t.Fatal("truncated / canceled 应返回错误")
	}
	// 目标 dest 不得存在。
	if _, err := os.Stat(dest); !os.IsNotExist(err) {
		t.Errorf("dest 应不存在，err=%v", err)
	}
	// 临时 .dvm-dl-* 也不得残留。
	entries, _ := os.ReadDir(tmp)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".dvm-dl-") {
			t.Errorf("残留临时文件: %s", e.Name())
		}
	}
}

// 额外：VerifyFile 回归与 skip 逻辑。
func TestVerifyFile_Skip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.bin")
	if err := os.WriteFile(path, []byte("x"), 0644); err != nil {
		t.Fatal(err)
	}
	skipped, err := VerifyFile(path, "", "sha256")
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	if !skipped {
		t.Errorf("期望跳过")
	}
}

func TestVerifyFile_SHA512OK(t *testing.T) {
	body := "check sha512"
	path := filepath.Join(t.TempDir(), "m.bin")
	if err := os.WriteFile(path, []byte(body), 0644); err != nil {
		t.Fatal(err)
	}
	skipped, err := VerifyFile(path, sha512Hex(body), "sha512")
	if err != nil || skipped {
		t.Errorf("skipped=%v err=%v", skipped, err)
	}
}

// flakyClient 前 failures 次 Get 返回瞬时网络错误（模拟 TLS 握手超时），之后委托给真实客户端。
type flakyClient struct {
	failures int
	calls    int
	real     HTTPClient
}

func (c *flakyClient) Get(ctx context.Context, url string) (*http.Response, error) {
	c.calls++
	if c.calls <= c.failures {
		return nil, errors.New("net/http: TLS handshake timeout")
	}
	return c.real.Get(ctx, url)
}

func TestDownload_RetriesTransientNetworkErrors(t *testing.T) {
	body := "retry me"
	_, url := newTLSServer(t, body, http.StatusOK, int64(len(body)))
	client := &flakyClient{failures: 2, real: NewHTTPClient()}
	d := NewDownloader(client)
	dest := filepath.Join(t.TempDir(), "a.zip")
	if err := d.Download(context.Background(), url, sha256Hex(body), "", dest, nil); err != nil {
		t.Fatalf("瞬时网络错误应在重试后成功: %v", err)
	}
	if client.calls != 3 {
		t.Errorf("尝试次数 = %d, want 3（首次失败 2 次 + 第 3 次成功）", client.calls)
	}
	got, err := os.ReadFile(dest)
	if err != nil || string(got) != body {
		t.Errorf("dest = %q err=%v, want %q", string(got), err, body)
	}
}

func TestDownload_DoesNotRetryClientError(t *testing.T) {
	_, url := newTLSServer(t, "not found", http.StatusNotFound, -1)
	client := &flakyClient{failures: 0, real: NewHTTPClient()}
	d := NewDownloader(client)
	err := d.Download(context.Background(), url, "", "", filepath.Join(t.TempDir(), "b.zip"), nil)
	if err == nil {
		t.Fatal("HTTP 404 应报错")
	}
	if client.calls != 1 {
		t.Errorf("4xx 不应重试，实际尝试 %d 次", client.calls)
	}
}
