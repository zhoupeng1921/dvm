package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"gitee.com/zhoushouyi/dvm/internal/group"
	"gitee.com/zhoushouyi/dvm/internal/state"
	"gitee.com/zhoushouyi/dvm/internal/system"
)

// GroupView 是分组的展示视图。
type GroupView struct {
	Name  string            `json:"name"`
	Tools map[string]string `json:"tools"`
	// Matched 表示组内每个工具的版本都能解析到已安装版本，
	// 且与当前全局激活版本一致（页面用于高亮"当前生效的分组"）。
	Matched bool `json:"matched"`
}

// ProjectEntryView 是项目配置中单个工具的生效情况。
type ProjectEntryView struct {
	Version  string `json:"version"`
	Source   string `json:"source"`             // "project" | "group:<name>"
	Resolved string `json:"resolved,omitempty"` // 已安装的精确版本
	Warning  string `json:"warning,omitempty"`
}

// ProjectView 是当前工作目录向上找到的项目配置（.dvm.toml）视图。
type ProjectView struct {
	File     string                      `json:"file"`
	Dir      string                      `json:"dir"`
	Group    string                      `json:"group,omitempty"`
	Entries  map[string]ProjectEntryView `json:"entries"`
	Warnings []string                    `json:"warnings,omitempty"`
}

// EffectiveVersion 是某个工具在"当前目录"下的最终生效版本与来源。
type EffectiveVersion struct {
	Tool    string `json:"tool"`
	Version string `json:"version"`
	Source  string `json:"source"` // "global" | "project" | "group:<name>"
}

// projectView 读取当前工作目录（s.getwd）向上找到的项目配置并解析已安装版本。
func (s *Service) projectView(p system.DvmPaths) (*ProjectView, error) {
	wd := ""
	if s.getwd != nil {
		if d, err := s.getwd(); err == nil {
			wd = d
		}
	}
	return s.projectViewAt(p, wd)
}

// projectViewAt 读取指定目录向上找到的项目配置并解析已安装版本。
func (s *Service) projectViewAt(p system.DvmPaths, wd string) (*ProjectView, error) {
	ctx, err := group.LoadContext(wd, p.GroupsPath())
	if err != nil {
		return nil, fmt.Errorf("加载项目配置失败: %w", err)
	}
	if ctx == nil {
		return nil, nil
	}
	ctx.Resolve(p)
	v := &ProjectView{
		File:     ctx.File,
		Dir:      ctx.Dir,
		Group:    ctx.Group,
		Entries:  make(map[string]ProjectEntryView, len(ctx.Entries)),
		Warnings: ctx.Warnings,
	}
	for tool, e := range ctx.Entries {
		v.Entries[tool] = ProjectEntryView{
			Version:  e.Version,
			Source:   e.Source,
			Resolved: e.Resolved,
			Warning:  e.Warning,
		}
	}
	return v, nil
}

// Groups 返回所有命名分组视图（按名称排序）。
func (s *Service) Groups() ([]GroupView, error) {
	p, err := s.paths.Paths()
	if err != nil {
		return nil, fmt.Errorf("解析路径失败: %w", err)
	}
	f, err := group.NewStore(p.GroupsPath()).Load()
	if err != nil {
		return nil, err
	}
	st, err := state.NewStore(p.StateFile).Load()
	if err != nil {
		return nil, fmt.Errorf("加载状态失败: %w", err)
	}
	names := group.Names(f)
	views := make([]GroupView, 0, len(names))
	for _, name := range names {
		tools, _ := group.Lookup(f, name)
		views = append(views, GroupView{Name: name, Tools: tools, Matched: s.groupMatches(p, tools, st.Active)})
	}
	return views, nil
}

// groupMatches 判断分组解析后的版本是否与全局激活版本完全一致。
func (s *Service) groupMatches(p system.DvmPaths, tools map[string]string, active map[string]string) bool {
	if len(tools) == 0 {
		return false
	}
	for tool, want := range tools {
		resolved, err := group.ResolveVersion(p, tool, want)
		if err != nil {
			return false
		}
		if active[tool] != resolved {
			return false
		}
	}
	return true
}

