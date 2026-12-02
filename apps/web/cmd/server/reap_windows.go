//go:build windows

package main

import (
	"fmt"
	"os/exec"
	"strconv"
	"strings"
)

// portListenerPIDs 返回在指定 TCP 端口上监听的进程 PID。
//
// 用 netstat -ano 而不是向端口发请求：这里需要的是「谁占着它」，
// 而端口被占时往往连不上，探测本身就会失败。
func portListenerPIDs(port int) []int {
	if port <= 0 {
		return nil
	}
	cmd := exec.Command("netstat", "-ano", "-p", "tcp")
	detachProcess(cmd)
	out, err := cmd.Output()
	if err != nil {
		return nil
	}

	needle := ":" + strconv.Itoa(port)
	seen := make(map[int]bool)
	var pids []int

	for _, line := range strings.Split(string(out), "\n") {
		fields := strings.Fields(line)
		// 列序：Proto  LocalAddr  ForeignAddr  State  PID
		if len(fields) < 5 || !strings.EqualFold(fields[3], "LISTENING") {
			continue
		}
		// 本地地址可能形如 0.0.0.0:8787、[::]:8787、127.0.0.1:8787，
		// 统一用「后缀匹配 :端口」覆盖这几种写法。
		if !strings.HasSuffix(fields[1], needle) {
			continue
		}
		if pid, convErr := strconv.Atoi(fields[4]); convErr == nil && pid > 0 && !seen[pid] {
			seen[pid] = true
			pids = append(pids, pid)
		}
	}
	return pids
}

// processImageName 返回指定 PID 的映像名（如 cloudflare-manager.exe）。
//
// 用 tasklist 的 CSV 输出：第一列就是映像名。
// 查不到时返回空串，调用方据此判定「不是本程序」而不做任何操作。
func processImageName(pid int) string {
	if pid <= 0 {
		return ""
	}
	cmd := exec.Command("tasklist", "/FI", fmt.Sprintf("PID eq %d", pid), "/FO", "CSV", "/NH")
	detachProcess(cmd)
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	line := strings.TrimSpace(string(out))
	if line == "" {
		return ""
	}
	// CSV 形如 "cloudflare-manager.exe","1234","Console","1","20,000 K"
	if !strings.HasPrefix(line, "\"") {
		return ""
	}
	rest := line[1:]
	if idx := strings.Index(rest, "\""); idx >= 0 {
		return rest[:idx]
	}
	return ""
}
