// Package httpapi 提供 HTTP 路由、中间件与各只读端点。
package httpapi

import (
	"context"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/wcpe/cloudflare-manager/internal/auth"
	"github.com/wcpe/cloudflare-manager/internal/mcp"
)

// 会话 Cookie 名称。
const sessionCookie = "cfmc_session"

// Server 持有各依赖，并提供 gin.Engine。
type Server struct {
	// Store 是账户存储，支持读写。
	Store      Store
	CF         CloudflareAPI
	Auth       *auth.Manager
	Log        *slog.Logger
	TrustProxy bool
	Version    string

	// MCP 是内建的 MCP 服务，通过 /mcp 端点对外提供。
	MCP *mcp.Server
	// MCPToken 是 MCP 端点的 Bearer 访问令牌。
	// 为空时只允许通过 Web 会话访问。
	MCPToken string

	// LocalToken 是本机 CLI 专用的 Bearer 令牌。
	// 与 MCPToken 并用但约束更严：除令牌匹配外，还要求请求来自回环地址。
	// 为空表示不启用本机通道（所有请求按原有规则校验）。
	LocalToken string

	// Alerts 是后台巡检告警中心。零值时自动初始化，调用方无需显式赋值。
	// 巡检本身由 StartAlertInspector 启动，未启动时该字段仍可读取（返回空列表）。
	Alerts *alertCenter

	// static 是初始化时构建一次的静态资源处理器，
	// 避免每次未匹配请求都重建 FileServer。
	static gin.HandlerFunc

	// alertInit 保证 Alerts 只被惰性初始化一次，
	// 避免并发首次访问时各建一个实例（见 alertHub）。
	alertInit sync.Once

	// mail 是邮件通知的运行状态（日限计数等）。
	// 只放内存：日限是短期防刷屏保护，重启清零可接受。
	// 用互斥锁保护，因为巡检协程与手工巡检都会写它。
	mailMu sync.Mutex
	mail   mailState
}

// alertHub 惰性返回告警中心，保证零值 Server 也能工作（测试里常见）。
//
// 需要加锁：巡检协程、告警接口、首次基线采集可能同时首次访问，
// 不加锁会各建一个实例，其中一个的告警直接丢掉。
func (s *Server) alertHub() *alertCenter {
	s.alertInit.Do(func() {
		if s.Alerts == nil {
			s.Alerts = newAlertCenter()
		}
	})
	return s.Alerts
}

// StartAlertInspector 启动后台巡检协程，返回停止函数。
//
// 巡检只读取 Cloudflare 数据，不写任何资源。它先做一次同步基线采集，
// 这样用户打开页面时看到的告警列表就是有意义的（而不是空 + 稍后才冒出来）。
func (s *Server) StartAlertInspector(ctx context.Context) func() {
	hub := s.alertHub()
	hub.setRunning(true)

	// 首次基线同步采集一次。用超时保护，避免启动被 Cloudflare 的慢响应拖住。
	baselineCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
	go func() {
		defer cancel()
		s.inspectOnce(baselineCtx)
	}()

	done := make(chan struct{})
	go func() {
		ticker := time.NewTicker(alertInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				s.inspectOnce(ctx)
			case <-done:
				return
			case <-ctx.Done():
				return
			}
		}
	}()

	return func() {
		close(done)
		hub.setRunning(false)
	}
}

