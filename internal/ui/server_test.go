package ui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"gitee.com/zhoushouyi/dvm/internal/app"
)

// fakeBackend 实现 Backend，记录调用参数并返回预设结果。
type fakeBackend struct {
	overview    *app.Overview
	overviewErr error

	useRes     *app.UseResult
	useErr     error
	lastTool   string
	lastVer    string
	installRes *app.InstallResult
	installErr error
	progress   []string

	removeRes *app.RemoveResult
	removeErr error

	tools    []app.ToolAvailability
	versions *app.ToolVersions
	regErr   error

	mirrorState  *app.MirrorState
	mirrorErr    error
	setMirrorErr error

	// blockUntilCancel 为 true 时 Install 阻塞到 ctx 被取消；started 在进入 Install 时关闭
	blockUntilCancel bool
	started          chan struct{}

	// 维护中心：doctor / clean / prune / update
	doctorRep    *app.DoctorReport
	doctorErr    error
	cleanRep     *app.CleanReport
	cleanErr     error
	lastCleanTgt string
	lastCleanApp bool

	pruneRep       *app.PruneReport
	pruneErr       error
	lastPruneTool  string
	lastPruneAll   bool
	lastPruneKeep  int
	lastPruneApply bool

	updateCheckRep *app.UpdateCheckReport
	updateCheckErr error
	lastCheckTool  string

	updateRes      *app.UpdateResult
	updateErr      error
	updateProgress []string
	lastUpdateSpec string
	lastUpdateForce bool

	// 真实版本核对
	realVersions    []app.RealVersion
	realVersionsErr error

	// 分组
	groupUseName     string
	groupUseRes      []app.UseResult
	groupUseErr      error
	groupSaveName    string
	groupSaveErr     error
	groupCreateName  string
	groupCreateTools map[string]string
	groupCreateErr   error
	groupRemoveName  string
	groupRemoveErr   error
	groupBindName    string
	groupBindDir     string
	groupBindRes     *app.ProjectView
	groupBindErr     error
	groupUnbindCnt   int
	groupUnbindErr   error
}

func (f *fakeBackend) GroupUnbind() error {
	f.groupUnbindCnt++
	return f.groupUnbindErr
}

func (f *fakeBackend) GroupBindDir(name, dir string) (*app.ProjectView, error) {
	f.groupBindName, f.groupBindDir = name, dir
	if f.groupBindErr != nil {
		return nil, f.groupBindErr
	}
	if f.groupBindRes != nil {
		return f.groupBindRes, nil
	}
	return &app.ProjectView{File: ".dvm.toml", Group: name}, nil
}

func (f *fakeBackend) GroupUse(_ context.Context, name string) ([]app.UseResult, error) {
	f.groupUseName = name
	if f.groupUseErr != nil {
		return nil, f.groupUseErr
	}
	return f.groupUseRes, nil
}

func (f *fakeBackend) GroupSave(name string) (*app.GroupView, error) {
	f.groupSaveName = name
	if f.groupSaveErr != nil {
		return nil, f.groupSaveErr
	}
	return &app.GroupView{Name: name, Matched: true}, nil
}

func (f *fakeBackend) GroupCreate(name string, tools map[string]string) (*app.GroupView, error) {
	f.groupCreateName, f.groupCreateTools = name, tools
	if f.groupCreateErr != nil {
		return nil, f.groupCreateErr
	}
	return &app.GroupView{Name: name, Tools: tools}, nil
}

func (f *fakeBackend) GroupRemove(name string) error {
	f.groupRemoveName = name
	return f.groupRemoveErr
}

func (f *fakeBackend) RealVersions(_ context.Context) ([]app.RealVersion, error) {
	if f.realVersionsErr != nil {
		return nil, f.realVersionsErr
	}
	return f.realVersions, nil
}

func (f *fakeBackend) Doctor() (*app.DoctorReport, error) {
	if f.doctorErr != nil {
		return nil, f.doctorErr
	}
	return f.doctorRep, nil
}

func (f *fakeBackend) Clean(target string, apply bool) (*app.CleanReport, error) {
	f.lastCleanTgt, f.lastCleanApp = target, apply
	if f.cleanErr != nil {
		return nil, f.cleanErr
	}
	return f.cleanRep, nil
}

func (f *fakeBackend) Prune(_ context.Context, tool string, all bool, keep int, apply bool, _ func(string)) (*app.PruneReport, error) {
	f.lastPruneTool, f.lastPruneAll, f.lastPruneKeep, f.lastPruneApply = tool, all, keep, apply
	if f.pruneErr != nil {
		return nil, f.pruneErr
	}
	return f.pruneRep, nil
}

func (f *fakeBackend) UpdateCheck(_ context.Context, tool string) (*app.UpdateCheckReport, error) {
	f.lastCheckTool = tool
	if f.updateCheckErr != nil {
		return nil, f.updateCheckErr
	}
	return f.updateCheckRep, nil
}

func (f *fakeBackend) Update(_ context.Context, spec string, force bool, progress func(string)) (*app.UpdateResult, error) {
	f.lastUpdateSpec, f.lastUpdateForce = spec, force
	for _, line := range f.updateProgress {
		if progress != nil {
			progress(line)
		}
	}
	if f.updateErr != nil {
		return nil, f.updateErr
	}
	return f.updateRes, nil
}

