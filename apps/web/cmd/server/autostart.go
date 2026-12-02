// 开机自启登记。
//
// 参考 Vantaloom 的做法：它由 Inno Setup 安装器在
// `{userstartup}`（用户启动文件夹）放一个指向 `ctl start` 的快捷方式，
// 并加 `Flags: runhidden`。这里没有安装器，因此分平台用系统原生的
// 自启机制实现同等效果，且**都不需要管理员权限**：
//
//   - Windows：写入 HKCU\Software\Microsoft\Windows\CurrentVersion\Run
//     比启动文件夹更直接：无需创建 .lnk（那要 COM），也不用处理
//     中文路径在快捷方式里的引号问题。HKCU 是当前用户范围，不碰机器级配置。
//   - Linux：写 ~/.config/autostart/*.desktop（XDG 标准，各桌面环境通用）
//   - macOS：写 ~/Library/LaunchAgents/*.plist（用户级 LaunchAgent）
//
// 统一用「登记一条启动命令」的语义，命令固定是 `<自身> start`，
// 因此开机后会由已经实现的 start 负责实际的后台拉起与单实例检查。
package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/wcpe/cloudflare-manager/internal/config"
)

// autostartName 是自启条目的标识名。
//
// 三平台共用同一名字，便于用户按名称查找与手动清理。
const autostartName = "cloudflare-manager"

// errAutostartUnsupported 表示当前平台未实现自启登记。
var errAutostartUnsupported = errors.New("当前平台暂不支持自启登记")

// autostartCommand 返回开机时执行的完整命令。
//
// 用 os.Executable 而不是 os.Args[0]：后者可能是相对路径或经 shell 解析过
// 的简写，写进注册表后开机语境下往往找不到。
func autostartCommand() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("无法定位自身可执行文件：%w", err)
	}
	return quoteIfNeeded(exe) + " start", nil
}

// quoteIfNeeded 在路径含空格时加引号。
//
// 不加引号会把 "C:\Program Files\..." 拆成两段，开机时直接失败。
func quoteIfNeeded(path string) string {
	if strings.ContainsAny(path, " \t") && !strings.HasPrefix(path, "\"") {
		return `"` + path + `"`
	}
	return path
}

// exePathFromCommand 从登记的命令里取出可执行文件路径。
//
// 命令形如 `"C:\Program Files\app.exe" start` 或 `/opt/app start`。
// 返回空串表示无法解析（例如命令为空或格式异常），
// 调用方据此跳过校验而不是报错——解析不出来不等于登记有问题。
func exePathFromCommand(command string) string {
	command = strings.TrimSpace(command)
	if command == "" {
		return ""
	}
	// 带引号：取第一对引号内的内容
	if strings.HasPrefix(command, `"`) {
		if end := strings.Index(command[1:], `"`); end >= 0 {
			return command[1 : end+1]
		}
		return ""
	}
	// 不带引号：取第一个空白之前的部分
	if idx := strings.IndexAny(command, " \t"); idx > 0 {
		return command[:idx]
	}
	return command
}

// autostartPathState 描述登记项里那条可执行文件路径的当前状态。
type autostartPathState struct {
	// Exe 是解析出的可执行文件路径，空表示无法解析
	Exe string
	// Exists 表示该路径当前是否存在
	Exists bool
	// Resolvable 表示路径已成功解析（与 Exists 区分：解析失败不算失效）
	Resolvable bool
}

// inspectAutostartPath 检查登记的命令是否仍然可用。
//
// 为什么需要这个检查：自启登记的是「当时那个可执行文件的绝对路径」。
// 通过 npm 安装时，该路径位于 npm 全局目录下的平台包里，
// 会因为 npm update / uninstall、Node 版本切换而失效。
// 失效后开机自启会**静默失败**——用户只会觉得「自启莫名其妙不管用了」，
// 没有任何线索。因此这里主动检出并把话说明白。
func inspectAutostartPath(command string) autostartPathState {
	exe := exePathFromCommand(command)
	if exe == "" {
		return autostartPathState{}
	}
	_, statErr := os.Stat(exe)
	return autostartPathState{
		Exe:        exe,
		Exists:     statErr == nil,
		Resolvable: true,
	}
}

