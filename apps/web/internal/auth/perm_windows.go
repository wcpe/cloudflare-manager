//go:build windows

package auth

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// restrictToOwner 在 Windows 上收紧文件 ACL，只允许当前用户访问。
// Windows 会忽略 os.WriteFile 的 POSIX 权限位，因此必须显式调用 icacls。
//
// 顺序很重要：先授予当前用户完全控制，再移除继承。
// 若反过来先断继承、授权又失败，文件将变成谁都读不了。
// 每一步之后都验证文件仍可读，验证失败则回退到宽松状态而不是留下锁死的文件。
func restrictToOwner(path string) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return
	}

	user := currentUsername()
	if user == "" {
		return
	}

	// 第一步：显式授予当前用户完全控制（此时继承还在，文件始终可读）
	if err := exec.Command("icacls", abs, "/grant", fmt.Sprintf("%s:F", user)).Run(); err != nil {
		return
	}
	if !canRead(abs) {
		return
	}

	// 第二步：断开继承，使上面授予的权限成为唯一来源
	if err := exec.Command("icacls", abs, "/inheritance:r").Run(); err != nil {
		// 断开继承失败不致命，文件仍受继承权限保护
		return
	}
	if !canRead(abs) {
		// 万一断继承后当前用户失去访问权，恢复继承，避免留下无法读取的文件
		_ = exec.Command("icacls", abs, "/inheritance:e").Run()
	}
}

// canRead 验证文件对当前进程仍可读，作为 ACL 操作后的安全网。
func canRead(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	_ = f.Close()
	return true
}

// currentUsername 返回形如 DOMAIN\user 的当前账户名，供 icacls 使用。
func currentUsername() string {
	out, err := exec.Command("cmd", "/c", "echo", "%USERDOMAIN%\\%USERNAME%").Output()
	if err != nil {
		return ""
	}
	name := strings.TrimSpace(string(out))
	// 环境变量未展开时会原样返回 %VAR% 形式，此时放弃收紧
	if name == "" || strings.Contains(name, "%") {
		return ""
	}
	return name
}
