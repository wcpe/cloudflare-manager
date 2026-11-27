package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/wcpe/cloudflare-manager/internal/accounts"
	"github.com/wcpe/cloudflare-manager/internal/cfapi"
)

// AccountStore 抽象账户读取，便于测试替换。
type AccountStore interface {
	Load() ([]accounts.Account, error)
	Path() string
}

// CloudflareAPI 抽象 Cloudflare 客户端。
type CloudflareAPI interface {
	Do(ctx context.Context, acc accounts.Account, req cfapi.Request) (json.RawMessage, *cfapi.ResultInfo, error)
	ResolveAccountID(ctx context.Context, acc accounts.Account) (string, error)
	ResolveZoneID(ctx context.Context, acc accounts.Account, zone string) (string, error)
}

// Server 是 MCP 服务的核心。
type Server struct {
	Accounts AccountStore
	CF       CloudflareAPI
	Version  string
}

// New 创建一个 MCP 服务。
func New(store AccountStore, cf CloudflareAPI, version string) *Server {
	return &Server{Accounts: store, CF: cf, Version: version}
}

// Handle 处理单条 JSON-RPC 消息，返回响应。
// 返回 nil 表示这是通知，无需响应。
func (s *Server) Handle(ctx context.Context, raw []byte) *jsonrpcResponse {
	var req jsonrpcRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		return &jsonrpcResponse{
			JSONRPC: "2.0",
			Error:   &rpcError{Code: codeParseError, Message: "JSON 解析失败"},
		}
	}

	isNotification := len(req.ID) == 0 || string(req.ID) == "null"

	switch req.Method {
	case "initialize":
		var params struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		_ = json.Unmarshal(req.Params, &params)
		return &jsonrpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: initializeResult{
				ProtocolVersion: pickProtocol(params.ProtocolVersion),
				Capabilities:    capabilities{Tools: map[string]any{"listChanged": false}},
				ServerInfo:      serverInfo{Name: "cloudflare-multi-account-mcp", Version: s.Version},
			},
		}

	case "notifications/initialized", "notifications/cancelled":
		// 通知无需响应
		return nil

	case "ping":
		if isNotification {
			return nil
		}
		return &jsonrpcResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{}}

	case "tools/list":
		return &jsonrpcResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{"tools": s.tools()}}

	case "tools/call":
		var params struct {
			Name      string         `json:"name"`
			Arguments map[string]any `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &params); err != nil {
			return &jsonrpcResponse{
				JSONRPC: "2.0",
				ID:      req.ID,
				Error:   &rpcError{Code: codeInvalidParams, Message: "参数解析失败"},
			}
		}
		result := s.callTool(ctx, params.Name, params.Arguments)
		return &jsonrpcResponse{JSONRPC: "2.0", ID: req.ID, Result: result}

	default:
		if isNotification {
			return nil
		}
		return &jsonrpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Error:   &rpcError{Code: codeMethodNotFound, Message: "未实现的方法：" + req.Method},
		}
	}
}

// callTool 分发工具调用。所有错误都转成工具级结果。
func (s *Server) callTool(ctx context.Context, name string, args map[string]any) toolCallResult {
	if args == nil {
		args = map[string]any{}
	}

	switch name {
	case "cf_accounts":
		return s.toolAccounts()
	case "cf_request":
		return s.toolRequest(ctx, args)
	case "cf_tunnels":
		return s.toolTunnels(ctx, args)
	case "cf_tunnel_config":
		return s.toolTunnelConfig(ctx, args)
	case "cf_dns_list":
		return s.toolDNSList(ctx, args)
	case "cf_abuse_reports":
		return s.toolAbuseReports(ctx, args)
	case "cf_search":
		return s.toolSearch(args)
	default:
		return errorResult(fmt.Errorf("未知工具：%s", name))
	}
}

// ─── 账户解析辅助 ────────────────────────────────────────

// argString 从参数中取字符串。
func argString(args map[string]any, key string) string {
	v, ok := args[key]
	if !ok || v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	return fmt.Sprintf("%v", v)
}

// argBool 从参数中取布尔值。
func argBool(args map[string]any, key string) bool {
	v, ok := args[key]
	if !ok || v == nil {
		return false
	}
	switch t := v.(type) {
	case bool:
		return t
	case string:
		return t == "true" || t == "1"
	}
	return false
}

// argInt 从参数中取整数。
func argInt(args map[string]any, key string, fallback int) int {
	v, ok := args[key]
	if !ok || v == nil {
		return fallback
	}
	switch t := v.(type) {
	case float64:
		return int(t)
	case int:
		return t
	}
	return fallback
}

// requireAccount 按名称或 account_id 解析账户。
// 配置了多个账户时必须显式指定，避免操作到错误账户。
func (s *Server) requireAccount(selector string) (accounts.Account, error) {
	list, err := s.Accounts.Load()
	if err != nil {
		return accounts.Account{}, fmt.Errorf("%w\n请检查数据目录与 CF_DB_PATH 环境变量", err)
	}
	if len(list) == 0 {
		return accounts.Account{}, errors.New("未配置任何账户")
	}

	names := make([]string, 0, len(list))
	for _, a := range list {
		names = append(names, a.Name)
	}

	selector = strings.TrimSpace(selector)
	if selector == "" {
		if len(list) == 1 {
			return list[0], nil
		}
		return accounts.Account{}, fmt.Errorf("配置了多个账户，请用 account 参数指定其中之一：%s", strings.Join(names, "、"))
	}

	// 在内存里匹配，避免为了「列出候选」再查一次数据库
	key := strings.ToLower(selector)
	for _, a := range list {
		if strings.ToLower(a.Name) == key {
			return a, nil
		}
	}
	for _, a := range list {
		if a.AccountID != "" && strings.ToLower(a.AccountID) == key {
			return a, nil
		}
	}
	return accounts.Account{}, fmt.Errorf("不存在账户「%s」。可用账户：%s", selector, strings.Join(names, "、"))
}
