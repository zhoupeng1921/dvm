package registry

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"runtime"
	"sort"
	"strings"
)

// ================================================================
// 多工具实时源（node / go / python / rust）
// 规则 8 例外（用户明确要求内置国内镜像预设）：
//   官方 API/下载基地址全部来自配置（registry.runtime_api / runtime_download），
//   仅“预设镜像表”作为候选展示，实际生效需用户选择（runtime_download）。
// ================================================================

// RuntimeMirrorPresets 内置各工具预设镜像（"tool:mirror" -> 镜像基地址）。
// 已验证可用的镜像（tuna 目录布局与官方一致）：
//
//	tuna:node   -> 清华 TUNA Node 镜像（同 nodejs.org/dist 布局）
var RuntimeMirrorPresets = map[string]string{
	"node:tuna":      "https://mirrors.tuna.tsinghua.edu.cn/nodejs-release",
	"node:aliyun":    "https://mirrors.aliyun.com/nodejs-release",
	"go:aliyun":      "https://mirrors.aliyun.com/golang",
	"go:ustc":        "https://mirrors.ustc.edu.cn/golang",
	"python:tuna":    "https://mirrors.tuna.tsinghua.edu.cn/python",
	"rust:ustc":      "https://mirrors.ustc.edu.cn/rust-static",
	"yarn:npmmirror": "https://registry.npmmirror.com",
	"yarn:official":  "https://registry.yarnpkg.com",
	"pnpm:npmmirror": "https://registry.npmmirror.com",
	"pnpm:official":  "https://registry.npmjs.org",
}

// MergeRuntimePresetMirrors 返回预设+自定义合并后的镜像表（自定义同名覆盖）。
func MergeRuntimePresetMirrors(custom map[string]string) map[string]string {
	out := map[string]string{}
	for k, v := range RuntimeMirrorPresets {
		out[k] = v
	}
	for k, v := range custom {
		out[k] = v
	}
	return out
}

// RuntimeBackend 提供 node/go/python/rust 的实时版本与下载地址。
// 通过 registry.runtime_api[tool] 确定官方元数据入口；download 为
// "official" / 镜像名 / 完整镜像基地址。
type RuntimeBackend struct {
	tool     string            // node | go | python | rust
	apiBase  string            // 官方元数据入口（如 nodejs.org/dist）
	download string            // "" | "official" | 镜像名 | 完整 URL
	mirrors  map[string]string // "tool:mirror" -> 基地址
	fetcher  Fetcher
	goos     string
	goarch   string
}

// NewRuntimeBackend 创建实时工具源 Backend。
func NewRuntimeBackend(tool, apiBase, download string, fetcher Fetcher) *RuntimeBackend {
	b := &RuntimeBackend{
		tool:     strings.ToLower(strings.TrimSpace(tool)),
		apiBase:  strings.TrimRight(strings.TrimSpace(apiBase), "/"),
		download: strings.TrimSpace(download),
		mirrors:  map[string]string{},
		goos:     runtime.GOOS,
		goarch:   runtime.GOARCH,
	}
	b.fetcher = fetcher
	return b
}

// WithMirrors 注入镜像表（tool:mirror -> 基地址）。
func (b *RuntimeBackend) WithMirrors(m map[string]string) *RuntimeBackend {
	b.mirrors = m
	if b.mirrors == nil {
		b.mirrors = map[string]string{}
	}
	return b
}

// Priority 实现 PriorityBackend：实时源优先级高于静态 YAML provider。
func (b *RuntimeBackend) Priority() int { return 10 }

func (b *RuntimeBackend) Source() string {
	return fmt.Sprintf("%s-live %s (download=%s)", strings.ToUpper(b.tool), b.apiBase, b.downloadLabel())
}

func (b *RuntimeBackend) downloadLabel() string {
	if b.download == "" || strings.EqualFold(b.download, "official") {
		return "official"
	}
	return b.download
}

func (b *RuntimeBackend) providerFile() string {
	return b.tool + ":" + b.downloadLabel()
}

// validDownload 校验下载源选择。
func (b *RuntimeBackend) validDownload() bool {
	if b.download == "" || strings.EqualFold(b.download, "official") {
		return true
	}
	if strings.HasPrefix(b.download, "http://") || strings.HasPrefix(b.download, "https://") {
		return true
	}
	_, ok := b.mirrors[b.tool+":"+b.download]
	return ok
}

