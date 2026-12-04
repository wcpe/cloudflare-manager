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
//   - 不覆盖已存在的其它程序：安装目录虽由我们自己创建，但 Unix 上是
//     ~/.local/bin 这种被众多工具共享的目录，cfm 这个名字完全可能已被
//     别的工具占用。因此安装前校验归属（见 installRecord），认不出来就
//     拒绝覆盖，必须由用户显式加 --force。
//   - 幂等：重复 install 覆盖自身（即升级），不报错。
package main

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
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

// installRecordName 是安装归属记录的文件名。
const installRecordName = "install.json"

// installRecord 记录「那个目标文件是本程序装的」。
//
// 只记一个路径不够：目标位置可能先被别的工具占用，也可能在我们装好之后
// 被别人替换掉。因此额外记录安装时那个文件的 SHA256——只有摘要与磁盘上
// 的现文件一致，才认为它仍然属于我们，才允许覆盖或删除。
type installRecord struct {
	Path    string `json:"path"`
	SHA256  string `json:"sha256"`
	Version string `json:"version"`
}

// installRecordPath 返回归属记录文件的路径。
func installRecordPath(stateDir string) string {
	return filepath.Join(stateDir, installRecordName)
}

// fileSHA256 计算文件内容的摘要。
func fileSHA256(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("读取文件失败：%w", err)
	}
	sum := sha256.Sum256(data)
	return fmt.Sprintf("%x", sum), nil
}

// readInstallRecord 读取归属记录；不存在或内容损坏时返回 nil。
//
// 记录损坏一律当作「无法确认归属」处理，让调用方走「拒绝操作」的分支，
// 而不是因为读不出来就当作可以随便覆盖。
func readInstallRecord(stateDir string) *installRecord {
	data, err := os.ReadFile(installRecordPath(stateDir))
	if err != nil {
		return nil
	}
	var rec installRecord
	if err := json.Unmarshal(data, &rec); err != nil {
		return nil
	}
	return &rec
}

// writeInstallRecord 写入归属记录。
func writeInstallRecord(stateDir string, rec installRecord) error {
	if err := os.MkdirAll(stateDir, 0o755); err != nil {
		return fmt.Errorf("创建状态目录失败：%w", err)
	}
	data, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return fmt.Errorf("序列化安装记录失败：%w", err)
	}
	data = append(data, '\n')
	if err := os.WriteFile(installRecordPath(stateDir), data, 0o644); err != nil {
		return fmt.Errorf("写入安装记录失败：%w", err)
	}
	return nil
}

// rememberInstall 为刚装好的文件登记归属。
func rememberInstall(stateDir, target string) error {
	sum, err := fileSHA256(target)
	if err != nil {
		return err
	}
	return writeInstallRecord(stateDir, installRecord{
		Path:    target,
		SHA256:  sum,
		Version: version,
	})
}

// ownedByUs 判断 target 是否确实由本程序安装。
//
// 返回的第二个值说明判断依据，用于在拒绝时告诉用户「为什么认不出来」。
func ownedByUs(stateDir, target string) (bool, string) {
	// 先看文件本身：用 Lstat 而不是 Stat，因为后者会跟随软链接。
	// 失效的软链接 Stat 会报「不存在」，容易被误判成「目标为空、可以直接装」，
	// 进而把一个属于别人的链接顶掉。软链接一律不认为是我们装的——
	// 本程序只安装普通文件。
	info, statErr := os.Lstat(target)
	if statErr != nil {
		return false, "目标不存在"
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return false, "目标是一个软链接，不是本程序安装的普通文件"
	}

	rec := readInstallRecord(stateDir)
	if rec == nil {
		return false, "没有找到本程序的安装记录"
	}
	if !samePath(rec.Path, target) {
		return false, fmt.Sprintf("安装记录指向的是 %s", rec.Path)
	}
	sum, err := fileSHA256(target)
	if err != nil {
		return false, fmt.Sprintf("无法读取目标文件：%v", err)
	}
	if sum != rec.SHA256 {
		return false, "目标文件内容与安装记录不一致（可能已被其它程序替换）"
	}
	return true, "与安装记录一致"
}

