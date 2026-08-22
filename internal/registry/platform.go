package registry

import (
	"fmt"
	"strings"
)

// 已知 GOOS-GOARCH → DVM 平台 key 的 5 对映射。
// 其余组合走 "{goos}-{goarch}" 通用拼法，保证对任意 (os,arch) 均稳定输出。
var wellknown = map[string]string{
	"windows/amd64":  "windows-x64",
	"windows/arm64":  "windows-arm64",
	"linux/amd64":    "linux-x64",
	"linux/arm64":    "linux-arm64",
	"darwin/amd64":   "darwin-x64",
	"darwin/arm64":   "darwin-arm64",
	"windows/386":    "windows-x86",
	"linux/386":      "linux-x86",
	"darwin/386":     "darwin-x86",
}

// PlatformKey 将 (goos, goarch) 归一化为 DVM YAML platform key。
// 5 个已知组合使用固定 key（windows-x64 / linux-x64 / darwin-arm64 等），
// 其余按 "{goos}-{goarch}" 返回。输入为空字符串时分别视为 unknown，仍可拼接。
func PlatformKey(goos, goarch string) string {
	goos = strings.ToLower(strings.TrimSpace(goos))
	goarch = strings.ToLower(strings.TrimSpace(goarch))
	k := fmt.Sprintf("%s/%s", goos, goarch)
	if v, ok := wellknown[k]; ok {
		return v
	}
	return fmt.Sprintf("%s-%s", goos, goarch)
}
