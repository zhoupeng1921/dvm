package runtime

import (
	"fmt"
	"sort"
	"strings"

	"gitee.com/zhoushouyi/dvm/internal/registry"
)

// ResolveInstalledVersion 把用户输入的 version 解析为已安装运行时中的规范化 Version。
// 匹配优先级（按命中类型）：
//  1. Version 精确命中（"21.0.10"）
//  2. DirName 精确命中（"jdk-21.0.10"）
//  3. Version 前缀命中（"21"→"21.0.10"）
//  4. DirName 前缀命中（"jdk-21"→"jdk-21.0.10"）
//
// 前缀命中多个候选时取版本号最高者（与 registry.Resolve 的前缀语义保持一致）；
// 非前缀层（1/2）命中多个候选视为冲突并报错。
func ResolveInstalledVersion(candidates []Runtime, tool, version string) (string, error) {
	if len(candidates) == 0 {
		return "", fmt.Errorf("运行时未安装: %s@%s", tool, version)
	}

	byPriority := make([][]string, 4)
	collect := func(bucketIdx int, r Runtime) {
		for _, existing := range byPriority[bucketIdx] {
			if existing == r.Version {
				return
			}
		}
		byPriority[bucketIdx] = append(byPriority[bucketIdx], r.Version)
	}

	prefixDot := version + "."
	for _, r := range candidates {
		vHitExact := r.Version == version
		dHitExact := r.DirName == version
		vHitPrefix := !vHitExact && strings.HasPrefix(r.Version, prefixDot)
		dHitPrefix := !dHitExact && strings.HasPrefix(r.DirName, prefixDot)

		switch {
		case vHitExact:
			collect(0, r)
		case dHitExact:
			collect(1, r)
		case vHitPrefix:
			collect(2, r)
		case dHitPrefix:
			collect(3, r)
		}
	}

	var finalMatches []string
	var isPrefixTier bool
	for i := 0; i < len(byPriority); i++ {
		if len(byPriority[i]) > 0 {
			finalMatches = byPriority[i]
			sort.Strings(finalMatches)
			isPrefixTier = (i == 2 || i == 3)
			break
		}
	}

	if len(finalMatches) == 0 {
		return "", fmt.Errorf("运行时未安装: %s@%s", tool, version)
	}
	if len(finalMatches) == 1 {
		return finalMatches[0], nil
	}
	if isPrefixTier {
		best := finalMatches[0]
		for _, v := range finalMatches[1:] {
			if registry.CompareVersion(v, best) > 0 {
				best = v
			}
		}
		return best, nil
	}
	return "", fmt.Errorf("版本 %q 有多个已安装版本匹配，请使用完整版本号或目录名: %s", version, strings.Join(finalMatches, ", "))
}
