package registry

import (
	"context"
	"errors"
	"fmt"
	"io"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
)

// MavenBackend 从 Apache 官方 dlcdn 或国内镜像的目录列表动态发现 Maven 3.x 版本。
// 解决静态 registry/maven.yaml 只内置少量示例版本的问题：选定下载源后即可列出该源
// 实际提供的全部版本；下载地址按所选源拼装，并尽力从同一源读取 .sha512 校验值。
type MavenBackend struct {
	apiBase  string            // 官方基地址（默认下载源 / 列表源）
	download string            // "" | official | 镜像名 | 完整基地址
	mirrors  map[string]string // "maven:<name>" -> 基地址
	fetcher  Fetcher
}

// NewMavenBackend 创建 Maven 动态版本后端。
func NewMavenBackend(apiBase, download string, fetcher Fetcher) *MavenBackend {
	return &MavenBackend{
		apiBase:  strings.TrimRight(strings.TrimSpace(apiBase), "/"),
		download: strings.TrimSpace(download),
		mirrors:  map[string]string{},
		fetcher:  fetcher,
	}
}

// WithMirrors 注入镜像表（maven:<name> -> 基地址）。
func (b *MavenBackend) WithMirrors(m map[string]string) *MavenBackend {
	b.mirrors = m
	if b.mirrors == nil {
		b.mirrors = map[string]string{}
	}
	return b
}

// Priority 实现 PriorityBackend：动态源优先于静态 maven.yaml（后者保留为离线兜底）。
func (b *MavenBackend) Priority() int { return 10 }

func (b *MavenBackend) downloadLabel() string {
	if b.download == "" || strings.EqualFold(b.download, "official") {
		return "official"
	}
	return b.download
}

// sourceBase 返回当前下载源对应的基地址（官方 / 镜像名 / 完整 URL）。
func (b *MavenBackend) sourceBase() string {
	if b.download == "" || strings.EqualFold(b.download, "official") {
		return b.apiBase
	}
	if strings.HasPrefix(b.download, "http://") || strings.HasPrefix(b.download, "https://") {
		return strings.TrimRight(b.download, "/")
	}
	if base, ok := b.mirrors["maven:"+b.download]; ok && base != "" {
		return strings.TrimRight(base, "/")
	}
	return b.apiBase
}

func (b *MavenBackend) validDownload() bool {
	if b.download == "" || strings.EqualFold(b.download, "official") {
		return true
	}
	if strings.HasPrefix(b.download, "http://") || strings.HasPrefix(b.download, "https://") {
		return true
	}
	_, ok := b.mirrors["maven:"+b.download]
	return ok
}

func (b *MavenBackend) Source() string {
	return fmt.Sprintf("MAVEN-LIVE %s (download=%s)", b.sourceBase(), b.downloadLabel())
}

var mavenVersionHrefRe = regexp.MustCompile(`href="([0-9]+.[0-9]+.[0-9]+)/?"`)
var mavenSHA512Re = regexp.MustCompile(`^[0-9a-fA-F]{128}$`)

// Load 拉取版本列表并生成 Manifest（仅当前平台条目）。
func (b *MavenBackend) Load(ctx context.Context) (*Manifest, error) {
	if b.fetcher == nil {
		return nil, errors.New("Maven backend 缺少 Fetcher")
	}
	if !b.validDownload() {
		return nil, fmt.Errorf("runtime_download[maven]=%q 不是合法值：请填 official / 镜像名 / http(s) 基地址", b.download)
	}
	base := b.sourceBase()
	if base == "" {
		return nil, errors.New("Maven backend 缺少基地址（registry.runtime_api[maven] 未配置）")
	}
	listURL := base + "/maven/maven-3/"
	versions, err := b.fetchVersions(ctx, listURL)
	if err != nil {
		return nil, err
	}
	if len(versions) == 0 {
		return nil, fmt.Errorf("未从 %s 解析到 Maven 版本列表", listURL)
	}

	goos := runtime.GOOS
	ext, archive := "tar.gz", "tar.gz"
	bins := []string{"bin/mvn"}
	if goos == "windows" {
		ext, archive = "zip", "zip"
		bins = []string{"bin/mvn.cmd", "bin/mvnDebug.cmd"}
	}
	platKey := PlatformKey(runtime.GOOS, runtime.GOARCH)
	m := &Manifest{Runtimes: make([]RuntimeVersion, 0, len(versions))}
	for _, v := range versions {
		filename := fmt.Sprintf("apache-maven-%s-bin.%s", v, ext)
		m.Runtimes = append(m.Runtimes, RuntimeVersion{
			Tool:         "maven",
			Version:      v,
			URL:          fmt.Sprintf("%s/maven/maven-3/%s/binaries/%s", base, v, filename),
			Archive:      archive,
			Platform:     platKey,
			Home:         "apache-maven-" + v,
			Bin:          append([]string(nil), bins...),
			ProviderFile: "maven:" + b.downloadLabel(),
		})
	}

	// 并发尽力获取 .sha512（同源提供时校验；镜像站不提供校验文件的版本留空，安装时告警跳过）。
	cctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	b.fillChecksums(cctx, m)
	return m, nil
}

func (b *MavenBackend) fetchVersions(ctx context.Context, listURL string) ([]string, error) {
	rc, err := b.fetcher.Fetch(ctx, listURL)
	if err != nil {
		return nil, fmt.Errorf("拉取 Maven 版本列表 %s 失败: %w", listURL, err)
	}
	defer rc.Close()
	body, err := io.ReadAll(io.LimitReader(rc, 4<<20))
	if err != nil {
		return nil, fmt.Errorf("读取 Maven 版本列表失败: %w", err)
	}
	seen := map[string]struct{}{}
	var out []string
	for _, mm := range mavenVersionHrefRe.FindAllStringSubmatch(string(body), -1) {
		v := mm[1]
		if _, ok := seen[v]; ok {
			continue
		}
		seen[v] = struct{}{}
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool { return compareVersion(out[i], out[j]) > 0 })
	return out, nil
}

func (b *MavenBackend) fillChecksums(ctx context.Context, m *Manifest) {
	const workers = 8
	sem := make(chan struct{}, workers)
	var wg sync.WaitGroup
	for i := range m.Runtimes {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				return
			}
			rv := &m.Runtimes[idx]
			hex, ok := b.fetchSHA512(ctx, rv.URL+".sha512")
			if ok {
				rv.HashAlgo = "sha512"
				rv.HashHex = hex
			}
		}(i)
	}
	wg.Wait()
}

func (b *MavenBackend) fetchSHA512(ctx context.Context, url string) (string, bool) {
	rc, err := b.fetcher.Fetch(ctx, url)
	if err != nil {
		return "", false
	}
	defer rc.Close()
	body, err := io.ReadAll(io.LimitReader(rc, 4096))
	if err != nil {
		return "", false
	}
	for _, field := range strings.Fields(string(body)) {
		if mavenSHA512Re.MatchString(field) {
			return strings.ToLower(field), true
		}
	}
	return "", false
}

var _ Backend = (*MavenBackend)(nil)
var _ PriorityBackend = (*MavenBackend)(nil)
