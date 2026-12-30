package registry

import (
	"context"
	"net/url"
	"strings"
)

// URLRewriteBackend 包装任意 Backend，对指定工具的下载 URL 做镜像基地址重写：
// 保留原 URL 的路径与查询串，把 scheme/host 替换为镜像基地址的 scheme/host(+前缀路径)。
//
// 典型用途：maven 的静态 provider 里写的是 Apache 官方 CDN 地址，用户选择国内镜像后，
// 将 https://<official>/maven/maven-3/... 重写为 https://<mirror-base>/maven/maven-3/...
type URLRewriteBackend struct {
	inner Backend
	tool  string
	base  string
}

// NewURLRewriteBackend 包装 inner，对 tool 的条目把下载地址重写到 base（镜像基地址）。
func NewURLRewriteBackend(inner Backend, tool, base string) *URLRewriteBackend {
	return &URLRewriteBackend{
		inner: inner,
		tool:  strings.ToLower(strings.TrimSpace(tool)),
		base:  strings.TrimRight(strings.TrimSpace(base), "/"),
	}
}

func (b *URLRewriteBackend) Source() string {
	return b.inner.Source() + " mirror=" + b.base
}

// Priority 透传内层 Backend 的优先级（若实现了 PriorityBackend）。
func (b *URLRewriteBackend) Priority() int {
	if pb, ok := b.inner.(PriorityBackend); ok {
		return pb.Priority()
	}
	return 0
}

// Load 调用内层 Load 并按需重写目标工具的 URL。返回的是副本，避免修改内层缓存。
func (b *URLRewriteBackend) Load(ctx context.Context) (*Manifest, error) {
	m, err := b.inner.Load(ctx)
	if err != nil || m == nil {
		return m, err
	}
	bu, perr := url.Parse(b.base)
	if perr != nil || bu.Scheme == "" || bu.Host == "" {
		return m, nil
	}
	out := &Manifest{Runtimes: make([]RuntimeVersion, len(m.Runtimes))}
	copy(out.Runtimes, m.Runtimes)
	basePath := strings.TrimRight(bu.Path, "/")
	for i := range out.Runtimes {
		rv := &out.Runtimes[i]
		if !strings.EqualFold(rv.Tool, b.tool) {
			continue
		}
		orig, uerr := url.Parse(strings.TrimSpace(rv.URL))
		if uerr != nil || orig.Scheme == "" || orig.Host == "" {
			continue
		}
		nu := *bu
		nu.Path = basePath + "/" + strings.TrimLeft(orig.Path, "/")
		nu.RawPath = ""
		nu.RawQuery = orig.RawQuery
		nu.Fragment = orig.Fragment
		rv.URL = nu.String()
	}
	return out, nil
}