// Handler 组装完整的中间件链与路由，返回标准 http.Handler。
func (s *Server) Handler() http.Handler {
	// Gin 默认会打印自己的调试日志，这里关掉，统一走 slog
	gin.SetMode(gin.ReleaseMode)
	engine := gin.New()

	// 替换 gin 的默认信任代理设置，改为受 TrustProxy 控制。
	// 若不加限制地信任 X-Forwarded-For，攻击者可伪造该头绕过登录限流。
	if s.TrustProxy {
		_ = engine.SetTrustedProxies(nil) // nil 表示信任所有来源，由其自行解析
	} else {
		_ = engine.SetTrustedProxies([]string{})
	}

	engine.Use(s.ginSecurityHeaders())
	engine.Use(s.ginRequestLog())

	api := engine.Group("/api")
	{
		api.POST("/login", s.ginAdapt(s.handleLogin))
		api.POST("/logout", s.ginAdapt(s.handleLogout))

		// 需要登录的分组
		authed := api.Group("", s.ginRequireAuth())
		{
			authed.GET("/me", s.ginAdapt(s.handleMe))
			// 设置页数据：数据库路径、限流状态、版本与数据规模。
			// 这些信息不随账户变化，只在用户主动打开设置页时才需要。
			authed.GET("/settings", s.ginAdapt(s.handleSettings))
			// 邮件通知配置。读取时不返回密码明文，只给 hasPassword 标记。
			authed.GET("/mail-settings", s.ginAdapt(s.handleGetMailSettings))
			authed.PUT("/mail-settings", s.ginAdapt(s.handleSaveMailSettings))
			// 用当前配置发一封测试邮件，便于调试授权码与端口。
			authed.POST("/mail-settings/test", s.ginAdapt(s.handleTestMail))
			authed.GET("/accounts", s.ginAdapt(s.handleAccounts))
			// 侧边栏摘要：并行汇总每个账户的邮箱、域名、Tunnel、举报与时间戳。
			// 会为每个账户打多次 Cloudflare API，前端必须配合缓存使用。
			authed.GET("/accounts/summaries", s.ginAdapt(s.handleAccountSummaries))
			// 主动清空服务端缓存，让下一次请求重新拉取 Cloudflare。
			// 不带 account 参数清全部，带 ?account=名称 只清该账户。
			authed.POST("/refresh", s.ginAdapt(s.handleRefresh))
			// 跨账户全局搜索：域名、DNS 记录、Tunnel 三类资源。
			authed.GET("/search", s.ginAdapt(s.handleGlobalSearch))
			authed.GET("/accounts/:name/zones", s.ginAdapt(s.handleZones))
			authed.GET("/accounts/:name/dns", s.ginAdapt(s.handleDNS))
			authed.GET("/accounts/:name/tunnels", s.ginAdapt(s.handleTunnels))
			authed.GET("/accounts/:name/tunnels/:id/config", s.ginAdapt(s.handleTunnelConfig))
			authed.GET("/accounts/:name/abuse-reports", s.ginAdapt(s.handleAbuseReports))
			// 后台巡检告警。?since=上次最大 id，只取增量。
			authed.GET("/alerts", s.ginAdapt(s.handleAlerts))
			// 举报通告流：跨账户汇总，数据来自持久化快照（不打 Cloudflare）。
			// 首页用它一眼看清「有没有被投诉」。
			authed.GET("/abuse-feed", s.ginAdapt(s.handleAbuseFeed))
			// 立即巡检全部账户。与后台巡检互斥，已有巡检时返回 409。
			authed.POST("/inspect", s.ginAdapt(s.handleInspectNow))
			// 账户身份信息（邮箱、用户名）自动拉取。
			// cfat_ token 无法访问 /user，实际是从 /accounts/{id} 的 name 解析。
			authed.POST("/accounts/fetch-identities", s.ginAdapt(s.handleFetchAllIdentities))
			authed.POST("/accounts/:name/fetch-identity", s.ginAdapt(s.handleFetchIdentity))
			// 读取账户的控制台登录密码明文。
			// 单独接口而不是塞进列表：便于审计，也避免明文随列表四处流动。
			authed.GET("/accounts/:name/login-credential", s.ginAdapt(s.handleLoginCredential))
			// 账户分组与拖拽排序。分组让侧边栏在账户变多后仍能快速定位。
			authed.GET("/groups", s.ginAdapt(s.handleListGroups))
			authed.POST("/groups", s.ginAdapt(s.handleCreateGroup))
			authed.PATCH("/groups/:id", s.ginAdapt(s.handleUpdateGroup))
			authed.DELETE("/groups/:id", s.ginAdapt(s.handleDeleteGroup))
			// 批量保存拖拽结果：一次性提交多条，避免逐条写产生重复位置
			authed.POST("/accounts/reorder", s.ginAdapt(s.handleReorderAccounts))
			// R2 的 S3 兼容凭据。与账户 token 是两套独立凭据，单独表存储。
			authed.GET("/r2-credentials", s.ginAdapt(s.handleListR2))
			authed.PUT("/r2-credentials/:accountId", s.ginAdapt(s.handleUpsertR2))
			authed.DELETE("/r2-credentials/:accountId", s.ginAdapt(s.handleDeleteR2))
			// R2 存储桶浏览。账户未开通 R2 时返回 enabled=false 而非报错。
			authed.GET("/accounts/:name/r2/buckets", s.ginAdapt(s.handleR2Buckets))
			// 快照历史与对比。history 返回每次抓取，diff 给出最新一条与上一条的差异。
			authed.GET("/accounts/:name/snapshot-history", s.ginAdapt(s.handleSnapshotHistory))
			authed.GET("/snapshot-diffs", s.ginAdapt(s.handleAllSnapshotDiffs))
			// Workers 脚本与路由。
			authed.GET("/accounts/:name/workers/scripts", s.ginAdapt(s.handleWorkerScripts))

			// DNS 记录写操作。zone 通过查询参数指定，记录 ID 走路径参数。
			authed.POST("/accounts/:name/dns", s.ginAdapt(s.handleDNSCreate))
			authed.PATCH("/accounts/:name/dns/:id", s.ginAdapt(s.handleDNSUpdate))
			authed.DELETE("/accounts/:name/dns/:id", s.ginAdapt(s.handleDNSDelete))
			// DNS 批量删除。逐条执行并逐条回报，删到一半失败也能知道现状。
			authed.POST("/accounts/:name/dns/bulk-delete", s.ginAdapt(s.handleDNSBulkDelete))

			// 域名流量趋势。账户级 token 不支持 /analytics/dashboard，
			// 内部改用 GraphQL，两种 token 都可用。
			authed.GET("/accounts/:name/analytics", s.ginAdapt(s.handleZoneAnalytics))

			// Tunnel 配置写操作。只对 config_src=cloudflare 的 Tunnel 生效。
			authed.PUT("/accounts/:name/tunnels/:id/config", s.ginAdapt(s.handleTunnelConfigUpdate))

			// 举报处置明细（Cloudflare 的 mitigations 子资源）。
			authed.GET("/accounts/:name/abuse-reports/:id/mitigations", s.ginAdapt(s.handleAbuseMitigation))
			// 单条举报详情：举报理由、涉及作品、被举报 URL 只在详情接口里有，
			// 列表接口不返回这些字段。
			authed.GET("/accounts/:name/abuse-reports/:id", s.ginAdapt(s.handleAbuseReportDetail))
			// 针对处置发起复议（removed / misclassified），或提交 DMCA 反通知。
			authed.POST("/accounts/:name/abuse-reports/:id/mitigations/appeal", s.ginAdapt(s.handleAbuseAppeal))

			// Tunnel 生命周期。create 产出的 Tunnel 需要再用 /token 拿连接 token，
			// 在目标机器上跑 cloudflared 才能建立连接。
			authed.POST("/accounts/:name/tunnels", s.ginAdapt(s.handleTunnelCreate))
			authed.GET("/accounts/:name/tunnels/:id/token", s.ginAdapt(s.handleTunnelToken))
			// 删除会真实中断服务，默认拒绝有活跃连接的 Tunnel；force=true 才能强制删除。
			authed.DELETE("/accounts/:name/tunnels/:id", s.ginAdapt(s.handleTunnelDelete))

			// 账户写操作。全部要求登录，且只处理本地数据库中的账户记录，
			// 不触碰 Cloudflare 侧的资源配置。
			authed.POST("/accounts", s.ginAdapt(s.handleCreateAccount))
			authed.PATCH("/accounts/:name", s.ginAdapt(s.handleUpdateAccount))
			authed.DELETE("/accounts/:name", s.ginAdapt(s.handleDeleteAccount))
			// token 校验不落盘，用于添加账户前先验证
			authed.POST("/accounts/verify-token", s.ginAdapt(s.handleVerifyToken))
			// 批量导入。逐条处理并回报每条结果，不因单条失败而全部回滚。
			authed.POST("/accounts/import", s.ginAdapt(s.handleBulkImportAccounts))
			// 导出账户列表。默认脱敏 token，?include_tokens=true 才给明文。
			authed.GET("/accounts/export", s.ginAdapt(s.handleExportAccounts))
			// 单个账户的可复制文本，供前端「复制账户信息」使用。
			authed.GET("/accounts/:name/copy-text", s.ginAdapt(s.handleCopyAccountText))
		}
	}

	// MCP 端点。独立于 /api 分组，自带认证逻辑：
	// 既能复用 Web 会话 Cookie，也支持 Bearer token 供自动化客户端使用。
	engine.Any(mcpPath, s.ginMCP())

	// 未匹配的路径交给 NoRoute 统一处理，区分 API 与前端资源。
	// 不能在 /api 下注册 catch-all：Gin 的路由树不允许
	// '*any' 与已存在的 'accounts' 等固定段共存。
	s.static = s.ginStatic()
	engine.NoRoute(s.ginNotFound())

	return engine
}

