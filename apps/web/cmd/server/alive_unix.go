//go:build !windows

package main

import (
	"os"
	"syscall"
)

// processAlive 判断指定 PID 的进程是否还活着。
//
// Unix 上 os.FindProcess 永远返回成功（它不做任何系统调用），
// 必须再发一个 0 号信号才算真正探测：进程存在时返回 nil，
// 不存在时返回 ESRCH。这也是标准的存活检测手法。
func processAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	proc, err := os.FindProcess(pid)
	if err != nil {
		return false
	}
	defer func() { _ = proc.Release() }()

	// 信号 0 不投递任何信号，只做权限与存在性检查
	if sigErr := proc.Signal(syscall.Signal(0)); sigErr != nil {
		return false
	}
	return true
}
