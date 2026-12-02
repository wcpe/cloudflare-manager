//go:build !windows

package main

import (
	"os/exec"
	"syscall"
)

// detachProcess 让子进程脱离当前终端会话。
//
// Setsid 建立新的会话：子进程因此不再是终端的会话首进程，
// 终端关闭或父进程退出时不会收到 SIGHUP 而被终止。
//
// 只被 `cfm start`（用户显式执行）调用，不存在任何隐式触发路径。
func detachProcess(cmd *exec.Cmd) {
	if cmd == nil {
		return
	}
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Setsid = true
}

// hideWindow 在 Unix 上是空操作。
//
// 提供它只为让调用方（tasklist/netstat/reg 这类辅助命令的封装）
// 保持平台无关的写法：那些命令本身是 Windows 专有，
// 而 Unix 侧对应实现不需要任何隐藏窗口的处理。
func hideWindow(cmd *exec.Cmd) {
	// Unix 没有「控制台窗口」概念，无需处理
}