// ginNotFound 处理所有未匹配的路径。
// API 路径返回结构化错误，其余交由前端路由处理。
func (s *Server) ginNotFound() gin.HandlerFunc {
	return func(c *gin.Context) {
		p := c.Request.URL.Path
		if !strings.HasPrefix(p, "/api/") {
			// 非 API 请求走静态资源 / SPA 回退
			s.static(c)
			return
		}
		if knownAPIPath(p) && c.Request.Method != http.MethodGet && c.Request.Method != http.MethodHead {
			c.JSON(http.StatusMethodNotAllowed, errorBodyOf("该接口仅支持只读访问"))
			return
		}
		c.JSON(http.StatusNotFound, errorBodyOf("接口不存在"))
	}
}

// ginAdapt 把标准的 http.HandlerFunc 适配成 gin.HandlerFunc。
// 现有处理器均为 net/http 签名，用适配层可以完全不动它们，
// 也保留了它们各自独立的单元测试能力。
func (s *Server) ginAdapt(h http.HandlerFunc) gin.HandlerFunc {
	return func(c *gin.Context) {
		// 把 gin 的路径参数转成 r.PathValue 可读，
		// 处理器里用的是 r.PathValue("name")，不应改动它们。
		// 注意不要写进 URL.Query()：那会和真实的查询参数混淆。
		for _, p := range c.Params {
			c.Request.SetPathValue(p.Key, p.Value)
		}
		h(c.Writer, c.Request)
	}
}

