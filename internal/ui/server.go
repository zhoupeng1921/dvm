// Package ui 实现 `dvm ui` 的本地 Web 服务：内嵌单页前端 + JSON API + SSE 安装进度。
//
// 安全约束（本地服务，默认只监听 127.0.0.1）：
//   - 所有请求先校验 Host 必须是回环地址，防 DNS rebinding；
//   - 页面与 API 都需要启动时生成的随机 token（页面走 ?token=，API 走 X-DVM-Token 头或 ?token=）；
//   - 响应带 X-Frame-Options: DENY 与 frame-ancestors 'none'，防点击劫持。
package ui

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"gitee.com/zhoushouyi/dvm/internal/app"
)

//go:embed static/index.html
var indexHTML string

const (
	tokenPlaceholder = "__DVM_TOKEN__"
	maxJobs          = 16
	apiTimeout         = 60 * time.Second
	installTimeout     = 30 * time.Minute
	removeTimeout      = 2 * time.Minute
	updateCheckTimeout = 2 * time.Minute
	maxBodyBytes     = 1 << 20
)

// Backend 是 UI 依赖的服务层契约；*app.Service 满足该接口，测试可注入 fake。
type Backend interface {
	Overview(ctx context.Context) (*app.Overview, error)
	Use(ctx context.Context, tool, version string) (*app.UseResult, error)
	Install(ctx context.Context, tool, version string, progress func(line string)) (*app.InstallResult, error)
	Remove(ctx context.Context, tool, version string, progress func(line string)) (*app.RemoveResult, error)
	AvailableTools(ctx context.Context) ([]app.ToolAvailability, error)
	AvailableVersions(ctx context.Context, tool, query string) (*app.ToolVersions, error)
	MirrorOptions(tool string) (*app.MirrorState, error)
	SetMirror(tool, value string) error
	Doctor() (*app.DoctorReport, error)
	Clean(target string, apply bool) (*app.CleanReport, error)
	Prune(ctx context.Context, tool string, all bool, keep int, apply bool, progress func(line string)) (*app.PruneReport, error)
	UpdateCheck(ctx context.Context, tool string) (*app.UpdateCheckReport, error)
	Update(ctx context.Context, spec string, force bool, progress func(line string)) (*app.UpdateResult, error)
	RealVersions(ctx context.Context) ([]app.RealVersion, error)
	// 分组：按组切换 / 保存当前激活 / 创建 / 删除
	GroupUse(ctx context.Context, name string) ([]app.UseResult, error)
	GroupSave(name string) (*app.GroupView, error)
	GroupCreate(name string, tools map[string]string) (*app.GroupView, error)
	GroupRemove(name string) error
	GroupBindDir(name, dir string) (*app.ProjectView, error)
	GroupUnbind() error
}

// Server 处理 UI 的 HTTP 请求。
type Server struct {
	backend Backend
	token   string

	jobsMu   sync.Mutex
	jobs     map[string]*installJob
	jobOrder []string
}

// NewServer 创建 Server。token 由调用方生成（见 NewToken），可传空串用于测试。
func NewServer(backend Backend, token string) *Server {
	return &Server{backend: backend, token: token, jobs: map[string]*installJob{}}
}

// NewToken 生成访问令牌（24 字节随机数的十六进制字符串）。
func NewToken() (string, error) {
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("生成访问 token 失败: %w", err)
	}
	return hex.EncodeToString(b), nil
}

