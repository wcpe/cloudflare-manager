//go:build !windows

package main

import (
	"os/exec"
	"strconv"
	"strings"
)

// portListenerPIDs 返回在指定 TCP 端口上监听的进程 PID。
//
// 优先用 lsof；缺失时退回 ss。两者都可能不存在（精简容器里常见），
// 此时返回空列表，上层据此跳过回收而不是报错——
// 回收只是兜底手段，失败不该阻断 stop 的主流程。
func portListenerPIDs(port int) []int {
	if port <= 0 {
		return nil
	}

	if pids := lsofListenerPIDs(port); len(pids) > 0 {
		return pids
	}
	return ssListenerPIDs(port)
}

// lsofListenerPIDs 用 lsof 查询监听指定端口的进程。
func lsofListenerPIDs(port int) []int {
	cmd := exec.Command("lsof", "-nP", "-iTCP:"+strconv.Itoa(port), "-sTCP:LISTEN", "-t")
	out, err := cmd.Output()
	if err != nil {
		return nil
	}
	return parsePIDLines(string(out))
}

// ssListenerPIDs 用 ss 查询监听指定端口的进程（lsof 缺失时的退路）。
func ssListenerPIDs(port int) []int {
	cmd := exec.Command("ss", "-lptnH", "sport = :"+strconv.Itoa(port))
	out, err := cmd.Output()
	if err != nil {
		return nil
	}
	// ss 把 PID 写在 users:(("name",pid=1234,fd=5)) 里
	var pids []int
	seen := make(map[int]bool)
	for _, field := range strings.Fields(string(out)) {
		idx := strings.Index(field, "pid=")
		if idx < 0 {
			continue
		}
		rest := field[idx+4:]
		end := strings.IndexAny(rest, ",)")
		if end < 0 {
			continue
		}
		if pid, convErr := strconv.Atoi(rest[:end]); convErr == nil && pid > 0 && !seen[pid] {
			seen[pid] = true
			pids = append(pids, pid)
		}
	}
	return pids
}

// parsePIDLines 解析「一行一个 PID」的输出。
func parsePIDLines(out string) []int {
	var pids []int
	seen := make(map[int]bool)
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if pid, err := strconv.Atoi(line); err == nil && pid > 0 && !seen[pid] {
			seen[pid] = true
			pids = append(pids, pid)
		}
	}
	return pids
}

// processImageName 返回指定 PID 的映像名。
//
// 用 ps 取 command 的第一个字段（可执行文件名）。
// 查不到时返回空串，调用方据此判定「不是本程序」而不做任何操作。
func processImageName(pid int) string {
	if pid <= 0 {
		return ""
	}
	out, err := exec.Command("ps", "-p", strconv.Itoa(pid), "-o", "comm=").Output()
	if err != nil {
		return ""
	}
	name := strings.TrimSpace(string(out))
	if name == "" {
		return ""
	}
	// 可能带完整路径，只取文件名部分参与比较
	if idx := strings.LastIndexByte(name, '/'); idx >= 0 {
		name = name[idx+1:]
	}
	return name
}