// runInstall 实现 `cfm install`。
func runInstall(args []string, stdout, stderr io.Writer) int {
	// --force 是覆盖已存在目标的唯一途径：默认必须能确认归属才动手，
	// 免得把别的工具放在同名位置的程序直接顶掉。
	force := false
	for _, arg := range args {
		switch arg {
		case "--force", "-f":
			force = true
		default:
			fmt.Fprintf(stderr, "用法：cloudflare-manager install [--force]\n")
			fmt.Fprintf(stderr, "  --force  覆盖已存在且无法确认归属的目标文件\n")
			return 2
		}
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

	target, err := performInstall(src, force)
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

	// PATH 里可能已经有别的 cfm（最常见的是 npm 全局安装的启动器）。
	// 终端按 PATH 顺序查找命令，先命中的那个才是用户实际敲到的；
	// 那种情况下本程序装好了却"没生效"，用户很难自己看出原因。
	if other, lookErr := exec.LookPath(installedBinaryName()); lookErr == nil && !samePath(other, target) {
		fmt.Fprintf(stderr, "\n警告：PATH 中还有一个更靠前的 %s：%s\n", installedBinaryName(), other)
		fmt.Fprintf(stderr, "输入 cfm 时会先运行它，而不是刚装好的这个。\n")
		fmt.Fprintf(stderr, "如需改用刚装好的版本，请移除上面那个（例如 npm uninstall -g cloudflare-manager-mcp），\n")
		fmt.Fprintf(stderr, "或直接使用完整路径执行：%s\n", target)
	}

	fmt.Fprintf(stdout, "\n现在可以在任意目录执行：cfm help\n")
	return 0
}

// performInstall 把 src 复制到标准目录，返回目标路径。
//
// force 为 false 时，只有能确认目标文件由本程序安装才允许覆盖——
// 安装目录是与其他工具共享的，同名文件不一定属于我们。
func performInstall(src string, force bool) (string, error) {
	dataDir, err := installDataDir()
	if err != nil {
		return "", err
	}
	stateDir, err := installStateDir()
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
		// 仍补写归属记录：早于本功能安装的旧版本没有记录，
		// 补上之后 uninstall 才能识别出这个文件属于我们。
		if err := rememberInstall(stateDir, target); err != nil {
			return "", err
		}
		return target, nil
	}

	// 目标已存在时要先确认归属，否则可能顶掉别的工具的同名程序。
	// 用 Lstat 而不是 Stat：Stat 会跟随软链接，失效链接会被看成
	// 「不存在」，从而绕过归属检查直接替换。
	if _, statErr := os.Lstat(target); statErr == nil {
		owned, why := ownedByUs(stateDir, target)
		if !owned && !force {
			return "", fmt.Errorf(
				"目标位置已存在文件，且无法确认它由本程序安装：%s\n原因：%s\n"+
					"为免覆盖其它工具，安装已中止。确认可以覆盖请加 --force 重试",
				target, why)
		}
		if !owned && force {
			// 用户已明确要求覆盖，如实记录这一点便于事后追溯
			fmt.Fprintf(os.Stderr, "警告：将覆盖无法确认归属的已存在文件：%s\n", target)
		}
	}

	if err := copyExecutable(src, target); err != nil {
		return "", err
	}
	if err := rememberInstall(stateDir, target); err != nil {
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
		// Windows 上后台服务正占用着目标 exe 时，删不掉也换不了。
		// 这个报错原文（Access is denied / being used by another process）
		// 对用户几乎没有指导意义，因此这里补一句可执行的指引。
		if isWindows() {
			return fmt.Errorf(
				"安装到目标位置失败：%w\n"+
					"目标文件可能正被后台服务占用。请先执行 cfm stop 停掉服务，\n"+
					"再用下载好的新版重新执行 install", err)
		}
		return fmt.Errorf("安装到目标位置失败：%w", err)
	}
	return nil
}

// runUninstall 实现 `cfm uninstall`。
func runUninstall(args []string, stdout, stderr io.Writer) int {
	force := false
	for _, arg := range args {
		switch arg {
		case "--force", "-f":
			force = true
		default:
			fmt.Fprintf(stderr, "用法：cloudflare-manager uninstall [--force]\n")
			fmt.Fprintf(stderr, "  --force  删除无法确认归属的目标文件\n")
			return 2
		}
	}

	dataDir, err := installDataDir()
	if err != nil {
		fmt.Fprintf(stderr, "%v\n", err)
		return 1
	}
	stateDir, err := installStateDir()
	if err != nil {
		fmt.Fprintf(stderr, "%v\n", err)
		return 1
	}

	// 测试环境一律拒绝：install 已经把「测试不产生持久副作用」作为原则，
	// uninstall 同样不能例外。Windows 上目标目录由 LOCALAPPDATA 推导，
	// 与测试用的 CF_DATA_DIR 无关，真跑下去会删掉开发机上真正安装的 cfm。
	self, _ := os.Executable()
	if isTestBinary(self) {
		fmt.Fprintf(stderr, "当前运行在测试环境中，拒绝执行卸载\n")
		return 1
	}

	target := installTargetPath(dataDir)
	// Lstat：失效的软链接 Stat 会报不存在，会被误判成「没装过」而漏删
	if _, statErr := os.Lstat(target); statErr != nil {
		fmt.Fprintf(stdout, "未安装到标准目录（%s）\n", target)
		return 0
	}

	// 自删的坑只在 Windows 上存在：正在运行的 exe 无法删除。
	// Unix 允许删除正在运行的文件（体现在进程退出前仍然有效），
	// 因此在 Unix 上不应该拦住用户——否则从安装目录执行 uninstall
	// 会永远失败，还得让用户去找原始下载文件。
	if isWindows() && samePath(self, target) {
		fmt.Fprintf(stderr, "当前正运行安装目录中的程序，无法删除自身。\n")
		fmt.Fprintf(stderr, "请改用原始下载的文件执行：cloudflare-manager uninstall\n")
		return 1
	}

	// 删除前确认归属：安装目录与其他工具共享，同名文件可能是别人的
	owned, why := ownedByUs(stateDir, target)
	if !owned && !force {
		fmt.Fprintf(stderr, "目标文件无法确认由本程序安装：%s\n", target)
		fmt.Fprintf(stderr, "原因：%s\n", why)
		fmt.Fprintf(stderr, "为免误删其它工具，卸载已中止。确认要删除请加 --force 重试\n")
		return 1
	}
	if !owned && force {
		fmt.Fprintf(stderr, "警告：将删除无法确认归属的文件：%s\n", target)
	}

	if err := os.Remove(target); err != nil {
		fmt.Fprintf(stderr, "删除失败：%v\n", err)
		return 1
	}
	// 记录一并清掉，避免下次安装时误判
	_ = os.Remove(installRecordPath(stateDir))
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
