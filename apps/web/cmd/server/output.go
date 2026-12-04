package main

import (
	"fmt"
	"io"
	"log/slog"
	"text/tabwriter"

	"github.com/wcpe/cloudflare-manager/internal/config"
)

// 版本与帮助输出，以及少量小工具。
//
// 这些内容刻意写在一个文件里：它们是「用户第一次接触这个二进制时看到的东西」，
// 集中维护才能保证 help 里列出的子命令与实际分发逻辑不脱节。

// printVersion 打印版本号。
//
// 只输出裸版本字符串（形如 v0.1.0 或 dev），便于脚本 `$(cloudflare-manager version)` 直接取用。
func printVersion(w io.Writer) {
	fmt.Fprintln(w, version)
}

// printUsage 打印用法说明。
func printUsage(w io.Writer) {
	// 路径相关的内容从 config 的实际解析结果取，而不是写死：
	// 早先这里硬编码了 %LOCALAPPDATA%，在 Linux/macOS 上是错的。
	// 解析值还需要考虑用户已设的环境变量，否则「默认值」与「当前生效值」
	// 混在一起更让人困惑，因此同时列出两者。
	cfg := config.Load()

	fmt.Fprintf(w, `cloudflare-manager — Cloudflare 多账户管理器

用法：
  cloudflare-manager start  [--port N] [--bind localhost|lan|IP]   后台启动，不占用终端
  cloudflare-manager stop   [--port N] [--bind ...]                停止后台服务
  cloudflare-manager status [--port N] [--bind ...]                查看后台状态
  cloudflare-manager autostart <enable|disable|status>             开机自启登记
  cloudflare-manager install [--force]  安装到标准目录并加入用户 PATH
  cloudflare-manager uninstall [--force] 从标准目录移除
  cloudflare-manager serve  [--port N] [--bind ...]                前台启动（日志打终端）
  cloudflare-manager mcp                MCP stdio 服务（stdin/stdout 上收发 JSON-RPC）
  cloudflare-manager accounts           列出本机配置的账户（token 已脱敏）
  cloudflare-manager tunnels [account] [--save]  列出 Tunnel；只有一个账户时可省略 account
  cloudflare-manager abuse [account] [--save]    列出滥用举报；只有一个账户时可省略 account
  cloudflare-manager version            打印版本号（也可用 --version / -v）
  cloudflare-manager help               显示本说明（也可用 --help / -h）

  不带任何参数时显示本说明。
  同一份数据目录同时只允许一个服务实例，重复 start 会被拒绝。

监听选项（start / serve）：
  --port N          监听端口，默认 8787
  --bind 值         绑定地址，决定谁能访问：
                      localhost   仅本机（默认）
                      lan         所有网卡，局域网可访问
                      IP          只监听该网卡，如 192.168.1.10
                    绑到非回环地址会暴露 Web 面板，请务必配置 HTTPS 与强密码。

开机自启（autostart）：
  enable            登记开机自启，登录时自动执行 start
  disable           取消登记
  status            查看是否已登记，并校验登记的可执行文件是否仍存在
  Windows 写当前用户的注册表 Run 项，Linux 写 ~/.config/autostart，
  macOS 写 ~/Library/LaunchAgents，均无需管理员/root 权限。
  注意：登记的是可执行文件绝对路径。通过 npm 安装时该路径位于
  npm 全局目录内，升级或切换 Node 版本后需重新执行 enable。

安装到标准目录（install / uninstall）：
  从 GitHub Release 下载的单文件二进制，建议执行一次 install：
  它会把自己复制到固定的用户级目录并接入 PATH，之后在任意位置
  都能直接敲 cfm。
    Windows  %%LOCALAPPDATA%%\cloudflare-manager\bin\cfm.exe
    Unix     ~/.local/bin/cfm
  不装也可以，直接敲完整路径运行；但那个路径一旦被挪动，
  已登记的开机自启就会失效——install 之后路径稳定，不会有这个问题。
  Windows 会自动写入用户 PATH（不需要管理员）；Unix 只做检查并
  提示需要添加的那一行，不擅自改写 shell 配置文件。
  安装时会记录归属，uninstall 只删自己装的那一个；目标位置若已有
  无法确认归属的同名文件，install / uninstall 都会中止，确认要
  覆盖或删除时加 --force。

环境变量：
  CF_WEB_ADDR       HTTP 监听地址（完整 host:port），优先于 CF_PORT/CF_BIND
  CF_PORT           监听端口，默认 %d
  CF_BIND           绑定地址，默认 %s（仅本机）；可设 lan 开放局域网
  CF_DATA_DIR       数据目录。默认是用户级应用数据目录：
                       Windows      %s
                       Linux/macOS  %s
  CF_DB_PATH        SQLite 数据库路径，覆盖 CF_DATA_DIR 推导出的默认值
  CF_MCP_TOKEN      /mcp 端点的 Bearer 令牌；为空时仅接受 Web 会话认证
  CF_READONLY       设为 1 时拒绝一切写操作（含 cf_dns_write 与 cf_request 的写方法）
  CF_LOCAL_ADDR     本机常驻服务的地址，默认 127.0.0.1:8787
  CF_LOCAL_TOKEN    本机专用令牌；留空则从数据目录的 local-token 读取或自动生成
  CF_NO_AUTOSPAWN   设为 1 时 CLI 不复用常驻服务，一律直连 Cloudflare

HTTP 代理（仅影响访问 Cloudflare API 的出站请求，不影响本地监听）：
  HTTP_PROXY        HTTP 请求的代理地址，如 http://127.0.0.1:7890
  HTTPS_PROXY       HTTPS 请求的代理地址（访问 api.cloudflare.com 走这一项）
  NO_PROXY          不走代理的主机列表，逗号分隔
                    以上均由 Go 标准库自动读取，无需额外配置开关。

当前生效的路径（受环境变量影响，可能与上面的默认值不同）：
  数据目录  %s
  数据库    %s

选项：
  --save            仅 tunnels/abuse 可用：实时查询后把该账户的最新快照写入数据库，
                    让 cf_mgr_* / cf_find_account 这些读快照的工具在不跑 serve 巡检时也有数据。

说明：
  - 日志一律写 stderr；CLI 的数据输出写 stdout，可直接管道给其他工具。
  - mcp 模式把 stdout 完全交给 JSON-RPC 协议，因此不能与管道混用日志。
  - 除 tunnels/abuse 外，其余子命令都不接受额外参数；多写参数会以用法错误退出。
  - tunnels/abuse 本就实时打 Cloudflare API（不读快照库）；--save 只追加「写库」这一步。
  - 若本机已有服务在跑，tunnels/abuse 会复用它；CLI 自身从不启动进程。
    --save 始终直连，因为要写快照库。
  - start 会把服务日志写到数据目录下的 serve.log，PID 记录在同目录的 serve.pid。
  - 只有显式执行 start 才会创建后台进程；stop 依据 serve.pid 定位并结束它。
`,
		config.DefaultPort,
		config.DefaultBindHost,
		config.DefaultDataDirForOS("windows"),
		config.DefaultDataDirForOS("unix"),
		cfg.DataDir,
		cfg.DBPath,
	)
}

