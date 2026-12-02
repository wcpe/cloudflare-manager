// 服务类子命令的参数解析：--port 与 --bind。
//
// 与 tunnels/abuse 的 --save 解析分开：那两个是数据查询命令，
// 参数语义完全不同。混用一个解析器会让「--port 出现在 tunnels 里」
// 这种错误配置被静默接受。
package main

import (
	"fmt"
	"net"
	"strconv"
	"strings"

	"github.com/wcpe/cloudflare-manager/internal/config"
)

// serviceOptions 是服务类子命令可覆盖的选项。
type serviceOptions struct {
	// Port 为 0 表示未指定，沿用配置里的值
	Port int
	// BindHost 为空表示未指定，沿用配置里的值
	BindHost string
}

// serviceOptsUsage 是这两个选项的统一说明，供各命令的错误提示复用。
const serviceOptsUsage = "[--port <端口>] [--bind <localhost|lan|IP>]"

// parseServiceOptions 解析 --port / --bind。
//
// 同时支持 `--port 9000` 与 `--port=9000` 两种写法：前者是常见习惯，
// 后者在脚本里更清晰，两个都支持不会有歧义。
func parseServiceOptions(args []string) (serviceOptions, error) {
	var opts serviceOptions

	for i := 0; i < len(args); i++ {
		arg := args[i]

		// 取出可能内联的取值（--key=value 形式）
		name, inlineValue, hasInline := strings.Cut(arg, "=")

		takeValue := func() (string, error) {
			if hasInline {
				return inlineValue, nil
			}
			if i+1 >= len(args) {
				return "", fmt.Errorf("选项 %s 缺少取值", name)
			}
			i++
			return args[i], nil
		}

		switch name {
		case "--port", "-p":
			raw, err := takeValue()
			if err != nil {
				return opts, err
			}
			port, convErr := strconv.Atoi(strings.TrimSpace(raw))
			// 端口范围校验放在这里而不是交给监听时报错：
			// 「端口 70000」这种明显笔误应当立刻被指出。
			if convErr != nil || port <= 0 || port > 65535 {
				return opts, fmt.Errorf("无效端口 %q（应为 1-65535）", raw)
			}
			opts.Port = port

		case "--bind", "-b":
			raw, err := takeValue()
			if err != nil {
				return opts, err
			}
			value := strings.TrimSpace(raw)
			if value == "" {
				return opts, fmt.Errorf("选项 %s 缺少取值", name)
			}
			opts.BindHost = config.NormalizeBindHost(value)

		default:
			// 未知参数一律拒绝：静默忽略会让人以为配置生效了，
			// 例如把 --bind 拼成 --bing，结果只监听本机却以为开了局域网。
			return opts, fmt.Errorf("未知选项：%s", arg)
		}
	}

	return opts, nil
}

// applyServiceOptions 把命令行覆盖项落到配置上。
//
// 重新推导 Addr 与 LocalAddr：这两个字段由 BindHost/Port 派生，
// 只改 BindHost 而不重算它们，会出现「监听了新端口但 CLI 仍连旧端口」。
func applyServiceOptions(cfg config.Config, opts serviceOptions) config.Config {
	if opts.Port != 0 {
		cfg.Port = opts.Port
	}
	if opts.BindHost != "" {
		cfg.BindHost = opts.BindHost
	}
	cfg.Addr = joinHostPort(cfg.BindHost, cfg.Port)
	cfg.LocalAddr = joinHostPort(config.ProbeHost(cfg.BindHost), cfg.Port)
	return cfg
}

// joinHostPort 把主机与端口拼成 listen 地址。
//
// 抽出来是为了让「Addr 与 LocalAddr 必须同步重算」这件事只有一处实现：
// 两个地方各写一遍格式化，很容易只改其中一个而留下不一致。
func joinHostPort(host string, port int) string {
	return net.JoinHostPort(host, strconv.Itoa(port))
}
