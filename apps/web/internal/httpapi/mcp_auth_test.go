package httpapi

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/wcpe/cloudflare-manager/internal/auth"
)

// /mcp 端点认证的测试。
//
// 重点覆盖本机令牌（LocalToken）的安全边界：它让同机 CLI 不必配置
// CF_MCP_TOKEN 就能复用常驻服务，因此约束必须比普通令牌更严——
// 令牌匹配之外，还要求请求来自回环地址。
//
// 全部用纯内存的 httptest，不启动任何真实监听端口或子进程。

// mcpTestServer 构造一个带认证的 Server，仅用于认证判定测试。
func mcpTestServer(t *testing.T, mcpToken, localToken string) *Server {
	t.Helper()
	dir := t.TempDir()
	mgr, _, err := auth.NewManager(filepath.Join(dir, "users.json"))
	if err != nil {
		t.Fatalf("初始化认证失败：%v", err)
	}
	return &Server{
		Auth:       mgr,
		Log:        newLogger(),
		MCPToken:   mcpToken,
		LocalToken: localToken,
	}
}

// authorizeRequest 用给定 RemoteAddr 与 Authorization 头跑一次认证判定。
//
// 直接调用 mcpAuthorized 而不是发真实 HTTP 请求：本测试关心的是判定逻辑，
// 不需要经过 gin 路由、MCP 处理等无关环节。RemoteAddr 也只有在直接
// 构造请求时才能精确控制（httptest 的真实来源恒为 127.0.0.1）。
func authorizeRequest(t *testing.T, s *Server, remoteAddr, authHeader string) bool {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, mcpPath, nil)
	req.RemoteAddr = remoteAddr
	if authHeader != "" {
		req.Header.Set("Authorization", authHeader)
	}
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = req
	return s.mcpAuthorized(c)
}

// 回环地址 + 正确的本机令牌 → 放行。
// 这是 CLI 复用常驻服务的正常路径。
func TestMCPLocalTokenLoopbackAllowed(t *testing.T) {
	const localToken = "local-secret-token"
	s := mcpTestServer(t, "", localToken)

	for _, addr := range []string{"127.0.0.1:54321", "[::1]:54321"} {
		if !authorizeRequest(t, s, addr, "Bearer "+localToken) {
			t.Errorf("回环地址 %s 携带正确本机令牌应放行", addr)
		}
	}
}

// 令牌正确但来源不是回环地址 → 必须拒绝。
//
// 这是本机通道最关键的一条约束：服务默认监听 0.0.0.0，
// 若只看令牌不看来源，令牌一旦泄露就等同于远程后门。
func TestMCPLocalTokenNonLoopbackRejected(t *testing.T) {
	const localToken = "local-secret-token"
	s := mcpTestServer(t, "", localToken)

	for _, addr := range []string{"192.168.1.10:54321", "10.0.0.5:1234", "203.0.113.7:80"} {
		if authorizeRequest(t, s, addr, "Bearer "+localToken) {
			t.Errorf("非回环地址 %s 即使令牌正确也不应放行", addr)
		}
	}
}

// 回环地址但令牌错误 → 拒绝。
func TestMCPLocalTokenWrongTokenRejected(t *testing.T) {
	s := mcpTestServer(t, "", "local-secret-token")

	if authorizeRequest(t, s, "127.0.0.1:1234", "Bearer wrong-token") {
		t.Error("错误的本机令牌不应放行")
	}
}

// 未配置本机令牌时，任何 Bearer 都不应因本机令牌分支而放行。
func TestMCPLocalTokenDisabled(t *testing.T) {
	s := mcpTestServer(t, "", "")

	if authorizeRequest(t, s, "127.0.0.1:1234", "Bearer anything") {
		t.Error("未启用本机令牌时不应放行任意 Bearer")
	}
}

// MCPToken 用于外部自动化客户端，不受回环限制。
// 这条确保原有能力没有被本机令牌的改动静默削弱。
func TestMCPTokenStillWorksFromAnywhere(t *testing.T) {
	const mcpToken = "external-mcp-token"
	s := mcpTestServer(t, mcpToken, "local-secret-token")

	if !authorizeRequest(t, s, "203.0.113.7:80", "Bearer "+mcpToken) {
		t.Error("MCPToken 应允许非回环来源（外部客户端场景）")
	}
}

// 两个令牌都未配置、也没有会话 Cookie → 拒绝。
func TestMCPNoCredentialsRejected(t *testing.T) {
	s := mcpTestServer(t, "", "")

	if authorizeRequest(t, s, "127.0.0.1:1234", "") {
		t.Error("无凭据不应放行")
	}
}

// RemoteAddr 异常（无端口）时必须保守拒绝，而不是 panic 或误放行。
func TestMCPMalformedRemoteAddrRejected(t *testing.T) {
	const localToken = "local-secret-token"
	s := mcpTestServer(t, "", localToken)

	for _, addr := range []string{"", "not-an-address", "127.0.0.1"} {
		if authorizeRequest(t, s, addr, "Bearer "+localToken) {
			t.Errorf("异常 RemoteAddr %q 应保守拒绝", addr)
		}
	}
}

// GET /mcp 是存活探针，必须无需认证即可返回服务信息。
//
// CLI 靠它判断「本机是否已有服务在跑」，若它也要求认证，
// 探测就会永远失败，复用能力形同虚设。
func TestMCPGetProbeRequiresNoAuth(t *testing.T) {
	s := mcpTestServer(t, "external-token", "")

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodGet, mcpPath, nil)
	// 显式不设置 Authorization

	s.ginMCP()(c)

	if rec.Code != http.StatusOK {
		t.Fatalf("GET 探针应无需认证返回 200，实际 %d", rec.Code)
	}
	// 必须自报服务名：CLI 靠它确认「端口上跑的是不是自家服务」
	if !strings.Contains(rec.Body.String(), "cloudflare-multi-account-mcp") {
		t.Errorf("探针响应应包含服务名，实际：%s", rec.Body.String())
	}
}
