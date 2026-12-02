//go:build windows

package main

import (
	"fmt"
	"os/exec"
	"strings"
)

// autostartRunKey 是当前用户的开机自启注册表位置。
//
// 用 HKCU 而不是 HKLM：机器级自启需要管理员权限，
// 且会影响系统所有用户——本工具是单用户工具，没有那个必要。
const autostartRunKey = `HKCU\Software\Microsoft\Windows\CurrentVersion\Run`

// autostartEnable 写入注册表 Run 项。
//
// 覆盖式写入（reg add ... /f）：重复启用不会产生多条记录，
// 也顺便修正可执行文件换位置后的旧值。
func autostartEnable(command string) error {
	cmd := exec.Command("reg", "add", autostartRunKey,
		"/v", autostartName,
		"/t", "REG_SZ",
		"/d", command,
		"/f",
	)
	detachProcess(cmd)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("%v（%s）", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// autostartDisable 删除注册表 Run 项，返回是否确实删掉了什么。
func autostartDisable() (bool, error) {
	// 先查一下，避免把「本来就没有」当成失败或成功
	if enabled, _, err := autostartStatus(); err == nil && !enabled {
		return false, nil
	}

	cmd := exec.Command("reg", "delete", autostartRunKey, "/v", autostartName, "/f")
	detachProcess(cmd)
	if out, err := cmd.CombinedOutput(); err != nil {
		// 条目不存在时 reg 以非零退出，这不算错误
		msg := strings.TrimSpace(string(out))
		if strings.Contains(msg, "unable to find") || strings.Contains(msg, "找不到") {
			return false, nil
		}
		return false, fmt.Errorf("%v（%s）", err, msg)
	}
	return true, nil
}

// autostartStatus 查询自启项是否已登记，并返回登记的命令。
func autostartStatus() (bool, string, error) {
	cmd := exec.Command("reg", "query", autostartRunKey, "/v", autostartName)
	detachProcess(cmd)
	out, err := cmd.Output()
	if err != nil {
		// 查不到即未登记，这在正常不过，不当作错误
		return false, "", nil
	}

	// 输出形如：
	//     cloudflare-manager    REG_SZ    C:\path\to\cfm.exe start
	for _, line := range strings.Split(string(out), "\n") {
		if !strings.Contains(line, autostartName) {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) >= 3 {
			// 值里可能含空格，取 REG_SZ 之后的全部内容
			idx := strings.Index(line, "REG_SZ")
			if idx >= 0 {
				return true, strings.TrimSpace(line[idx+len("REG_SZ"):]), nil
			}
			return true, strings.TrimSpace(strings.Join(fields[2:], " ")), nil
		}
		return true, strings.TrimSpace(line), nil
	}
	return false, "", nil
}
