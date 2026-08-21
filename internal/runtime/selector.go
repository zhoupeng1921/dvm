package runtime

import (
	"errors"
	"strings"
)

// Selector 解析 "tool@version" 形式的版本规格字符串。
// 抽象为结构体以便未来扩展（如支持范围、别名等），当前实现为无状态解析。
type Selector struct{}

// NewSelector 创建 Selector。
func NewSelector() *Selector {
	return &Selector{}
}

// Parse 将 spec 解析为 tool 与 version。
// 规格格式：tool@version，两侧均不可为空。
// 不允许 spec 中包含路径分隔符（防止路径注入）。
// 不允许多个 @（防止歧义）。
func (s *Selector) Parse(spec string) (tool, version string, err error) {
	if spec == "" {
		return "", "", errors.New("版本规格为空")
	}
	parts := strings.SplitN(spec, "@", 2)
	if len(parts) != 2 {
		return "", "", errors.New("版本规格缺少 '@' 分隔符，期望 tool@version")
	}
	tool = parts[0]
	version = parts[1]
	if tool == "" || version == "" {
		return "", "", errors.New("版本规格中 tool 或 version 为空")
	}
	if strings.Contains(version, "@") {
		return "", "", errors.New("version 不允许包含 '@'")
	}
	if containsSeparator(tool) || containsSeparator(version) {
		return "", "", errors.New("版本规格中不允许包含路径分隔符")
	}
	return tool, version, nil
}

// containsSeparator 检测字符串是否包含任一平台的路径分隔符或可疑字符。
// 防止通过 spec 注入路径越权。
func containsSeparator(s string) bool {
	return strings.ContainsAny(s, `/\`)
}