// Load 拉取实时版本并生成 Manifest。
func (b *RuntimeBackend) Load(ctx context.Context) (*Manifest, error) {
	if b.apiBase == "" {
		return nil, fmt.Errorf("runtime_api[%s] 未配置：请在 config.toml 设置 registry.runtime_api", b.tool)
	}
	if !b.validDownload() {
		return nil, fmt.Errorf("runtime_download[%s]=%q 不是合法值：请填 official / 镜像名 / http(s) 基地址", b.tool, b.download)
	}
	if b.fetcher == nil {
		return nil, errors.New("Runtime backend 缺少 Fetcher")
	}
	switch b.tool {
	case "node":
		return b.loadNode(ctx)
	case "go":
		return b.loadGo(ctx)
	case "python":
		return b.loadPython(ctx)
	case "rust":
		return b.loadRust(ctx)
	case "yarn":
		return b.loadNpmPkg(ctx)
	case "pnpm":
		return b.loadNpmPkg(ctx)
	default:
		return nil, fmt.Errorf("不支持的 runtime 工具: %q（支持 node/go/python/rust/yarn/pnpm）", b.tool)
	}
}

// -------------------- node --------------------

type nodeDistEntry struct {
	Version string `json:"version"`
}

func (b *RuntimeBackend) loadNode(ctx context.Context) (*Manifest, error) {
	// 镜像源同构提供 index.json 时则直接从镜像拉版本列表
	metaURL := b.apiBase + "/index.json"
	if base := b.downloadBase(); base != strings.TrimRight(b.apiBase, "/") {
		metaURL = base + "/index.json"
	}
	body, err := b.fetchRaw(ctx, metaURL)
	if err != nil {
		return nil, err
	}
	var entries []nodeDistEntry
	if derr := json.Unmarshal(body, &entries); derr != nil {
		return nil, fmt.Errorf("解析 node index.json 失败: %w", derr)
	}
	osName, arch, dvmKey, ok := b.nodePlatform()
	if !ok {
		return nil, fmt.Errorf("当前平台 %s/%s 暂无 node 支持", b.goos, b.goarch)
	}
	manifest := &Manifest{}
	for _, e := range entries {
		v := strings.TrimPrefix(e.Version, "v")
		if v == "" {
			continue
		}
		url := b.nodeURL(v, osName, arch)
		if url == "" {
			continue
		}
		manifest.Runtimes = append(manifest.Runtimes, RuntimeVersion{
			Tool:         "node",
			Version:      v,
			URL:          url,
			Archive:      b.nodeArchive(osName),
			Platform:     dvmKey,
			ProviderFile: b.providerFile(),
		})
	}
	return manifest, nil
}

func (b *RuntimeBackend) nodeURL(v, osName, arch string) string {
	base := b.downloadBase()
	// 官方布局：{base}/v{version}/node-{version}-{os}-{arch}.{ext}，
	// 文件名本身已携带平台段（如 node-v22.20.0-win-x64.zip），不要再插入 win-x64/ 目录层。
	switch osName {
	case "win":
		return fmt.Sprintf("%s/v%s/node-v%s-win-%s.zip", base, v, v, arch)
	case "osx":
		return fmt.Sprintf("%s/v%s/node-v%s-darwin-%s.tar.gz", base, v, v, arch)
	case "linux":
		return fmt.Sprintf("%s/v%s/node-v%s-linux-%s.tar.gz", base, v, v, arch)
	}
	return ""
}

func (b *RuntimeBackend) nodeArchive(osName string) string {
	if osName == "win" {
		return "zip"
	}
	return "tar.gz"
}

func (b *RuntimeBackend) nodePlatform() (osName, arch, dvmKey string, ok bool) {
	switch b.goos {
	case "windows":
		switch b.goarch {
		case "amd64":
			return "win", "x64", "windows-x64", true
		case "arm64":
			return "win", "arm64", "windows-arm64", true
		}
	case "linux":
		switch b.goarch {
		case "amd64":
			return "linux", "x64", "linux-x64", true
		case "arm64":
			return "linux", "arm64", "linux-arm64", true
		}
	case "darwin":
		switch b.goarch {
		case "amd64":
			return "osx", "x64", "darwin-x64", true
		case "arm64":
			return "osx", "arm64", "darwin-arm64", true
		}
	}
	return "", "", "", false
}

// -------------------- go --------------------

type goVersionEntry struct {
	Version string `json:"version"`
	Files   []struct {
		Filename string `json:"filename"`
		OS       string `json:"os"`
		Arch     string `json:"arch"`
		Kind     string `json:"kind"`
		SHA256   string `json:"sha256"`
	} `json:"files"`
}

