package shim

import "errors"

// errExecSentinel 是 manager_test 用的测试哨兵错误。
var errExecSentinel = errors.New("sentinel exec path error")