// GroupCreate 新建或覆盖一个命名分组（tools: tool -> version，可为完整版本或前缀）。
func (s *Service) GroupCreate(name string, tools map[string]string) (*GroupView, error) {
	p, err := s.paths.Paths()
	if err != nil {
		return nil, fmt.Errorf("解析路径失败: %w", err)
	}
	store := group.NewStore(p.GroupsPath())
	f, err := store.Load()
	if err != nil {
		return nil, err
	}
	if err := group.Set(f, name, tools); err != nil {
		return nil, err
	}
	if err := store.Save(f); err != nil {
		return nil, err
	}
	toolsCopy, _ := group.Lookup(f, name)
	return &GroupView{Name: name, Tools: toolsCopy}, nil
}

// GroupSave 把当前全局激活版本保存为分组（覆盖同名分组）。
func (s *Service) GroupSave(name string) (*GroupView, error) {
	p, err := s.paths.Paths()
	if err != nil {
		return nil, fmt.Errorf("解析路径失败: %w", err)
	}
	if err := group.ValidateName(name); err != nil {
		return nil, err
	}
	st, err := state.NewStore(p.StateFile).Load()
	if err != nil {
		return nil, fmt.Errorf("加载状态失败: %w", err)
	}
	tools := make(map[string]string, len(st.Active))
	for tool, ver := range st.Active {
		if strings.TrimSpace(ver) != "" {
			tools[tool] = ver
		}
	}
	if len(tools) == 0 {
		return nil, fmt.Errorf("当前没有已激活的运行时，请先 dvm use <tool>@<version> 再保存为分组")
	}
	store := group.NewStore(p.GroupsPath())
	f, err := store.Load()
	if err != nil {
		return nil, err
	}
	if err := group.Set(f, name, tools); err != nil {
		return nil, err
	}
	if err := store.Save(f); err != nil {
		return nil, err
	}
	return &GroupView{Name: name, Tools: tools, Matched: true}, nil
}

// GroupRemove 删除指定分组。
func (s *Service) GroupRemove(name string) error {
	p, err := s.paths.Paths()
	if err != nil {
		return fmt.Errorf("解析路径失败: %w", err)
	}
	store := group.NewStore(p.GroupsPath())
	f, err := store.Load()
	if err != nil {
		return err
	}
	if !group.Remove(f, name) {
		return fmt.Errorf("分组 %q 不存在", name)
	}
	return store.Save(f)
}

// GroupUse 按分组切换全局激活版本：组内所有工具先全部解析为已安装版本，
// 任一未安装则整体报错且不做任何修改；全部可用后写入 state.json 并补齐 binmap / shim。
func (s *Service) GroupUse(ctx context.Context, name string) ([]UseResult, error) {
	p, err := s.paths.Paths()
	if err != nil {
		return nil, fmt.Errorf("解析路径失败: %w", err)
	}
	f, err := group.NewStore(p.GroupsPath()).Load()
	if err != nil {
		return nil, err
	}
	tools, ok := group.Lookup(f, name)
	if !ok {
		return nil, fmt.Errorf("分组 %q 不存在（可用 dvm group list 查看）", name)
	}

	names := make([]string, 0, len(tools))
	for tool := range tools {
		names = append(names, tool)
	}
	sort.Strings(names)

	resolved := make(map[string]string, len(tools))
	var missing []string
	for _, tool := range names {
		ver, rerr := group.ResolveVersion(p, tool, tools[tool])
		if rerr != nil {
			missing = append(missing, fmt.Sprintf("%s@%s", tool, tools[tool]))
			continue
		}
		resolved[tool] = ver
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("分组 %q 中有未安装的工具版本: %s（请先 dvm install <tool>@<version>）", name, strings.Join(missing, ", "))
	}

	store := state.NewStore(p.StateFile)
	st, err := store.Load()
	if err != nil {
		return nil, fmt.Errorf("加载状态失败: %w", err)
	}
	for _, tool := range names {
		st = state.SetActive(st, tool, resolved[tool])
	}
	if err := store.Save(st); err != nil {
		return nil, fmt.Errorf("保存状态失败: %w", err)
	}

	results := make([]UseResult, 0, len(names))
	for _, tool := range names {
		r := UseResult{Tool: tool, Requested: tools[tool], Resolved: resolved[tool]}
		changed, ensureErr := s.ensureShims(ctx, p, tool, resolved[tool])
		r.ShimsChanged = changed
		if ensureErr != nil {
			r.Warning = ensureErr.Error()
		}
		results = append(results, r)
	}
	return results, nil
}

// GroupBind 把指定分组绑定到当前工作目录（等价 GroupBindDir(name, "")）。
func (s *Service) GroupBind(name string) (*ProjectView, error) {
	return s.GroupBindDir(name, "")
}

