package app

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"gitee.com/zhoushouyi/dvm/internal/cleaner"
	"gitee.com/zhoushouyi/dvm/internal/installer"
	"gitee.com/zhoushouyi/dvm/internal/registry"
	"gitee.com/zhoushouyi/dvm/internal/state"
	"gitee.com/zhoushouyi/dvm/internal/system"
)

// -------------------- doctor --------------------

// DoctorItem 是环境诊断的单项结果。
type DoctorItem struct {
	Name   string `json:"name"`
	OK     bool   `json:"ok"`
	Detail string `json:"detail"`
}

// DoctorReport 是环境诊断结果（等价于 CLI `dvm doctor`）。
type DoctorReport struct {
	OK    bool         `json:"ok"`
	Items []DoctorItem `json:"items"`
}

// Doctor 检查 ~/.dvm 工作目录与 config.toml 是否存在且类型正确。
// 单项失败不返回 error，由 OK=false + Items 中的 FAIL 项表达。
func (s *Service) Doctor() (*DoctorReport, error) {
	results, err := system.NewDoctor(s.paths).Check()
	if err != nil {
		return nil, fmt.Errorf("诊断失败: %w", err)
	}
	rep := &DoctorReport{OK: true, Items: make([]DoctorItem, 0, len(results))}
	for _, r := range results {
		if !r.OK {
			rep.OK = false
		}
		rep.Items = append(rep.Items, DoctorItem{Name: r.Name, OK: r.OK, Detail: r.Detail})
	}
	return rep, nil
}

// -------------------- clean --------------------

// CleanItem 是清理计划中的单项。
type CleanItem struct {
	Path    string `json:"path"`
	Kind    string `json:"kind"`
	Display string `json:"display"`
}

// CleanReport 是一次清理预览/执行的结果。
type CleanReport struct {
	Target  string      `json:"target"`
	Applied bool        `json:"applied"`
	Summary int         `json:"summary"`
	Items   []CleanItem `json:"items"`
}

// Clean 预览或执行对 ~/.dvm 内部资源的清理（等价于 CLI `dvm clean <target> [--force]`）。
// apply=false 仅返回待清理清单（dry-run，不触碰文件）；apply=true 才真正删除。
func (s *Service) Clean(target string, apply bool) (*CleanReport, error) {
	target = strings.ToLower(strings.TrimSpace(target))
	if target == "" {
		return nil, fmt.Errorf("清理目标不可为空（可选：cache / shims / binmap / all）")
	}
	c := cleaner.NewCleaner(s.paths)
	plan, err := c.Plan(cleaner.Target(target))
	if err != nil {
		return nil, err
	}
	rep := &CleanReport{
		Target:  string(plan.Target),
		Applied: apply,
		Summary: len(plan.Items),
		Items:   make([]CleanItem, 0, len(plan.Items)),
	}
	for _, it := range plan.Items {
		rep.Items = append(rep.Items, CleanItem{Path: it.Path, Kind: it.Kind, Display: it.Display})
	}
	if apply && len(plan.Items) > 0 {
		if err := c.Apply(plan); err != nil {
			return rep, fmt.Errorf("清理执行失败: %w", err)
		}
	}
	return rep, nil
}

// -------------------- prune --------------------

// PruneVersionView 是 prune 报告中的单个版本条目。
type PruneVersionView struct {
	Tool    string `json:"tool"`
	Version string `json:"version"`
	Reason  string `json:"reason,omitempty"`
}

// PruneReport 是一次 prune 预览/执行的结果。
type PruneReport struct {
	Applied bool               `json:"applied"`
	Removed []PruneVersionView `json:"removed"`
	Kept    []PruneVersionView `json:"kept"`
}

// Prune 预览或执行旧版本清理（等价于 CLI `dvm prune`）。
// tool 为空时必须 all=true（清理全部工具）；tool 可带 @version 精确指定某个版本；
// apply=false 仅预览（dry-run），apply=true 才真正卸载。激活版本始终受保护。
func (s *Service) Prune(ctx context.Context, tool string, all bool, keep int, apply bool, progress func(line string)) (*PruneReport, error) {
	tool = strings.TrimSpace(tool)
	if tool == "" && !all {
		return nil, fmt.Errorf("未指定工具时必须选择清理全部工具")
	}
	if tool != "" && all {
		return nil, fmt.Errorf("工具与清理全部工具不能同时指定，请二选一")
	}
	if err := validateSpec(tool); err != nil {
		return nil, err
	}
	if keep < 1 {
		return nil, fmt.Errorf("保留数量必须 ≥ 1（当前 %d）", keep)
	}
	if progress == nil {
		progress = func(string) {}
	}
	p, err := s.paths.Paths()
	if err != nil {
		return nil, fmt.Errorf("解析路径失败: %w", err)
	}
	inst := s.buildInstaller(p, s.registryFor(p))
	progressFn := func(format string, args ...any) { progress(fmt.Sprintf(format, args...)) }
	plan, err := inst.Prune(ctx, tool, all, keep, apply, progressFn)
	if err != nil {
		// 部分工具失败时 installer 仍会返回已处理的 plan，尽量把清单带回给调用方
		if plan != nil {
			return toPruneReport(plan, apply), err
		}
		return nil, err
	}
	return toPruneReport(plan, apply), nil
}