// Handler 返回挂好路由与安全中间件的 http.Handler。
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/", s.handleIndex)
	mux.HandleFunc("/api/overview", s.handleOverview)
	mux.HandleFunc("/api/use", s.handleUse)
	mux.HandleFunc("/api/install", s.handleInstall)
	mux.HandleFunc("/api/install/cancel", s.handleInstallCancel)
	mux.HandleFunc("/api/remove", s.handleRemove)
	// 任务事件流（SSE）：/api/job/events 是通用名，/api/install/events 保留兼容旧页面
	mux.HandleFunc("/api/job/events", s.handleJobEvents)
	mux.HandleFunc("/api/install/events", s.handleJobEvents)
	mux.HandleFunc("/api/registry/tools", s.handleRegistryTools)
	mux.HandleFunc("/api/registry/versions", s.handleRegistryVersions)
	mux.HandleFunc("/api/mirror", s.handleMirror)
	// 维护中心：诊断 / 清理 / 旧版本清理 / 升级
	mux.HandleFunc("/api/doctor", s.handleDoctor)
	mux.HandleFunc("/api/clean", s.handleClean)
	mux.HandleFunc("/api/prune", s.handlePrune)
	mux.HandleFunc("/api/update/check", s.handleUpdateCheck)
	mux.HandleFunc("/api/update", s.handleUpdate)
	// 真实版本核对：直接执行 java -version / mvn -v / go version 等
	mux.HandleFunc("/api/realversions", s.handleRealVersions)
	// 分组：按组切换 / 保存当前为分组 / 创建 / 删除
	mux.HandleFunc("/api/group/use", s.handleGroupUse)
	mux.HandleFunc("/api/group/save", s.handleGroupSave)
	mux.HandleFunc("/api/group/create", s.handleGroupCreate)
	mux.HandleFunc("/api/group/remove", s.handleGroupRemove)
	mux.HandleFunc("/api/group/bind", s.handleGroupBind)
	mux.HandleFunc("/api/group/unbind", s.handleGroupUnbind)
	return s.guard(mux)
}

// guard 统一加安全响应头并校验 Host。
func (s *Server) guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !isLoopbackHost(r.Host) {
			http.Error(w, "forbidden host", http.StatusForbidden)
			return
		}
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Content-Security-Policy", "frame-ancestors 'none'")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}

// -------------------- 页面 --------------------

func (s *Server) handleIndex(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !s.tokenFromRequest(r) {
		http.Error(w, "缺少或错误的 token，请使用命令行输出的完整链接打开", http.StatusForbidden)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	// 把 token 注入页面，前端后续请求通过 X-DVM-Token 头携带。
	_, _ = w.Write([]byte(strings.ReplaceAll(indexHTML, tokenPlaceholder, s.token)))
}

// -------------------- API --------------------

func (s *Server) handleOverview(w http.ResponseWriter, r *http.Request) {
	if !s.beginAPI(w, r, http.MethodGet) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), apiTimeout)
	defer cancel()
	ov, err := s.backend.Overview(ctx)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, ov)
}

