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
// CREATE_NO_WINDOW：不分配控制台窗口。与 DETACHED_PROCESS 一起用，
// 才能覆盖「控制台子系统程序」和「GUI 子系统程序」两种情况，
// 否则某些环境下仍可能闪出一个窗口。
const (
	createNewProcessGroup = 0x00000200
	detachedProcess       = 0x00000008
	createNoWindow        = 0x08000000
)

// detachProcess 让子进程脱离当前终端会话，父进程退出后继续运行。
//
// 只被 `cfm start`（用户显式执行）调用，不存在任何隐式触发路径。
// 同时也被 tasklist / taskkill 这类辅助命令复用：它们本就在后台路径上
// 被频繁调用，不隐藏窗口的话会在某些环境里闪出控制台。
func detachProcess(cmd *exec.Cmd) {
	if cmd == nil {
		return
	}
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	// 用 |= 叠加而不是直接赋值：调用方可能已经设过其它标志
	cmd.SysProcAttr.CreationFlags |= createNewProcessGroup | detachedProcess | createNoWindow
	cmd.SysProcAttr.HideWindow = true
}
