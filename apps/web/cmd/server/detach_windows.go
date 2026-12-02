//go:build windows

package main

import (
	"os/exec"
	"syscall"
)

// Windows 进程创建标志。
//
// 这里的关键教训：**DETACHED_PROCESS 不是「无窗口」标志**。
// 它的语义是「不继承父控制台」，而控制台子系统程序以它启动时，
// 加载器仍会短暂分配控制台再脱离——表现就是命令行窗口一闪而过。
// 真正保证「不出现任何窗口」的是 CREATE_NO_WINDOW。
//
// 因此下面所有派生进程（守护进程与辅助命令）一律使用 CREATE_NO_WINDOW，
// 不再使用 DETACHED_PROCESS。
const (
	// CREATE_NEW_PROCESS_GROUP：子进程自成一个进程组，
	// 不接收父控制台发出的 Ctrl+C —— 否则用户按一次 Ctrl+C
	// 会把后台服务一并带走。
	createNewProcessGroup = 0x00000200
	// CREATE_NO_WINDOW：控制台子系统程序以「无窗口」方式运行。
	// 这是唯一能让控制台程序完全不闪窗口的开关。
	//
	// 它还会为子进程建立独立于父终端的控制台环境，
	// 因此用户关掉终端时，子进程不会收到 CTRL_CLOSE_EVENT 而一起退出——
	// 这正是我们需要的「脱离终端存活」效果，无需 DETACHED_PROCESS。
	createNoWindow = 0x08000000
)

// hideWindow 让短命辅助命令（tasklist / netstat / taskkill / reg）
// 完全静默地运行，不闪现任何窗口。
func hideWindow(cmd *exec.Cmd) {
	if cmd == nil {
		return
	}
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.CreationFlags |= createNoWindow
	// HideWindow 只对 GUI 子系统程序生效，与上面的标志互补：
	// 本程序的辅助命令是控制台程序（靠 createNoWindow），
	// 但保留它也覆盖了将来可能出现的 GUI 子进程。
	cmd.SysProcAttr.HideWindow = true
}

// detachProcess 让**守护进程**脱离当前终端会话，父进程退出后继续运行。
//
// 只被 `cfm start`（用户显式执行）调用，不存在任何隐式触发路径。
//
// 与 hideWindow 的唯一区别是额外加了 CREATE_NEW_PROCESS_GROUP：
// 守护进程要长期运行，必须保证用户在终端里按 Ctrl+C 时不被一起带走。
func detachProcess(cmd *exec.Cmd) {
	if cmd == nil {
		return
	}
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.CreationFlags |= createNoWindow | createNewProcessGroup
	cmd.SysProcAttr.HideWindow = true
}
