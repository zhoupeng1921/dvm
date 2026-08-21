// Package main 是 DVM (Developer Version Manager) 的 CLI 入口点。
// DVM 是一个跨平台的开发环境版本管理工具，用于管理多种开发工具的不同版本。
package main

import (
	"fmt"
	"os"
)

func main() {
	if len(os.Args) < 2 {
		printUsage()
		os.Exit(1)
	}

	cmd := os.Args[1]
	switch cmd {
	case "-h", "--help", "help":
		printUsage()
	case "-v", "--version", "version":
		fmt.Println("dvm version management tool")
	default:
		fmt.Fprintf(os.Stderr, "unknown command: %s\n", cmd)
		printUsage()
		os.Exit(1)
	}
}

func printUsage() {
	fmt.Println(`DVM - Developer Version Manager

Usage:
  dvm <command> [flags]

Commands:
  help        显示帮助信息
  version     显示 DVM 版本信息

DVM 用于跨平台管理开发工具的多个版本，所有工具安装于 ~/.dvm/runtimes 下，
版本之间完全隔离，通过 shim 机制路由命令到当前激活的版本。`)
}
