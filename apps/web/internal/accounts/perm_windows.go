//go:build windows

package accounts

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// restrictFile 在 Windows 上收紧文件 ACL，只允许当前用户访问。
// 用于 SQLite 数据库文件，其中含明文 token。
//
// 顺序很关键：先授予当前用户完全控制，再断开继承。
// 若反过来，一旦授权失败，文件会变成谁都读不了。
// 每一步后都验证文件仍可读，验证失败则回退。
func restrictFile(path string) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return
	}

	user := currentUser()
	if user == "" {
		return
	}

	if err := exec.Command("icacls", abs, "/grant", fmt.Sprintf("%s:F", user)).Run(); err != nil {
		return
	}
	if !readable(abs) {
		return
	}

	if err := exec.Command("icacls", abs, "/inheritance:r").Run(); err != nil {
		return
	}
	if !readable(abs) {
		// 断继承后失去访问权时恢复继承，避免留下锁死的文件
		_ = exec.Command("icacls", abs, "/inheritance:e").Run()
	}
}

// readable 验证文件对当前进程仍可读。
func readable(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	_ = f.Close()
	return true
}

// currentUser 返回 DOMAIN\user 形式的账户名，供 icacls 使用。
func currentUser() string {
	out, err := exec.Command("cmd", "/c", "echo", "%USERDOMAIN%\\%USERNAME%").Output()
	if err != nil {
		return ""
	}
	name := strings.TrimSpace(string(out))
	// 环境变量未展开时返回 %VAR% 形式，此情况下放弃收紧
	if name == "" || strings.Contains(name, "%") {
		return ""
	}
	return name
}