// runAutostart 实现 `cfm autostart enable|disable|status`。
func runAutostart(args []string, stdout, stderr io.Writer) int {
	if len(args) != 1 {
		fmt.Fprintf(stderr, "用法：cloudflare-manager autostart <enable|disable|status>\n")
		return 2
	}

	action := strings.ToLower(strings.TrimSpace(args[0]))
	switch action {
	case "status":
		enabled, detail, err := autostartStatus()
		if err != nil {
			fmt.Fprintf(stderr, "查询失败：%v\n", err)
			return 1
		}
		if !enabled {
			fmt.Fprintln(stdout, "未启用开机自启")
			if detail != "" {
				fmt.Fprintf(stdout, "  %s\n", detail)
			}
			return 0
		}

		fmt.Fprintf(stdout, "已启用开机自启\n  命令：%s\n", detail)

		// 路径有效性检查：登记的是绝对路径，而通过 npm 安装时该路径位于
		// npm 全局目录里，会随 npm 升级/卸载或 Node 版本切换而失效。
		// 不检查的话表现是「开机没起来但没有任何报错」，极难排查。
		state := inspectAutostartPath(detail)
		if state.Resolvable && !state.Exists {
			fmt.Fprintf(stdout, "\n⚠ 登记已失效：可执行文件已不存在\n    缺失路径：%s\n", state.Exe)
			fmt.Fprintf(stdout, "  常见原因：重装/升级过 npm 包，或切换了 Node 版本\n")
			fmt.Fprintf(stdout, "  处理：重新执行 cloudflare-manager autostart enable\n")
			// 失效属于需要用户处理的问题，用非零退出码让脚本也能察觉
			return 1
		}
		if state.Resolvable {
			fmt.Fprintf(stdout, "  路径检查：可执行文件存在\n")
		}
		return 0

	case "enable":
		cmd, err := autostartCommand()
		if err != nil {
			fmt.Fprintf(stderr, "%v\n", err)
			return 1
		}
		if err := autostartEnable(cmd); err != nil {
			fmt.Fprintf(stderr, "启用自启失败：%v\n", err)
			return 1
		}
		fmt.Fprintf(stdout, "已启用开机自启\n  命令：%s\n", cmd)
		// 提示服务本身也要在跑：自启只负责开机拉起，
		// 与「现在是否在跑」是两件事，避免用户以为启用后立刻就生效。
		fmt.Fprintf(stdout, "  说明：下次登录时自动执行 start；当前实例可用 status 查看\n")
		return 0

	case "disable":
		removed, err := autostartDisable()
		if err != nil {
			fmt.Fprintf(stderr, "关闭自启失败：%v\n", err)
			return 1
		}
		if removed {
			fmt.Fprintln(stdout, "已关闭开机自启")
		} else {
			fmt.Fprintln(stdout, "开机自启本来就未启用")
		}
		return 0

	default:
		fmt.Fprintf(stderr, "未知操作：%s\n用法：cloudflare-manager autostart <enable|disable|status>\n", action)
		return 2
	}
}

// autostartDataDir 返回用于定位自启文件的目录（macOS/Linux 需要）。
//
// 直接用用户主目录下的固定位置，不跟随 CF_DATA_DIR：
// 自启是「用户级」概念，换个数据目录不该让开机行为跟着变。
func userHome() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("无法定位用户主目录：%w", err)
	}
	return home, nil
}

// 确保 config 包被引用：数据目录相关的语义在 config 里，
// 这里保留导入以便后续把自启文件路径也纳入配置体系。
var _ = config.DefaultPort
