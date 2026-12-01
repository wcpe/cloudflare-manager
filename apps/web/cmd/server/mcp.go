package main

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/wcpe/cloudflare-manager/internal/accounts"
	"github.com/wcpe/cloudflare-manager/internal/cfapi"
	"github.com/wcpe/cloudflare-manager/internal/config"
	"github.com/wcpe/cloudflare-manager/internal/mcp"
)

// runMCP 以 MCP stdio 传输运行服务。
//
// 与 serve 的差别只在「不启动 HTTP、不做认证」：
// 客户端是拉起本进程的本地程序，stdin/stdout 本身就是授权边界，
// 再加一层登录既无意义也无法实现（stdio 上不能走 Cookie 握手）。
//
// 数据库用与 serve 完全相同的 accounts.Open：同一个文件、同一套迁移。
// 共用 Open 而不是另造只读入口，是因为 WAL + busy_timeout 已经把
// 「Web 服务与 MCP 客户端同时读写同一库」这件事处理掉了；
// 另开一个只读路径反而会绕过迁移，遇到老库直接报「无此列」。
func runMCP(stdin io.Reader, stdout, stderr io.Writer) int {
	cfg := config.Load()

	// stdio 模式下 stdout 是协议通道，任何非协议输出都会让客户端解析失败。
	// main 已经绑过一次，这里再绑一次是刻意的：runMCP 也可能被单独调用
	// （例如后续新增子命令）时仍需保证日志落在 stderr。
	logger := slog.New(slog.NewTextHandler(stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))
	slog.SetDefault(logger)

	store, err := accounts.Open(cfg.DBPath)
	if err != nil {
		// 打不开数据库就不能静默退化：退化成空结果会让模型以为「没有账户」，
		// 而真实原因是数据目录或权限问题。
		fmt.Fprintf(stderr, "打开账户数据库失败：%v\n（数据库路径：%s，可用 CF_DB_PATH / CF_DATA_DIR 覆盖）\n",
			err, cfg.DBPath)
		return 1
	}
	defer func() { _ = store.Close() }()

	logger.Info("MCP stdio 模式已启动", "版本", version, "数据库", cfg.DBPath)

	// 只读模式必须在这里接进 Server：stdio 模式没有 HTTP 层，
	// 但 cf_dns_write 一样的危险，守卫只能放在 MCP 服务自己身上。
	server := mcp.NewWithOptions(store, cfapi.New(), version, mcp.Options{ReadOnly: cfg.ReadOnly})
	if cfg.ReadOnly {
		logger.Info("已启用只读模式，写工具将被拒绝")
	}

	// 信号与 EOF 都算正常结束：客户端关掉管道会得到 EOF，
	// 用户按 Ctrl+C 则走信号分支。两者都不该打印错误。
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	done := make(chan error, 1)
	go func() {
		done <- mcp.ServeStdio(ctx, server, stdin, stdout)
	}()

	select {
	case err := <-done:
		if err != nil && ctx.Err() == nil {
			fmt.Fprintf(stderr, "MCP stdio 异常结束：%v\n", err)
			return 1
		}
	case <-ctx.Done():
		// ctx 取消后 ServeStdio 会自己返回（它的读取是可中断的，见 stdio.go），
		// 因此这里不必等 done——进程紧接着就要退出了。
		// 注意：即便读 goroutine 还阻塞在 stdin 上也没关系，它随进程一起消失。
	}
	return 0
}
