//go:build windows

package main

import (
	"os/exec"
	"syscall"
)

// Windows 进程创建标志。
//
// CREATE_NEW_PROCESS_GROUP：让子进程不接收当前控制台发出的 Ctrl+C，
// 否则用户在终端里按一次 Ctrl+C 会把后台服务一并带走。
// DETACHED_PROCESS：不继承父进程的控制台，使其真正独立于当前会话。
const (
	createNewProcessGroup = 0x00000200
	detachedProcess       = 0x00000008
)

// detachProcess 让子进程脱离当前终端会话，父进程退出后继续运行。
//
// 只被 `cfm start`（用户显式执行）调用，不存在任何隐式触发路径。
func detachProcess(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.CreationFlags |= createNewProcessGroup | detachedProcess
	// HideWindow 避免后台启动时弹出控制台窗口
	cmd.SysProcAttr.HideWindow = true
}
