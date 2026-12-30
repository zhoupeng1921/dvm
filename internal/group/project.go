package group

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/pelletier/go-toml/v2"

	"gitee.com/zhoushouyi/dvm/internal/runtime"
	"gitee.com/zhoushouyi/dvm/internal/system"
)

// ProjectFileName 是项目根目录下的项目配置文件名称。
const ProjectFileName = ".dvm.toml"

// Project 是 .dvm.toml 的数据模型。
//
// 示例：
//
//	# .dvm.toml
//	group = "node22-java21"
//
//	[tools]
//	node = "22.20.0"   # 覆盖 group 中的同名工具
//	jdk = "21"
type Project struct {
	Group string            `toml:"group,omitempty"`
	Tools map[string]string `toml:"tools,omitempty"`
}

// LoadProject 读取并解析 .dvm.toml。
func LoadProject(path string) (*Project, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("读取项目配置 %s 失败: %w", path, err)
	}
	var p Project
	if err := toml.Unmarshal(data, &p); err != nil {
		return nil, fmt.Errorf("解析项目配置 %s 失败: %w", path, err)
	}
	p.Group = strings.TrimSpace(p.Group)
	tools := make(map[string]string, len(p.Tools))
	for k, v := range p.Tools {
		tools[strings.TrimSpace(k)] = strings.TrimSpace(v)
	}
	p.Tools = tools
	return &p, nil
}

// SaveProject 把项目配置写入 path（带说明注释，UTF-8 无 BOM）。
func SaveProject(path string, proj *Project) error {
	if proj == nil {
		return fmt.Errorf("项目配置不能为 nil")
	}
	p := Project{Group: strings.TrimSpace(proj.Group), Tools: map[string]string{}}
	for k, v := range proj.Tools {
		p.Tools[strings.TrimSpace(k)] = strings.TrimSpace(v)
	}
	if p.Group != "" {
		if err := ValidateName(p.Group); err != nil {
			return err
		}
	}
	for tool, ver := range p.Tools {
		if err := ValidateTool(tool); err != nil {
			return err
		}
		if err := ValidateVersion(ver); err != nil {
			return fmt.Errorf("%s: %w", tool, err)
		}
	}
	if len(p.Tools) == 0 {
		p.Tools = nil
	}
	body, err := toml.Marshal(p)
	if err != nil {
		return fmt.Errorf("序列化项目配置失败: %w", err)
	}
	header := "# 项目级 DVM 配置（由 dvm project init 生成，可手动编辑）\n" +
		"# group 引用 ~/.dvm/groups.json 中的全局分组；[tools] 可覆盖或追加工具版本。\n" +
		"# 在该目录（或其子目录）下执行命令时，shim 会自动按此配置选版本。\n\n"
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return fmt.Errorf("创建项目配置目录失败: %w", err)
	}
	if err := os.WriteFile(path, []byte(header+string(body)), 0644); err != nil {
		return fmt.Errorf("写入项目配置失败: %w", err)
	}
	return nil
}

// FindProject 从 startDir 开始逐级向上查找最近的 .dvm.toml。
// 没有找到时返回 ("", nil, nil)；解析失败时返回 (path, nil, err)。
func FindProject(startDir string) (string, *Project, error) {
	dir := startDir
	if strings.TrimSpace(dir) == "" {
		wd, err := os.Getwd()
		if err != nil {
			return "", nil, fmt.Errorf("获取当前目录失败: %w", err)
		}
		dir = wd
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", nil, fmt.Errorf("解析目录失败: %w", err)
	}
	for {
		candidate := filepath.Join(abs, ProjectFileName)
		if info, serr := os.Stat(candidate); serr == nil && !info.IsDir() {
			proj, lerr := LoadProject(candidate)
			if lerr != nil {
				// 保留路径，由调用方以 Warning 形式提示并回退全局。
				return candidate, nil, lerr
			}
			return candidate, proj, nil
		}
		parent := filepath.Dir(abs)
		if parent == abs {
			break
		}
		abs = parent
	}
	return "", nil, nil
}

// Entry 是项目配置中对某个工具的版本指令（合并 group 与 [tools] 之后）。
type Entry struct {
	// Version 是配置里写的原始版本（完整版本或前缀）。
	Version string `json:"version"`
	// Source 是来源："project"（[tools] 直接指定）或 "group:<name>"（来自引用的全局分组）。
	Source string `json:"source"`
	// Resolved 是 Resolve 后解析到的已安装精确版本；未安装时为空。
	Resolved string `json:"resolved,omitempty"`
	// Warning 是解析失败原因（通常是版本未安装）。
	Warning string `json:"warning,omitempty"`
}

// ProjectContext 描述某目录向上找到的项目配置及合并后的逐工具指令。
type ProjectContext struct {
	File     string           `json:"file"`
	Dir      string           `json:"dir"`
	Group    string           `json:"group,omitempty"`
	Entries  map[string]Entry `json:"entries"`
	Warnings []string         `json:"warnings,omitempty"`
}

