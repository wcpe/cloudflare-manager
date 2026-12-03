// `cfm install` / `cfm uninstall`：把可执行文件装到标准目录并接入 PATH。
//
// 解决什么问题：GitHub Release 下发的单文件二进制，用户要么双击（控制台
// 一闪而过，看不到任何输出），要么每次敲完整路径。装到标准目录后，
// 任意位置都能用 `cfm` 命令。
//
// 另一层收益（更重要）：`cfm autostart` 登记的是「当前可执行文件的绝对路径」。
// 直接运行 Release 下载的文件时，那个路径可能在「下载」文件夹里，
// 用户清理下载目录后自启就失效了。装到标准目录后路径稳定，
// 自启不会再因为挪文件而坏掉。
//
// 设计约束：
//   - 只改**用户级** PATH，绝不碰系统级——后者需要管理员权限，
//     且会影响机器上所有用户。
//   - 不覆盖已存在的其它程序：目标目录由我们自己创建，文件名固定为 cfm，
//     不往 /usr/local/bin 这类公共目录塞东西。
//   - 幂等：重复 install 覆盖自身（即升级），不报错。
package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// installDirName 是安装目录名，位于用户级数据目录下。
const installDirName = "bin"

// installedBinaryName 返回安装后可执行文件名。
//
// 固定叫 cfm（而非 cloudflare-manager），因为它是日常敲的命令；
// Windows 上带 .exe 后缀，否则系统不认。
func installedBinaryName() string {
	if isWindows() {
		return "cfm.exe"
	}
	return "cfm"
}

// installTargetPath 返回安装后的完整路径。
func installTargetPath(dataDir string) string {
	return filepath.Join(dataDir, installDirName, installedBinaryName())
}

// runInstall 实现 `cfm install`。
func runInstall(args []string, stdout, stderr io.Writer) int {
	if len(args) > 0 {
		fmt.Fprintf(stderr, "用法：cloudflare-manager install\n")
		return 2
	}

	src, err := os.Executable()
	if err != nil {
		fmt.Fprintf(stderr, "无法定位自身可执行文件：%v\n", err)
		return 1
	}

	// 测试环境不落盘：安装会写用户目录、改 PATH，
	// 属于不该在测试里发生的持久副作用。
	if isTestBinary(src) {
		fmt.Fprintf(stderr, "当前运行在测试环境中，拒绝执行安装\n")
		return 1
	}

	target, err := performInstall(src)
	if err != nil {
		fmt.Fprintf(stderr, "安装失败：%v\n", err)
		return 1
	}

	fmt.Fprintf(stdout, "已安装到：%s\n", target)

	// PATH 处理结果单独说明，因为「装好了但敲 cfm 提示找不到」
	// 是这类工具最常见的困惑
	added, pathErr := ensureInPath(filepath.Dir(target))
	switch {
	case pathErr != nil:
		// PATH 改不动不影响安装本身，给出可手动操作的指引即可
		fmt.Fprintf(stderr, "警告：未能自动加入 PATH（%v）\n", pathErr)
		fmt.Fprintf(stderr, "请手动把该目录加入用户 PATH：%s\n", filepath.Dir(target))
	case added:
		fmt.Fprintf(stdout, "已加入用户 PATH\n")
		// 已打开的终端不会重新读取 PATH，必须讲清楚，否则用户会以为没生效
		fmt.Fprintf(stdout, "请重新打开终端使 PATH 生效\n")
	default:
		fmt.Fprintf(stdout, "该目录已在 PATH 中\n")
	}

	fmt.Fprintf(stdout, "\n现在可以在任意目录执行：cfm help\n")
	return 0
}

// performInstall 把 src 复制到标准目录，返回目标路径。
func performInstall(src string) (string, error) {
	dataDir, err := installDataDir()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(dataDir, installDirName)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("创建安装目录失败：%w", err)
	}

	target := filepath.Join(dir, installedBinaryName())

	// 从同一路径启动再装到同一路径时无需复制（用户重复执行 install）
	if samePath(src, target) {
		return target, nil
	}

	if err := copyExecutable(src, target); err != nil {
		return "", err
	}
	return target, nil
}

