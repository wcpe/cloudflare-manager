//go:build windows

package main

import "os"

// processAlive 判断指定 PID 的进程是否还活着。
//
// Windows 上 os.FindProcess 会真正调用 OpenProcess：进程不存在时返回错误，
// 因此可以直接用它判断。这与 Unix 的语义不同（Unix 上 FindProcess 永远成功），
// 所以两边需要分开实现。
func processAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	proc, err := os.FindProcess(pid)
	if err != nil {
		return false
	}
	// FindProcess 成功即代表句柄打开成功；关闭它避免句柄泄漏
	_ = proc.Release()
	return true
}
