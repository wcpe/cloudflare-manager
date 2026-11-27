//go:build !windows

package auth

import "os"

// restrictToOwner 在 POSIX 系统上把文件权限收紧为 0600。
// os.WriteFile 的 0600 在新建文件时已生效，这里处理文件已存在、
// 上文权限更宽松的情况（例如先前被手动改过）。
func restrictToOwner(path string) {
	_ = os.Chmod(path, 0o600)
}