func (f *fakeBackend) MirrorOptions(tool string) (*app.MirrorState, error) {
	if f.mirrorErr != nil {
		return nil, f.mirrorErr
	}
	if f.mirrorState != nil {
		return f.mirrorState, nil
	}
	return &app.MirrorState{
		Tool:    tool,
		Current: "official",
		Options: []app.MirrorOption{{Value: "official", Label: "官方源（直连）"}},
	}, nil
}

func (f *fakeBackend) SetMirror(tool, value string) error {
	f.lastTool, f.lastVer = tool, value
	if f.setMirrorErr != nil {
		return f.setMirrorErr
	}
	return nil
}

func (f *fakeBackend) Overview(context.Context) (*app.Overview, error) {
	if f.overviewErr != nil {
		return nil, f.overviewErr
	}
	return f.overview, nil
}

func (f *fakeBackend) Use(_ context.Context, tool, version string) (*app.UseResult, error) {
	f.lastTool, f.lastVer = tool, version
	if f.useErr != nil {
		return nil, f.useErr
	}
	return f.useRes, nil
}

func (f *fakeBackend) Install(ctx context.Context, tool, version string, progress func(string)) (*app.InstallResult, error) {
	f.lastTool, f.lastVer = tool, version
	for _, line := range f.progress {
		progress(line)
	}
	// blockUntilCancel：模拟一个会一直跑到被取消/超时的安装任务
	if f.blockUntilCancel {
		if f.started != nil {
			close(f.started)
		}
		<-ctx.Done()
		return nil, ctx.Err()
	}
	if f.installErr != nil {
		return nil, f.installErr
	}
	return f.installRes, nil
}

func (f *fakeBackend) Remove(_ context.Context, tool, version string, progress func(string)) (*app.RemoveResult, error) {
	f.lastTool, f.lastVer = tool, version
	if f.removeErr != nil {
		return nil, f.removeErr
	}
	if progress != nil {
		progress("Removing: " + tool + "@" + version)
	}
	return f.removeRes, nil
}

func (f *fakeBackend) AvailableTools(context.Context) ([]app.ToolAvailability, error) {
	if f.regErr != nil {
		return nil, f.regErr
	}
	return f.tools, nil
}

func (f *fakeBackend) AvailableVersions(_ context.Context, tool, query string) (*app.ToolVersions, error) {
	f.lastTool, f.lastVer = tool, query
	if f.regErr != nil {
		return nil, f.regErr
	}
	return f.versions, nil
}

const testToken = "test-token-abc"

func do(t *testing.T, h http.Handler, method, target, body, token, host string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	req.Host = host
	if token != "" {
		req.Header.Set("X-DVM-Token", token)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestIndexRequiresTokenAndInjectsIt(t *testing.T) {
	h := NewServer(&fakeBackend{}, testToken).Handler()

	rec := do(t, h, http.MethodGet, "/", "", "", "127.0.0.1:7777")
	if rec.Code != http.StatusForbidden {
		t.Fatalf("无 token 访问首页 = %d, want 403", rec.Code)
	}

	rec = do(t, h, http.MethodGet, "/?token="+testToken, "", "", "127.0.0.1:7777")
	if rec.Code != http.StatusOK {
		t.Fatalf("带 token 访问首页 = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, testToken) {
		t.Error("首页未注入 token")
	}
	if strings.Contains(body, tokenPlaceholder) {
		t.Error("首页仍残留 token 占位符")
	}
}

func TestGuardRejectsForeignHost(t *testing.T) {
	h := NewServer(&fakeBackend{}, testToken).Handler()
	rec := do(t, h, http.MethodGet, "/api/overview", "", testToken, "evil.example:80")
	if rec.Code != http.StatusForbidden {
		t.Fatalf("非回环 Host = %d, want 403", rec.Code)
	}
}

func TestGuardSetsSecurityHeaders(t *testing.T) {
	h := NewServer(&fakeBackend{overview: &app.Overview{}}, testToken).Handler()
	rec := do(t, h, http.MethodGet, "/api/overview", "", testToken, "127.0.0.1:7777")
	if got := rec.Header().Get("X-Frame-Options"); got != "DENY" {
		t.Errorf("X-Frame-Options = %q", got)
	}
	if got := rec.Header().Get("Content-Security-Policy"); got != "frame-ancestors 'none'" {
		t.Errorf("CSP = %q", got)
	}
}

func TestAPIRequiresToken(t *testing.T) {
	h := NewServer(&fakeBackend{overview: &app.Overview{}}, testToken).Handler()

	rec := do(t, h, http.MethodGet, "/api/overview", "", "", "127.0.0.1:7777")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("无 token 调用 API = %d, want 401", rec.Code)
	}

	rec = do(t, h, http.MethodGet, "/api/overview", "", "wrong-token", "127.0.0.1:7777")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("错误 token 调用 API = %d, want 401", rec.Code)
	}

	rec = do(t, h, http.MethodGet, "/api/overview", "", testToken, "127.0.0.1:7777")
	if rec.Code != http.StatusOK {
		t.Fatalf("正确 token 调用 API = %d, want 200", rec.Code)
	}
}

func TestOverviewReturnsJSON(t *testing.T) {
	overview := &app.Overview{
		Root:     "/home/u/.dvm",
		Runtimes: "/home/u/.dvm/runtimes",
		Shims:    "/home/u/.dvm/shims",
		Active:   map[string]string{"jdk": "21.0.10"},
		Tools: []app.ToolView{{
			Tool:   "jdk",
			Active: "21.0.10",
			Versions: []app.VersionView{
				{Version: "21.0.10", DirName: "21.0.10", Path: "/home/u/.dvm/runtimes/jdk/21.0.10", Active: true},
			},
		}},
	}
	h := NewServer(&fakeBackend{overview: overview}, testToken).Handler()
	rec := do(t, h, http.MethodGet, "/api/overview", "", testToken, "127.0.0.1:7777")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}

	var got app.Overview
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("响应不是合法 JSON: %v", err)
	}
	if len(got.Tools) != 1 || got.Tools[0].Tool != "jdk" || !got.Tools[0].Versions[0].Active {
		t.Errorf("响应内容不符: %+v", got)
	}
}

