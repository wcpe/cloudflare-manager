// Package mcp 实现 MCP（Model Context Protocol）服务端。
//
// 与 apps/mcp 的 Node 版不同，这里的传输层是 HTTP（Streamable HTTP），
// 因为 Go 版要部署在服务器上供远程访问，不能用 stdio。
//
// 多账户支持：每次 tools/call 通过 account 参数指定目标账户，
// 在单次请求内切换身份，不需要重建连接。
package mcp

import (
	"encoding/json"
	"fmt"
)

// 支持的 MCP 协议版本，按新到旧排列。
var supportedProtocols = []string{"2025-06-18", "2025-03-26", "2024-11-05"}

// jsonrpcRequest 是 JSON-RPC 2.0 请求。
type jsonrpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

// jsonrpcResponse 是 JSON-RPC 2.0 响应。
type jsonrpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// JSON-RPC 标准错误码
const (
	codeParseError     = -32700
	codeInvalidRequest = -32600
	codeMethodNotFound = -32601
	codeInvalidParams  = -32602
	codeInternalError  = -32603
)

// 工具调用的内容块，遵循 MCP 的 content 结构。
type contentBlock struct {
	Type string `json:"type"`
	Text string `json:"text,omitempty"`
}

// toolCallResult 是 tools/call 的返回值。
type toolCallResult struct {
	Content []contentBlock `json:"content"`
	IsError bool           `json:"isError,omitempty"`
}

// textResult 构造纯文本结果。
func textResult(text string) toolCallResult {
	return toolCallResult{Content: []contentBlock{{Type: "text", Text: text}}}
}

// errorResult 构造错误结果。业务错误以工具结果返回而非协议错误，
// 这样客户端可以自行纠正参数后重试，会话不会中断。
func errorResult(err error) toolCallResult {
	return toolCallResult{
		Content: []contentBlock{{Type: "text", Text: "错误：" + err.Error()}},
		IsError: true,
	}
}

// toolDefinition 是 tools/list 返回的单个工具。
type toolDefinition struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
}

// serverInfo 用于 initialize 响应。
type serverInfo struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

// capabilities 声明服务端能力。
type capabilities struct {
	Tools map[string]any `json:"tools"`
}

// initializeResult 是 initialize 的返回值。
type initializeResult struct {
	ProtocolVersion string       `json:"protocolVersion"`
	Capabilities    capabilities `json:"capabilities"`
	ServerInfo      serverInfo   `json:"serverInfo"`
}

// pickProtocol 选择双方都支持的协议版本。
func pickProtocol(requested string) string {
	for _, v := range supportedProtocols {
		if v == requested {
			return v
		}
	}
	return supportedProtocols[0]
}

// marshalContent 把任意值序列化成 JSON 字符串，用于工具结果。
func marshalContent(v any) (string, error) {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// truncate 截断过长输出并标注，避免一次列表撑爆上下文。
func truncate(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return fmt.Sprintf("%s\n\n--- 已截断 %d 个字符 ---", s[:max], len(s)-max)
}