// GroupBindDir 把指定分组绑定到 dir 指定的目录：在该目录写入/更新 .dvm.toml（group = name），
// 之后进入该目录（或其子目录）即自动按此分组生效；其他目录不受影响。
// dir 为空时使用当前工作目录；dir 必须是已存在的目录。已有 .dvm.toml 的 [tools] 会保留。
func (s *Service) GroupBindDir(name, dir string) (*ProjectView, error) {
	p, err := s.paths.Paths()
	if err != nil {
		return nil, fmt.Errorf("解析路径失败: %w", err)
	}
	f, err := group.NewStore(p.GroupsPath()).Load()
	if err != nil {
		return nil, err
	}
	if _, ok := group.Lookup(f, name); !ok {
		return nil, fmt.Errorf("项目/分组 %q 不存在", name)
	}
	wd := strings.TrimSpace(dir)
	if wd == "" {
		if s.getwd != nil {
			if d, derr := s.getwd(); derr == nil {
				wd = d
			}
		}
	}
	if strings.TrimSpace(wd) == "" {
		return nil, fmt.Errorf("无法确定目标目录")
	}
	wd = strings.Trim(wd, "\"'")
	abs, aerr := filepath.Abs(wd)
	if aerr != nil {
		return nil, fmt.Errorf("无效的目录 %q: %w", dir, aerr)
	}
	wd = abs
	info, serr := os.Stat(wd)
	if serr != nil {
		return nil, fmt.Errorf("目录不存在: %s", wd)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("不是目录: %s", wd)
	}
	target := filepath.Join(wd, group.ProjectFileName)
	proj := &group.Project{}
	if existing, lerr := group.LoadProject(target); lerr == nil && existing != nil {
		proj = existing // 保留已有的 [tools] 覆盖
	}
	proj.Group = name
	if err := group.SaveProject(target, proj); err != nil {
		return nil, err
	}
	return s.projectViewAt(p, wd)
}

// GroupUnbind 取消当前工作目录的项目绑定：清除 .dvm.toml 中的 group；
// 若文件里已没有 [tools]，直接删除 .dvm.toml。未绑定任何配置时直接返回 nil。
func (s *Service) GroupUnbind() error {
	wd := ""
	if s.getwd != nil {
		if d, derr := s.getwd(); derr == nil {
			wd = d
		}
	}
	if strings.TrimSpace(wd) == "" {
		return fmt.Errorf("无法确定当前目录")
	}
	target := filepath.Join(wd, group.ProjectFileName)
	proj, lerr := group.LoadProject(target)
	if lerr != nil {
		if os.IsNotExist(lerr) {
			return nil
		}
		return lerr
	}
	if proj == nil {
		return nil
	}
	hadGroup := proj.Group != ""
	proj.Group = ""
	if len(proj.Tools) == 0 {
		if err := os.Remove(target); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	if hadGroup {
		return group.SaveProject(target, proj)
	}
	return nil
}

// ProjectContext 返回当前工作目录向上找到的项目配置视图（无则为 nil）。
func (s *Service) ProjectContext() (*ProjectView, error) {
	p, err := s.paths.Paths()
	if err != nil {
		return nil, fmt.Errorf("解析路径失败: %w", err)
	}
	return s.projectView(p)
}

// EffectiveVersions 返回当前工作目录下的逐工具生效版本：
// 项目配置中已安装的版本覆盖全局 state.json，其余沿用全局激活版本。
func (s *Service) EffectiveVersions() (map[string]EffectiveVersion, *ProjectView, error) {
	p, err := s.paths.Paths()
	if err != nil {
		return nil, nil, fmt.Errorf("解析路径失败: %w", err)
	}
	st, err := state.NewStore(p.StateFile).Load()
	if err != nil {
		return nil, nil, fmt.Errorf("加载状态失败: %w", err)
	}
	eff := make(map[string]EffectiveVersion, len(st.Active))
	for tool, ver := range st.Active {
		if strings.TrimSpace(ver) == "" {
			continue
		}
		eff[tool] = EffectiveVersion{Tool: tool, Version: ver, Source: "global"}
	}
	proj, err := s.projectView(p)
	if err != nil {
		return nil, nil, err
	}
	if proj != nil {
		for tool, e := range proj.Entries {
			if e.Resolved != "" {
				eff[tool] = EffectiveVersion{Tool: tool, Version: e.Resolved, Source: e.Source}
			}
		}
	}
	return eff, proj, nil
}
