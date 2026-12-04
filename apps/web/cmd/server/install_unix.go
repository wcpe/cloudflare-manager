//go:build !windows

package main

import (
	"fmt"
	"os"
	"path/filepath"
)

// isWindows 供跨平台逻辑判断当前平台。
func isWindows() bool { return false }

// installDataDir 返回安装用的数据目录。
//
// Unix 上装到 ~/.local/bin：这是 XDG 约定里用户级可执行文件的标准位置，
// 大多数发行版的默认 PATH 已包含它。不装到 /usr/local/bin，
// 那需要 sudo 且属于系统级改动。
func installDataDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("无法定位用户主目录：%w", err)
	}
	return filepath.Join(home, ".local"), nil
}

// installStateDir 返回本程序专用的状态目录，用于存放安装归属记录。
//
// 不能像 Windows 那样直接放在 installDataDir() 下：Unix 的 ~/.local 是
// 众多工具共享的位置，往里面写一个通用的 install.json 会与别人撞名。
// 因此按 XDG 约定放进 ~/.local/share/cloudflare-manager。
func installStateDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("无法定位用户主目录：%w", err)
	}
	return filepath.Join(home, ".local", "share", "cloudflare-manager"), nil
}

// ensureInPath 检查 ~/.local/bin 是否已在 PATH 中。
//
// Unix 上不自动改写 shell 配置文件（.bashrc / .zshrc 等）：
//   - 用户可能用多种 shell，改错文件反而制造困惑
//   - 直接追加内容到别人的 dotfile 过于侵入
//
// 因此这里只做检查并如实报告，由调用方把「需要手动加一行」讲给用户。
func ensureInPath(dir string) (bool, error) {
	if inPath(dir) {
		return false, nil
	}
	// 没有自动改动，返回 false 表示「无需改动 PATH」，
	// 但调用方需要知道它其实不在 PATH 里——通过下面的提示完成说明。
	fmt.Fprintf(os.Stderr, "提示：%s 不在 PATH 中，请在 shell 配置里加入：\n", dir)
	fmt.Fprintf(os.Stderr, "  export PATH=\"%s:$PATH\"\n", dir)
	return false, nil
}

// removeFromPath 在 Unix 上仅做提示，不自动改写 shell 配置。
func removeFromPath(dir string) (bool, error) {
	if !inPath(dir) {
		return false, nil
	}
	fmt.Fprintf(os.Stderr, "提示：请自行从 shell 配置中移除 %s\n", dir)
	return false, nil
}

// inPath 判断目录是否已在 PATH 中。
func inPath(dir string) bool {
	want := filepath.Clean(dir)
	for _, entry := range filepath.SplitList(os.Getenv("PATH")) {
		if entry == "" {
			continue
		}
		if filepath.Clean(entry) == want {
			return true
		}
	}
	return false
}
