// Package mcp 实现 MCP（Model Context Protocol）服务端。
//
// 传输层与协议逻辑是分开的：本包的 Server.Handle 只负责「一条 JSON-RPC
// 消息进、一条响应出」，不关心消息从哪来。目前有两处传输实现在复用它：
//
//   - HTTP（Streamable HTTP）：见 httpapi/mcp_endpoint.go，服务端部署时用，
//     可供远程客户端访问；
//   - stdio：见本包 stdio.go，把本二进制当子进程拉起时用，天然只限本机。
//
// 早期版本认为 Go 版「要部署在服务器上，不能用 stdio」，因此只做 HTTP。
// 这个假设在单二进制模式下不再成立：同一个可执行文件既可以是服务器，
// 也可以是本地客户端的 stdio 后端，所以 stdio 传输已补齐。
//
// 多账户支持：每次 tools/call 通过 account 参数指定目标账户，
// 在单次请求内切换身份，不需要重建连接。
//
// 工具按数据来源分成两组：
//   - cf_*      直连 Cloudflare API，反映此刻真实状态
//   - cf_mgr_*  只读管理器本地 SQLite 快照，毫秒级返回，可能已过期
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
//
// 按 rune 边界截断而不是按字节：输出里有大量中文（3 字节 / 字），
// 直接切片 s[:max] 会把某个字截成半个，产生乱码。
// 这里用 []rune 转换，代价是一次额外分配，但能保证输出始终是合法 UTF-8。
// 注意 max 的语义因此变成「字符数上限」，而非字节数——对「别撑爆上下文」
// 这个目的来说，字符数反而是更贴近直觉的度量。
func truncate(s string, max int) string {
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	return fmt.Sprintf("%s\n\n--- 已截断 %d 个字符 ---", string(runes[:max]), len(runes)-max)
}
