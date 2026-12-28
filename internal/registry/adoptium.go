package registry

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"runtime"
	"strings"
)

// AdoptiumBackend 是「实时 JDK 源」：直接查询 Adoptium API 获取可用版本与下载元数据，
// 不再依赖手工维护的 YAML provider（规则 8：版本与下载地址全部来自运行时数据）。
type AdoptiumBackend struct {
	apiBase  string            // Adoptium API 基地址，来自 config.toml（jdk_api），非硬编码
	download string            // "" | "official" | 镜像名（jdk_mirrors 中定义）| 完整基地址（jdk_download）
	mirrors  map[string]string // 名字 -> 镜像基地址（来自 config.toml jdk_mirrors）
	fetcher  Fetcher
	goos     string // 注入平台便于测试；默认 runtime.GOOS
	goarch   string // 注入平台便于测试；默认 runtime.GOARCH
}

// NewAdoptiumBackend 创建 Adoptium 实时 JDK Backend。
// apiBase 必须非空；download 为空视为 official（使用 API 返回的官方地址）。
func NewAdoptiumBackend(apiBase, download string, fetcher Fetcher) *AdoptiumBackend {
	return &AdoptiumBackend{
		apiBase:  strings.TrimSpace(apiBase),
		download: strings.TrimSpace(download),
		mirrors:  map[string]string{},
		fetcher:  fetcher,
		goos:     runtime.GOOS,
		goarch:   runtime.GOARCH,
	}
}

// WithMirrors 注入 JDK 镜像表（名字 -> 基地址），来自 config.toml 的 jdk_mirrors。
// 返回自身便于链式构造；nil 表视为空。
// AdoptiumPresetMirrors 是内置预设镜像（名字 -> Adoptium archive 基地址）。仅保留经过验证可用的镜像。
// 仅作为候选：实际是否可用取决于镜像目录布局与 Adoptium 一致；
// 用户可通过 config.toml 的 jdk_mirrors 覆盖同名预设。
var AdoptiumPresetMirrors = map[string]string{
	// 清华 TUNA Adoptium 镜像（实测可下载，如 21.0.13.1+2 / 25.x / 8u）。
	// 注意：TUNA 每个大版本只同步最新构建，旧版本（如 21.0.10+7）不在镜像上；
	// app.Install 在镜像下载失败时会自动改用官方源重试。
	"tuna": "https://mirrors.tuna.tsinghua.edu.cn/Adoptium",
}

// MergePresetMirrors 返回预设+自定义合并后的镜像表（自定义优先同名覆盖），
// 供 NewClientFromConfig 注入 backend。
func MergePresetMirrors(custom map[string]string) map[string]string {
	out := map[string]string{}
	for k, v := range AdoptiumPresetMirrors {
		out[k] = v
	}
	for k, v := range custom {
		out[k] = v
	}
	return out
}

func (b *AdoptiumBackend) WithMirrors(m map[string]string) *AdoptiumBackend {
	b.mirrors = m
	if b.mirrors == nil {
		b.mirrors = map[string]string{}
	}
	return b
}

// Priority 实现 PriorityBackend：Adoptium 实时源的版本/URL 来自官方 API（最新 GA），
// 优先级高于本地静态 YAML/TOML provider，聚合冲突时覆盖旧条目而不报错。
func (b *AdoptiumBackend) Priority() int { return 10 }

func (b *AdoptiumBackend) Source() string {
	return fmt.Sprintf("Adoptium-API %s (download=%s)", b.apiBase, b.downloadLabel())
}

func (b *AdoptiumBackend) downloadLabel() string {
	if b.download == "" || strings.EqualFold(b.download, "official") {
		return "official"
	}
	if _, ok := b.mirrors[b.download]; ok {
		return b.download
	}
	return b.download
}

// providerFile 返回写入 Manifest.ProviderFile 的短标识，供 search 的 SOURCE 列展示。
func (b *AdoptiumBackend) providerFile() string {
	return "adoptium:" + b.downloadLabel()
}

