// 端口占用的兜底回收，以及自启所需的自身可执行文件识别。
//
// 为什么需要「回收」：服务被强杀、崩溃、或拉起超时之后，
// 进程可能已经脱离 PID 文件的记录却仍占着端口。此时 start 会失败，
// 而用户看到的只是「端口被占用」，无从下手。
//
// 安全边界（关键）：回收**必须**按进程名校验，只清本程序的残留实例。
// 绝不能按端口盲杀——同一端口上跑的可能是用户完全无关的服务，
// 盲杀属于误伤，后果比「端口被占」严重得多。
package main

import (
	"os"
	"path/filepath"
	"strings"
)

// reapPortListeners 回收占用指定端口的本程序残留进程，返回被清理的 PID。
//
// nameContains 为空时不做任何事：没有校验依据就不动手，
// 这是防止误杀的最后一道保险。
func reapPortListeners(port int, nameContains string) []int {
	if port <= 0 || nameContains == "" {
		return nil
	}

	self := os.Getpid()
	var killed []int
	for _, pid := range portListenerPIDs(port) {
		// 跳过无效 PID、自身、以及正在正常服务的实例
		if pid <= 0 || pid == self {
			continue
		}
		// 关键校验：进程名必须匹配本程序，否则一律不碰
		if !strings.Contains(processImageName(pid), nameContains) {
			continue
		}
		if killProcessTree(pid) == nil {
			killed = append(killed, pid)
		}
	}
	return killed
}

// selfExeBaseName 返回自身可执行文件名（不含扩展名）。
//
// 用它作为「是不是本程序」的判据：Windows 上是 cloudflare-manager，
// 测试环境下是 server.test —— 后者同样安全，因为回收只在
// stop 的失败分支里发生，而测试从不创建真实进程。
func selfExeBaseName() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	base := filepath.Base(exe)
	// 去掉 .exe / .test 之类扩展名，便于跨平台比较
	if idx := strings.IndexByte(base, '.'); idx > 0 {
		base = base[:idx]
	}
	return base
}