// handleRealVersions 探测各已安装工具的真实版本（java -version / mvn -v / go version 等）。
//
//	GET /api/realversions → {"items": [{tool, version, active, command, output, ok, error}]}
func (s *Server) handleRealVersions(w http.ResponseWriter, r *http.Request) {
	if !s.beginAPI(w, r, http.MethodGet) {
		return
	}
	// mvn -v 等命令需要启动 JVM，给足超时（内部每个命令还有各自 timeout）。
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	items, err := s.backend.RealVersions(ctx)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if items == nil {
		items = []app.RealVersion{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) handleUse(w http.ResponseWriter, r *http.Request) {
	if !s.beginAPI(w, r, http.MethodPost) {
		return
	}
	var req struct {
		Tool    string `json:"tool"`
		Version string `json:"version"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if strings.TrimSpace(req.Tool) == "" || strings.TrimSpace(req.Version) == "" {
		writeErr(w, http.StatusBadRequest, "tool 与 version 均不可为空")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), apiTimeout)
	defer cancel()
	res, err := s.backend.Use(ctx, req.Tool, req.Version)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleInstall(w http.ResponseWriter, r *http.Request) {
	if !s.beginAPI(w, r, http.MethodPost) {
		return
	}
	var req struct {
		Tool    string `json:"tool"`
		Version string `json:"version"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if strings.TrimSpace(req.Tool) == "" || strings.TrimSpace(req.Version) == "" {
		writeErr(w, http.StatusBadRequest, "tool 与 version 均不可为空")
		return
	}

	// 安装是长任务：用独立 context（不随 POST 请求结束而取消），
	// 但可以由 /api/install/cancel 主动取消（下载/重试循环都响应 ctx）。
	jobID := s.startJob(installTimeout, "安装", func(ctx context.Context, emit func(line string)) (string, error) {
		res, err := s.backend.Install(ctx, req.Tool, req.Version, emit)
		if err != nil {
			return "", err
		}
		if res != nil {
			return res.Resolved, nil
		}
		return "", nil
	})
	writeJSON(w, http.StatusOK, map[string]string{"jobId": jobID})
}

// startJob 启动一个长任务（安装 / 更新）并通过 SSE 事件流汇报进度与结果，返回 jobId。
// label 用于事件文案（如 "安装" → "安装已取消" / "安装超时: ..."）。
// run 返回的 resolved 会作为 done 事件的 resolved 字段。
func (s *Server) startJob(timeout time.Duration, label string, run func(ctx context.Context, emit func(line string)) (string, error)) string {
	job := s.newJob()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		job.setCancel(cancel)
		resolved, err := run(ctx, func(line string) {
			job.emit(jobEvent{Type: "progress", Line: line})
		})
		if err != nil {
			switch {
			case ctx.Err() == context.Canceled:
				job.emit(jobEvent{Type: "cancelled", Error: label + "已取消"})
			case ctx.Err() == context.DeadlineExceeded:
				job.emit(jobEvent{Type: "error", Error: label + "超时: " + err.Error()})
			default:
				job.emit(jobEvent{Type: "error", Error: err.Error()})
			}
			return
		}
		job.emit(jobEvent{Type: "done", Resolved: resolved})
	}()
	return job.id
}

// handleInstallCancel 取消一个进行中的安装任务。
//
//	POST /api/install/cancel {jobId} → {"cancelled": true|false}
//
// cancelled=false 表示任务已经结束（done/error/cancelled），本次取消是空操作。
func (s *Server) handleInstallCancel(w http.ResponseWriter, r *http.Request) {
	if !s.beginAPI(w, r, http.MethodPost) {
		return
	}
	var req struct {
		JobID string `json:"jobId"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if strings.TrimSpace(req.JobID) == "" {
		writeErr(w, http.StatusBadRequest, "jobId 不可为空")
		return
	}
	job := s.getJob(req.JobID)
	if job == nil {
		writeErr(w, http.StatusNotFound, "未知的 job: "+req.JobID)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"cancelled": job.cancelInstall()})
}

// handleRemove 卸载指定 tool@version（同步返回；删除是本地文件操作，无需进度流）。
// 激活中的版本也能删：底层 Uninstall 会自动取消激活，并在该工具已无其它版本时
// 连带清理 binmap 与 shim。
func (s *Server) handleRemove(w http.ResponseWriter, r *http.Request) {
	if !s.beginAPI(w, r, http.MethodPost) {
		return
	}
	var req struct {
		Tool    string `json:"tool"`
		Version string `json:"version"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if strings.TrimSpace(req.Tool) == "" || strings.TrimSpace(req.Version) == "" {
		writeErr(w, http.StatusBadRequest, "tool 与 version 均不可为空")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), removeTimeout)
	defer cancel()
	res, err := s.backend.Remove(ctx, req.Tool, req.Version, nil)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleJobEvents(w http.ResponseWriter, r *http.Request) {
	if !s.beginAPI(w, r, http.MethodGet) {
		return
	}
	jobID := r.URL.Query().Get("job")
	job := s.getJob(jobID)
	if job == nil {
		writeErr(w, http.StatusNotFound, "未知的 job: "+jobID)
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeErr(w, http.StatusInternalServerError, "当前响应不支持流式输出")
		return
	}

	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	flusher.Flush()

	// 事件以"任务内单调追加的切片 + 下标游标"方式读取（不使用有界 channel），
	// 因此无论安装输出多少行进度都不会丢事件，也不会丢掉最后的 done / error。
	ctx := r.Context()
	stopWatch := make(chan struct{})
	defer close(stopWatch)
	go func() { // 客户端断开时唤醒阻塞在 Cond 上的读循环
		select {
		case <-ctx.Done():
			job.wake()
		case <-stopWatch:
		}
	}()

	idx := 0
	for {
		batch, next, closed := job.waitEvents(idx)
		idx = next
		for _, ev := range batch {
			writeSSE(w, ev)
			flusher.Flush()
			if ev.Type != "progress" {
				return
			}
		}
		if closed || ctx.Err() != nil {
			return
		}
	}
}

func (s *Server) handleRegistryTools(w http.ResponseWriter, r *http.Request) {
	if !s.beginAPI(w, r, http.MethodGet) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), apiTimeout)
	defer cancel()
	tools, err := s.backend.AvailableTools(ctx)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"tools": tools})
}

