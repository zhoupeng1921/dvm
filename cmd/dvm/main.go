// Package main 是 DVM CLI 二进制的入口点。
// 仅负责调用 internal/cli 的 Execute；业务逻辑全部位于 internal 下。
package main

import (
	"gitee.com/zhoushouyi/dvm/internal/cli"
)

func main() {
	cli.Execute()
}
