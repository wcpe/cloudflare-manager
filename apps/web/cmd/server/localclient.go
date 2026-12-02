// 本机常驻服务复用：探测是否已在运行、经 /mcp 调工具。
//
// 动机：每次执行 `cfm tunnels` 都要重新加载数据库、新建 Cloudflare 客户端、
// 再打一次 API。若本机已有 serve 在跑，这些工作本可以复用。
//
// 设计原则（重要）：**复用是优化，不是依赖，也绝不启动进程**。
// 任何一步失败都必须安静回退到原有的进程内直连实现，让命令照常工作。
// 因此本文件的函数全部返回 ok 布尔值而不是致命错误。
//
// 曾经这里会在探测失败时自动拉起一个 serve，但那造成过严重事故：
// 拉起用 os.Executable()，在测试宿主里它就是测试二进制本身，而 Go 测试
// 进程会忽略未知位置参数并继续跑全部用例，于是每个副本又去拉起下一个副本，
// 递归自我复制并每次弹出控制台窗口。已彻底移除该能力——需要常驻服务时
// 由用户显式执行 `cfm serve`，CLI 只复用"已经在跑"的那一个。
//
// 安全边界：本机令牌 + 强制回环来源校验（见 httpapi.isLoopbackRequest）。
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// 本机服务探测与调用的时间参数。
const (
	// localProbeTimeout 是单次探测的超时。本机回环连接应当极快，
	// 超时设得短才能让「没有服务」这一情况迅速得出结论。
	localProbeTimeout = 800 * time.Millisecond

	// localCallTimeout 是单次工具调用的超时。与 cfapi 的默认超时同量级。
	localCallTimeout = 60 * time.Second
)

// localEndpoint 返回本机服务的 /mcp 地址。
func localEndpoint(addr string) string {
	return "http://" + addr + "/mcp"
}

// probeLocal 检查本机服务是否存活。
//
// 用 GET /mcp：该端点对 GET 返回服务信息 JSON，是最轻量的存活探针
// （不需要认证，也不触发任何 Cloudflare 请求）。
func probeLocal(ctx context.Context, addr string) bool {
	reqCtx, cancel := context.WithTimeout(ctx, localProbeTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, localEndpoint(addr), nil)
	if err != nil {
		return false
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return false
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return false
	}

	// 只认自家服务：端口可能被别的程序占用。
	// 解析失败就当作不是本服务，避免误连到无关进程。
	var info struct {
		Name string `json:"name"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&info); err != nil {
		return false
	}
	return info.Name == mcpServerName
}

// mcpServerName 是本服务在 /mcp GET 响应里自报的名字，
// 必须与 httpapi.mcp_endpoint 中的取值一致。
const mcpServerName = "cloudflare-multi-account-mcp"

// callLocalTool 经本机服务的 /mcp 端点调用一个工具，返回其文本结果。
//
// 走标准 MCP JSON-RPC：这样 CLI 复用的就是 MCP 客户端完全相同的那条路径，
// 不必为 CLI 单独开一个 HTTP 接口，也不会出现「CLI 能看到、MCP 看不到」的差异。
func callLocalTool(ctx context.Context, addr, token, tool string, params map[string]any) (string, bool, error) {
	reqBody := map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "tools/call",
		"params": map[string]any{
			"name":      tool,
			"arguments": params,
		},
	}
	payload, err := json.Marshal(reqBody)
	if err != nil {
		return "", false, fmt.Errorf("构造请求失败：%w", err)
	}

	reqCtx, cancel := context.WithTimeout(ctx, localCallTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, localEndpoint(addr), bytes.NewReader(payload))
	if err != nil {
		return "", false, fmt.Errorf("构造请求失败：%w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	// Accept 只列 application/json：明确的「不要 SSE」，
	// 服务端因此会回普通 JSON，解析路径只需一条。
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", false, fmt.Errorf("调用本机服务失败：%w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return "", false, fmt.Errorf("读取本机服务响应失败：%w", err)
	}

	if resp.StatusCode == http.StatusUnauthorized {
		// 令牌不匹配（例如用户删了令牌文件但旧服务还在跑）。
		// 交给调用方回退直连，不当作致命错误。
		return "", false, fmt.Errorf("本机服务拒绝了本机令牌（HTTP 401）")
	}
	if resp.StatusCode != http.StatusOK {
		return "", false, fmt.Errorf("本机服务返回 HTTP %d：%s", resp.StatusCode, snippet(raw))
	}

	// 解析 JSON-RPC 响应信封
	var envelope struct {
		Result *struct {
			Content []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
			IsError bool `json:"isError"`
		} `json:"result"`
		Error *struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return "", false, fmt.Errorf("解析本机服务响应失败：%w", err)
	}
	if envelope.Error != nil {
		return "", false, fmt.Errorf("本机服务返回错误 %d：%s", envelope.Error.Code, envelope.Error.Message)
	}
	if envelope.Result == nil {
		return "", false, fmt.Errorf("本机服务响应缺少 result")
	}

	// 拼接所有 text 内容块。与 mcp.CallToolText 的输出口径一致：
	// 服务端返回的文本原样取出，不在这一层做二次加工。
	var builder strings.Builder
	for _, block := range envelope.Result.Content {
		if block.Type == "" || block.Type == "text" {
			builder.WriteString(block.Text)
		}
	}
	return builder.String(), envelope.Result.IsError, nil
}

// snippet 截断响应体用于错误信息，避免把整页 HTML 打给用户。
func snippet(raw []byte) string {
	const limit = 200
	s := strings.TrimSpace(string(raw))
	if len(s) > limit {
		return s[:limit] + "…"
	}
	return s
}
