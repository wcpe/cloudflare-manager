// Package webui 把前端构建产物嵌入二进制，实现真正的单文件部署。
package webui

import (
	"embed"
	"io/fs"
)

// dist 对应 vite build 的输出目录。构建前该目录可能为空，
// 此时 embed 会失败，因此先放入一个占位文件保证编译通过。
//
//go:embed all:dist
var dist embed.FS

// FS 返回以 dist 为根的文件系统，供 http.FileServer 使用。
func FS() (fs.FS, error) {
	return fs.Sub(dist, "dist")
}

// Available 报告是否包含真实的前端产物（而非仅有占位文件）。
func Available() bool {
	sub, err := fs.Sub(dist, "dist")
	if err != nil {
		return false
	}
	entries, err := fs.ReadDir(sub, ".")
	if err != nil {
		return false
	}
	for _, e := range entries {
		if e.Name() == "index.html" {
			return true
		}
	}
	return false
}
