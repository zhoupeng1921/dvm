package updater

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gitee.com/zhoushouyi/dvm/internal/downloader"
)

// makeZip 构造只包含 dvm.exe（内容为 exeContent）的 zip 字节。
func makeZip(t *testing.T, exeContent string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.Create(exeBaseName())
	if err != nil {
		t.Fatalf("zip create: %v", err)
	}
	if _, err := w.Write([]byte(exeContent)); err != nil {
		t.Fatalf("zip write: %v", err)
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zip close: %v", err)
	}
	return buf.Bytes()
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func TestCompareVersions(t *testing.T) {
	tests := []struct {
		a, b string
		want int
	}{
		{"v0.2.0", "v0.2.0", 0},
		{"v0.2.1", "v0.2.0", 1},
		{"v0.10.0", "v0.9.9", 1},
		{"v0.2.0", "0.2.0", 0},
		{"v0.2.0-rc1", "v0.2.0", -1},
		{"v1.0", "v0.9.9", 1},
		{"v0.1.9", "v0.2", -1},
	}
	for _, tt := range tests {
		if got := CompareVersions(tt.a, tt.b); got != tt.want {
			t.Errorf("CompareVersions(%q,%q) = %d, want %d", tt.a, tt.b, got, tt.want)
		}
	}
}

func TestUpdateNeeded(t *testing.T) {
	m := &Manifest{Version: "v0.3.0", Commit: "def5678"}
	cases := []struct {
		name    string
		curVer  string
		curCmt  string
		force   bool
		want    bool
	}{
		{"newer version", "v0.2.0", "abc1234", false, true},
		{"same commit", "v0.2.0", "def5678", false, false},
		{"same commit force", "v0.2.0", "def5678", true, true},
		{"older manifest", "v1.0.0", "abc1234", false, false},
		{"same version new commit", "v0.3.0", "abc1234", false, true},
		{"same version local commit empty", "v0.3.0", "", false, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := UpdateNeeded(m, tc.curVer, tc.curCmt, tc.force); got != tc.want {
				t.Errorf("UpdateNeeded = %v, want %v", got, tc.want)
			}
		})
	}
	// 清单未提供 commit、版本号相同 → 无法区分构建，视为已是最新
	if UpdateNeeded(&Manifest{Version: "v0.3.0"}, "v0.3.0", "abc1234", false) {
		t.Error("同版本且清单无 commit 时不应更新")
	}
}