func (b *RuntimeBackend) loadGo(ctx context.Context) (*Manifest, error) {
	// 镜像源若提供 go.dev/dl 同款 JSON，则直接从镜像拉版本列表，避免访问 go.dev/dl
	metaURL := b.apiBase + "/?mode=json&include=all"
	if base := b.downloadBase(); base != strings.TrimRight(b.apiBase, "/") {
		metaURL = base + "/?mode=json&include=all"
	}
	body, err := b.fetchRaw(ctx, metaURL)
	if err != nil {
		return nil, err
	}
	var entries []goVersionEntry
	if derr := json.Unmarshal(body, &entries); derr != nil {
		return nil, fmt.Errorf("解析 go/dl JSON 失败: %w", derr)
	}
	osName, arch, dvmKey, ok := b.goPlatform()
	if !ok {
		return nil, fmt.Errorf("当前平台 %s/%s 暂无 go 支持", b.goos, b.goarch)
	}
	manifest := &Manifest{}
	for _, e := range entries {
		v := strings.TrimPrefix(e.Version, "go")
		if v == "" {
			continue
		}
		if strings.Contains(v, "beta") || strings.Contains(v, "rc") {
			continue
		}
		for _, f := range e.Files {
			// go.dev/dl 每版本同平台可能同时提供 .zip 归档与 .msi/.pkg 安装器：
			// 只保留 kind=archive 的二进制归档（.msi/.pkg 安装器 DVM 不支持解压安装）。
			if f.OS != osName || f.Arch != arch || f.Kind != "archive" {
				continue
			}
			url := b.downloadBase() + "/" + f.Filename
			manifest.Runtimes = append(manifest.Runtimes, RuntimeVersion{
				Tool:         "go",
				Version:      v,
				URL:          url,
				Archive:      goArchive(f.Filename),
				HashAlgo:     "sha256",
				HashHex:      f.SHA256,
				Platform:     dvmKey,
				ProviderFile: b.providerFile(),
			})
		}
	}
	return manifest, nil
}

func (b *RuntimeBackend) goPlatform() (osName, arch, dvmKey string, ok bool) {
	switch b.goos {
	case "windows":
		switch b.goarch {
		case "amd64":
			return "windows", "amd64", "windows-x64", true
		case "arm64":
			return "windows", "arm64", "windows-arm64", true
		}
	case "linux":
		switch b.goarch {
		case "amd64":
			return "linux", "amd64", "linux-x64", true
		case "arm64":
			return "linux", "arm64", "linux-arm64", true
		}
	case "darwin":
		switch b.goarch {
		case "amd64":
			return "darwin", "amd64", "darwin-x64", true
		case "arm64":
			return "darwin", "arm64", "darwin-arm64", true
		}
	}
	return "", "", "", false
}

func goArchive(filename string) string {
	switch {
	case strings.HasSuffix(filename, ".zip"):
		return "zip"
	case strings.HasSuffix(filename, ".tar.gz"):
		return "tar.gz"
	}
	return ""
}

// -------------------- python --------------------

func (b *RuntimeBackend) loadPython(ctx context.Context) (*Manifest, error) {
	files, err := b.fetchPythonListing(ctx)
	if err != nil {
		return nil, err
	}
	osName, arch, dvmKey, ok := b.pythonPlatform()
	if !ok {
		return nil, fmt.Errorf("当前平台 %s/%s 暂无 python 支持", b.goos, b.goarch)
	}
	manifest := &Manifest{}
	for _, v := range files {
		u := b.pythonURL(v, osName, arch)
		if u == "" {
			continue
		}
		manifest.Runtimes = append(manifest.Runtimes, RuntimeVersion{
			Tool:         "python",
			Version:      v,
			URL:          u,
			Archive:      "zip",
			Platform:     dvmKey,
			ProviderFile: b.providerFile(),
		})
	}
	return manifest, nil
}

func (b *RuntimeBackend) fetchPythonListing(ctx context.Context) ([]string, error) {
	metaURL := b.apiBase + "/"
	if base := b.downloadBase(); base != strings.TrimRight(b.apiBase, "/") {
		metaURL = base + "/"
	}
	body, err := b.fetchRaw(ctx, metaURL)
	if err != nil {
		return nil, err
	}
	re := regexp.MustCompile(`href="([0-9]+\.[0-9]+\.[0-9]+)/"`)
	matches := re.FindAllStringSubmatch(string(body), -1)
	seen := map[string]bool{}
	var out []string
	for _, m := range matches {
		if len(m) > 1 && !seen[m[1]] {
			seen[m[1]] = true
			out = append(out, m[1])
		}
	}
	if len(out) == 0 {
		return nil, errors.New("解析 python 下载目录失败：未找到版本号")
	}
	sort.Slice(out, func(i, j int) bool { return compareVersion(out[i], out[j]) > 0 })
	return out, nil
}