// copyExecutable 复制可执行文件并赋予执行权限。
//
// 先写临时文件再改名：安装过程中若被中断，不会留下一个损坏的 cfm
// 把原来的好文件覆盖掉。
func copyExecutable(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return fmt.Errorf("打开源文件失败：%w", err)
	}
	defer func() { _ = in.Close() }()

	tmp := dst + ".tmp"
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
	if err != nil {
		return fmt.Errorf("创建目标文件失败：%w", err)
	}

	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		_ = os.Remove(tmp)
		return fmt.Errorf("复制失败：%w", err)
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("写入目标文件失败：%w", err)
	}

	// 显式设置权限：Windows 上无意义，Unix 上决定能否直接执行
	if err := os.Chmod(tmp, 0o755); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("设置执行权限失败：%w", err)
	}

	// 改名为最终文件。Windows 上目标存在时 Rename 会失败，
	// 先删掉再改名，保证升级能覆盖旧版本。
	if err := os.Rename(tmp, dst); err != nil {
		if removeErr := os.Remove(dst); removeErr == nil {
			if retryErr := os.Rename(tmp, dst); retryErr == nil {
				return nil
			}
		}
		_ = os.Remove(tmp)
		return fmt.Errorf("安装到目标位置失败：%w", err)
	}
	return nil
}

// runUninstall 实现 `cfm uninstall`。
func runUninstall(args []string, stdout, stderr io.Writer) int {
	if len(args) > 0 {
		fmt.Fprintf(stderr, "用法：cloudflare-manager uninstall\n")
		return 2
	}

	dataDir, err := installDataDir()
	if err != nil {
		fmt.Fprintf(stderr, "%v\n", err)
		return 1
	}

	target := installTargetPath(dataDir)
	if _, statErr := os.Stat(target); statErr != nil {
		fmt.Fprintf(stdout, "未安装到标准目录（%s）\n", target)
		return 0
	}

	// 自删的坑：Windows 上正在运行的 exe 无法删除。
	// 因此从标准目录运行时，先提示用户改从别处执行，
	// 或直接允许失败并说明原因，而不是静默当作成功。
	self, _ := os.Executable()
	if samePath(self, target) {
		fmt.Fprintf(stderr, "当前正运行安装目录中的程序，无法删除自身。\n")
		fmt.Fprintf(stderr, "请改用原始下载的文件执行：cloudflare-manager uninstall\n")
		return 1
	}

	if err := os.Remove(target); err != nil {
		fmt.Fprintf(stderr, "删除失败：%v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "已删除：%s\n", target)

	removed, pathErr := removeFromPath(filepath.Dir(target))
	switch {
	case pathErr != nil:
		fmt.Fprintf(stderr, "警告：未能自动从 PATH 移除（%v）\n", pathErr)
	case removed:
		fmt.Fprintf(stdout, "已从用户 PATH 移除该目录\n")
		fmt.Fprintf(stdout, "请重新打开终端使更改生效\n")
	}
	return 0
}

// samePath 比较两个路径是否指向同一位置。
//
// Windows 路径大小写不敏感，Unix 敏感，因此按平台分别处理，
// 并先做一次 filepath.Clean 去掉 ./ 与多余分隔符。
func samePath(a, b string) bool {
	ca, err1 := filepath.Abs(a)
	cb, err2 := filepath.Abs(b)
	if err1 != nil || err2 != nil {
		return a == b
	}
	if isWindows() {
		return strings.EqualFold(filepath.Clean(ca), filepath.Clean(cb))
	}
	return filepath.Clean(ca) == filepath.Clean(cb)
}

// errInstallUnsupported 表示当前平台未实现安装逻辑。
var errInstallUnsupported = errors.New("当前平台暂不支持自动安装")
