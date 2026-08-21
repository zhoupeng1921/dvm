// Package cleaner 管理 ~/.dvm 下资源的清理。
//
// 提供两个阶段：
//  1. Plan(target)：根据目标类型枚举待删除的条目（dry-run 安全，不触碰文件）。
//  2. Apply(plan)：按 plan 真删除条目；条目一一对应，保证 dry-run 的清单与 force 执行结果一致。
//
// 支持的 target：
//   - cache   ：删除 ~/.dvm/cache 下所有下载文件（不删除目录本身）
//   - shims   ：删除 ~/.dvm/shims 下所有 shim 文件（不删除目录本身）
//   - binmap  ：把 ~/.dvm/binmap.json reset 为空 {"entries":{}}（不是删除文件）
//   - all     ：合并 cache + shims + binmap
package cleaner

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"gitee.com/zhoushouyi/dvm/internal/binmap"
	"gitee.com/zhoushouyi/dvm/internal/system"
)

// Target 是清理目标。
type Target string

const (
	TargetCache  Target = "cache"
	TargetShims  Target = "shims"
	TargetBinmap Target = "binmap"
	TargetAll    Target = "all"
)

// ValidTargets 列出所有合法 Target，便于 CLI 校验与 shell 补全。
var ValidTargets = []Target{TargetCache, TargetShims, TargetBinmap, TargetAll}

// Item 是待删条目（用于 dry-run 展示和执行）。
type Item struct {
	Path    string // 绝对路径
	Kind    string // file / dir / binmap
	Display string // 人类可读说明（例如 "cache: jdk-21.zip"）
}

// Plan 描述一次清理的待删集合。
type Plan struct {
	Target Target
	Items  []Item
}

// Cleaner 是清理器接口。
type Cleaner interface {
	// Plan 返回指定 target 的待删集合。
	// 空目录 / 不存在文件不报错，返回空 Items。
	Plan(target Target) (*Plan, error)
	// Apply 按 plan 真删条目；best-effort：遇到错误累积后一起返回，其余条目继续。
	Apply(plan *Plan) error
}

// OsFileFsCleaner 是 Cleaner 的基于真实文件系统的实现。
type OsFileFsCleaner struct {
	paths system.PathsResolver
}

// NewCleaner 用 PathsResolver 创建 Cleaner。
func NewCleaner(paths system.PathsResolver) Cleaner {
	return &OsFileFsCleaner{paths: paths}
}

// Plan 实现接口。
func (c *OsFileFsCleaner) Plan(target Target) (*Plan, error) {
	p, err := c.paths.Paths()
	if err != nil {
		return nil, fmt.Errorf("解析路径失败: %w", err)
	}
	switch target {
	case TargetCache:
		return planFilesUnder(target, p.Cache, "cache")
	case TargetShims:
		return planFilesUnder(target, p.Shims, "shims")
	case TargetBinmap:
		return &Plan{
			Target: TargetBinmap,
			Items: []Item{{
				Path:    p.BinMapFile,
				Kind:    "binmap",
				Display: "binmap.json → reset to {}",
			}},
		}, nil
	case TargetAll:
		p1, err := planFilesUnder(TargetCache, p.Cache, "cache")
		if err != nil {
			return nil, err
		}
		p2, err := planFilesUnder(TargetShims, p.Shims, "shims")
		if err != nil {
			return nil, err
		}
		out := &Plan{Target: TargetAll}
		out.Items = append(out.Items, p1.Items...)
		out.Items = append(out.Items, p2.Items...)
		out.Items = append(out.Items, Item{
			Path:    p.BinMapFile,
			Kind:    "binmap",
			Display: "binmap.json → reset to {}",
		})
		return out, nil
	default:
		return nil, fmt.Errorf("未知 target %q (有效值: %s)", target, formatValidTargets())
	}
}

func formatValidTargets() string {
	parts := make([]string, len(ValidTargets))
	for i, t := range ValidTargets {
		parts[i] = string(t)
	}
	return strings.Join(parts, "/")
}

// planFilesUnder 枚举 root 下所有普通文件，不包括子目录自身。
// root 不存在时返回空 Plan（不报错）。
func planFilesUnder(target Target, root string, label string) (*Plan, error) {
	plan := &Plan{Target: target}
	_, err := os.Stat(root)
	if err != nil {
		if os.IsNotExist(err) {
			return plan, nil
		}
		return nil, fmt.Errorf("访问 %s 目录失败: %w", label, err)
	}
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, werr error) error {
		if werr != nil {
			// Walk 过程中遇到权限等问题，不整体失败，返回错误让上层决定。
			return werr
		}
		if d.IsDir() {
			return nil
		}
		rel, rerr := filepath.Rel(root, path)
		display := fmt.Sprintf("%s: %s", label, filepath.Base(path))
		if rerr == nil && rel != filepath.Base(path) {
			display = fmt.Sprintf("%s: %s", label, rel)
		}
		plan.Items = append(plan.Items, Item{
			Path:    path,
			Kind:    "file",
			Display: display,
		})
		return nil
	})
	if err != nil {
		return nil, err
	}
	return plan, nil
}

// Apply 实现接口。
func (c *OsFileFsCleaner) Apply(plan *Plan) error {
	if plan == nil {
		return nil
	}
	p, err := c.paths.Paths()
	if err != nil {
		return fmt.Errorf("解析路径失败: %w", err)
	}
	var errs []string
	// 重置 binmap 在最后执行，避免 cache/shims 出错时 binmap 已被清空（语义更可恢复）。
	var pendingBinmapReset bool
	for _, it := range plan.Items {
		switch it.Kind {
		case "binmap":
			pendingBinmapReset = true
			continue
		case "file", "dir":
			if err := os.RemoveAll(it.Path); err != nil && !os.IsNotExist(err) {
				errs = append(errs, fmt.Sprintf("删除 %s 失败: %v", it.Path, err))
			}
		default:
			errs = append(errs, fmt.Sprintf("未知条目类型 %q (path=%q)", it.Kind, it.Path))
		}
	}
	if pendingBinmapReset {
		store := binmap.NewStore(p.BinMapFile)
		if err := store.Save(&binmap.BinMap{Entries: map[string]string{}}); err != nil {
			errs = append(errs, fmt.Sprintf("重置 binmap.json 失败: %v", err))
		}
	}
	if len(errs) > 0 {
		return errors.New(strings.Join(errs, "; "))
	}
	return nil
}
