// Package main 是 DVM CLI 二进制的入口点。
//
// 启动时检测自身 basename：
//   - 若为 "dvm"（CLI 模式）：调用 internal/cli.Execute 处理命令
//   - 若为其他（shim 模式，如 "java"/"python"）：调用 internal/shim.Router
//     路由到 state.json 中激活的版本（AI_RULES 规则 4 shim 机制）
//
// 业务逻辑全部位于 internal 下，main 仅做模式分发。
package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"gitee.com/zhoushouyi/dvm/internal/binmap"
	"gitee.com/zhoushouyi/dvm/internal/cli"
	"gitee.com/zhoushouyi/dvm/internal/shim"
	"gitee.com/zhoushouyi/dvm/internal/state"
	"gitee.com/zhoushouyi/dvm/internal/system"
)

func main() {
	progName := cleanProgName(os.Args[0])
	if progName != "dvm" {
		runShim(progName)
		return
	}
	cli.Execute()
}

// cleanProgName 从 os.Args[0] 提取干净的程序名。
// 取 basename 并去掉 Windows .exe 扩展名（规则 5：跨平台路径处理）。
func cleanProgName(arg0 string) string {
	base := filepath.Base(arg0)
	return strings.TrimSuffix(base, ".exe")
}

// runShim 在 shim 模式下路由命令到激活版本。
func runShim(progName string) {
	paths := system.NewPathsResolver(system.NewOSHomeResolver())
	p, err := paths.Paths()
	if err != nil {
		fmt.Fprintf(os.Stderr, "dvm: 解析路径失败: %v\n", err)
		os.Exit(1)
	}
	store := state.NewStore(p.StateFile)
	binmapStore := binmap.NewStore(p.BinMapFile)
	router := shim.NewRouter(paths, store, binmapStore, nil)
	code, err := router.Route(progName, os.Args[1:])
	if err != nil {
		fmt.Fprintf(os.Stderr, "dvm: %v\n", err)
		os.Exit(1)
	}
	if code != 0 {
		os.Exit(code)
	}
}