func (s *Server) handleRegistryVersions(w http.ResponseWriter, r *http.Request) {
	if !s.beginAPI(w, r, http.MethodGet) {
		return
	}
	tool := r.URL.Query().Get("tool")
	query := r.URL.Query().Get("query")
	if strings.TrimSpace(tool) == "" {
		writeErr(w, http.StatusBadRequest, "缺少 tool 参数")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), apiTimeout)
	defer cancel()
	res, err := s.backend.AvailableVersions(ctx, tool, query)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// handleMirror 读取 / 修改某工具的下载源（写入 config.toml，CLI 与 UI 共用）。
//
//	GET  /api/mirror?tool=go        → 当前下载源 + 可选镜像列表
//	POST /api/mirror {tool, value}  → 保存选择后返回最新状态
func (s *Server) handleMirror(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		if !s.beginAPI(w, r, http.MethodGet) {
			return
		}
		tool := r.URL.Query().Get("tool")
		if strings.TrimSpace(tool) == "" {
			writeErr(w, http.StatusBadRequest, "缺少 tool 参数")
			return
		}
		st, err := s.backend.MirrorOptions(tool)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, st)
	case http.MethodPost:
		if !s.beginAPI(w, r, http.MethodPost) {
			return
		}
		var req struct {
			Tool  string `json:"tool"`
			Value string `json:"value"`
		}
		if err := decodeJSON(w, r, &req); err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		if strings.TrimSpace(req.Tool) == "" {
			writeErr(w, http.StatusBadRequest, "tool 不可为空")
			return
		}
		if err := s.backend.SetMirror(req.Tool, req.Value); err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		st, err := s.backend.MirrorOptions(req.Tool)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, st)
	default:
		writeErr(w, http.StatusMethodNotAllowed, "方法不允许: "+r.Method)
	}
}

// -------------------- 维护中心 --------------------

// handleDoctor 运行环境诊断（等价于 `dvm doctor`）。
//
//	GET /api/doctor → {ok, items:[{name, ok, detail}]}
func (s *Server) handleDoctor(w http.ResponseWriter, r *http.Request) {
	if !s.beginAPI(w, r, http.MethodGet) {
		return
	}
	rep, err := s.backend.Doctor()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, rep)
}