func toPruneReport(plan *installer.PrunePlan, applied bool) *PruneReport {
	rep := &PruneReport{
		Applied: applied,
		Removed: make([]PruneVersionView, 0, len(plan.Removed)),
		Kept:    make([]PruneVersionView, 0, len(plan.Kept)),
	}
	for _, it := range plan.Removed {
		rep.Removed = append(rep.Removed, PruneVersionView{Tool: it.Tool, Version: it.Version, Reason: it.Reason})
	}
	for _, it := range plan.Kept {
		rep.Kept = append(rep.Kept, PruneVersionView{Tool: it.Tool, Version: it.Version, Reason: it.Reason})
	}
	sortPruneViews(rep.Removed)
	sortPruneViews(rep.Kept)
	return rep
}

// sortPruneViews 按 tool 升序、版本升序排列，保证同一输入报告顺序稳定。
func sortPruneViews(list []PruneVersionView) {
	sort.Slice(list, func(i, j int) bool {
		if list[i].Tool != list[j].Tool {
			return list[i].Tool < list[j].Tool
		}
		return registry.CompareVersion(list[i].Version, list[j].Version) < 0
	})
}

// -------------------- update --------------------

// UpdateCheckView 是单个已安装工具的可升级信息。
type UpdateCheckView struct {
	Tool      string `json:"tool"`
	Installed string `json:"installed"`
	Active    string `json:"active"`
	Latest    string `json:"latest"`
}

// UpdateCheckReport 是更新检查结果（等价于 CLI `dvm update --check`）。
type UpdateCheckReport struct {
	Rows []UpdateCheckView `json:"rows"`
}

// UpdateCheck 检查已安装工具是否有 registry 中的更新版本（只读，不修改任何数据）。
func (s *Service) UpdateCheck(ctx context.Context, tool string) (*UpdateCheckReport, error) {
	tool = strings.TrimSpace(tool)
	if err := validateSpec(tool); err != nil {
		return nil, err
	}
	p, err := s.paths.Paths()
	if err != nil {
		return nil, fmt.Errorf("解析路径失败: %w", err)
	}
	rows, err := s.buildInstaller(p, s.registryFor(p)).CheckUpdates(ctx, tool)
	if err != nil {
		return nil, err
	}
	rep := &UpdateCheckReport{Rows: make([]UpdateCheckView, 0, len(rows))}
	for _, r := range rows {
		rep.Rows = append(rep.Rows, UpdateCheckView{
			Tool:      r.Tool,
			Installed: r.Installed,
			Active:    r.Active,
			Latest:    r.Latest,
		})
	}
	return rep, nil
}

// UpdateResult 是一次升级/重装的结果。
type UpdateResult struct {
	Spec       string `json:"spec"`
	Tool       string `json:"tool"`
	Version    string `json:"version"`
	PrevActive string `json:"prevActive,omitempty"`
	Status     string `json:"status"` // reinstalled | up-to-date | updated
}

// Update 升级/降级/重装指定工具（等价于 CLI `dvm update [--force] <tool>[@<version>]`）。
// progress 接收逐行进度文本。
func (s *Service) Update(ctx context.Context, spec string, force bool, progress func(line string)) (*UpdateResult, error) {
	spec = strings.TrimSpace(spec)
	if spec == "" {
		return nil, fmt.Errorf("需要工具名或 工具@版本（如 jdk / maven@3.9.16）")
	}
	if err := validateSpec(spec); err != nil {
		return nil, err
	}
	tool := spec
	if i := strings.Index(spec, "@"); i >= 0 {
		tool = spec[:i]
	}
	if strings.TrimSpace(tool) == "" {
		return nil, fmt.Errorf("解析规格失败: 工具名不可为空")
	}
	if progress == nil {
		progress = func(string) {}
	}
	p, err := s.paths.Paths()
	if err != nil {
		return nil, fmt.Errorf("解析路径失败: %w", err)
	}

	// 记录升级前的激活版本，用于结果区分"升级"与"已是最新"。
	var prevActive string
	if st, lerr := state.NewStore(p.StateFile).Load(); lerr == nil {
		prevActive = state.GetActive(st, tool)
	}

	head := fmt.Sprintf("Updating: %s", spec)
	if force {
		head += " (force)"
	}
	progress(head)

	inst := s.buildInstaller(p, s.registryFor(p))
	progressFn := func(format string, args ...any) { progress(fmt.Sprintf(format, args...)) }
	installed, err := inst.Update(ctx, spec, force, progressFn)
	if err != nil {
		return nil, err
	}

	res := &UpdateResult{Spec: spec, Tool: tool, Version: installed, PrevActive: prevActive}
	switch {
	case force:
		res.Status = "reinstalled"
		progress(fmt.Sprintf("Reinstalled: %s@%s", tool, installed))
	case prevActive == installed:
		res.Status = "up-to-date"
		progress(fmt.Sprintf("Already up to date: %s@%s", tool, installed))
	default:
		res.Status = "updated"
		if prevActive != "" {
			progress(fmt.Sprintf("Updated: %s  %s (from %s)", tool, installed, prevActive))
		} else {
			progress(fmt.Sprintf("Updated: %s@%s", tool, installed))
		}
	}
	return res, nil
}

// validateSpec 校验 tool / tool@version 规格不含路径分隔符与 ".."，避免越出 runtimes 目录。
// 空串合法（表示"未指定工具"）。
func validateSpec(spec string) error {
	if spec == "" {
		return nil
	}
	if len(spec) > 128 {
		return fmt.Errorf("参数过长: %s", spec)
	}
	if strings.ContainsAny(spec, `/\`) || strings.Contains(spec, "..") {
		return fmt.Errorf("参数中不允许包含路径分隔符或 '..': %s", spec)
	}
	return nil
}
