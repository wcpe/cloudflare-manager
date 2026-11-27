//go:build !windows

package accounts

import "os"

// restrictFile 在 POSIX 系统上把文件权限收紧为 0600。
// SQLite 数据库内含明文 token，不能让同组或其他用户读取。
func restrictFile(path string) {
	_ = os.Chmod(path, 0o600)
}