// handleClean 预览或执行清理（等价于 `dvm clean <target> [--force]`）。
//
//	POST /api/clean {target, apply} → {target, applied, summary, items[]}
//
// apply=false 只返回待清理清单（dry-run）；apply=true 才真正删除。
func (s *Server) handleClean(w http.ResponseWriter, r *http.Request) {
	if !s.beginAPI(w, r, http.MethodPost) {
		return
	}
	var req struct {
		Target string `json:"target"`
		Apply  bool   `json:"apply"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if strings.TrimSpace(req.Target) == "" {
		writeErr(w, http.StatusBadRequest, "target 不可为空")
		return
	}
	rep, err := s.backend.Clean(req.Target, req.Apply)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, rep)
}

// handlePrune 预览或执行旧版本清理（等价于 `dvm prune`）。
//
//	POST /api/prune {tool, all, keep, apply} → {applied, removed[], kept[]}
//
// keep 缺省（0）时按默认保留 2 个版本；apply=false 仅预览，apply=true 才真正卸载。
func (s *Server) handlePrune(w http.ResponseWriter, r *http.Request) {
	if !s.beginAPI(w, r, http.MethodPost) {
		return
	}
	var req struct {
		Tool  string `json:"tool"`
		All   bool   `json:"all"`
		Keep  int    `json:"keep"`
		Apply bool   `json:"apply"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if req.Keep == 0 {
		req.Keep = 2
	}
	ctx, cancel := context.WithTimeout(r.Context(), removeTimeout)
	defer cancel()
	rep, err := s.backend.Prune(ctx, req.Tool, req.All, req.Keep, req.Apply, nil)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, rep)
}

// handleUpdateCheck 检查已安装工具是否有可升级版本（等价于 `dvm update --check`）。
//
//	GET /api/update/check[?tool=] → {rows:[{tool, installed, active, latest}]}
func (s *Server) handleUpdateCheck(w http.ResponseWriter, r *http.Request) {
	if !s.beginAPI(w, r, http.MethodGet) {
		return
	}
	tool := strings.TrimSpace(r.URL.Query().Get("tool"))
	if strings.ContainsAny(tool, `/\`) || strings.Contains(tool, "..") {
		writeErr(w, http.StatusBadRequest, "参数中不允许包含路径分隔符或 '..'")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), updateCheckTimeout)
	defer cancel()
	rep, err := s.backend.UpdateCheck(ctx, tool)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, rep)
}

// handleUpdate 启动升级/重装任务（等价于 `dvm update [--force] <tool>[@<version>]`）。
//
//	POST /api/update {spec, force} → {jobId}，进度与结果走 /api/job/events SSE
//
// 与安装一样是长任务（可能包含下载），复用 startJob 的 job/SSE 机制。
func (s *Server) handleUpdate(w http.ResponseWriter, r *http.Request) {
	if !s.beginAPI(w, r, http.MethodPost) {
		return
	}
	var req struct {
		Spec  string `json:"spec"`
		Force bool   `json:"force"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if strings.TrimSpace(req.Spec) == "" {
		writeErr(w, http.StatusBadRequest, "spec 不可为空（工具名或 工具@版本）")
		return
	}
	jobID := s.startJob(installTimeout, "更新", func(ctx context.Context, emit func(line string)) (string, error) {
		res, err := s.backend.Update(ctx, req.Spec, req.Force, emit)
		if err != nil {
			return "", err
		}
		if res != nil {
			return res.Version, nil
		}
		return "", nil
	})
	writeJSON(w, http.StatusOK, map[string]string{"jobId": jobID})
}

// -------------------- 中间件 / 工具函数 --------------------

// beginAPI 统一做方法、token 校验；不通过时已写好响应，返回 false。
func (s *Server) beginAPI(w http.ResponseWriter, r *http.Request, method string) bool {
	if r.Method != method {
		writeErr(w, http.StatusMethodNotAllowed, "方法不允许: "+r.Method)
		return false
	}
	if !s.tokenFromRequest(r) {
		writeErr(w, http.StatusUnauthorized, "缺少或错误的 token")
		return false
	}
	return true
}

// tokenFromRequest 校验 X-DVM-Token 头或 ?token= 查询参数。
func (s *Server) tokenFromRequest(r *http.Request) bool {
	got := r.Header.Get("X-DVM-Token")
	if got == "" {
		got = r.URL.Query().Get("token")
	}
	if got == "" || s.token == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(got), []byte(s.token)) == 1
}

// isLoopbackHost 判断 Host 头是否指向本机回环地址。
func isLoopbackHost(hostport string) bool {
	host := hostport
	if h, _, err := net.SplitHostPort(hostport); err == nil {
		host = h
	}
	host = strings.Trim(host, "[]")
	switch strings.ToLower(host) {
	case "127.0.0.1", "localhost", "::1", "":
		return true
	}
	return false
}