func TestUseEndpoint(t *testing.T) {
	fb := &fakeBackend{useRes: &app.UseResult{Tool: "maven", Requested: "3", Resolved: "3.9.16", ShimsChanged: true}}
	h := NewServer(fb, testToken).Handler()

	rec := do(t, h, http.MethodPost, "/api/use", `{"tool":"maven","version":"3"}`, testToken, "127.0.0.1:7777")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if fb.lastTool != "maven" || fb.lastVer != "3" {
		t.Errorf("backend 收到参数 = %q %q", fb.lastTool, fb.lastVer)
	}
	var got app.UseResult
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("解析响应失败: %v", err)
	}
	if got.Resolved != "3.9.16" {
		t.Errorf("Resolved = %q, want 3.9.16", got.Resolved)
	}

	// 业务错误映射为 400 + error 文本
	fb.useErr = errors.New("运行时未安装: maven@9")
	rec = do(t, h, http.MethodPost, "/api/use", `{"tool":"maven","version":"9"}`, testToken, "127.0.0.1:7777")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("业务错误 status = %d, want 400", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "运行时未安装") {
		t.Errorf("错误文本未透传: %s", rec.Body.String())
	}

	// 空参数直接拒绝，不调用 backend
	rec = do(t, h, http.MethodPost, "/api/use", `{"tool":"","version":""}`, testToken, "127.0.0.1:7777")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("空参数 status = %d, want 400", rec.Code)
	}

	// 方法不允许
	rec = do(t, h, http.MethodGet, "/api/use", "", testToken, "127.0.0.1:7777")
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET /api/use status = %d, want 405", rec.Code)
	}
}

func TestInstallSSEStreamsProgressThenDone(t *testing.T) {
	fb := &fakeBackend{
		progress:   []string{"解析元数据: maven@3", "下载完成"},
		installRes: &app.InstallResult{Tool: "maven", Requested: "3", Resolved: "3.9.16"},
	}
	h := NewServer(fb, testToken).Handler()

	rec := do(t, h, http.MethodPost, "/api/install", `{"tool":"maven","version":"3"}`, testToken, "127.0.0.1:7777")
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/install status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var start struct {
		JobID string `json:"jobId"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &start); err != nil || start.JobID == "" {
		t.Fatalf("未拿到 jobId: %s (%v)", rec.Body.String(), err)
	}

	// token 通过 query 传入（EventSource 无法设置自定义头）
	rec = do(t, h, http.MethodGet, "/api/install/events?job="+start.JobID+"&token="+testToken, "", "", "127.0.0.1:7777")
	if rec.Code != http.StatusOK {
		t.Fatalf("SSE status = %d", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
		t.Errorf("Content-Type = %q", ct)
	}
	body := rec.Body.String()
	for _, want := range []string{`"type":"progress"`, "解析元数据: maven@3", `"type":"done"`, `"resolved":"3.9.16"`} {
		if !strings.Contains(body, want) {
			t.Errorf("SSE 输出缺少 %q\n实际: %s", want, body)
		}
	}

	// 未知 job → 404
	rec = do(t, h, http.MethodGet, "/api/install/events?job=nope&token="+testToken, "", "", "127.0.0.1:7777")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("未知 job status = %d, want 404", rec.Code)
	}
}

// TestInstallSSE_LargeProgressNoEventDrop 回归：早期实现用容量 64 的 channel 转发事件，
// 进度行一多就会丢弃末尾的 done，导致前端收不到"安装完成"、左侧列表不刷新。
// 现在事件改为只追加切片 + 下标游标，必须一条不丢且以 done 收尾。
func TestInstallSSE_LargeProgressNoEventDrop(t *testing.T) {
	lines := make([]string, 300)
	for i := range lines {
		lines[i] = fmt.Sprintf("progress line %d", i+1)
	}
	fb := &fakeBackend{
		progress:   lines,
		installRes: &app.InstallResult{Tool: "go", Requested: "1.27", Resolved: "1.27.5"},
	}
	h := NewServer(fb, testToken).Handler()

	rec := do(t, h, http.MethodPost, "/api/install", `{"tool":"go","version":"1.27"}`, testToken, "127.0.0.1:7777")
	var start struct {
		JobID string `json:"jobId"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &start); err != nil || start.JobID == "" {
		t.Fatalf("未拿到 jobId: %s (%v)", rec.Body.String(), err)
	}

	rec = do(t, h, http.MethodGet, "/api/install/events?job="+start.JobID+"&token="+testToken, "", "", "127.0.0.1:7777")
	body := rec.Body.String()
	for _, want := range []string{`"line":"progress line 1"}`, `"line":"progress line 150"}`, `"line":"progress line 300"}`, `"type":"done"`, `"resolved":"1.27.5"`} {
		if !strings.Contains(body, want) {
			t.Errorf("SSE 输出缺少 %q", want)
		}
	}
	// done 必须是最后一条事件
	if idx := strings.LastIndex(body, `"type":"done"`); idx < 0 || strings.Contains(body[idx:], `"type":"progress"`) {
		t.Errorf("done 不是最后一条事件: %s", body[max(0, len(body)-200):])
	}
}