// LoadContext 从 startDir 向上查找 .dvm.toml 并合并分组，得到逐工具指令。
// groupsPath 为 ~/.dvm/groups.json 路径；没有项目文件时返回 (nil, nil)。
// 项目文件损坏或分组缺失等问题不中断调用，记入 Warnings（shim 会打印并回退全局）。
func LoadContext(startDir, groupsPath string) (*ProjectContext, error) {
	file, proj, findErr := FindProject(startDir)
	if findErr != nil && file == "" {
		return nil, findErr
	}
	if file == "" {
		return nil, nil
	}
	if proj == nil {
		// 找到 .dvm.toml 但解析失败：返回带 Warning 的空上下文（调用方回退全局）
		return &ProjectContext{
			File:     file,
			Dir:      filepath.Dir(file),
			Entries:  map[string]Entry{},
			Warnings: []string{fmt.Sprintf("解析项目配置失败: %v", findErr)},
		}, nil
	}
	ctx := &ProjectContext{
		File:    file,
		Dir:     filepath.Dir(file),
		Group:   proj.Group,
		Entries: map[string]Entry{},
	}
	if ctx.Group != "" {
		if verr := ValidateName(ctx.Group); verr != nil {
			ctx.Warnings = append(ctx.Warnings, fmt.Sprintf("项目配置 group=%q 非法: %v", ctx.Group, verr))
		} else {
			var tools map[string]string
			var ok bool
			if groupsPath == "" {
				ctx.Warnings = append(ctx.Warnings, fmt.Sprintf("无法加载项目引用的分组 %q：未找到 groups.json", ctx.Group))
			} else if f, lerr := NewStore(groupsPath).Load(); lerr != nil {
				ctx.Warnings = append(ctx.Warnings, fmt.Sprintf("读取分组文件失败: %v", lerr))
			} else if tools, ok = Lookup(f, ctx.Group); !ok {
				ctx.Warnings = append(ctx.Warnings, fmt.Sprintf("项目引用的分组 %q 不存在（可用 dvm group create %s ... 创建）", ctx.Group, ctx.Group))
			}
			if ok {
				for tool, ver := range tools {
					if verr := ValidateTool(tool); verr != nil {
						ctx.Warnings = append(ctx.Warnings, fmt.Sprintf("分组 %q 中的工具名非法: %v", ctx.Group, verr))
						continue
					}
					if verr := ValidateVersion(ver); verr != nil {
						ctx.Warnings = append(ctx.Warnings, fmt.Sprintf("分组 %q 中 %s 的版本非法: %v", ctx.Group, tool, verr))
						continue
					}
					ctx.Entries[tool] = Entry{Version: ver, Source: "group:" + ctx.Group}
				}
			}
		}
	}
	for tool, ver := range proj.Tools {
		if verr := ValidateTool(tool); verr != nil {
			ctx.Warnings = append(ctx.Warnings, fmt.Sprintf("项目配置 [tools] 中的工具名非法: %v", verr))
			continue
		}
		if verr := ValidateVersion(ver); verr != nil {
			ctx.Warnings = append(ctx.Warnings, fmt.Sprintf("项目配置 [tools] 中 %s 的版本非法: %v", tool, verr))
			continue
		}
		// [tools] 优先级高于 group：覆盖同名工具。
		ctx.Entries[tool] = Entry{Version: ver, Source: "project"}
	}
	sort.Strings(ctx.Warnings)
	return ctx, nil
}

// staticPathsResolver 把现成的 DvmPaths 包一层供 runtime.Manager 使用。
type staticPathsResolver struct {
	p system.DvmPaths
}

func (r staticPathsResolver) Paths() (system.DvmPaths, error) { return r.p, nil }

// ResolveVersion 扫描 runtimes/<tool> 并把 want（完整版本或前缀）解析为已安装精确版本。
func ResolveVersion(p system.DvmPaths, tool, want string) (string, error) {
	cands, err := runtime.NewManager(staticPathsResolver{p}).Scan(tool)
	if err != nil {
		return "", fmt.Errorf("扫描运行时失败: %w", err)
	}
	return runtime.ResolveInstalledVersion(cands, tool, want)
}

// Resolve 为 ctx 中每个 Entry 解析已安装精确版本（填充 Resolved / Warning）。
func (c *ProjectContext) Resolve(p system.DvmPaths) {
	if c == nil {
		return
	}
	for tool, e := range c.Entries {
		resolved, err := ResolveVersion(p, tool, e.Version)
		if err != nil {
			e.Resolved = ""
			e.Warning = err.Error()
		} else {
			e.Resolved = resolved
			e.Warning = ""
		}
		c.Entries[tool] = e
	}
}

// EffectiveFor 返回某工具在项目上下文中的生效版本。
// 仅在项目指定且已安装（Resolved 非空）时返回 ok=true；
// 否则调用方应回退全局 state.json。
func (c *ProjectContext) EffectiveFor(tool string) (version, source string, ok bool) {
	if c == nil {
		return "", "", false
	}
	e, found := c.Entries[tool]
	if !found || e.Resolved == "" {
		return "", "", false
	}
	return e.Resolved, e.Source, true
}

// ToolNames 返回项目配置涉及的工具名（排序后）。
func (c *ProjectContext) ToolNames() []string {
	if c == nil {
		return nil
	}
	names := make([]string, 0, len(c.Entries))
	for t := range c.Entries {
		names = append(names, t)
	}
	sort.Strings(names)
	return names
}
