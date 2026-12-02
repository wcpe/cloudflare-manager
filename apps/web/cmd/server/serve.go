package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/wcpe/cloudflare-manager/internal/accounts"
	"github.com/wcpe/cloudflare-manager/internal/auth"
	"github.com/wcpe/cloudflare-manager/internal/cfapi"
	"github.com/wcpe/cloudflare-manager/internal/config"
	"github.com/wcpe/cloudflare-manager/internal/httpapi"
	"github.com/wcpe/cloudflare-manager/internal/mcp"
	"github.com/wcpe/cloudflare-manager/internal/webui"
)

// runServe 启动 HTTP 服务（Web 面板 + /mcp 端点）。
//
// 这段逻辑原封不动搬自单模式时代：加载配置、打开数据库、一次性迁移、
// 初始化认证、启动后台巡检与会话清理、监听信号并优雅关闭。
// 重构只换了「谁来调用它」，行为一字未改——包括 defer 的先后顺序，
// 因为那里隐含着「先停巡检、再关数据库」的依赖关系。
func runServe(args []string, stdout, stderr io.Writer) int {
	opts, err := parseServiceOptions(args)
	if err != nil {
		fmt.Fprintf(stderr, "%v\n用法：cloudflare-manager serve %s\n", err, serviceOptsUsage)
		return 2
	}
	cfg := applyServiceOptions(config.Load(), opts)

	// 前台运行时把最终监听地址先讲清楚：用户敲了 --bind lan
	// 却以为只开本机、或反过来，都是很实际的安全隐患。
	fmt.Fprintf(stdout, "监听地址：%s\n", cfg.Addr)
	if !config.IsLoopbackBind(cfg.BindHost) {
		fmt.Fprintf(stdout, "警告：已绑定非回环地址，局域网/外网可访问；请确保已配置 HTTPS 与强密码。\n")
	}

	if err := serve(cfg, stderr); err != nil {
		slog.Error("服务启动失败", "错误", err)
		return 1
	}
	return 0
}