func TestInstallSSEEmitsErrorEvent(t *testing.T) {
	fb := &fakeBackend{installErr: errors.New("下载失败: 无网络")}
	h := NewServer(fb, testToken).Handler()

	rec := do(t, h, http.MethodPost, "/api/install", `{"tool":"jdk","version":"21"}`, testToken, "127.0.0.1:7777")
	var start struct {
		JobID string `json:"jobId"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &start); err != nil || start.JobID == "" {
		t.Fatalf("未拿到 jobId: %s", rec.Body.String())
	}
	rec = do(t, h, http.MethodGet, "/api/install/events?job="+start.JobID+"&token="+testToken, "", "", "127.0.0.1:7777")
	if !strings.Contains(rec.Body.String(), `"type":"error"`) {
		t.Errorf("应输出 error 事件，实际: %s", rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "下载失败") {
		t.Errorf("错误文本未透传: %s", rec.Body.String())
	}
}

func TestRemoveEndpoint(t *testing.T) {
	fb := &fakeBackend{removeRes: &app.RemoveResult{Tool: "maven", Version: "3.9.16"}}
	h := NewServer(fb, testToken).Handler()

	rec := do(t, h, http.MethodPost, "/api/remove", `{"tool":"maven","version":"3.9.16"}`, testToken, "127.0.0.1:7777")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if fb.lastTool != "maven" || fb.lastVer != "3.9.16" {
		t.Errorf("backend 收到参数 = %q %q", fb.lastTool, fb.lastVer)
	}
	var got app.RemoveResult
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || got.Version != "3.9.16" {
		t.Errorf("响应 = %s (%v)", rec.Body.String(), err)
	}

	// 空参数
	rec = do(t, h, http.MethodPost, "/api/remove", `{"tool":"maven","version":""}`, testToken, "127.0.0.1:7777")
	if rec.Code != http.StatusBadRequest {
		t.Errorf("空参数 status = %d, want 400", rec.Code)
	}

	// 业务错误（未安装 / 删除失败）映射 400 并透传文本
	fb.removeErr = errors.New("maven@9.9.9 未安装")
	rec = do(t, h, http.MethodPost, "/api/remove", `{"tool":"maven","version":"9.9.9"}`, testToken, "127.0.0.1:7777")
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "未安装") {
		t.Errorf("业务错误响应异常: %d %s", rec.Code, rec.Body.String())
	}

	// 未授权
	rec = do(t, h, http.MethodPost, "/api/remove", `{"tool":"maven","version":"3.9.16"}`, "", "127.0.0.1:7777")
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("无 token status = %d, want 401", rec.Code)
	}

	// 方法不允许
	rec = do(t, h, http.MethodGet, "/api/remove", "", testToken, "127.0.0.1:7777")
	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("GET status = %d, want 405", rec.Code)
	}
}

func TestJobEventsAliasRoutes(t *testing.T) {
	fb := &fakeBackend{
		progress:   []string{"line-1"},
		installRes: &app.InstallResult{Tool: "go", Requested: "1", Resolved: "1.0.0"},
	}
	h := NewServer(fb, testToken).Handler()
	rec := do(t, h, http.MethodPost, "/api/install", `{"tool":"go","version":"1"}`, testToken, "127.0.0.1:7777")
	var start struct {
		JobID string `json:"jobId"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &start); err != nil || start.JobID == "" {
		t.Fatalf("未拿到 jobId: %s", rec.Body.String())
	}
	// 新通用路由 /api/job/events 与旧路由都应可用
	for _, path := range []string{"/api/job/events", "/api/install/events"} {
		rec = do(t, h, http.MethodGet, path+"?job="+start.JobID+"&token="+testToken, "", "", "127.0.0.1:7777")
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"type":"done"`) {
			t.Errorf("%s 响应异常: %d %s", path, rec.Code, rec.Body.String())
		}
	}
}

func TestInstallCancel(t *testing.T) {
	started := make(chan struct{})
	fb := &fakeBackend{blockUntilCancel: true, started: started}
	h := NewServer(fb, testToken).Handler()

	rec := do(t, h, http.MethodPost, "/api/install", `{"tool":"jdk","version":"27"}`, testToken, "127.0.0.1:7777")
	if rec.Code != http.StatusOK {
		t.Fatalf("start install status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var start struct {
		JobID string `json:"jobId"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &start); err != nil || start.JobID == "" {
		t.Fatalf("未拿到 jobId: %s (%v)", rec.Body.String(), err)
	}
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("安装 goroutine 未启动")
	}

	// 取消进行中的任务
	rec = do(t, h, http.MethodPost, "/api/install/cancel", `{"jobId":"`+start.JobID+`"}`, testToken, "127.0.0.1:7777")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"cancelled":true`) {
		t.Fatalf("cancel 响应异常: %d %s", rec.Code, rec.Body.String())
	}

	// SSE 事件流应以 cancelled 结束（而不是 error / done）
	rec = do(t, h, http.MethodGet, "/api/job/events?job="+start.JobID+"&token="+testToken, "", "", "127.0.0.1:7777")
	if rec.Code != http.StatusOK {
		t.Fatalf("events status = %d", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, `"type":"cancelled"`) {
		t.Errorf("事件流缺少 cancelled: %s", body)
	}
	if strings.Contains(body, `"type":"error"`) || strings.Contains(body, `"type":"done"`) {
		t.Errorf("取消后不应再出现 error/done: %s", body)
	}

	// 已结束的任务再次取消 → cancelled:false
	rec = do(t, h, http.MethodPost, "/api/install/cancel", `{"jobId":"`+start.JobID+`"}`, testToken, "127.0.0.1:7777")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"cancelled":false`) {
		t.Errorf("重复取消响应异常: %d %s", rec.Code, rec.Body.String())
	}

	// 未知 jobId → 404；缺 jobId → 400；无 token → 401；GET → 405
	rec = do(t, h, http.MethodPost, "/api/install/cancel", `{"jobId":"nosuch"}`, testToken, "127.0.0.1:7777")
	if rec.Code != http.StatusNotFound {
		t.Errorf("未知 job status = %d, want 404", rec.Code)
	}
	rec = do(t, h, http.MethodPost, "/api/install/cancel", `{"jobId":""}`, testToken, "127.0.0.1:7777")
	if rec.Code != http.StatusBadRequest {
		t.Errorf("空 jobId status = %d, want 400", rec.Code)
	}
	rec = do(t, h, http.MethodPost, "/api/install/cancel", `{"jobId":"x"}`, "", "127.0.0.1:7777")
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("无 token status = %d, want 401", rec.Code)
	}
	rec = do(t, h, http.MethodGet, "/api/install/cancel", "", testToken, "127.0.0.1:7777")
	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("GET status = %d, want 405", rec.Code)
	}
}

