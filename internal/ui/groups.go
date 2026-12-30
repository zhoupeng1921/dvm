package ui

import (
	"context"
	"net/http"
	"strings"

	"gitee.com/zhoushouyi/dvm/internal/app"
)

// handleGroupUse 按分组切换全局激活版本（等价 CLI: dvm group use <name>）。
//
//	POST /api/group/use {"name":"modern"} → {"group":"modern","results":[UseResult...]}
func (s *Server) handleGroupUse(w http.ResponseWriter, r *http.Request) {
	if !s.beginAPI(w, r, http.MethodPost) {
		return
	}
	var req struct {
		Name string `json:"name"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		writeErr(w, http.StatusBadRequest, "分组名不可为空")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), apiTimeout)
	defer cancel()
	results, err := s.backend.GroupUse(ctx, name)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if results == nil {
		results = []app.UseResult{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"group": name, "results": results})
}

// handleGroupSave 把当前激活版本保存为分组（等价 CLI: dvm group save <name>）。
//
//	POST /api/group/save {"name":"web"} → GroupView
func (s *Server) handleGroupSave(w http.ResponseWriter, r *http.Request) {
	if !s.beginAPI(w, r, http.MethodPost) {
		return
	}
	var req struct {
		Name string `json:"name"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		writeErr(w, http.StatusBadRequest, "分组名不可为空")
		return
	}
	gv, err := s.backend.GroupSave(name)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, gv)
}

// handleGroupCreate 显式创建分组（等价 CLI: dvm group create <name> tool@ver ...）。
//
//	POST /api/group/create {"name":"web","tools":{"node":"22","jdk":"21"}} → GroupView
func (s *Server) handleGroupCreate(w http.ResponseWriter, r *http.Request) {
	if !s.beginAPI(w, r, http.MethodPost) {
		return
	}
	var req struct {
		Name  string            `json:"name"`
		Tools map[string]string `json:"tools"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		writeErr(w, http.StatusBadRequest, "分组名不可为空")
		return
	}
	if len(req.Tools) == 0 {
		writeErr(w, http.StatusBadRequest, "tools 不可为空（格式：{\"tool\":\"version\"}）")
		return
	}
	gv, err := s.backend.GroupCreate(name, req.Tools)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, gv)
}

// handleGroupRemove 删除分组（等价 CLI: dvm group remove <name>）。
//
//	POST /api/group/remove {"name":"web"} → {"removed":true}
func (s *Server) handleGroupRemove(w http.ResponseWriter, r *http.Request) {
	if !s.beginAPI(w, r, http.MethodPost) {
		return
	}
	var req struct {
		Name string `json:"name"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		writeErr(w, http.StatusBadRequest, "分组名不可为空")
		return
	}
	if err := s.backend.GroupRemove(name); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"removed": true})
}
// handleGroupBind 把项目/分组绑定到当前工作目录（在 UI 启动目录写入 .dvm.toml）。
//
//	POST /api/group/bind {"name":"modern"} → ProjectView
func (s *Server) handleGroupBind(w http.ResponseWriter, r *http.Request) {
	if !s.beginAPI(w, r, http.MethodPost) {
		return
	}
	var req struct {
		Name string `json:"name"`
		Dir  string `json:"dir"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		writeErr(w, http.StatusBadRequest, "项目/分组名不可为空")
		return
	}
	proj, err := s.backend.GroupBindDir(name, strings.TrimSpace(req.Dir))
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, proj)
}
// handleGroupUnbind 取消当前工作目录的项目绑定（清除 .dvm.toml 的 group；无 tools 时删除文件）。
//
//	POST /api/group/unbind → {"unbound":true}
func (s *Server) handleGroupUnbind(w http.ResponseWriter, r *http.Request) {
	if !s.beginAPI(w, r, http.MethodPost) {
		return
	}
	if err := s.backend.GroupUnbind(); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"unbound": true})
}


