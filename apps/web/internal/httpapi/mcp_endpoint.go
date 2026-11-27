// MCP over HTTP 传输层。
//
// 实现 MCP 的 Streamable HTTP 传输：客户端向单一端点 POST JSON-RPC 消息，
// 服务端以 application/json 或 text/event-stream 返回。
// 本实现采用无状态模式：不维护会话 ID，每条请求独立处理。
// 这让部署更简单（无需粘性会话），代价是失去服务端推送能力——
// 对本服务的只读查询场景没有影响。
package httpapi

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/wcpe/cloudflare-manager/internal/mcp"
)

// MCP 允许的请求体上限。工具参数不应超过此大小。
const maxMCPBody = 1 << 20 // 1 MiB

// MCP 端点路径。客户端配置此地址即可接入。
const mcpPath = "/mcp"

// ginMCP 处理 MCP 的 JSON-RPC 请求。
//
// 认证：MCP 端点复用 Web 的会话认证。若客户端无法携带 Cookie，
// 也支持通过 Authorization: Bearer <MCP_TOKEN> 访问，
// 后者由配置项单独控制，避免把 Web 会话暴露给自动化客户端。
func (s *Server) ginMCP() gin.HandlerFunc {
	return func(c *gin.Context) {
		// GET 用于探测端点是否存活，返回服务信息
		if c.Request.Method == http.MethodGet {
			c.JSON(http.StatusOK, gin.H{
				"name":        "cloudflare-multi-account-mcp",
				"version":     s.Version,
				"transport":   "streamable-http",
				"description": "POST JSON-RPC 2.0 消息至此端点",
			})
			return
		}

		if c.Request.Method != http.MethodPost {
			c.Header("Allow", "GET, POST")
			c.JSON(http.StatusMethodNotAllowed, errorBodyOf("仅支持 GET 与 POST"))
			return
		}

		// 认证：Cookie 或 Bearer token 二选一
		if !s.mcpAuthorized(c) {
			c.Header("WWW-Authenticate", `Bearer realm="mcp"`)
			c.JSON(http.StatusUnauthorized, errorBodyOf("未授权：需要有效的会话或 Bearer token"))
			return
		}

		body, err := io.ReadAll(io.LimitReader(c.Request.Body, maxMCPBody))
		if err != nil {
			c.JSON(http.StatusBadRequest, errorBodyOf("读取请求体失败"))
			return
		}
		if len(body) == 0 {
			c.JSON(http.StatusBadRequest, errorBodyOf("请求体为空"))
			return
		}

		resp := s.MCP.Handle(c.Request.Context(), body)

		// 通知类消息无需响应，按 MCP 规范返回 202
		if resp == nil {
			c.Status(http.StatusAccepted)
			return
		}

		// 客户端声明只接受 SSE 时，用事件流格式返回。
		// 这样兼容按 MCP 规范实现、只处理 text/event-stream 的客户端。
		if wantsSSE(c.Request) {
			c.Header("Content-Type", "text/event-stream")
			c.Header("Cache-Control", "no-cache")
			c.Header("Connection", "keep-alive")
			payload, marshalErr := json.Marshal(resp)
			if marshalErr != nil {
				c.JSON(http.StatusInternalServerError, errorBodyOf("序列化响应失败"))
				return
			}
			c.Status(http.StatusOK)
			_, _ = c.Writer.Write([]byte("event: message\ndata: "))
			_, _ = c.Writer.Write(payload)
			_, _ = c.Writer.Write([]byte("\n\n"))
			c.Writer.Flush()
			return
		}

		c.JSON(http.StatusOK, resp)
	}
}

// wantsSSE 判断客户端是否只接受事件流。
// MCP 规范要求客户端在 Accept 中同时列出 application/json 与 text/event-stream；
// 若只列 text/event-stream，则必须用 SSE 响应。
func wantsSSE(r *http.Request) bool {
	accept := strings.ToLower(r.Header.Get("Accept"))
	if !strings.Contains(accept, "text/event-stream") {
		return false
	}
	// 同时接受 JSON 时优先用 JSON，解析更简单
	return !strings.Contains(accept, "application/json")
}

// mcpAuthorized 校验 MCP 访问权限。
// 优先使用 Bearer token（供自动化客户端），其次复用 Web 会话 Cookie。
func (s *Server) mcpAuthorized(c *gin.Context) bool {
	// Bearer token 方式
	if s.MCPToken != "" {
		authHeader := c.Request.Header.Get("Authorization")
		if strings.HasPrefix(authHeader, "Bearer ") {
			token := strings.TrimSpace(strings.TrimPrefix(authHeader, "Bearer "))
			// 常量时间比较，避免时序侧信道
			if constantTimeEqual(token, s.MCPToken) {
				return true
			}
		}
	}

	// 复用 Web 会话
	if cookie, err := c.Request.Cookie(sessionCookie); err == nil {
		if _, ok := s.Auth.Validate(cookie.Value); ok {
			return true
		}
	}
	return false
}

// constantTimeEqual 以常量时间比较两个字符串。
// 长度不同时立即返回，但这对 token 比对可接受（长度本身不是秘密）。
func constantTimeEqual(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	var diff byte
	for i := 0; i < len(a); i++ {
		diff |= a[i] ^ b[i]
	}
	return diff == 0
}

// 确保 mcp 包被引用，避免未使用导入。
var _ = mcp.New