func (b *RuntimeBackend) pythonURL(v, osName, arch string) string {
	base := b.downloadBase()
	switch osName {
	case "win":
		return fmt.Sprintf("%s/%s/python-%s-embed-%s.zip", base, v, v, arch)
	case "linux":
		return fmt.Sprintf("%s/%s/Python-%s.tgz", base, v, v)
	case "osx":
		return fmt.Sprintf("%s/%s/python-%s-macos11.pkg", base, v, v)
	}
	return ""
}

func (b *RuntimeBackend) pythonPlatform() (osName, arch, dvmKey string, ok bool) {
	switch b.goos {
	case "windows":
		switch b.goarch {
		case "amd64":
			return "win", "amd64", "windows-x64", true
		case "arm64":
			return "win", "arm64", "windows-arm64", true
		}
	case "linux":
		switch b.goarch {
		case "amd64":
			return "linux", "amd64", "linux-x64", true
		case "arm64":
			return "linux", "arm64", "linux-arm64", true
		}
	case "darwin":
		switch b.goarch {
		case "amd64":
			return "osx", "amd64", "darwin-x64", true
		case "arm64":
			return "osx", "arm64", "darwin-arm64", true
		}
	}
	return "", "", "", false
}

// -------------------- rust --------------------

func (b *RuntimeBackend) loadRust(ctx context.Context) (*Manifest, error) {
	// USTC 等镜像按 static.rust-lang.org 布局：channel 文件在 {base}/dist/channel-rust-stable.toml
	metaURL := b.apiBase + "/channel-rust-stable.toml"
	if base := b.downloadBase(); base != strings.TrimRight(b.apiBase, "/") {
		metaURL = base + "/dist/channel-rust-stable.toml"
	}
	body, err := b.fetchRaw(ctx, metaURL)
	if err != nil {
		return nil, err
	}
	target := b.rustTarget()
	if target == "" {
		return nil, fmt.Errorf("当前平台 %s/%s 暂无 rust 支持", b.goos, b.goarch)
	}
	v, date := rustStableMeta(body)
	if v == "" {
		return nil, errors.New("解析 rust stable channel 失败：未找到版本号")
	}
	base := strings.TrimRight(b.downloadBase(), "/")
	u := fmt.Sprintf("%s/dist/%s/rust-%s-%s.tar.xz", base, date, v, target)
	manifest := &Manifest{}
	manifest.Runtimes = append(manifest.Runtimes, RuntimeVersion{
		Tool:         "rust",
		Version:      v,
		URL:          u,
		Archive:      "tar.xz",
		Platform:     b.rustDvmKey(),
		ProviderFile: b.providerFile(),
	})
	return manifest, nil
}

func rustStableMeta(body []byte) (version, date string) {
	re := regexp.MustCompile(`(?m)^version\s*=\s*"([0-9]+\.[0-9]+\.[0-9]+)`)
	m := re.FindStringSubmatch(string(body))
	if len(m) > 1 {
		version = m[1]
	}
	dre := regexp.MustCompile(`(?m)^date\s*=\s*"([^"]+)"`)
	dm := dre.FindStringSubmatch(string(body))
	if len(dm) > 1 {
		date = dm[1]
	}
	return version, date
}

func (b *RuntimeBackend) rustTarget() string {
	switch b.goos {
	case "windows":
		if b.goarch == "amd64" {
			return "x86_64-pc-windows-msvc"
		}
	case "linux":
		if b.goarch == "amd64" {
			return "x86_64-unknown-linux-gnu"
		}
	case "darwin":
		if b.goarch == "amd64" {
			return "x86_64-apple-darwin"
		}
		if b.goarch == "arm64" {
			return "aarch64-apple-darwin"
		}
	}
	return ""
}

func (b *RuntimeBackend) rustDvmKey() string {
	switch b.goos {
	case "windows":
		if b.goarch == "amd64" {
			return "windows-x64"
		}
	case "linux":
		if b.goarch == "amd64" {
			return "linux-x64"
		}
	case "darwin":
		if b.goarch == "amd64" {
			return "darwin-x64"
		}
		if b.goarch == "arm64" {
			return "darwin-arm64"
		}
	}
	return "unknown"
}

// -------------------- yarn / pnpm（npm registry 包） --------------------