func decodeJSON(w http.ResponseWriter, r *http.Request, dst any) error {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBodyBytes))
	if err := dec.Decode(dst); err != nil {
		return fmt.Errorf("请求体解析失败: %w", err)
	}
	return nil
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

func writeSSE(w http.ResponseWriter, ev jobEvent) {
	b, err := json.Marshal(ev)
	if err != nil {
		return
	}
	_, _ = fmt.Fprintf(w, "data: %s\n\n", b)
}

// -------------------- 安装任务 --------------------

type jobEvent struct {
	Type     string `json:"type"` // progress | done | error
	Line     string `json:"line,omitempty"`
	Resolved string `json:"resolved,omitempty"`
	Error    string `json:"error,omitempty"`
}

// installJob 保存一次安装任务的全部事件。
// 事件只追加不丢弃：SSE 端用下标游标顺序读取（见 waitEvents），
// 因此进度行再多也不会把最后的 done / error 挤掉。
type installJob struct {
	id     string
	mu     sync.Mutex
	cond   *sync.Cond
	events []jobEvent
	closed bool
	// cancel 取消底层安装（下载/重试循环都会响应）；可能为 nil（尚未设置或任务已结束）
	cancel context.CancelFunc
	// wantCancel 记录"取消请求早于 setCancel 到达"，setCancel 时立即补发
	wantCancel bool
}

func newInstallJob(id string) *installJob {
	j := &installJob{id: id}
	j.cond = sync.NewCond(&j.mu)
	return j
}

// setCancel 登记取消函数（安装 goroutine 启动后立即调用）。
// 若取消请求早于本调用到达，这里立即补发。
func (j *installJob) setCancel(cancel context.CancelFunc) {
	j.mu.Lock()
	j.cancel = cancel
	want := j.wantCancel
	j.mu.Unlock()
	if want {
		cancel()
	}
}

// cancelInstall 请求取消任务。返回 false 表示任务此前已经结束，本次取消无效果。
func (j *installJob) cancelInstall() bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.closed {
		return false
	}
	if j.cancel != nil {
		j.cancel()
	} else {
		j.wantCancel = true
	}
	return true
}

func (j *installJob) emit(ev jobEvent) {
	j.mu.Lock()
	j.events = append(j.events, ev)
	if ev.Type != "progress" {
		j.closed = true
	}
	j.cond.Broadcast()
	j.mu.Unlock()
}

// wake 唤醒所有等待事件的读循环（用于客户端断开时及时退出）。
func (j *installJob) wake() {
	j.mu.Lock()
	j.cond.Broadcast()
	j.mu.Unlock()
}

// waitEvents 阻塞直到 idx 之后有新事件或任务已结束，
// 返回新事件切片、下一次读取的下标与任务是否已结束。
func (j *installJob) waitEvents(idx int) (batch []jobEvent, next int, closed bool) {
	j.mu.Lock()
	defer j.mu.Unlock()
	for idx >= len(j.events) && !j.closed {
		j.cond.Wait()
	}
	if idx < len(j.events) {
		batch = append([]jobEvent(nil), j.events[idx:]...)
		idx = len(j.events)
	}
	return batch, idx, j.closed
}

func (s *Server) newJob() *installJob {
	id := randomID()
	job := newInstallJob(id)
	s.jobsMu.Lock()
	s.jobs[id] = job
	s.jobOrder = append(s.jobOrder, id)
	for len(s.jobOrder) > maxJobs {
		old := s.jobOrder[0]
		s.jobOrder = s.jobOrder[1:]
		delete(s.jobs, old)
	}
	s.jobsMu.Unlock()
	return job
}

func (s *Server) getJob(id string) *installJob {
	s.jobsMu.Lock()
	defer s.jobsMu.Unlock()
	return s.jobs[id]
}

func randomID() string {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("job-%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(b)
}
