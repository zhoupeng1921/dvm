// Package state 管理 DVM 当前激活的运行时版本状态。
// 状态以 JSON 持久化到 ~/.dvm/state.json，结构为 { "active": { "<tool>": "<version>" } }。
//
// 通过 Store 接口抽象 IO，便于测试注入内存实现。
package state

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

// State 是 DVM 持久化状态的内存表示。
type State struct {
	Active map[string]string `json:"active"`
}

// Store 负责 State 的加载与保存。
// 接口优先设计，使测试可注入内存实现。
type Store interface {
	// Load 读取 state.json。
	// 文件不存在时返回空 State（不视为错误，首次使用前常态）。
	Load() (*State, error)
	// Save 将 State 写入 state.json，自动创建父目录。
	Save(*State) error
}

// jsonStore 是 Store 的默认实现，基于本地文件系统。
type jsonStore struct {
	path string
}

// NewStore 创建基于 JSON 文件的 Store。
// stateFile 为 state.json 的绝对路径。
func NewStore(stateFile string) Store {
	return &jsonStore{path: stateFile}
}

// Load 读取并反序列化 state.json。
// 文件不存在时返回空 State，确保调用方安全使用。
func (s *jsonStore) Load() (*State, error) {
	data, err := os.ReadFile(s.path)
	if err != nil {
		if os.IsNotExist(err) {
			return &State{Active: map[string]string{}}, nil
		}
		return nil, fmt.Errorf("读取 state 文件失败: %w", err)
	}
	var st State
	if err := json.Unmarshal(data, &st); err != nil {
		return nil, fmt.Errorf("解析 state 文件失败: %w", err)
	}
	if st.Active == nil {
		st.Active = map[string]string{}
	}
	return &st, nil
}

// Save 将 State 序列化为 JSON 并写入文件，自动创建父目录。
func (s *jsonStore) Save(st *State) error {
	if st == nil {
		return fmt.Errorf("state 不能为 nil")
	}
	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return fmt.Errorf("创建 state 目录失败: %w", err)
	}
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return fmt.Errorf("序列化 state 失败: %w", err)
	}
	if err := os.WriteFile(s.path, data, 0644); err != nil {
		return fmt.Errorf("写入 state 文件失败: %w", err)
	}
	return nil
}

// SetActive 设置 tool 的激活版本并返回更新后的 State（不可变语义，调用方需自行 Save）。
// 提供此辅助函数以集中校验参数，避免在多处重复 nil 检查。
func SetActive(st *State, tool, version string) *State {
	if st == nil {
		st = &State{Active: map[string]string{}}
	}
	if st.Active == nil {
		st.Active = map[string]string{}
	}
	// 复制以避免共享可变状态。
	out := &State{Active: map[string]string{}}
	for k, v := range st.Active {
		out.Active[k] = v
	}
	out.Active[tool] = version
	return out
}

// GetActive 返回 tool 的激活版本，若未设置返回空字符串。
func GetActive(st *State, tool string) string {
	if st == nil || st.Active == nil {
		return ""
	}
	return st.Active[tool]
}