// Load 拉取 Adoptium 可用版本并生成 Manifest（仅当前平台，image_type=jdk）。
// 单个 feature release 拉取失败会被跳过（保留已成功的部分）；全部失败才返回错误。
func (b *AdoptiumBackend) Load(ctx context.Context) (*Manifest, error) {
	if b.apiBase == "" {
		return nil, errors.New("Adoptium API 基地址未配置（运行 `dvm registry set jdk_api` 或手动写入 config.toml）")
	}
	// 规则 8：下载源必须是 official / http(s) 基地址 / jdk_mirrors 中已定义的镜像名。
	if !b.validDownload() {
		return nil, fmt.Errorf("jdk_download=%q 不是合法值：请填 \"\" / official / http(s) 基地址 / 镜像名（dvm jdk mirror list）", b.download)
	}

	if b.fetcher == nil {
		return nil, errors.New("Adoptium backend 缺少 Fetcher")
	}
	osName, arch, dvmKey, ok := adoptiumPlatform(b.goos, b.goarch)
	if !ok {
		return nil, fmt.Errorf("当前平台 %s/%s 暂无 Adoptium 支持", b.goos, b.goarch)
	}

	releases, err := b.fetchAvailableReleases(ctx)
	if err != nil {
		return nil, err
	}
	if len(releases) == 0 {
		return nil, errors.New("Adoptium 未返回可用版本列表")
	}

	manifest := &Manifest{}
	seen := map[string]struct{}{}
	var errs []string
	for _, major := range releases {
		assets, aerr := b.fetchAssets(ctx, major, osName, arch)
		if aerr != nil {
			errs = append(errs, fmt.Sprintf("%d: %v", major, aerr))
			continue
		}
		for _, a := range assets {
			rv, ok := b.buildRuntimeVersion(a, major, dvmKey)
			if !ok {
				continue
			}
			if _, dup := seen[rv.Version]; dup {
				continue
			}
			seen[rv.Version] = struct{}{}
			manifest.Runtimes = append(manifest.Runtimes, rv)
		}
	}
	if len(manifest.Runtimes) == 0 {
		if len(errs) > 0 {
			return nil, fmt.Errorf("Adoptium 拉取全部失败: %s", strings.Join(errs, "; "))
		}
		return nil, fmt.Errorf("Adoptium 当前平台 %s/%s 无可用 JDK 版本", b.goos, b.goarch)
	}
	return manifest, nil
}

// fetchAvailableReleases 调用 /v3/info/available_releases 获取 GA feature release 列表。
func (b *AdoptiumBackend) fetchAvailableReleases(ctx context.Context) ([]int, error) {
	endpoint := strings.TrimRight(b.apiBase, "/") + "/v3/info/available_releases"
	rc, err := b.fetcher.Fetch(ctx, endpoint)
	if err != nil {
		return nil, fmt.Errorf("拉取 Adoptium available_releases 失败: %w", err)
	}
	defer rc.Close()
	var resp struct {
		AvailableReleases []int `json:"available_releases"`
	}
	if derr := json.NewDecoder(rc).Decode(&resp); derr != nil {
		return nil, fmt.Errorf("解析 Adoptium available_releases 失败: %w", derr)
	}
	return resp.AvailableReleases, nil
}

// fetchAssets 调用 /v3/assets/feature_releases/{major}/ga 获取指定大版本的最新 GA 资产。
func (b *AdoptiumBackend) fetchAssets(ctx context.Context, major int, osName, arch string) ([]adoptiumAsset, error) {
	q := url.Values{}
	q.Set("architecture", arch)
	q.Set("image_type", "jdk")
	q.Set("jvm_impl", "hotspot")
	q.Set("os", osName)
	q.Set("page", "0")
	q.Set("page_size", "10")
	q.Set("sort_method", "DEFAULT")
	q.Set("sort_order", "DESC")
	q.Set("vendor", "adoptium")
	endpoint := fmt.Sprintf("%s/v3/assets/feature_releases/%d/ga?%s",
		strings.TrimRight(b.apiBase, "/"), major, q.Encode())
	rc, err := b.fetcher.Fetch(ctx, endpoint)
	if err != nil {
		return nil, fmt.Errorf("拉取 Adoptium %d 资产失败: %w", major, err)
	}
	defer rc.Close()
	body, rerr := io.ReadAll(rc)
	if rerr != nil {
		return nil, fmt.Errorf("读取 Adoptium %d 资产响应失败: %w", major, rerr)
	}
	var assets []adoptiumAsset
	if derr := json.Unmarshal(body, &assets); derr != nil {
		return nil, fmt.Errorf("解析 Adoptium %d 资产失败: %w", major, derr)
	}
	return assets, nil
}

// buildRuntimeVersion 从单个资产构建 RuntimeVersion；不可用（无归档包/版本号非法）时 ok=false。
func (b *AdoptiumBackend) buildRuntimeVersion(a adoptiumAsset, major int, dvmKey string) (RuntimeVersion, bool) {
	version := normalizeAdoptiumVersion(a.VersionData.OpenJDKVersion)
	if version == "" {
		return RuntimeVersion{}, false
	}
	var pkg *adoptiumPackage
	for i := range a.Binaries {
		if a.Binaries[i].Package.Link != "" {
			pkg = &a.Binaries[i].Package
			break
		}
	}
	if pkg == nil {
		return RuntimeVersion{}, false
	}
	archive := archiveFromAdoptiumName(pkg.Name)
	if archive == "" {
		return RuntimeVersion{}, false
	}
	return RuntimeVersion{
		Tool:         "jdk",
		Version:      version,
		URL:          b.packageURL(major, *pkg),
		Archive:      archive,
		HashAlgo:     "sha256",
		HashHex:      strings.TrimSpace(pkg.Checksum),
		Platform:     dvmKey,
		ProviderFile: b.providerFile(),
	}, true
}

