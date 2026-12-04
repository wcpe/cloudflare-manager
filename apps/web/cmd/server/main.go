// 单二进制入口，按子命令分发三种运行模式：
//
//	cloudflare-manager               显示帮助
//	cloudflare-manager serve         HTTP 服务（前台运行，占住当前终端）
//	cloudflare-manager start         在后台启动 HTTP 服务
//	cloudflare-manager stop          停止后台服务
//	cloudflare-manager status        查看后台服务状态
//	cloudflare-manager mcp          MCP stdio 服务，供本地客户端当子进程使用
//	cloudflare-manager accounts     列出账户
//	cloudflare-manager tunnels …    列出 Tunnel
//	cloudflare-manager abuse …      列出滥用举报
//	cloudflare-manager version      打印版本
//	cloudflare-manager help         用法说明
//
// 不引入 CLI 框架：子命令只有几个，手写 os.Args 分发更简单，
// 也避免为了一点参数解析把依赖树撑大（本项目的构建目标是零 CGO、少依赖）。
//
// 输出约定（很重要，stdio 模式靠它才能工作）：
//   - 日志一律走 stderr（slog 默认即如此）；
//   - CLI 的数据输出走 stdout，既能被管道消费，也不会污染 MCP 协议流。
package main

import (
	"io"
	"os"
)

// version 可在构建时通过 -ldflags 注入。
var version = "dev"

func main() {
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

// run 是 main 的可测版本：返回退出码而不是直接 os.Exit，
// 并把三个标准流显式传入，让 stdio 模式与 CLI 输出都能在测试里断言。
//
// 参数用 io.Reader / io.Writer 而不是 *os.File：
// 测试因此可以直接传 strings.Reader / bytes.Buffer，
// 不必再为每次断言落盘临时文件。
//
// 退出码约定：0 成功 / 1 运行期失败 / 2 用法错误。
// 区分用法错误（2）与运行失败（1）是 Unix 惯例，
// 脚本因此能判断「是我调错了」还是「环境有问题」。
func run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	// 日志默认输出锁定到 stderr。
	//
	// 必须放在任何可能写日志的操作之前：MCP stdio 模式下 stdout 是协议通道，
	// 混进一行日志就会让客户端解析失败。slog 默认本就写 stderr，
	// 这里显式设置是为了防止后续有人在别处改了默认 handler。
	lockLogToStderr(stderr)

	command := ""
	if len(args) > 0 {
		command = args[0]
	}
	// args[1:] 在 len(args)==0 时会越界 panic，因此显式保持 nil。
	var rest []string
	if len(args) > 1 {
		rest = args[1:]
	}

	// 参数校验交给各子命令自己：服务类命令要接受 --port/--bind，
	// 而 tunnels/abuse 接受位置参数，两者规则不同。
	// 这里只拦「完全不接受任何参数」的命令（version/help/mcp 等），
	// 避免把 --port 这种服务专有选项误当成合法参数放行到别处。
	if len(rest) > 0 && !acceptsAnyArgs(command) {
		printfErr(stderr, "命令 %s 不接受额外参数：%v\n\n", displayCommand(command), rest)
		printUsage(stderr)
		return 2
	}

	switch command {
	case "":
		// 无参数时打印帮助，而不是隐式启动服务。
		//
		// 早先空命令等价于 serve，直接敲 `cfm` 会在用户毫无预期的情况下
		// 占用 8787 端口并在前台阻塞；想确认用法的人反而被挂住。
		// 现在启动服务必须显式写 `serve`：多打一个词的成本，
		// 远低于「以为是看帮助、实际起了个服务」的困惑。
		printUsage(stdout)
		return 0
	case "serve":
		return runServe(rest, stdout, stderr)
	case "start":
		return runStart(rest, stdout, stderr)
	case "stop":
		return runStop(rest, stdout, stderr)
	case "status":
		return runStatus(rest, stdout, stderr)
	case "autostart":
		return runAutostart(rest, stdout, stderr)
	case "install":
		return runInstall(rest, stdout, stderr)
	case "uninstall":
		return runUninstall(rest, stdout, stderr)
	case "mcp", "stdio":
		return runMCP(stdin, stdout, stderr)
	case "accounts":
		return runAccounts(stdout, stderr)
	case "tunnels":
		return runTunnels(rest, stdout, stderr)
	case "abuse":
		return runAbuse(rest, stdout, stderr)
	case "version", "--version", "-v":
		printVersion(stdout)
		return 0
	case "help", "--help", "-h":
		printUsage(stdout)
		return 0
	default:
		// 未知命令按用法错误处理：直接跑 serve 会让人以为命令生效了，
		// 而实际上启动了一个监听端口的服务，排查起来非常费解。
		printfErr(stderr, "未知命令：%s\n\n", command)
		printUsage(stderr)
		return 2
	}
}

// acceptsAnyArgs 判断该子命令是否可能带参数。
//
// 具体参数是否合法由各子命令自行校验：
//   - tunnels / abuse：可选的位置参数（账户名）+ --save
//   - serve / start / stop / status：--port 与 --bind
//
// 只有 mcp / version / help 这类命令完全不带参数。
func acceptsAnyArgs(command string) bool {
	switch command {
	case "tunnels", "abuse", "serve", "start", "stop", "status", "autostart",
		"install", "uninstall":
		return true
	default:
		return false
	}
}

// displayCommand 把空命令显示成它的实际含义，便于错误信息可读。
func displayCommand(command string) string {
	if command == "" {
		return "(默认 help)"
	}
	return command
}