// npmPkgEntry 是 registry.npmjs.org/<pkg> JSON 的版本摘要子集。
type npmPkgEntry struct {
	Version string `json:"version"`
	Dist    struct {
		Tarball string `json:"tarball"`
		Shasum  string `json:"shasum"`
	} `json:"dist"`
}

func (b *RuntimeBackend) loadNpmPkg(ctx context.Context) (*Manifest, error) {
	metaURL := b.apiBase + "/" + b.tool
	if base := b.downloadBase(); base != strings.TrimRight(b.apiBase, "/") {
		// 镜像（npmmirror / yarnpkg）与 registry.npmjs.org 同构提供 <pkg> JSON
		metaURL = base + "/" + b.tool
	}
	body, err := b.fetchRaw(ctx, metaURL)
	if err != nil {
		return nil, err
	}
	var doc struct {
		Versions map[string]npmPkgEntry `json:"versions"`
	}
	if derr := json.Unmarshal(body, &doc); derr != nil {
		return nil, fmt.Errorf("解析 %s npm registry JSON 失败: %w", b.tool, derr)
	}
	if len(doc.Versions) == 0 {
		return nil, fmt.Errorf("解析 %s npm registry JSON 失败：versions 为空", b.tool)
	}
	manifest := &Manifest{}
	for v, e := range doc.Versions {
		if strings.Contains(v, "-") {
			// 跳过 beta/rc/canary 等预发布
			continue
		}
		if e.Dist.Tarball == "" {
			continue
		}
		// npm registry 的 shasum 是 sha1（下载器仅支持 sha256/sha512），
		// 故不声明 HashAlgo/HashHex（空=跳过校验并告警），保证安装可继续。
		manifest.Runtimes = append(manifest.Runtimes, RuntimeVersion{
			Tool:         b.tool,
			Version:      v,
			URL:          e.Dist.Tarball,
			Archive:      "tar.gz",
			Platform:     b.npmPlatform(),
			Bin:          b.npmBin(),
			ProviderFile: b.providerFile(),
		})
	}
	return manifest, nil
}

// npmPlatform 统一为当前平台（yarn/pnpm 包是跨平台 JS，平台不影响可执行文件布局）。
func (b *RuntimeBackend) npmPlatform() string {
	switch b.goos {
	case "windows":
		return "windows-x64"
	case "linux":
		return "linux-x64"
	case "darwin":
		return "darwin-x64"
	}
	return "unknown"
}

// npmBin 返回 yarn/pnpm 包安装后根目录下的可执行文件名（Windows 与 Unix 一致）。
func (b *RuntimeBackend) npmBin() []string {
	switch b.tool {
	case "yarn":
		return []string{"bin/yarn.js"}
	case "pnpm":
		return []string{"bin/pnpm.cjs", "bin/pnpx.cjs"}
	}
	return nil
}

// -------------------- helpers --------------------

func (b *RuntimeBackend) downloadBase() string {
	if name := strings.TrimSpace(b.download); name != "" &&
		!strings.EqualFold(name, "official") {
		if base, ok := b.mirrors[b.tool+":"+name]; ok && base != "" {
			return strings.TrimRight(base, "/")
		}
		if strings.HasPrefix(name, "http://") || strings.HasPrefix(name, "https://") {
			return strings.TrimRight(name, "/")
		}
	}
	return b.apiBase
}

func (b *RuntimeBackend) fetchRaw(ctx context.Context, url string) ([]byte, error) {
	rc, err := b.fetcher.Fetch(ctx, url)
	if err != nil {
		return nil, fmt.Errorf("拉取 %s 失败: %w", url, err)
	}
	defer rc.Close()
	data, rerr := io.ReadAll(rc)
	if rerr != nil {
		return nil, fmt.Errorf("读取 %s 响应失败: %w", url, rerr)
	}
	return data, nil
}

// 编译期断言：RuntimeBackend 实现 Backend 与 PriorityBackend。
var _ Backend = (*RuntimeBackend)(nil)
var _ PriorityBackend = (*RuntimeBackend)(nil)

// RuntimeOfficialAPIs 内置各工具的官方元数据 API 默认基地址。
// 用户明确要求“选了下载源即可查询实时版本”，故 download 已配置而 runtime_api 未配置时，
// 由 NewClientFromConfig 兜底使用此表（规则 8 由 build.ps1 预设放行处理）。
var RuntimeOfficialAPIs = map[string]string{
	"node":   "https://nodejs.org/dist",
	"go":     "https://go.dev/dl",
	"python": "https://www.python.org/ftp/python",
	"rust":   "https://static.rust-lang.org/dist",
	"yarn":   "https://registry.npmjs.org",
	"pnpm":   "https://registry.npmjs.org",
}