// serve 是 HTTP 模式的实际实现，返回错误由调用方决定退出码。
func serve(cfg config.Config, stderr io.Writer) error {
	logger := slog.New(slog.NewTextHandler(stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))
	slog.SetDefault(logger)

	// 单实例约束：同一份数据目录同时只允许一个服务。
	//
	// 拿不到锁就直接返回错误，而不是降级继续启动——
	// 两个实例会在同一份 SQLite 上互相覆盖快照，
	// 且巡检告警会重复推送，出问题后极难判断是哪个实例写的。
	release, lockErr := acquireInstanceLock(cfg.DataDir, cfg.Addr)
	if lockErr != nil {
		return lockErr
	}
	defer release()

	// 账户存储改用 SQLite，数据文件在 data/ 目录下。
	// 相比纯文本文件，它支持上百个账户、并发访问与事务回滚。
	store, err := accounts.Open(cfg.DBPath)
	if err != nil {
		return fmt.Errorf("打开账户数据库失败：%w", err)
	}
	defer func() { _ = store.Close() }()

	logger.Info("账户数据库已就绪", "路径", cfg.DBPath)

	// 旧版 accounts.json 存在且数据库为空时，自动导入一次
	if migrated, mErr := accounts.MigrateFromFile(store, cfg.LegacyAccountsFile); mErr != nil {
		logger.Warn("旧账户文件导入失败，可手动处理", "错误", mErr, "源文件", cfg.LegacyAccountsFile)
	} else if migrated.Imported > 0 {
		logger.Info("已从旧账户文件导入",
			"成功", migrated.Imported,
			"跳过重名", migrated.Skipped,
			"源文件", migrated.Source,
		)
		logger.Warn("旧文件已保留作为回滚依据，确认无误后可自行删除", "路径", migrated.Source)
	}

	authMgr, initialPassword, err := auth.NewManager(cfg.UsersFile)
	if err != nil {
		return err
	}
	if initialPassword != "" {
		// 仅首次启动打印一次，之后只能通过删除用户文件重新生成
		logger.Warn("已生成初始登录密码，请立即保存并妥善保管",
			"用户名", authMgr.Username(),
			"密码", initialPassword,
			"用户文件", cfg.UsersFile,
		)
	}

	if cfg.ReadOnly {
		logger.Info("已启用只读模式，所有写操作将被拒绝")
	}
	if !webui.Available() {
		logger.Warn("未检测到前端产物，请先执行 pnpm build:ui；否则页面将返回 503")
	}

	// Cloudflare 客户端在 Web 与 MCP 之间共用，zone/account 缓存因此也能共享
	cfClient := cfapi.New()

	// 本机 CLI 复用的专用令牌。
	//
	// 自动生成并落在数据目录，目的是让 `cfm tunnels` 这类命令能直接复用
	// 这个常驻服务，而不必要求用户先去配一个 CF_MCP_TOKEN。
	// 生成失败不阻断启动：Web 面板与 MCP 端点照常工作，
	// 只是 CLI 会退回直连模式（稍慢，但功能完整）。
	localToken, tokenErr := config.LoadOrCreateLocalToken(cfg.DataDir)
	if tokenErr != nil {
		logger.Warn("本机令牌不可用，CLI 将退回直连模式",
			"错误", tokenErr,
			"数据目录", cfg.DataDir,
		)
		localToken = ""
	} else if localToken != "" {
		logger.Info("本机 CLI 通道已启用", "令牌文件", config.LocalTokenPath(cfg.DataDir))
	}

	srv := &httpapi.Server{
		Store:      store,
		CF:         cfClient,
		Auth:       authMgr,
		Log:        logger,
		TrustProxy: cfg.TrustProxy,
		Version:    version,
		// 内建 MCP 服务：与 Web 界面共用同一份账户存储和 API 客户端，
		// 通过 /mcp 端点对外提供，支持按 account 参数切换账户。
		// 只读模式一并传入：/mcp 端点暴露的写工具必须与 Web 写接口保持同一套约束。
		MCP:        mcp.NewWithOptions(store, cfClient, version, mcp.Options{ReadOnly: cfg.ReadOnly}),
		MCPToken:   cfg.MCPToken,
		LocalToken: localToken,
	}

	if cfg.MCPToken == "" {
		logger.Info("MCP 端点已启用，仅接受 Web 会话认证",
			"路径", "/mcp",
			"说明", "如需自动化客户端访问，请设置 CF_MCP_TOKEN")
	} else {
		logger.Info("MCP 端点已启用，支持 Bearer token 认证", "路径", "/mcp")
	}

	httpServer := &http.Server{
		Addr:              cfg.Addr,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	// 后台定期清理过期会话，避免内存随运行时间增长
	stopCleanup := startSessionCleanup(authMgr, logger)
	defer stopCleanup()

	// 后台巡检：定期检查举报与 Tunnel 状态变化，产出告警供前端通知中心展示。
	// 巡检只读，不创建/修改/删除任何 Cloudflare 资源。
	alertCtx, stopAlerts := context.WithCancel(context.Background())
	defer stopAlerts()
	stopInspector := srv.StartAlertInspector(alertCtx)
	defer stopInspector()
	// 间隔从常量读，不写死：曾经这里硬编码「1 分钟」，
	// 调整巡检周期后日志仍显示旧值，会让人误判巡检是否生效。
	logger.Info("后台巡检已启动",
		"间隔", httpapi.AlertInterval().String(),
		"说明", "举报审核以天计，故周期较长；需要即时结果请用「立即巡检」")

	// 监听中断信号，收到后优雅关闭
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	errCh := make(chan error, 1)
	go func() {
		logger.Info("服务已启动", "地址", cfg.Addr, "版本", version)
		// 绑到非回环地址意味着服务对整个网络开放。本服务代管多个账户的
		// Cloudflare token，且默认不启用 HTTPS，必须在日志里讲清楚风险，
		// 否则用户很容易在不知情的情况下把 token 管理面暴露到局域网。
		if !config.IsLoopbackBind(cfg.BindHost) {
			logger.Warn("服务监听在非回环地址，局域网/外网均可访问",
				"绑定", cfg.BindHost,
				"提示", "请确保已配置 HTTPS 与强密码；仅本机使用请设 --bind localhost")
		}
		if err := httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()

	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
		logger.Info("收到退出信号，正在关闭服务")
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return httpServer.Shutdown(shutdownCtx)
}

// startSessionCleanup 启动一个后台协程定期清理过期会话，返回停止函数。
func startSessionCleanup(mgr *auth.Manager, logger *slog.Logger) func() {
	ticker := time.NewTicker(10 * time.Minute)
	done := make(chan struct{})

	go func() {
		for {
			select {
			case <-ticker.C:
				if n := mgr.CleanupExpired(); n > 0 {
					logger.Info("已清理过期会话", "数量", n)
				}
			case <-done:
				ticker.Stop()
				return
			}
		}
	}()

	return func() { close(done) }
}