// lockLogToStderr 把 slog 的默认输出锁定到指定 writer（通常是 stderr）。
//
// stdio 模式下这是硬性前提：stdout 是协议通道，混入一行日志就会让客户端
// 解析失败且很难定位。因此进入任何模式前都先执行这一步。
func lockLogToStderr(stderr io.Writer) {
	slog.SetDefault(slog.New(slog.NewTextHandler(stderr, &slog.HandlerOptions{Level: slog.LevelInfo})))
}

// printfErr 是「写往 stderr 的格式化输出」的简写，忽略写入错误。
//
// 写 stderr 失败时已无路可走（没有更可靠的通道可报告），
// 因此这里不返回错误，避免调用方为无意义的检查增加分支。
func printfErr(w io.Writer, format string, a ...any) {
	_, _ = fmt.Fprintf(w, format, a...)
}

// newTabWriter 创建统一的表格输出器。
//
// 参数固定（最小宽度 0、制表符宽 8、padding 2、空格补齐），
// 保证同一份数据从 CLI 输出时列对齐方式始终一致。
func newTabWriter(w io.Writer) *tabwriter.Writer {
	return tabwriter.NewWriter(w, 0, 8, 2, ' ', 0)
}

// flushTabWriter 刷新表格输出。
func flushTabWriter(tw *tabwriter.Writer) {
	_ = tw.Flush()
}
