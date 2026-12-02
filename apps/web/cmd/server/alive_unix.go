//go:build !windows

package main

import (
	"errors"
	"fmt"
	"os"
	"syscall"
)

// processAlive 判断指定 PID 的进程是否还活着。
//
// Unix 上 os.FindProcess 永远返回成功（它不做任何系统调用），
// 必须再发一个 0 号信号才算真正探测：进程存在时返回 nil，
// 不存在时返回 ESRCH。
//
// EPERM 也算存活：信号发不出去只是因为权限不足（进程属于其他用户），
// 恰恰说明该 PID 确实被占用。
func processAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	proc, err := os.FindProcess(pid)
	if err != nil {
		return false
	}
	defer func() { _ = proc.Release() }()

	if sigErr := proc.Signal(syscall.Signal(0)); sigErr != nil {
		return errors.Is(sigErr, syscall.EPERM)
	}
	return true
}

// killProcessTree 结束指定进程及其子进程。
//
// 与 Windows 的 taskkill /T 对应：先给整个进程组发 SIGKILL。
// detachProcess 用 Setsid 让子进程成为新会话首进程，
// 因此它的进程组 ID 就等于自身 PID，负号即「整组」。
func killProcessTree(pid int) error {
	if pid <= 0 {
		return fmt.Errorf("无效 PID：%d", pid)
	}
	// 优先按进程组杀，覆盖子进程
	if err := syscall.Kill(-pid, syscall.SIGKILL); err == nil {
		return nil
	}
	// 进程组不存在（子进程未按 Setsid 启动）时退回单进程
	proc, err := os.FindProcess(pid)
	if err != nil {
		return err
	}
	return proc.Signal(syscall.SIGKILL)
}