// packageURL 决定下载地址：official 用 API 返回的官方链接；
// 其它值视为镜像基地址（需遵循 Adoptium archive 布局 /{major}/jdk/{arch}/{os}/{filename}）。
func (b *AdoptiumBackend) packageURL(major int, pkg adoptiumPackage) string {
	if b.download == "" || strings.EqualFold(b.download, "official") {
		return pkg.Link
	}
	base := b.resolveDownloadBase()
	osName, arch, _, _ := adoptiumPlatform(b.goos, b.goarch)
	return fmt.Sprintf("%s/%d/jdk/%s/%s/%s", base, major, arch, osName, pkg.Name)
}

// resolveDownloadBase 把 jdk_download 解析为镜像基地址：
//   - 命中 JDKMirrors 中的名字 -> 使用该镜像基地址
//   - 否则按字面值处理（须为 http(s) 完整基地址）
func (b *AdoptiumBackend) resolveDownloadBase() string {
	if name := strings.TrimSpace(b.download); name != "" {
		if base, ok := b.mirrors[name]; ok && base != "" {
			return strings.TrimRight(base, "/")
		}
	}
	return strings.TrimRight(b.download, "/")
}

// adoptiumAsset 是 assets API 返回的单条 release 的所需字段子集。
type adoptiumAsset struct {
	ReleaseName string `json:"release_name"`
	VersionData struct {
		Major          int    `json:"major"`
		OpenJDKVersion string `json:"openjdk_version"`
	} `json:"version_data"`
	Binaries []struct {
		Package adoptiumPackage `json:"package"`
	} `json:"binaries"`
}

// adoptiumPackage 是 assets API 中二进制归档包的所需字段子集。
type adoptiumPackage struct {
	Name     string `json:"name"`
	Link     string `json:"link"`
	Checksum string `json:"checksum"`
}

// adoptiumPlatform 把 Go 平台映射为 Adoptium API 的 os/arch 与 DVM platform key。
func adoptiumPlatform(goos, goarch string) (osName, arch, dvmKey string, ok bool) {
	switch goos {
	case "windows":
		switch goarch {
		case "amd64":
			return "windows", "x64", "windows-x64", true
		case "arm64":
			return "windows", "aarch64", "windows-arm64", true
		}
	case "linux":
		switch goarch {
		case "amd64":
			return "linux", "x64", "linux-x64", true
		case "arm64":
			return "linux", "aarch64", "linux-arm64", true
		}
	case "darwin":
		switch goarch {
		case "amd64":
			return "mac", "x64", "darwin-x64", true
		case "arm64":
			return "mac", "aarch64", "darwin-arm64", true
		}
	}
	return "", "", "", false
}

// normalizeAdoptiumVersion 把 openjdk_version 规范化为 DVM 版本号：
//
//	"21.0.12.1+1-LTS" -> "21.0.12.1"
//	"21.0.12+8"       -> "21.0.12"
func normalizeAdoptiumVersion(openjdkVersion string) string {
	v := strings.TrimSpace(openjdkVersion)
	if i := strings.IndexByte(v, '-'); i >= 0 {
		v = v[:i]
	}
	if i := strings.IndexByte(v, '+'); i >= 0 {
		v = v[:i]
	}
	return strings.TrimSpace(v)
}

// archiveFromAdoptiumName 根据归档文件名推断 archive 类型。
func archiveFromAdoptiumName(name string) string {
	switch {
	case strings.HasSuffix(name, ".tar.gz"):
		return "tar.gz"
	case strings.HasSuffix(name, ".tar.xz"):
		return "tar.xz"
	case strings.HasSuffix(name, ".zip"):
		return "zip"
	default:
		return ""
	}
}

// isValidAdoptiumDownload 校验 jdk_download 取值：空和 "official" 表示使用 API 官方链接，
// 其它值必须是 http(s) 镜像基地址（用户显式提供，符合规则 8）。
// validDownload 校验 jdk_download："" / "official" / "oracle" / http(s) 基地址 / 镜像名（在 b.mirrors 中有定义）都合法。
func (b *AdoptiumBackend) validDownload() bool {
	if b.download == "" || strings.EqualFold(b.download, "official") || strings.EqualFold(b.download, "oracle") {
		return true
	}
	if strings.HasPrefix(b.download, "http://") || strings.HasPrefix(b.download, "https://") {
		return true
	}
	_, ok := b.mirrors[b.download]
	return ok
}
