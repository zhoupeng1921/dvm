// Package binmap 维护"可执行文件名→tool 名"的映射。
//
// 用途：shim 启动时用自身 basename（如 "java"）查此映射得到 tool 名（如 "jdk"），
// 再查 state.json 得到激活版本，最终路由到 runtimes/<tool>/<version>/bin/<execName>。
//
// 这解决了 tool 名与可执行文件名不一致的问题（如 JDK 的 tool=jdk 但 exe=java/javac/jar）。
// 映射数据在 install 时通过扫描 bin/ 目录动态填充，不硬编码（AI_RULES 规则 8）。
//
// 存储格式 ~/.dvm/binmap.json：
//
//	{"entries":{"java":"jdk","javac":"jdk","python":"python"}}
package binmap

import (
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"
)

// BinMap 是可执行文件名→tool 名的映射。
type BinMap struct {
	Entries map[string]string `json:"entries"`
}

// Store 管理 BinMap 的持久化。
// 接口优先设计，便于测试注入 fake（与 state.Store 模式一致）。
type Store interface {
	Load() (*BinMap, error)
	Save(*BinMap) error
}

// jsonStore 是 Store 的默认实现，读写 JSON 文件。
type jsonStore struct {
	path string
}

// NewStore 创建 Store。
// path 为 binmap.json 绝对路径（由调用方从 PathsResolver 注入）。
func NewStore(path string) Store {
	return &jsonStore{path: path}
}

// Load 从文件加载 BinMap。
// 文件不存在时返回空 BinMap（首次使用常态，不报错，与 state.Load 一致）。
func (s *jsonStore) Load() (*BinMap, error) {
	data, err := os.ReadFile(s.path)
	if err != nil {
		if os.IsNotExist(err) {
			return &BinMap{Entries: map[string]string{}}, nil
		}
		return nil, fmt.Errorf("读取 binmap 失败: %w", err)
	}
	var bm BinMap
	if err := json.Unmarshal(data, &bm); err != nil {
		return nil, fmt.Errorf("解析 binmap 失败: %w", err)
	}
	if bm.Entries == nil {
		bm.Entries = map[string]string{}
	}
	return &bm, nil
}

// Save 将 BinMap 写入文件。
// 自动创建嵌套父目录。
func (s *jsonStore) Save(bm *BinMap) error {
	if bm == nil {
		return fmt.Errorf("binmap 不能为 nil")
	}
	data, err := json.MarshalIndent(bm, "", "  ")
	if err != nil {
		return fmt.Errorf("序列化 binmap 失败: %w", err)
	}
	if err := os.MkdirAll(parentDir(s.path), 0755); err != nil {
		return fmt.Errorf("创建 binmap 父目录失败: %w", err)
	}
	if err := os.WriteFile(s.path, data, 0644); err != nil {
		return fmt.Errorf("写入 binmap 失败: %w", err)
	}
	return nil
}

// Lookup 返回可执行文件对应的 tool 名，未找到返回空串。
// 查找大小写不敏感，适配 Windows 平台 mvnDebug / mvndebug 这类大小写混合的命令名。
func Lookup(bm *BinMap, execName string) string {
	if bm == nil || bm.Entries == nil {
		return ""
	}
	if v, ok := bm.Entries[execName]; ok {
		return v
	}
	// 精确命中失败后用小写兜底。
	key := strings.ToLower(execName)
	for k, v := range bm.Entries {
		if strings.ToLower(k) == key {
			return v
		}
	}
	return ""
}

// Add 返回添加映射后的新 BinMap 实例（不可变，与 state.SetActive 一致）。
// 幂等：重复添加相同映射无副作用。
// 大小写不敏感去重：若 Entries 中已有相同 execName（忽略大小写），则覆盖该原有键为当前 execName。
func Add(bm *BinMap, execName, tool string) *BinMap {
	entries := make(map[string]string)
	if bm != nil {
		key := strings.ToLower(execName)
		for k, v := range bm.Entries {
			if strings.ToLower(k) == key {
				continue
			}
			entries[k] = v
		}
	}
	entries[execName] = tool
	return &BinMap{Entries: entries}
}

// RemoveByTool 返回删除指定 tool 的所有映射条目后的新 BinMap 实例（不可变）。
func RemoveByTool(bm *BinMap, tool string) *BinMap {
	if bm == nil {
		return &BinMap{Entries: map[string]string{}}
	}
	entries := make(map[string]string)
	for k, v := range bm.Entries {
		if v != tool {
			entries[k] = v
		}
	}
	return &BinMap{Entries: entries}
}

// Tools 返回映射中涉及的所有 tool 名（去重排序）。
func Tools(bm *BinMap) []string {
	if bm == nil || bm.Entries == nil {
		return nil
	}
	seen := make(map[string]struct{})
	for _, tool := range bm.Entries {
		seen[tool] = struct{}{}
	}
	result := make([]string, 0, len(seen))
	for tool := range seen {
		result = append(result, tool)
	}
	sort.Strings(result)
	return result
}

// ExecNames 返回映射中指定 tool 对应的所有可执行文件名（排序）。
// 用于 uninstall 时清理该 tool 的所有 shim。
func ExecNames(bm *BinMap, tool string) []string {
	if bm == nil || bm.Entries == nil {
		return nil
	}
	var result []string
	for execName, t := range bm.Entries {
		if t == tool {
			result = append(result, execName)
		}
	}
	sort.Strings(result)
	return result
}

// parentDir 返回路径的父目录（仅用 filepath 时需另导入；此包避免依赖 path/filepath
// 以保持纯数据操作，parentDir 用 os.PathSeparator 手动处理）。
func parentDir(path string) string {
	for i := len(path) - 1; i >= 0; i-- {
		if path[i] == '/' || path[i] == os.PathSeparator {
			return path[:i]
		}
	}
	return "."
}
