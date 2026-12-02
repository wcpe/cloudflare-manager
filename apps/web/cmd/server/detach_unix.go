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
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Setsid = true
}
