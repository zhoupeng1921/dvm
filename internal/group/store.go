// Package group 实现 DVM 的分组（profile）与按项目切换能力。
//
// 分组：~/.dvm/groups.json 保存命名分组（组名 -> {tool: version}），
// 版本可写完整版本号或前缀（如 22 / 21），切换时解析为已安装的最高匹配版本。
//
// 项目：项目根目录放 .dvm.toml，可引用全局分组（group = "web"），
// 并用 [tools] 直接覆盖或追加个别工具版本。
//
// 生效优先级（逐工具）：项目 [tools] > 项目引用的 group > 全局 state.json。
// shim 每次执行命令时从当前目录向上查找最近的 .dvm.toml 并按该优先级选版本，
// 因此"进入项目目录即自动切换"无需手动操作。
package group

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode"
)

// FileName 是分组定义文件在 ~/.dvm 下的文件名。
const FileName = "groups.json"

// File 是 groups.json 的内存表示：组名 -> {tool: version}。
type File struct {
	Groups map[string]map[string]string `json:"groups"`
}

// Store 负责分组定义的加载与保存，接口化便于测试注入。
type Store interface {
	Load() (*File, error)
	Save(*File) error
}

type jsonStore struct {
	path string
}

// NewStore 创建基于 JSON 文件的分组 Store。
func NewStore(path string) Store {
	return &jsonStore{path: path}
}

// Load 读取 groups.json。文件不存在时返回空 File（不视为错误）。
func (s *jsonStore) Load() (*File, error) {
	data, err := os.ReadFile(s.path)
	if err != nil {
		if os.IsNotExist(err) {
			return &File{Groups: map[string]map[string]string{}}, nil
		}
		return nil, fmt.Errorf("读取分组文件失败: %w", err)
	}
	var f File
	if err := json.Unmarshal(data, &f); err != nil {
		return nil, fmt.Errorf("解析分组文件失败: %w", err)
	}
	if f.Groups == nil {
		f.Groups = map[string]map[string]string{}
	}
	return &f, nil
}

// Save 将分组定义写入 JSON 文件，自动创建父目录。
func (s *jsonStore) Save(f *File) error {
	if f == nil {
		return fmt.Errorf("分组定义不能为 nil")
	}
	if f.Groups == nil {
		f.Groups = map[string]map[string]string{}
	}
	data, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return fmt.Errorf("序列化分组定义失败: %w", err)
	}
	if dir := filepath.Dir(s.path); dir != "" {
		if err := os.MkdirAll(dir, 0755); err != nil {
			return fmt.Errorf("创建分组定义父目录失败: %w", err)
		}
	}
	if err := os.WriteFile(s.path, data, 0644); err != nil {
		return fmt.Errorf("写入分组文件失败: %w", err)
	}
	return nil
}

// ValidateName 校验分组名：非空、长度 <=64、不含空白与路径分隔符 / @。
func ValidateName(name string) error {
	if name == "" {
		return fmt.Errorf("分组名不能为空")
	}
	if strings.TrimSpace(name) != name {
		return fmt.Errorf("分组名不能以空白开头或结尾")
	}
	if len(name) > 64 {
		return fmt.Errorf("分组名过长（最多 64 字符）")
	}
	if name == "." || name == ".." {
		return fmt.Errorf("分组名不能是 %q", name)
	}
	for _, r := range name {
		if unicode.IsSpace(r) || r == '/' || r == '\\' || r == '@' {
			return fmt.Errorf("分组名 %q 含非法字符（不允许空白、路径分隔符与 @）", name)
		}
	}
	return nil
}

// ValidateTool 校验工具名：非空、不含路径分隔符 / @ / 空白。
func ValidateTool(tool string) error {
	if tool == "" {
		return fmt.Errorf("工具名不能为空")
	}
	if strings.TrimSpace(tool) != tool {
		return fmt.Errorf("工具名不能以空白开头或结尾")
	}
	for _, r := range tool {
		if unicode.IsSpace(r) || r == '/' || r == '\\' || r == '@' {
			return fmt.Errorf("工具名 %q 含非法字符", tool)
		}
	}
	return nil
}

// ValidateVersion 校验版本（完整版本或前缀）：非空、不含路径分隔符与空白。
func ValidateVersion(ver string) error {
	if ver == "" {
		return fmt.Errorf("版本号不能为空")
	}
	if strings.TrimSpace(ver) != ver {
		return fmt.Errorf("版本号不能包含空白字符")
	}
	if strings.ContainsAny(ver, `/\\`) {
		return fmt.Errorf("版本号 %q 不能包含路径分隔符", ver)
	}
	return nil
}

// Lookup 返回指定分组的成员副本；不存在返回 (nil, false)。
func Lookup(f *File, name string) (map[string]string, bool) {
	if f == nil || f.Groups == nil {
		return nil, false
	}
	tools, ok := f.Groups[name]
	if !ok {
		return nil, false
	}
	cp := make(map[string]string, len(tools))
	for k, v := range tools {
		cp[k] = v
	}
	return cp, true
}

// Names 返回所有分组名（按字典序排序）。
func Names(f *File) []string {
	if f == nil || f.Groups == nil {
		return nil
	}
	names := make([]string, 0, len(f.Groups))
	for n := range f.Groups {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

// Set 新建或覆盖分组。校验失败返回错误（不修改 f）。
func Set(f *File, name string, tools map[string]string) error {
	if f == nil {
		return fmt.Errorf("分组定义不能为 nil")
	}
	if err := ValidateName(name); err != nil {
		return err
	}
	if len(tools) == 0 {
		return fmt.Errorf("分组 %q 至少需要一个工具版本（如 node@22）", name)
	}
	cp := make(map[string]string, len(tools))
	for tool, ver := range tools {
		if err := ValidateTool(tool); err != nil {
			return err
		}
		if err := ValidateVersion(ver); err != nil {
			return fmt.Errorf("%s: %w", tool, err)
		}
		cp[tool] = ver
	}
	if f.Groups == nil {
		f.Groups = map[string]map[string]string{}
	}
	f.Groups[name] = cp
	return nil
}

// Remove 删除指定分组；返回是否存在。
func Remove(f *File, name string) bool {
	if f == nil || f.Groups == nil {
		return false
	}
	if _, ok := f.Groups[name]; !ok {
		return false
	}
	delete(f.Groups, name)
	return true
}
