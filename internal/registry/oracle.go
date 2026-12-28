package registry

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"strings"
)

// OracleBackend 提供 Oracle 官方 JDK 下载源。
// 目录布局：https://download.oracle.com/java/{major}/archive/jdk-{major}_{os}-{arch}_bin.{ext}
//
// 为什么统一用 archive 而不是 latest：实测 Oracle CDN 的 latest 只对当前在售版本有效
// （25 / 27 返回 200，17 / 21 / 24 / 26 均 404），而 archive 对所有大版本都可用。
// download.oracle.com 在国内通常可直连，可作为 GitHub（Adoptium/Temurin）不可达时的替代源。
// 11/8 需账号认证不在此列。
//
// 基地址默认官方 https://download.oracle.com/java，可通过 jdk_download 自定义镜像基地址覆盖。
type OracleBackend struct {
	base   string
	majors []int // Oracle 官方 archive 渠道可用的大版本（新→旧）
	goos   string
	goarch string
}

// NewOracleBackend 创建 Oracle 官方 JDK Backend。base 为空时使用官方基地址。
func NewOracleBackend(base string) *OracleBackend {
	if strings.TrimSpace(base) == "" {
		base = "https://download.oracle.com/java"
	}
	return &OracleBackend{
		base:   strings.TrimRight(strings.TrimSpace(base), "/"),
		majors: []int{27, 26, 25, 24, 21, 17},
		goos:   runtime.GOOS,
		goarch: runtime.GOARCH,
	}
}

// Priority 实现 PriorityBackend：实时源较高优先级，聚合时覆盖同版本静态 registry 条目。
func (b *OracleBackend) Priority() int { return 10 }

func (b *OracleBackend) Source() string       { return "Oracle-JDK " + b.base }
func (b *OracleBackend) providerFile() string { return "oracle" }

// Load 生成 Oracle 官方可下载版本清单。
func (b *OracleBackend) Load(ctx context.Context) (*Manifest, error) {
	_ = ctx
	if strings.TrimSpace(b.base) == "" {
		return nil, errors.New("Oracle 基地址为空")
	}
	osName, arch, dvmKey, ok := oraclePlatform(b.goos, b.goarch)
	if !ok {
		return nil, fmt.Errorf("当前平台 %s/%s 暂无 Oracle JDK 支持", b.goos, b.goarch)
	}
	ext := "zip"
	if osName == "linux" || osName == "macos" {
		ext = "tar.gz"
	}
	manifest := &Manifest{}
	for _, major := range b.majors {
		fname := fmt.Sprintf("jdk-%d_%s-%s_bin.%s", major, osName, arch, ext)
		u := fmt.Sprintf("%s/%d/archive/%s", b.base, major, fname)
		manifest.Runtimes = append(manifest.Runtimes, RuntimeVersion{
			Tool:         "jdk",
			Version:      fmt.Sprintf("%d", major),
			URL:          u,
			Archive:      ext,
			Platform:     dvmKey,
			ProviderFile: b.providerFile(),
		})
	}
	return manifest, nil
}

func oraclePlatform(goos, goarch string) (osName, arch, dvmKey string, ok bool) {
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
			return "macos", "x64", "darwin-x64", true
		case "arm64":
			return "macos", "aarch64", "darwin-arm64", true
		}
	}
	return "", "", "", false
}
