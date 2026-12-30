package registry

import (
	"context"
	"encoding/base64"
	"encoding/hex"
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
	"php:windows":    "https://downloads.php.net/~windows",
	"pip:aliyun":     "https://mirrors.aliyun.com/pypi/simple",
	// uv 走 GitHub Release 下载：实测 ghproxy.com / ghfast.top 已不可用，gh-proxy.com 可用
	"uv:gh-proxy": "https://gh-proxy.com/",
	"pip:tuna":    "https://mirrors.tuna.tsinghua.edu.cn/pypi/web/simple",
	// maven：Apache 官方 CDN 的国内镜像（目录布局同为 /maven/maven-3/...）
	"maven:aliyun":      "https://mirrors.aliyun.com/apache",
	"maven:tuna":        "https://mirrors.tuna.tsinghua.edu.cn/apache",
	"maven:huaweicloud": "https://mirrors.huaweicloud.com/apache",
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
	case "php":
		return b.loadPHP(ctx)
	case "pip":
		return b.loadPip(ctx)
	case "yarn":
		return b.loadNpmPkg(ctx)
	case "pnpm":
		return b.loadNpmPkg(ctx)
	case "uv":
		return b.loadUv(ctx)
	default:
		return nil, fmt.Errorf("不支持的 runtime 工具: %q（支持 node/go/python/rust/php/pip/yarn/pnpm）", b.tool)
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

// -------------------- php（Windows 二进制 zip）--------------------

// phpWinEntry 是 PHP Windows releases 页面的一个 NTS x64 zip 版本条目。
type phpWinEntry struct {
	Version string
}

// loadPHP 抓取 downloads.php.net/~windows/releases/ HTML 目录页，
// 提取 php-<ver>-nts-Win32-vs16-x64.zip 作为实时元数据。
// 官方仅对 Windows 提供预编译二进制；Linux/macOS 使用 registry YAML 兜底。
func (b *RuntimeBackend) loadPHP(ctx context.Context) (*Manifest, error) {
	osName, arch, dvmKey, ok := b.phpPlatform()
	if !ok {
		return nil, fmt.Errorf("当前平台 %s/%s 暂无 php 预编译二进制（官方仅提供源码包）", b.goos, b.goarch)
	}
	body, err := b.fetchRaw(ctx, strings.TrimRight(b.downloadBase(), "/")+"/releases/")
	if err != nil {
		return nil, err
	}
	entries, perr := parsePHPWinListing(string(body))
	if perr != nil {
		return nil, perr
	}
	manifest := &Manifest{}
	for _, e := range entries {
		u := b.phpURL(e.Version, osName, arch)
		if u == "" {
			continue
		}
		manifest.Runtimes = append(manifest.Runtimes, RuntimeVersion{
			Tool:         "php",
			Version:      e.Version,
			URL:          u,
			Archive:      "zip",
			Platform:     dvmKey,
			ProviderFile: b.providerFile(),
		})
	}
	return manifest, nil
}

// parsePHPWinListing 从 HTML 目录页提取所有 NTS x64 zip 版本号（按版本号降序）。
func parsePHPWinListing(html string) ([]phpWinEntry, error) {
	re := regexp.MustCompile(`php-([0-9]+\.[0-9]+\.[0-9]+)-nts-Win32-vs16-x64\.zip`)
	seen := map[string]bool{}
	var out []phpWinEntry
	for _, m := range re.FindAllStringSubmatch(html, -1) {
		if len(m) < 2 || seen[m[1]] {
			continue
		}
		seen[m[1]] = true
		out = append(out, phpWinEntry{Version: m[1]})
	}
	if len(out) == 0 {
		return nil, errors.New("解析 php Windows releases 失败：未找到版本")
	}
	sort.Slice(out, func(i, j int) bool { return compareVersion(out[i].Version, out[j].Version) > 0 })
	return out, nil
}

// phpURL 生成 Windows 官方 NTS x64 zip 下载地址。
func (b *RuntimeBackend) phpURL(v, osName, arch string) string {
	if osName != "win" || arch != "x64" {
		return ""
	}
	return strings.TrimRight(b.downloadBase(), "/") + "/releases/php-" + v + "-nts-Win32-vs16-x64.zip"
}

// phpPlatform 仅 Windows amd64 提供预编译二进制。
func (b *RuntimeBackend) phpPlatform() (osName, arch, dvmKey string, ok bool) {
	switch b.goos {
	case "windows":
		if b.goarch == "amd64" {
			return "win", "x64", "windows-x64", true
		}
	}
	return "", "", "", false
}

// -------------------- pip（PyPI JSON 包）--------------------

// pipReleaseFile 是 PyPI JSON releases[v] 中的单个文件条目。
type pipReleaseFile struct {
	Filename string `json:"filename"`
	URL      string `json:"url"`
	// Digests 是 PyPI 给出的文件校验和（digests.sha256 为小写 hex）。
	// 实时源必须带上它，否则安装时会跳过校验或误用离线 YAML 的哈希。
	Digests struct {
		SHA256 string `json:"sha256"`
	} `json:"digests"`
}

// loadPip 抓取 {api}/pip/json（PyPI 标准 JSON），
// 每个稳定版本优先选择 wheel（.whl，zip 归档），否则回退到 tar.gz，
// 并从 digests.sha256 填入校验和。
// wheel 解压后只有 pip/ 包，没有可执行入口，使用方式建议 `python -m pip -V`。
func (b *RuntimeBackend) loadPip(ctx context.Context) (*Manifest, error) {
	metaURL := b.apiBase + "/pip/json"
	if base := b.downloadBase(); base != strings.TrimRight(b.apiBase, "/") {
		metaURL = base + "/pip/json"
	}
	body, err := b.fetchRaw(ctx, metaURL)
	if err != nil {
		return nil, err
	}
	var doc struct {
		Releases map[string][]pipReleaseFile `json:"releases"`
	}
	if derr := json.Unmarshal(body, &doc); derr != nil {
		return nil, fmt.Errorf("解析 pip PyPI JSON 失败: %w", derr)
	}
	if len(doc.Releases) == 0 {
		return nil, errors.New("解析 pip PyPI JSON 失败：releases 为空")
	}
	manifest := &Manifest{}
	for v, files := range doc.Releases {
		if strings.Contains(v, "-") {
			// 跳过 beta/rc/post 等预发布版本
			continue
		}
		f := pickPipFile(files)
		if f == nil {
			continue
		}
		archive := "zip"
		if strings.HasSuffix(f.Filename, ".tar.gz") {
			archive = "tar.gz"
		}
		sha := strings.TrimSpace(f.Digests.SHA256)
		manifest.Runtimes = append(manifest.Runtimes, RuntimeVersion{
			Tool:         "pip",
			Version:      v,
			URL:          f.URL,
			SHA256:       sha,
			HashAlgo:     "sha256",
			HashHex:      sha,
			Archive:      archive,
			Platform:     b.pipPlatform(),
			ProviderFile: b.providerFile(),
		})
	}
	return manifest, nil
}

// pickPipFile 从某版本的发布文件中选择 wheel，否则回退第一个文件。
func pickPipFile(files []pipReleaseFile) *pipReleaseFile {
	for i := range files {
		if strings.HasSuffix(files[i].Filename, ".whl") {
			return &files[i]
		}
	}
	if len(files) > 0 {
		return &files[0]
	}
	return nil
}

// pipPlatform 与 npmPlatform 相同：wheel 为跨平台纯 Python 包。
func (b *RuntimeBackend) pipPlatform() string {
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

// -------------------- yarn / pnpm（npm registry 包） --------------------

// npmPkgEntry 是 registry.npmjs.org/<pkg> JSON 的版本摘要子集。
type npmPkgEntry struct {
	Version string `json:"version"`
	// Bin 是包的 bin 字段：多数包为对象 {"pnpm":"bin/pnpm.cjs"}，少数为单个字符串路径。
	// 不同大版本布局可能变化（pnpm 12+ 入口在包根目录，没有 bin/ 子目录），故按元数据动态取。
	Bin  json.RawMessage `json:"bin"`
	Dist struct {
		Tarball   string `json:"tarball"`
		Shasum    string `json:"shasum"`
		Integrity string `json:"integrity"`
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
		// 但 dist.integrity 通常是 sha512-<base64>，转成 hex 后即可正常校验；
		// integrity 缺失时留空（跳过校验并告警），保证安装可继续。
		hashAlgo, hashHex := parseNpmIntegrity(e.Dist.Integrity)
		// 入口路径取自该版本的 bin 字段（老 pnpm 在 bin/*.cjs，pnpm 12+ 在包根目录）；
		// bin 缺失时留空，由 installer 自动扫描兜底。
		manifest.Runtimes = append(manifest.Runtimes, RuntimeVersion{
			Tool:         b.tool,
			Version:      v,
			URL:          e.Dist.Tarball,
			Archive:      "tar.gz",
			HashAlgo:     hashAlgo,
			HashHex:      hashHex,
			Platform:     b.npmPlatform(),
			Bin:          parseNpmBin(e.Bin),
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

// parseNpmBin 解析 npm registry 版本元数据里的 bin 字段，返回包根目录下的入口相对路径：
//   - 对象：{"pnpm":"bin/pnpm.cjs","pnpx":"bin/pnpx.cjs"}（pnpm 10 及以前）
//     {"pnpm":"pnpm","pnpx":"pnpx"}（pnpm 12+ 根目录布局，无 bin/ 子目录）
//   - 字符串："bin/yarn.js"（单入口包）
//
// 结果按命令名排序并去重；空值返回 nil 时 installer 跳过 bin 自检、改用自动扫描兜底。
func parseNpmBin(raw json.RawMessage) []string {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return nil
	}
	seen := map[string]bool{}
	var out []string
	add := func(p string) {
		p = strings.TrimSpace(strings.TrimPrefix(strings.ReplaceAll(p, "\\", "/"), "./"))
		if p == "" || seen[p] {
			return
		}
		seen[p] = true
		out = append(out, p)
	}
	var m map[string]string
	if err := json.Unmarshal(raw, &m); err == nil && len(m) > 0 {
		keys := make([]string, 0, len(m))
		for k := range m {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			add(m[k])
		}
		return out
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		add(s)
		return out
	}
	return nil
}

// parseNpmIntegrity 把 npm registry 的 dist.integrity（"sha512-<base64>"）转成
// downloader 可校验的 (algo, hex)；当前仅支持 sha512，无法解析时返回空（跳过校验）。
func parseNpmIntegrity(raw string) (algo, hexStr string) {
	s := strings.TrimSpace(raw)
	if !strings.HasPrefix(s, "sha512-") {
		return "", ""
	}
	sum, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(s, "sha512-"))
	if err != nil || len(sum) == 0 {
		return "", ""
	}
	return "sha512", hex.EncodeToString(sum)
}

// -------------------- uv --------------------

type githubReleaseAsset struct {
	Name               string `json:"name"`
	BrowserDownloadURL string `json:"browser_download_url"`
}

type githubRelease struct {
	TagName string               `json:"tag_name"`
	Assets  []githubReleaseAsset `json:"assets"`
}

// uvMirror rewrites a GitHub host URL through the configured download mirror.
// When download is "" (empty) or "official", the URL is returned unchanged.
// Otherwise the mirror base (from mirrors or direct URL) is prepended.
func (b *RuntimeBackend) uvMirror(url string) string {
	if b.download == "" || strings.EqualFold(b.download, "official") {
		return url
	}
	base := b.uvMirrorBase()
	if base == "" {
		return url
	}
	return strings.TrimRight(base, "/") + "/" + url
}

// uvMirrorBase returns the mirror prefix for GitHub-hosted URLs.
func (b *RuntimeBackend) uvMirrorBase() string {
	if key, ok := b.mirrors[b.tool+":"+b.download]; ok && key != "" {
		return key
	}
	if strings.HasPrefix(b.download, "http://") || strings.HasPrefix(b.download, "https://") {
		return b.download
	}
	return ""
}

func (b *RuntimeBackend) loadUv(ctx context.Context) (*Manifest, error) {
	apiURL := b.uvMirror(b.apiBase)
	body, err := b.fetchRaw(ctx, apiURL)
	if err != nil {
		return nil, err
	}
	var releases []githubRelease
	if derr := json.Unmarshal(body, &releases); derr != nil {
		return nil, fmt.Errorf("解析 uv GitHub Releases 失败: %w", derr)
	}
	platKey := b.uvDVMPlatformKey()
	if platKey == "" {
		return nil, fmt.Errorf("当前平台 %s/%s 不支持 uv", b.goos, b.goarch)
	}
	manifest := &Manifest{}
	for _, rel := range releases {
		v := strings.TrimPrefix(rel.TagName, "v")
		if v == "" {
			continue
		}
		for _, asset := range rel.Assets {
			assetPlat, archive := b.uvPlatformAsset(asset.Name)
			if assetPlat != platKey {
				continue
			}
			manifest.Runtimes = append(manifest.Runtimes, RuntimeVersion{
				Tool:         "uv",
				Version:      v,
				URL:          b.uvMirror(asset.BrowserDownloadURL),
				Archive:      archive,
				Platform:     platKey,
				Home:         "",
				Bin:          b.uvBin(platKey),
				ProviderFile: b.providerFile(),
			})
			break
		}
	}
	return manifest, nil
}

func (b *RuntimeBackend) uvDVMPlatformKey() string {
	switch b.goos {
	case "windows":
		if b.goarch == "amd64" {
			return "windows-x64"
		}
	case "linux":
		switch b.goarch {
		case "amd64":
			return "linux-x64"
		case "arm64":
			return "linux-arm64"
		}
	case "darwin":
		switch b.goarch {
		case "amd64":
			return "darwin-x64"
		case "arm64":
			return "darwin-arm64"
		}
	}
	return ""
}

func (b *RuntimeBackend) uvPlatformAsset(name string) (platformKey, archive string) {
	// uv release assets use Rust target triples; the arch + OS must match jointly
	// to avoid e.g. uv-aarch64-pc-windows-msvc.zip being mistaken for amd64.
	switch {
	// ── Windows ──
	case strings.Contains(name, "x86_64-pc-windows"):
		return "windows-x64", "zip"
	case strings.Contains(name, "i686-pc-windows"):
		return "windows-x86", "zip"
	case strings.Contains(name, "aarch64-pc-windows"):
		return "windows-arm64", "zip"
	// ── Linux ──
	case strings.Contains(name, "x86_64-unknown-linux"):
		return "linux-x64", "tar.gz"
	case strings.Contains(name, "aarch64-unknown-linux"):
		return "linux-arm64", "tar.gz"
	case strings.Contains(name, "armv7-unknown-linux"):
		return "linux-arm", "tar.gz"
	case strings.Contains(name, "i686-unknown-linux"):
		return "linux-x86", "tar.gz"
	// ── macOS ──
	case strings.Contains(name, "x86_64-apple-darwin"):
		return "darwin-x64", "tar.gz"
	case strings.Contains(name, "aarch64-apple-darwin"):
		return "darwin-arm64", "tar.gz"
	}
	return "", ""
}

func (b *RuntimeBackend) uvBin(platformKey string) []string {
	if strings.HasPrefix(platformKey, "windows") {
		return []string{"uv.exe", "uvx.exe"}
	}
	return []string{"uv", "uvx"}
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
	"php":    "https://downloads.php.net/~windows",
	"pip":    "https://pypi.org/pypi",
	"maven":  "https://dlcdn.apache.org",
	"uv":     "https://api.github.com/repos/astral-sh/uv/releases",
}
