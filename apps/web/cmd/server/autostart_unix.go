//go:build !windows

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// autostartEnable 在非 Windows 平台登记开机自启。
//
// Linux 用 XDG 自启目录（各桌面环境通用）；macOS 用用户级 LaunchAgent。
// 两者都只作用于当前用户，不需要 root。
func autostartEnable(command string) error {
	path, content, err := autostartFileFor(command)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("创建自启目录失败：%w", err)
	}
	// 0600：里面是本机可执行文件路径，与安全无关，
	// 但没必要给同机其他用户可读的余地
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		return fmt.Errorf("写入自启文件失败：%w", err)
	}
	return nil
}

// autostartDisable 删除自启文件，返回是否确实删掉了什么。
func autostartDisable() (bool, error) {
	path, _, err := autostartFileFor("")
	if err != nil {
		return false, err
	}
	if err := os.Remove(path); err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, fmt.Errorf("删除自启文件失败：%w", err)
	}
	return true, nil
}

// autostartStatus 查询自启文件是否存在，并返回其中登记的命令。
func autostartStatus() (bool, string, error) {
	path, _, err := autostartFileFor("")
	if err != nil {
		return false, "", err
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return false, "", nil
		}
		return false, "", fmt.Errorf("读取自启文件失败：%w", err)
	}

	// 从文件内容里还原出执行命令：Linux 取 Exec=，macOS 取第一个 string
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "Exec=") {
			return true, strings.TrimPrefix(line, "Exec="), nil
		}
		if strings.Contains(line, "<string>") {
			start := strings.Index(line, "<string>")
			end := strings.Index(line, "</string>")
			if start >= 0 && end > start {
				return true, line[start+len("<string>") : end], nil
			}
		}
	}
	return true, "", nil
}

// autostartFileFor 返回自启文件路径与其内容。
//
// command 为空时只算路径（供查询与删除使用），此时内容为空串。
func autostartFileFor(command string) (path string, content string, err error) {
	home, err := userHome()
	if err != nil {
		return "", "", err
	}

	if runtime.GOOS == "darwin" {
		path = filepath.Join(home, "Library", "LaunchAgents", autostartName+".plist")
		if command == "" {
			return path, "", nil
		}
		// 拆出可执行文件与参数：plist 的 ProgramArguments 要求分开写
		exe, args := splitCommand(command)
		content = fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key><string>%s</string>
  <key>ProgramArguments</key>
  <array>
    <string>%s</string>
%s  </array>
  <key>RunAtLoad</key><true/>
</dict>
</plist>
`, autostartName, exe, arrayItems(args))
		return path, content, nil
	}

	// Linux 及其它 Unix：XDG autostart
	dir := os.Getenv("XDG_CONFIG_HOME")
	if dir == "" {
		dir = filepath.Join(home, ".config")
	}
	path = filepath.Join(dir, "autostart", autostartName+".desktop")
	if command == "" {
		return path, "", nil
	}
	content = fmt.Sprintf(`[Desktop Entry]
Type=Application
Name=Cloudflare Manager
Comment=后台启动 Cloudflare 多账户管理服务
Exec=%s
Terminal=false
X-GNOME-Autostart-enabled=true
`, command)
	return path, content, nil
}

// splitCommand 把 `"path with space" start` 拆成可执行文件与参数。
func splitCommand(command string) (string, []string) {
	command = strings.TrimSpace(command)
	if strings.HasPrefix(command, `"`) {
		if end := strings.Index(command[1:], `"`); end >= 0 {
			exe := command[1 : end+1]
			rest := strings.Fields(strings.TrimSpace(command[end+2:]))
			return exe, rest
		}
	}
	fields := strings.Fields(command)
	if len(fields) == 0 {
		return command, nil
	}
	return fields[0], fields[1:]
}

// arrayItems 把参数渲染成 plist 的 <string> 条目。
func arrayItems(args []string) string {
	var b strings.Builder
	for _, a := range args {
		b.WriteString("    <string>" + a + "</string>\n")
	}
	return b.String()
}
