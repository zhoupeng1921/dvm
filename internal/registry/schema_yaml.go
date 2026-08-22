package registry

import (
	"fmt"
	"io"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// PlatformArtifact 描述某 (version, platform) 下的单一归档元数据。
// 字段全部为可选：空 URL 的条目在 flatten 时会被忽略（避免把空壳条目当可用）。
type PlatformArtifact struct {
	URL     string   `yaml:"url"`
	SHA256  string   `yaml:"sha256"`
	SHA512  string   `yaml:"sha512"`
	Archive string   `yaml:"archive"`
	Home    string   `yaml:"home"`
	Bin     []string `yaml:"bin"`
}

// PlatformMap 是 "platform key -> artifact" 的直接映射（Maven 风格）。
type PlatformMap map[string]PlatformArtifact

// versionEntry 是 YAML 中每个 version 值的形态：
//   - 可能直接就是 PlatformMap（maven.yaml / go.yaml 风格）
//   - 也可能外层再套一个 platform: 键（jdk.yaml 用户示例风格）
//
// 解析时两种都接受；yaml.v3 会按字段 tag 尽量匹配。
type versionEntry struct {
	// 直接映射形态：{windows-x64: {...}, linux-x64: {...}}
	PlatformMap `yaml:",inline"`
	// 套一层 platform 形态：{platform: {windows-x64: {...}}}
	Platform PlatformMap `yaml:"platform"`
}

// ProviderDoc 是单个 YAML 的根结构。
// 每个 YAML 对应一个 tool；Name 字段为显式声明；若缺省则由调用方按文件名去扩展名补齐。
type ProviderDoc struct {
	Name     string                  `yaml:"name"`
	Versions map[string]versionEntry `yaml:"versions"`
}

// ParseProviderYAML 从 reader 读取 YAML 并解析为 ProviderDoc。
// YAML 空或 versions 缺省时返回空 Doc（不是 error），由上层决定是否视为错误。
func ParseProviderYAML(r io.Reader) (*ProviderDoc, error) {
	data, err := io.ReadAll(r)
	if err != nil {
		return nil, fmt.Errorf("读取 YAML 失败: %w", err)
	}
	doc := &ProviderDoc{}
	if len(strings.TrimSpace(string(data))) == 0 {
		return doc, nil
	}
	if err := yaml.Unmarshal(data, doc); err != nil {
		return nil, fmt.Errorf("解析 YAML 失败: %w", err)
	}
	return doc, nil
}

// FlattenProvider 将 ProviderDoc 按指定平台 key 展平为 RuntimeVersion 列表。
// 同一 version 的解析规则：
//  1. 优先从 entry.Platform[platformKey] 取值（jdk.yaml 套 platform 层的写法）。
//  2. 否则从 entry.PlatformMap[platformKey] 取值（maven 直接映射写法）。
//  3. 两者都不存在 → 该 version 对该平台不可用，跳过。
//  4. URL 为空 → 跳过（空壳条目无意义）。
//
// tool 用于填 RuntimeVersion.Tool；providerFile 填 RuntimeVersion.ProviderFile（来源追踪）。
// 平台 key 用 PlatformKey 生成，如 windows/amd64→windows-x64，填到每一条 RuntimeVersion.Platform。
// Hash 推断：sha256 非空 → algo=sha256；否则 sha512 非空 → algo=sha512；否则 algo/hash 为空
// （installer 会走 verify-skip 并输出 WARN）。优先序与 TR-2.4 文档一致：sha256 优先。
func FlattenProvider(doc *ProviderDoc, tool, platformKey, providerFile string) []RuntimeVersion {
	if doc == nil {
		return nil
	}
	versions := make([]string, 0, len(doc.Versions))
	for v := range doc.Versions {
		versions = append(versions, v)
	}
	// 稳定顺序便于测试断言与 CLI 输出顺序一致性。
	sort.Strings(versions)

	out := make([]RuntimeVersion, 0, len(versions))
	for _, ver := range versions {
		entry := doc.Versions[ver]
		art, ok := pickPlatformArtifact(entry, platformKey)
		if !ok {
			continue
		}
		if strings.TrimSpace(art.URL) == "" {
			continue
		}
		rv := RuntimeVersion{
			Tool:         tool,
			Version:      ver,
			URL:          art.URL,
			Archive:      normalizeArchive(art.Archive),
			Platform:     platformKey,
			Home:         normalizeHome(art.Home),
			Bin:          cloneStrings(art.Bin),
			ProviderFile: providerFile,
		}
		rv.HashAlgo, rv.HashHex = inferHash(art)
		// 兼容老调用方：当 algo=sha256 时同步填 SHA256 字段，确保 legacy 读取一致。
		if rv.HashAlgo == "sha256" {
			rv.SHA256 = rv.HashHex
		}
		out = append(out, rv)
	}
	return out
}

// pickPlatformArtifact 返回 (version, platform) 对应的条目，ok=false 表示缺失。
func pickPlatformArtifact(e versionEntry, platformKey string) (PlatformArtifact, bool) {
	// 1) 套一层 platform 的写法。
	if a, ok := e.Platform[platformKey]; ok {
		return a, true
	}
	// 2) 直接 PlatformMap（inline）的写法。
	if a, ok := e.PlatformMap[platformKey]; ok {
		return a, true
	}
	return PlatformArtifact{}, false
}

// inferHash 按 "sha256 优先、缺省再看 sha512、都空则留空" 规则返回 (algo, hex)。
// algo 全部小写返回，hex 两端空白去除、保持原大小写（校验阶段 EqualFold）。
func inferHash(a PlatformArtifact) (algo, hex string) {
	if h := strings.TrimSpace(a.SHA256); h != "" {
		return "sha256", h
	}
	if h := strings.TrimSpace(a.SHA512); h != "" {
		return "sha512", h
	}
	return "", ""
}

// normalizeArchive 把 archive 字段规整为 install 可识别的形态（zip/tar.gz）。
// 前导 "." 去除，大小写转小写；空则按 URL 后缀兜底推断（实在无法推断返回空）。
func normalizeArchive(s string) string {
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(s, ".")
	s = strings.ToLower(s)
	if s == "tgz" {
		return "tar.gz"
	}
	return s
}

// normalizeHome 规整 home 偏移字段：空串 / "." 都返回 ""（installer 判定空即"归档根"）。
// 去除末尾路径分隔符避免 Windows 上 Join 出怪路径。
func normalizeHome(s string) string {
	s = strings.TrimSpace(s)
	if s == "." || s == "" {
		return ""
	}
	return strings.TrimRight(s, `/\`)
}

// cloneStrings 返回输入切片的深拷贝；nil/空保留。
func cloneStrings(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	out := make([]string, len(in))
	copy(out, in)
	return out
}
