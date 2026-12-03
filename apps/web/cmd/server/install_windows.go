//go:build windows

package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/wcpe/cloudflare-manager/internal/config"
)

// isWindows 供跨平台逻辑判断当前平台。
func isWindows() bool { return true }

// installDataDir 返回安装用的基准目录。
//
// 用 %LOCALAPPDATA%\cloudflare-manager（数据目录的**上一级**），
// 而不是数据目录本身：data/ 存放数据库与本机令牌，
// 把可执行文件混进去会让「备份数据目录」时连带拷出二进制，
// 也不便于用户区分「可删的缓存」与「要保留的程序」。
func installDataDir() (string, error) {
	cfg := config.Load()
	if cfg.DataDir == "" {
		return "", fmt.Errorf("无法确定数据目录")
	}
	// cfg.DataDir 形如 ...\cloudflare-manager\data，取上一级
	parent := filepath.Dir(cfg.DataDir)
	// 若用户把 CF_DATA_DIR 指到别处，其父目录可能不适合装程序；
	// 此时退回 LOCALAPPDATA 下的固定位置，保证安装路径稳定可预期。
	if base := os.Getenv("LOCALAPPDATA"); base != "" {
		want := filepath.Join(base, "cloudflare-manager")
		if !strings.EqualFold(filepath.Clean(parent), filepath.Clean(want)) {
			return want, nil
		}
	}
	return parent, nil
}

// ensureInPath 把 dir 加入当前用户的 PATH，返回是否发生了改变。
//
// 只改 HKCU 下的用户 PATH：
//   - 不需要管理员权限
//   - 不影响机器上的其他用户
//
// 注意不能用 setx：它会把超过 1024 字符的 PATH 截断，这在
// 装了很多工具的机器上会直接损坏 PATH。这里通过 .NET 的
// GetEnvironmentVariable/SetEnvironmentVariable 读写 User 作用域，
// 能正确处理长度，也避免了手工拼注册表字符串的转义问题。
func ensureInPath(dir string) (bool, error) {
	if inPath(dir) {
		return false, nil
	}

	// 先读用户级 PATH（不含系统级），追加后再写回。
	// 用 -notlike 再判一次：inPath 判断的是本进程已加载的 PATH，
	// 而用户可能刚在别的窗口改过注册表，以注册表为准更准确。
	script := fmt.Sprintf(`
$dir = %s
$cur = [Environment]::GetEnvironmentVariable('Path','User')
if ($null -eq $cur) { $cur = '' }
$parts = $cur -split ';' | Where-Object { $_ -ne '' }
if ($parts -contains $dir) { Write-Output 'already'; exit 0 }
$new = if ($cur.TrimEnd(';') -eq '') { $dir } else { $cur.TrimEnd(';') + ';' + $dir }
[Environment]::SetEnvironmentVariable('Path', $new, 'User')
Write-Output 'added'
`, psQuote(dir))

	cmd := exec.Command("powershell", "-NoProfile", "-NonInteractive", "-Command", script)
	hideWindow(cmd)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return false, fmt.Errorf("%v（%s）", err, strings.TrimSpace(string(out)))
	}
	return strings.Contains(string(out), "added"), nil
}

// removeFromPath 从当前用户的 PATH 移除 dir，返回是否发生了改变。
func removeFromPath(dir string) (bool, error) {
	script := fmt.Sprintf(`
$dir = %s
$cur = [Environment]::GetEnvironmentVariable('Path','User')
if ($null -eq $cur) { Write-Output 'absent'; exit 0 }
$parts = $cur -split ';' | Where-Object { $_ -ne '' }
if (-not ($parts -contains $dir)) { Write-Output 'absent'; exit 0 }
$new = ($parts | Where-Object { $_ -ne $dir }) -join ';'
[Environment]::SetEnvironmentVariable('Path', $new, 'User')
Write-Output 'removed'
`, psQuote(dir))

	cmd := exec.Command("powershell", "-NoProfile", "-NonInteractive", "-Command", script)
	hideWindow(cmd)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return false, fmt.Errorf("%v（%s）", err, strings.TrimSpace(string(out)))
	}
	return strings.Contains(string(out), "removed"), nil
}

// inPath 判断目录是否已在当前进程的 PATH 中。
//
// 只用于「是否需要改动」的快速判断：进程启动时的 PATH 可能与注册表
// 不同步，因此真正写入前仍以注册表内容为准（见 ensureInPath）。
func inPath(dir string) bool {
	want := filepath.Clean(dir)
	for _, entry := range filepath.SplitList(os.Getenv("PATH")) {
		if entry == "" {
			continue
		}
		if strings.EqualFold(filepath.Clean(entry), want) {
			return true
		}
	}
	return false
}

// psQuote 把字符串包成 PowerShell 单引号字面量。
//
// 单引号内是字面量，唯一的转义是把 ' 写成 ''；
// 这比双引号安全——双引号里 $ 与反引号会被解释。
func psQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}
