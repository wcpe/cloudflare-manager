//go:build windows

package main

import (
	"fmt"
	"os/exec"
	"strconv"
	"strings"
)

// processAlive 判断指定 PID 的进程是否还活着。
//
// 必须用 tasklist 而不是 os.FindProcess：后者在 Windows 上只做 OpenProcess，
// 进程已退出但句柄尚未全部释放时仍会成功返回，于是「已死」被误判为「还活着」。
// 这个误判在实际使用中很致命——服务崩溃或 stop 之后，锁会一直被当成有人持有，
// 结果是服务再也起不来，用户只能手动删文件。
//
// tasklist 查的是系统当前进程列表，语义明确。
func processAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	cmd := exec.Command("tasklist", "/FI", fmt.Sprintf("PID eq %d", pid), "/FO", "CSV", "/NH")
	// 隐藏窗口：这条命令会在后台路径上被频繁调用，
	// 不隐藏的话某些环境下会闪出控制台窗口。
	detachProcess(cmd)
	out, err := cmd.Output()
	if err != nil {
		// tasklist 不可用（极少数精简系统）时保守地认为进程已不在，
		// 让上层走「陈旧锁接管」路径——宁可多起一次，也不要永久卡死。
		return false
	}
	return strings.Contains(string(out), fmt.Sprintf("\"%d\"", pid))
}

// killProcessTree 结束指定进程及其子进程。
//
// 用 taskkill /T 而不是 proc.Kill()：后者只杀直接子进程。
// 本服务会派生子进程（巡检协程虽在同进程内，但外部场景如包装脚本会多一层），
// 漏杀的子进程会继续占着端口，导致紧接着的 start 失败。
func killProcessTree(pid int) error {
	if pid <= 0 {
		return fmt.Errorf("无效 PID：%d", pid)
	}
	cmd := exec.Command("taskkill", "/PID", strconv.Itoa(pid), "/T", "/F")
	detachProcess(cmd)
	return cmd.Run()
}