func TestMirrorEndpoints(t *testing.T) {
	fb := &fakeBackend{
		mirrorState: &app.MirrorState{
			Tool:    "go",
			Current: "aliyun",
			Options: []app.MirrorOption{
				{Value: "official", Label: "官方源（直连）"},
				{Value: "aliyun", Label: "阿里云镜像", Base: "https://mirrors.aliyun.com/golang"},
			},
		},
	}
	h := NewServer(fb, testToken).Handler()

	rec := do(t, h, http.MethodGet, "/api/mirror?tool=go", "", testToken, "127.0.0.1:7777")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/mirror status = %d, body = %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	for _, want := range []string{`"current":"aliyun"`, `"value":"official"`, `阿里云镜像`} {
		if !strings.Contains(body, want) {
			t.Errorf("响应缺少 %q: %s", want, body)
		}
	}

	rec = do(t, h, http.MethodPost, "/api/mirror", `{"tool":"go","value":"tuna"}`, testToken, "127.0.0.1:7777")
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/mirror status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if fb.lastTool != "go" || fb.lastVer != "tuna" {
		t.Errorf("backend 收到参数 = %q %q", fb.lastTool, fb.lastVer)
	}

	// 缺 tool
	rec = do(t, h, http.MethodGet, "/api/mirror", "", testToken, "127.0.0.1:7777")
	if rec.Code != http.StatusBadRequest {
		t.Errorf("缺 tool status = %d, want 400", rec.Code)
	}
	rec = do(t, h, http.MethodPost, "/api/mirror", `{"tool":"","value":"tuna"}`, testToken, "127.0.0.1:7777")
	if rec.Code != http.StatusBadRequest {
		t.Errorf("POST 空 tool status = %d, want 400", rec.Code)
	}

	// 业务错误（未知镜像）→ 400 并透传文本
	fb.setMirrorErr = errors.New(`未知的下载源 "nosuch"（工具 go）`)
	rec = do(t, h, http.MethodPost, "/api/mirror", `{"tool":"go","value":"nosuch"}`, testToken, "127.0.0.1:7777")
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "未知的下载源") {
		t.Errorf("未知镜像响应异常: %d %s", rec.Code, rec.Body.String())
	}

	// 未授权 + 方法不允许
	rec = do(t, h, http.MethodGet, "/api/mirror?tool=go", "", "", "127.0.0.1:7777")
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("无 token status = %d, want 401", rec.Code)
	}
	rec = do(t, h, http.MethodPut, "/api/mirror", "", testToken, "127.0.0.1:7777")
	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("PUT status = %d, want 405", rec.Code)
	}
}