// ginSecurityHeaders 附加安全响应头并禁止缓存 API 响应。
func (s *Server) ginSecurityHeaders() gin.HandlerFunc {
	return func(c *gin.Context) {
		h := c.Writer.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Content-Security-Policy",
			"default-src 'self'; img-src 'self' data:; style-src 'self' 'unsafe-inline'; script-src 'self'")
		if strings.HasPrefix(c.Request.URL.Path, "/api/") {
			h.Set("Cache-Control", "no-store")
		}
		c.Next()
	}
}

// ginRequestLog 记录请求日志，但绝不记录 Authorization 或 Cookie 内容。
func (s *Server) ginRequestLog() gin.HandlerFunc {
	return func(c *gin.Context) {
		start := time.Now()
		c.Next()

		if s.Log != nil {
			s.Log.Info("请求",
				"method", c.Request.Method,
				"path", c.Request.URL.Path,
				"status", c.Writer.Status(),
				"耗时", time.Since(start).Round(time.Millisecond).String(),
				"来源", s.clientIP(c.Request),
			)
		}
	}
}

// ginRequireAuth 校验会话 Cookie，未登录返回 401。
func (s *Server) ginRequireAuth() gin.HandlerFunc {
	return func(c *gin.Context) {
		cookie, err := c.Request.Cookie(sessionCookie)
		if err != nil {
			c.AbortWithStatusJSON(http.StatusUnauthorized, errorBodyOf("请先登录"))
			return
		}
		if _, ok := s.Auth.Validate(cookie.Value); !ok {
			c.AbortWithStatusJSON(http.StatusUnauthorized, errorBodyOf("会话已失效，请重新登录"))
			return
		}
		c.Next()
	}
}

// clientIP 返回客户端 IP。仅在显式信任代理时才读取 X-Forwarded-For。
func (s *Server) clientIP(r *http.Request) string {
	if s.TrustProxy {
		if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
			if first, _, ok := strings.Cut(xff, ","); ok {
				return strings.TrimSpace(first)
			}
			return strings.TrimSpace(xff)
		}
	}
	host := r.RemoteAddr
	if i := strings.LastIndex(host, ":"); i > 0 {
		host = host[:i]
	}
	return strings.Trim(host, "[]")
}

// knownAPIPath 报告某个路径是否对应已注册的接口。
// 用于在方法确实不被支持时返回 405 而不是 404。
//
// 注意：这里只判断「路径存在」，不判断方法是否被允许。
// 真正的允许方法由 Gin 路由表决定，未匹配到路由才会走到这里，
// 因此能到这里说明该方法确实没被注册。
func knownAPIPath(p string) bool {
	known := []string{
		"/api/me",
		"/api/accounts",
		"/api/accounts/verify-token",
		"/api/login",
		"/api/logout",
	}
	if contains(known, p) {
		return true
	}
	segs := strings.Split(strings.Trim(p, "/"), "/")
	if len(segs) < 3 || segs[0] != "api" || segs[1] != "accounts" {
		return false
	}
	// /api/accounts/{name} —— 支持 GET(隐含)、PATCH、DELETE
	if len(segs) == 3 {
		return true
	}
	// /api/accounts/{name}/{子资源}
	switch segs[3] {
	case "zones", "dns", "tunnels", "abuse-reports":
		return true
	}
	return false
}