func TestFetchManifest(t *testing.T) {
	sum := sha256Hex([]byte("zip-bytes"))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/latest.json":
			_ = json.NewEncoder(w).Encode(Manifest{
				Version: "v0.3.0", Commit: "abc1234", BuildTime: "2026-12-30T10:00:00Z",
				URL: "https://example.invalid/dvm.zip", SHA256: strings.ToUpper(sum),
			})
		case "/bad.json":
			_, _ = w.Write([]byte("{not json"))
		case "/missing.json":
			_, _ = w.Write([]byte(`{"version":"v0.3.0"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	client := downloader.NewHTTPClient()
	m, err := FetchManifest(context.Background(), client, srv.URL+"/latest.json")
	if err != nil {
		t.Fatalf("FetchManifest 失败: %v", err)
	}
	if m.Version != "v0.3.0" || m.Commit != "abc1234" || m.SHA256 != sum {
		t.Errorf("解析结果异常: %+v", m)
	}
	if _, err := FetchManifest(context.Background(), client, srv.URL+"/bad.json"); err == nil {
		t.Error("非法 JSON 应返回错误")
	}
	if _, err := FetchManifest(context.Background(), client, srv.URL+"/missing.json"); err == nil {
		t.Error("缺少 url/sha256 应返回错误")
	}
	if _, err := FetchManifest(context.Background(), client, srv.URL+"/nope.json"); err == nil {
		t.Error("HTTP 404 应返回错误")
	}
}

func TestExtractExeFromZip(t *testing.T) {
	dir := t.TempDir()
	zipPath := filepath.Join(dir, "pkg.zip")
	if err := os.WriteFile(zipPath, makeZip(t, "NEW-BINARY"), 0644); err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(dir, "out.exe")
	if err := ExtractExeFromZip(zipPath, dest); err != nil {
		t.Fatalf("ExtractExeFromZip 失败: %v", err)
	}
	got, _ := os.ReadFile(dest)
	if string(got) != "NEW-BINARY" {
		t.Errorf("提取内容 = %q, want NEW-BINARY", got)
	}

	// 不含可执行文件的 zip 应报错
	emptyZip := filepath.Join(dir, "empty.zip")
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	_, _ = zw.Create("readme.txt")
	_ = zw.Close()
	_ = os.WriteFile(emptyZip, buf.Bytes(), 0644)
	if err := ExtractExeFromZip(emptyZip, filepath.Join(dir, "none.exe")); err == nil {
		t.Error("缺少 dvm 可执行文件应返回错误")
	}
}

func TestReplaceExe_RollbackOnRenameFailure(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "dvm.exe")
	newExe := filepath.Join(dir, "new.exe")
	_ = os.WriteFile(target, []byte("OLD"), 0755)
	_ = os.WriteFile(newExe, []byte("NEW"), 0755)

	orig := renameFile
	defer func() { renameFile = orig }()
	calls := 0
	renameFile = func(oldpath, newpath string) error {
		calls++
		if calls == 2 {
			return errors.New("simulated rename failure")
		}
		return orig(oldpath, newpath)
	}

	if _, err := ReplaceExe(newExe, target); err == nil {
		t.Fatal("第二次 rename 失败时应返回错误")
	}
	got, err := os.ReadFile(target)
	if err != nil {
		t.Fatalf("回滚后 target 应仍然存在: %v", err)
	}
	if string(got) != "OLD" {
		t.Errorf("回滚后 target 内容 = %q, want OLD", got)
	}
}

func TestRun_FullUpdate(t *testing.T) {
	zipData := makeZip(t, "NEW-BINARY-CONTENT")
	sum := sha256Hex(zipData)

	var srvURL string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/latest.json":
			_ = json.NewEncoder(w).Encode(Manifest{
				Version: "v0.3.0", Commit: "fff9999", BuildTime: "2026-12-30T10:00:00Z",
				URL: srvURL + "/dvm.zip", SHA256: sum,
			})
		case "/dvm.zip":
			_, _ = w.Write(zipData)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	srvURL = srv.URL

	dir := t.TempDir()
	target := filepath.Join(dir, exeBaseName())
	if err := os.WriteFile(target, []byte("OLD-BINARY"), 0755); err != nil {
		t.Fatal(err)
	}
	relinkCalls := 0
	var out bytes.Buffer
	res, err := Run(context.Background(), Options{
		ManifestURL:    srv.URL + "/latest.json",
		CurrentVersion: "v0.2.0",
		CurrentCommit:  "abc1234",
		Client:         downloader.NewHTTPClient(),
		ExecPath:       func() (string, error) { return target, nil },
		Relink:         func() (int, error) { relinkCalls++; return 5, nil },
		Out:            &out,
		WorkDir:        dir,
	})
	if err != nil {
		t.Fatalf("Run 失败: %v\noutput: %s", err, out.String())
	}
	if !res.Updated {
		t.Fatal("res.Updated 应为 true")
	}
	if relinkCalls != 1 || res.ShimsRelinked != 5 {
		t.Errorf("relink 调用次数=%d, ShimsRelinked=%d, want 1 / 5", relinkCalls, res.ShimsRelinked)
	}
	got, _ := os.ReadFile(target)
	if string(got) != "NEW-BINARY-CONTENT" {
		t.Errorf("替换后内容 = %q, want NEW-BINARY-CONTENT", got)
	}
	backup, err := os.ReadFile(res.BackupPath)
	if err != nil {
		t.Fatalf("备份文件应存在: %v", err)
	}
	if string(backup) != "OLD-BINARY" {
		t.Errorf("备份内容 = %q, want OLD-BINARY", backup)
	}
	// 临时新文件不应残留在目录里
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".dvm-new-") {
			t.Errorf("残留临时文件: %s", e.Name())
		}
	}
	if !strings.Contains(out.String(), "Already up to date.") && !strings.Contains(out.String(), "Replaced:") {
		t.Errorf("输出缺少关键提示: %s", out.String())
	}
}

func TestRun_ChecksumMismatchLeavesTargetUntouched(t *testing.T) {
	zipData := makeZip(t, "EVIL")
	dir := t.TempDir()
	target := filepath.Join(dir, exeBaseName())
	_ = os.WriteFile(target, []byte("OLD-BINARY"), 0755)

	var srvURL string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/latest.json":
			_ = json.NewEncoder(w).Encode(Manifest{
				Version: "v0.3.0", Commit: "fff9999",
				URL: srvURL + "/dvm.zip", SHA256: strings.Repeat("0", 64),
			})
		case "/dvm.zip":
			_, _ = w.Write(zipData)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	srvURL = srv.URL

	relinkCalls := 0
	_, err := Run(context.Background(), Options{
		ManifestURL:    srv.URL + "/latest.json",
		CurrentVersion: "v0.2.0",
		CurrentCommit:  "abc1234",
		Client:         downloader.NewHTTPClient(),
		ExecPath:       func() (string, error) { return target, nil },
		Relink:         func() (int, error) { relinkCalls++; return 0, nil },
		WorkDir:        dir,
	})
	if err == nil {
		t.Fatal("SHA256 不匹配应返回错误")
	}
	got, _ := os.ReadFile(target)
	if string(got) != "OLD-BINARY" {
		t.Errorf("校验失败后 target 不应被替换，实际内容 = %q", got)
	}
	if relinkCalls != 0 {
		t.Errorf("校验失败不应重链 shim，实际调用 %d 次", relinkCalls)
	}
}

func TestRun_CheckOnlyAndUpToDate(t *testing.T) {
	var srvURL string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/latest.json" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(Manifest{
			Version: "v0.3.0", Commit: "fff9999",
			URL: srvURL + "/dvm.zip", SHA256: strings.Repeat("a", 64),
		})
	}))
	defer srv.Close()
	srvURL = srv.URL

	dir := t.TempDir()
	target := filepath.Join(dir, exeBaseName())
	_ = os.WriteFile(target, []byte("OLD"), 0755)

	// --check：有更新但不应下载/替换
	var out bytes.Buffer
	res, err := Run(context.Background(), Options{
		ManifestURL:    srv.URL + "/latest.json",
		CurrentVersion: "v0.2.0",
		CurrentCommit:  "abc1234",
		CheckOnly:      true,
		Client:         downloader.NewHTTPClient(),
		ExecPath:       func() (string, error) { return target, nil },
		Out:            &out,
	})
	if err != nil {
		t.Fatalf("Run(check) 失败: %v", err)
	}
	if !res.NeedsUpdate || res.Updated {
		t.Errorf("check 模式: NeedsUpdate=%v Updated=%v, want true/false", res.NeedsUpdate, res.Updated)
	}
	if got, _ := os.ReadFile(target); string(got) != "OLD" {
		t.Errorf("check 模式不应修改 target: %q", got)
	}

	// 同一 commit：直接判定已是最新，不触网下载
	out.Reset()
	res, err = Run(context.Background(), Options{
		ManifestURL:    srv.URL + "/latest.json",
		CurrentVersion: "v0.3.0",
		CurrentCommit:  "fff9999",
		Client:         downloader.NewHTTPClient(),
		ExecPath:       func() (string, error) { return target, nil },
		Out:            &out,
	})
	if err != nil {
		t.Fatalf("Run(up-to-date) 失败: %v", err)
	}
	if res.NeedsUpdate || res.Updated {
		t.Errorf("同 commit 不应更新: NeedsUpdate=%v Updated=%v", res.NeedsUpdate, res.Updated)
	}
	if !strings.Contains(out.String(), "Already up to date.") {
		t.Errorf("输出缺少 up to date 提示: %s", out.String())
	}
}
