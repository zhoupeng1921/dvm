package ui

import (
	"encoding/json"
	"errors"
	"net/http"
	"testing"

	"gitee.com/zhoushouyi/dvm/internal/app"
)

const loopbackHost = "127.0.0.1:7777"

func TestGroupUseEndpoint(t *testing.T) {
	fb := &fakeBackend{groupUseRes: []app.UseResult{{Tool: "jdk", Resolved: "21.0.10"}, {Tool: "node", Resolved: "22.20.0"}}}
	h := NewServer(fb, testToken).Handler()

	rec := do(t, h, http.MethodPost, "/api/group/use", `{"name":"modern"}`, testToken, loopbackHost)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if fb.groupUseName != "modern" {
		t.Errorf("GroupUse 收到 name = %q", fb.groupUseName)
	}
	var resp struct {
		Group   string           `json:"group"`
		Results []app.UseResult `json:"results"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("解析响应失败: %v", err)
	}
	if resp.Group != "modern" || len(resp.Results) != 2 {
		t.Errorf("响应异常: %+v", resp)
	}

	// 空名称 → 400
	rec = do(t, h, http.MethodPost, "/api/group/use", `{"name":"  "}`, testToken, loopbackHost)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("空名称 status = %d, want 400", rec.Code)
	}

	// 后端错误 → 400
	fb.groupUseErr = errors.New("分组 \"nope\" 不存在")
	rec = do(t, h, http.MethodPost, "/api/group/use", `{"name":"nope"}`, testToken, loopbackHost)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("后端错误 status = %d, want 400", rec.Code)
	}

	// 无 token → 401
	rec = do(t, h, http.MethodPost, "/api/group/use", `{"name":"modern"}`, "", loopbackHost)
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("无 token status = %d, want 401", rec.Code)
	}
}

func TestGroupSaveCreateRemoveEndpoints(t *testing.T) {
	fb := &fakeBackend{}
	h := NewServer(fb, testToken).Handler()

	rec := do(t, h, http.MethodPost, "/api/group/save", `{"name":"web"}`, testToken, loopbackHost)
	if rec.Code != http.StatusOK || fb.groupSaveName != "web" {
		t.Fatalf("save status=%d name=%q body=%s", rec.Code, fb.groupSaveName, rec.Body.String())
	}

	rec = do(t, h, http.MethodPost, "/api/group/create",
		`{"name":"modern","tools":{"node":"22","jdk":"21"}}`, testToken, loopbackHost)
	if rec.Code != http.StatusOK {
		t.Fatalf("create status=%d body=%s", rec.Code, rec.Body.String())
	}
	if fb.groupCreateName != "modern" || fb.groupCreateTools["node"] != "22" || fb.groupCreateTools["jdk"] != "21" {
		t.Errorf("GroupCreate 参数异常: %q %v", fb.groupCreateName, fb.groupCreateTools)
	}

	// 缺 tools → 400
	rec = do(t, h, http.MethodPost, "/api/group/create", `{"name":"modern"}`, testToken, loopbackHost)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("缺 tools status = %d, want 400", rec.Code)
	}

	rec = do(t, h, http.MethodPost, "/api/group/remove", `{"name":"web"}`, testToken, loopbackHost)
	if rec.Code != http.StatusOK || fb.groupRemoveName != "web" {
		t.Fatalf("remove status=%d name=%q", rec.Code, fb.groupRemoveName)
	}

	// 绑定到指定目录
	rec = do(t, h, http.MethodPost, "/api/group/bind", `{"name":"modern","dir":"D:\\proj\\web"}`, testToken, loopbackHost)
	if rec.Code != http.StatusOK || fb.groupBindName != "modern" || fb.groupBindDir != `D:\proj\web` {
		t.Fatalf("bind status=%d name=%q dir=%q body=%s", rec.Code, fb.groupBindName, fb.groupBindDir, rec.Body.String())
	}
	var proj app.ProjectView
	if err := json.Unmarshal(rec.Body.Bytes(), &proj); err != nil || proj.Group != "modern" {
		t.Errorf("bind 响应异常: %s err=%v", rec.Body.String(), err)
	}

	// 取消绑定
	rec = do(t, h, http.MethodPost, "/api/group/unbind", "", testToken, loopbackHost)
	if rec.Code != http.StatusOK || fb.groupUnbindCnt != 1 {
		t.Fatalf("unbind status=%d cnt=%d body=%s", rec.Code, fb.groupUnbindCnt, rec.Body.String())
	}

	// 方法不允许
	rec = do(t, h, http.MethodGet, "/api/group/use", "", testToken, loopbackHost)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("GET /api/group/use status = %d, want 405", rec.Code)
	}
}