func TestRegistryEndpoints(t *testing.T) {
	fb := &fakeBackend{
		tools: []app.ToolAvailability{{Tool: "maven", VersionCount: 2, Latest: "3.9.16", InstalledCount: 1}},
		versions: &app.ToolVersions{Tool: "maven", Total: 2, Versions: []app.AvailableVersion{
			{Version: "3.9.16", Status: "installed*", Source: "maven.yaml"},
			{Version: "3.8.9", Status: "available", Source: "maven.yaml"},
		}},
	}
	h := NewServer(fb, testToken).Handler()

	rec := do(t, h, http.MethodGet, "/api/registry/tools", "", testToken, "127.0.0.1:7777")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"tool":"maven"`) {
		t.Fatalf("tools 响应异常: %d %s", rec.Code, rec.Body.String())
	}

	rec = do(t, h, http.MethodGet, "/api/registry/versions?tool=maven&query=3.9", "", testToken, "127.0.0.1:7777")
	if rec.Code != http.StatusOK {
		t.Fatalf("versions 响应异常: %d %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "installed*") {
		t.Errorf("versions 未标注安装状态: %s", rec.Body.String())
	}
	if fb.lastTool != "maven" || fb.lastVer != "3.9" {
		t.Errorf("query 未透传: %q %q", fb.lastTool, fb.lastVer)
	}

	// 缺少 tool 参数
	rec = do(t, h, http.MethodGet, "/api/registry/versions", "", testToken, "127.0.0.1:7777")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("缺 tool 参数 status = %d, want 400", rec.Code)
	}

	// registry 失败 → 502
	fb.regErr = errors.New("拉取 registry 清单失败: 无 provider")
	rec = do(t, h, http.MethodGet, "/api/registry/tools", "", testToken, "127.0.0.1:7777")
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("registry 失败 status = %d, want 502", rec.Code)
	}
}

func TestDoctorEndpoint(t *testing.T) {
	fb := &fakeBackend{doctorRep: &app.DoctorReport{
		OK: false,
		Items: []app.DoctorItem{
			{Name: "root directory", OK: true, Detail: "/home/u/.dvm"},
			{Name: "config file", OK: false, Detail: "no such file"},
		},
	}}
	h := NewServer(fb, testToken).Handler()

	rec := do(t, h, http.MethodGet, "/api/doctor", "", testToken, "127.0.0.1:7777")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	for _, want := range []string{`"ok":false`, `"name":"root directory"`, `"name":"config file"`, "no such file"} {
		if !strings.Contains(body, want) {
			t.Errorf("响应缺少 %q: %s", want, body)
		}
	}

	fb.doctorErr = errors.New("诊断失败: 读取路径失败")
	rec = do(t, h, http.MethodGet, "/api/doctor", "", testToken, "127.0.0.1:7777")
	if rec.Code != http.StatusInternalServerError || !strings.Contains(rec.Body.String(), "诊断失败") {
		t.Errorf("错误响应异常: %d %s", rec.Code, rec.Body.String())
	}

	// 未授权 / 方法不允许
	rec = do(t, h, http.MethodGet, "/api/doctor", "", "", "127.0.0.1:7777")
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("无 token status = %d, want 401", rec.Code)
	}
	rec = do(t, h, http.MethodPost, "/api/doctor", "{}", testToken, "127.0.0.1:7777")
	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST status = %d, want 405", rec.Code)
	}
}

func TestCleanEndpoint(t *testing.T) {
	fb := &fakeBackend{cleanRep: &app.CleanReport{
		Target:  "cache",
		Applied: false,
		Summary: 1,
		Items:   []app.CleanItem{{Path: "/home/u/.dvm/cache/a.zip", Kind: "file", Display: "cache: a.zip"}},
	}}
	h := NewServer(fb, testToken).Handler()

	// 预览（dry-run）
	rec := do(t, h, http.MethodPost, "/api/clean", `{"target":"cache","apply":false}`, testToken, "127.0.0.1:7777")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if fb.lastCleanTgt != "cache" || fb.lastCleanApp {
		t.Errorf("backend 收到参数 = %q apply=%v", fb.lastCleanTgt, fb.lastCleanApp)
	}
	for _, want := range []string{`"applied":false`, `"display":"cache: a.zip"`, `"summary":1`} {
		if !strings.Contains(rec.Body.String(), want) {
			t.Errorf("响应缺少 %q: %s", want, rec.Body.String())
		}
	}

	// 执行
	fb.cleanRep = &app.CleanReport{Target: "binmap", Applied: true, Summary: 1, Items: []app.CleanItem{{Kind: "binmap", Display: "binmap.json → reset to {}"}}}
	rec = do(t, h, http.MethodPost, "/api/clean", `{"target":"binmap","apply":true}`, testToken, "127.0.0.1:7777")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"applied":true`) {
		t.Fatalf("apply 响应异常: %d %s", rec.Code, rec.Body.String())
	}
	if fb.lastCleanTgt != "binmap" || !fb.lastCleanApp {
		t.Errorf("backend 收到参数 = %q apply=%v", fb.lastCleanTgt, fb.lastCleanApp)
	}

	// 空 target → 400，不调用 backend
	fb.lastCleanTgt = ""
	rec = do(t, h, http.MethodPost, "/api/clean", `{"target":"","apply":false}`, testToken, "127.0.0.1:7777")
	if rec.Code != http.StatusBadRequest || fb.lastCleanTgt != "" {
		t.Errorf("空 target 响应异常: %d %s", rec.Code, rec.Body.String())
	}

	// 业务错误（未知 target）→ 400 透传
	fb.cleanErr = errors.New(`未知 target "nosuch" (有效值: cache/shims/binmap/all)`)
	rec = do(t, h, http.MethodPost, "/api/clean", `{"target":"nosuch","apply":false}`, testToken, "127.0.0.1:7777")
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "未知 target") {
		t.Errorf("未知 target 响应异常: %d %s", rec.Code, rec.Body.String())
	}

	// 未授权 / 方法不允许
	rec = do(t, h, http.MethodPost, "/api/clean", `{"target":"cache"}`, "", "127.0.0.1:7777")
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("无 token status = %d, want 401", rec.Code)
	}
	rec = do(t, h, http.MethodGet, "/api/clean", "", testToken, "127.0.0.1:7777")
	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("GET status = %d, want 405", rec.Code)
	}
}

