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
  cloudflare-manager [serve]            启动 HTTP 服务（Web 面板 + /mcp 端点），默认命令
  cloudflare-manager mcp                MCP stdio 服务（stdin/stdout 上收发 JSON-RPC）
  cloudflare-manager accounts           列出本机配置的账户（token 已脱敏）
  cloudflare-manager tunnels [account] [--save]  列出 Tunnel；只有一个账户时可省略 account
  cloudflare-manager abuse [account] [--save]    列出滥用举报；只有一个账户时可省略 account
  cloudflare-manager version            打印版本号（也可用 --version / -v）
  cloudflare-manager help               显示本说明（也可用 --help / -h）

环境变量：
  CF_WEB_ADDR       HTTP 监听地址，默认 %s
  CF_DATA_DIR       数据目录。默认是用户级应用数据目录：
                       Windows      %s
                       Linux/macOS  %s
  CF_DB_PATH        SQLite 数据库路径，覆盖 CF_DATA_DIR 推导出的默认值
  CF_MCP_TOKEN      /mcp 端点的 Bearer 令牌；为空时仅接受 Web 会话认证
  CF_READONLY       设为 1 时拒绝一切写操作（含 cf_dns_write 与 cf_request 的写方法）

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
`,
		config.DefaultAddr(),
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