func TestPruneEndpoint(t *testing.T) {
	fb := &fakeBackend{pruneRep: &app.PruneReport{
		Applied: false,
		Removed: []app.PruneVersionView{{Tool: "maven", Version: "3.8.9", Reason: "removed"}},
		Kept:    []app.PruneVersionView{{Tool: "maven", Version: "3.9.16", Reason: "active protected"}},
	}}
	h := NewServer(fb, testToken).Handler()

	rec := do(t, h, http.MethodPost, "/api/prune", `{"all":true,"keep":2,"apply":false}`, testToken, "127.0.0.1:7777")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if !fb.lastPruneAll || fb.lastPruneTool != "" || fb.lastPruneKeep != 2 || fb.lastPruneApply {
		t.Errorf("backend 收到参数 tool=%q all=%v keep=%d apply=%v", fb.lastPruneTool, fb.lastPruneAll, fb.lastPruneKeep, fb.lastPruneApply)
	}
	body := rec.Body.String()
	for _, want := range []string{`"removed":[`, `"version":"3.8.9"`, `"reason":"active protected"`, `"applied":false`} {
		if !strings.Contains(body, want) {
			t.Errorf("响应缺少 %q: %s", want, body)
		}
	}

	// 指定工具 + 执行；keep 缺省时默认 2
	fb.pruneRep = &app.PruneReport{Applied: true, Removed: []app.PruneVersionView{}, Kept: []app.PruneVersionView{}}
	rec = do(t, h, http.MethodPost, "/api/prune", `{"tool":"maven","keep":0,"apply":true}`, testToken, "127.0.0.1:7777")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"applied":true`) {
		t.Fatalf("apply 响应异常: %d %s", rec.Code, rec.Body.String())
	}
	if fb.lastPruneTool != "maven" || fb.lastPruneAll || fb.lastPruneKeep != 2 || !fb.lastPruneApply {
		t.Errorf("缺省 keep 未兜底为 2 或参数未透传: tool=%q all=%v keep=%d apply=%v",
			fb.lastPruneTool, fb.lastPruneAll, fb.lastPruneKeep, fb.lastPruneApply)
	}

	// 业务错误（激活版本保护等）→ 400 透传
	fb.pruneErr = errors.New("无法 prune maven: maven@3.9.16 是当前激活版本")
	rec = do(t, h, http.MethodPost, "/api/prune", `{"tool":"maven@3.9.16","apply":true}`, testToken, "127.0.0.1:7777")
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "激活版本") {
		t.Errorf("业务错误响应异常: %d %s", rec.Code, rec.Body.String())
	}

	// 未授权 / 方法不允许
	rec = do(t, h, http.MethodPost, "/api/prune", `{"all":true}`, "", "127.0.0.1:7777")
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("无 token status = %d, want 401", rec.Code)
	}
	rec = do(t, h, http.MethodGet, "/api/prune", "", testToken, "127.0.0.1:7777")
	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("GET status = %d, want 405", rec.Code)
	}
}

func TestUpdateCheckEndpoint(t *testing.T) {
	fb := &fakeBackend{updateCheckRep: &app.UpdateCheckReport{
		Rows: []app.UpdateCheckView{{Tool: "jdk", Installed: "21.0.10, 17.0.12", Active: "21.0.10", Latest: "21.0.12"}},
	}}
	h := NewServer(fb, testToken).Handler()

	rec := do(t, h, http.MethodGet, "/api/update/check?tool=jdk", "", testToken, "127.0.0.1:7777")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if fb.lastCheckTool != "jdk" {
		t.Errorf("tool 未透传: %q", fb.lastCheckTool)
	}
	for _, want := range []string{`"tool":"jdk"`, `"latest":"21.0.12"`, `"active":"21.0.10"`} {
		if !strings.Contains(rec.Body.String(), want) {
			t.Errorf("响应缺少 %q: %s", want, rec.Body.String())
		}
	}

	// 非法 tool（含路径分隔符）→ 400，不调用 backend
	fb.lastCheckTool = "sentinel"
	rec = do(t, h, http.MethodGet, "/api/update/check?tool=a/b", "", testToken, "127.0.0.1:7777")
	if rec.Code != http.StatusBadRequest || fb.lastCheckTool != "sentinel" {
		t.Errorf("非法 tool 响应异常: %d %s", rec.Code, rec.Body.String())
	}

	// registry 失败 → 502
	fb.updateCheckErr = errors.New("查询 jdk 最新版本失败: 无网络")
	rec = do(t, h, http.MethodGet, "/api/update/check", "", testToken, "127.0.0.1:7777")
	if rec.Code != http.StatusBadGateway || !strings.Contains(rec.Body.String(), "无网络") {
		t.Errorf("registry 失败响应异常: %d %s", rec.Code, rec.Body.String())
	}

	// 未授权 / 方法不允许
	rec = do(t, h, http.MethodGet, "/api/update/check", "", "", "127.0.0.1:7777")
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("无 token status = %d, want 401", rec.Code)
	}
	rec = do(t, h, http.MethodPost, "/api/update/check", "{}", testToken, "127.0.0.1:7777")
	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST status = %d, want 405", rec.Code)
	}
}

func TestUpdateEndpointSSE(t *testing.T) {
	fb := &fakeBackend{
		updateProgress: []string{"Updating: maven", "安装新版本: maven@3.9.16"},
		updateRes:      &app.UpdateResult{Spec: "maven", Tool: "maven", Version: "3.9.16", PrevActive: "3.8.9", Status: "updated"},
	}
	h := NewServer(fb, testToken).Handler()

	rec := do(t, h, http.MethodPost, "/api/update", `{"spec":"maven","force":false}`, testToken, "127.0.0.1:7777")
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/update status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var start struct {
		JobID string `json:"jobId"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &start); err != nil || start.JobID == "" {
		t.Fatalf("未拿到 jobId: %s (%v)", rec.Body.String(), err)
	}
	rec = do(t, h, http.MethodGet, "/api/job/events?job="+start.JobID+"&token="+testToken, "", "", "127.0.0.1:7777")
	if rec.Code != http.StatusOK {
		t.Fatalf("SSE status = %d", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{`"type":"progress"`, "Updating: maven", `"type":"done"`, `"resolved":"3.9.16"`} {
		if !strings.Contains(body, want) {
			t.Errorf("SSE 输出缺少 %q\n实际: %s", want, body)
		}
	}
	// 事件流以 done 结束后再断言 backend 收到的参数（job goroutine 是异步启动的）
	if fb.lastUpdateSpec != "maven" || fb.lastUpdateForce {
		t.Errorf("backend 收到参数 spec=%q force=%v", fb.lastUpdateSpec, fb.lastUpdateForce)
	}

	// 业务错误 → error 事件
	fb.updateErr = errors.New("读取 registry 最新版本失败: 无网络")
	rec = do(t, h, http.MethodPost, "/api/update", `{"spec":"jdk","force":true}`, testToken, "127.0.0.1:7777")
	var start2 struct {
		JobID string `json:"jobId"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &start2); err != nil || start2.JobID == "" {
		t.Fatalf("未拿到 jobId: %s", rec.Body.String())
	}
	rec = do(t, h, http.MethodGet, "/api/job/events?job="+start2.JobID+"&token="+testToken, "", "", "127.0.0.1:7777")
	if !strings.Contains(rec.Body.String(), `"type":"error"`) || !strings.Contains(rec.Body.String(), "无网络") {
		t.Errorf("错误事件异常: %s", rec.Body.String())
	}
	if !fb.lastUpdateForce || fb.lastUpdateSpec != "jdk" {
		t.Errorf("force/spec 未透传给 backend: spec=%q force=%v", fb.lastUpdateSpec, fb.lastUpdateForce)
	}

	// 空 spec → 400（不创建 job）
	rec = do(t, h, http.MethodPost, "/api/update", `{"spec":""}`, testToken, "127.0.0.1:7777")
	if rec.Code != http.StatusBadRequest {
		t.Errorf("空 spec status = %d, want 400", rec.Code)
	}
	// 未授权 / 错方法
	rec = do(t, h, http.MethodPost, "/api/update", `{"spec":"maven"}`, "", "127.0.0.1:7777")
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("无 token status = %d, want 401", rec.Code)
	}
	rec = do(t, h, http.MethodGet, "/api/update", "", testToken, "127.0.0.1:7777")
	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("GET status = %d, want 405", rec.Code)
	}
}

func TestRealVersionsEndpoint(t *testing.T) {
	fb := &fakeBackend{realVersions: []app.RealVersion{
		{Tool: "jdk", Version: "21.0.10", Active: true, Command: "java -version", Output: "openjdk version \"21.0.10\"", OK: true},
		{Tool: "maven", Version: "3.9.16", Active: true, Command: "mvn -v", Output: "Apache Maven 3.9.16", OK: true},
	}}
	h := NewServer(fb, testToken).Handler()

	rec := do(t, h, http.MethodGet, "/api/realversions", "", testToken, "127.0.0.1:7777")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/realversions = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{`"tool":"jdk"`, `"command":"java -version"`, "openjdk version", `"command":"mvn -v"`, "Apache Maven 3.9.16"} {
		if !strings.Contains(body, want) {
			t.Errorf("响应缺少 %q: %s", want, body)
		}
	}

	// 未授权 / 错方法
	rec = do(t, h, http.MethodGet, "/api/realversions", "", "", "127.0.0.1:7777")
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("无 token status = %d, want 401", rec.Code)
	}
	rec = do(t, h, http.MethodPost, "/api/realversions", "{}", testToken, "127.0.0.1:7777")
	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST status = %d, want 405", rec.Code)
	}

	// 后端错误 → 500
	h2 := NewServer(&fakeBackend{realVersionsErr: errors.New("boom")}, testToken).Handler()
	rec = do(t, h2, http.MethodGet, "/api/realversions", "", testToken, "127.0.0.1:7777")
	if rec.Code != http.StatusInternalServerError {
		t.Errorf("后端报错 status = %d, want 500", rec.Code)
	}
}

func TestIsLoopbackHost(t *testing.T) {
	cases := map[string]bool{
		"127.0.0.1:7777": true,
		"127.0.0.1":      true,
		"localhost:7777": true,
		"[::1]:7777":     true,
		"192.168.1.5:7777": false,
		"evil.example":     false,
	}
	for host, want := range cases {
		if got := isLoopbackHost(host); got != want {
			t.Errorf("isLoopbackHost(%q) = %v, want %v", host, got, want)
		}
	}
}
