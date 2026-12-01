package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/wcpe/cloudflare-manager/internal/accounts"
)

// stdio 传输层的测试。
//
// 这层的核心约定只有两条，测试也就围绕它们展开：
//  1. 每条响应必须是恰好一行 JSON，且写成之后立刻可读（逐条 flush）；
//  2. 通知与坏输入不能打乱后续消息的处理（MCP 会话必须是「坏一条不影响下一条」）。

// runStdio 用给定输入跑一遍 stdio 循环，返回输出与错误。
func runStdio(t *testing.T, s *Server, input string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	err := ServeStdio(context.Background(), s, strings.NewReader(input), &out)
	return out.String(), err
}

// splitLines 把输出切成非空行。
func splitLines(s string) []string {
	var out []string
	for _, line := range strings.Split(s, "\n") {
		if strings.TrimSpace(line) != "" {
			out = append(out, line)
		}
	}
	return out
}

// decodeResponses 逐行解析响应，顺带断言每行都是独立的合法 JSON。
func decodeResponses(t *testing.T, out string) []jsonrpcResponse {
	t.Helper()
	lines := splitLines(out)
	list := make([]jsonrpcResponse, 0, len(lines))
	for i, line := range lines {
		var resp jsonrpcResponse
		if err := json.Unmarshal([]byte(line), &resp); err != nil {
			t.Fatalf("第 %d 行不是合法 JSON：%v\n原文：%s", i+1, err, line)
		}
		list = append(list, resp)
	}
	return list
}

// ─── 基本收发 ────────────────────────────────────────────

func TestServeStdioInitialize(t *testing.T) {
	s, _ := newTestServer(t)
	input := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}` + "\n"

	out, err := runStdio(t, s, input)
	if err != nil {
		t.Fatalf("应干净退出：%v", err)
	}
	resps := decodeResponses(t, out)
	if len(resps) != 1 {
		t.Fatalf("应有 1 条响应，实际 %d", len(resps))
	}
	if string(resps[0].ID) != "1" {
		t.Errorf("id 应原样回传，实际 %s", resps[0].ID)
	}
	if resps[0].Error != nil {
		t.Fatalf("initialize 应成功：%+v", resps[0].Error)
	}
}

// 一整条会话：initialize → initialized 通知 → tools/list → tools/call
func TestServeStdioFullSession(t *testing.T) {
	s, _ := newTestServer(t)
	input := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"cf_accounts","arguments":{}}}`,
	}, "\n") + "\n"

	out, err := runStdio(t, s, input)
	if err != nil {
		t.Fatalf("应干净退出：%v", err)
	}

	// 通知不产生响应，因此是 3 条而不是 4 条
	resps := decodeResponses(t, out)
	if len(resps) != 3 {
		t.Fatalf("应有 3 条响应（通知无响应），实际 %d：\n%s", len(resps), out)
	}
	if string(resps[0].ID) != "1" || string(resps[1].ID) != "2" || string(resps[2].ID) != "3" {
		t.Errorf("响应顺序应与请求一致：%s / %s / %s", resps[0].ID, resps[1].ID, resps[2].ID)
	}

	// tools/list 应包含新工具
	listText, _ := json.Marshal(resps[1].Result)
	if !strings.Contains(string(listText), "cf_mgr_snapshot_summary") {
		t.Errorf("tools/list 应包含本地快照工具：%s", listText)
	}

	// tools/call 的文本结果里应有账户名
	callText, _ := json.Marshal(resps[2].Result)
	if !strings.Contains(string(callText), "公司A") {
		t.Errorf("cf_accounts 结果不符：%s", callText)
	}
}

// 每一行都必须是完整的单行 JSON：不能有跨行的 pretty print
func TestServeStdioWritesOneLinePerResponse(t *testing.T) {
	s, _ := newTestServer(t)
	input := `{"jsonrpc":"2.0","id":1,"method":"tools/list"}` + "\n"

	out, err := runStdio(t, s, input)
	if err != nil {
		t.Fatalf("应干净退出：%v", err)
	}
	if n := strings.Count(out, "\n"); n != 1 {
		t.Errorf("应恰好输出 1 行（1 个换行），实际 %d 个换行：\n%s", n, out)
	}
	if !strings.HasSuffix(out, "\n") {
		t.Error("响应应以换行结束，否则客户端读不到完整行")
	}
}

// ─── 坏输入 ─────────────────────────────────────────────

// 坏 JSON 要回 -32700，且不能影响后续消息
func TestServeStdioParseErrorContinues(t *testing.T) {
	s, _ := newTestServer(t)
	input := strings.Join([]string{
		`{这不合法`,
		`{"jsonrpc":"2.0","id":2,"method":"ping"}`,
	}, "\n") + "\n"

	out, err := runStdio(t, s, input)
	if err != nil {
		t.Fatalf("坏 JSON 不应终止循环：%v", err)
	}
	resps := decodeResponses(t, out)
	if len(resps) != 2 {
		t.Fatalf("应有 2 条响应，实际 %d：\n%s", len(resps), out)
	}
	if resps[0].Error == nil || resps[0].Error.Code != codeParseError {
		t.Errorf("第一条应为 -32700 解析错误：%+v", resps[0].Error)
	}
	if resps[1].Error != nil || string(resps[1].ID) != "2" {
		t.Errorf("第二条 ping 应正常成功：%+v", resps[1])
	}
}

// 空行不是消息，不应产生任何输出，也不该打断流程
func TestServeStdioSkipsBlankLines(t *testing.T) {
	s, _ := newTestServer(t)
	input := "\n\n   \n" + `{"jsonrpc":"2.0","id":1,"method":"ping"}` + "\n\n\n"

	out, err := runStdio(t, s, input)
	if err != nil {
		t.Fatalf("应干净退出：%v", err)
	}
	if n := len(decodeResponses(t, out)); n != 1 {
		t.Errorf("空行不应产生响应，实际 %d 条", n)
	}
}

// 未知方法应回 -32601，而不是静默丢弃
func TestServeStdioUnknownMethod(t *testing.T) {
	s, _ := newTestServer(t)
	input := `{"jsonrpc":"2.0","id":7,"method":"resources/list"}` + "\n"

	out, _ := runStdio(t, s, input)
	resps := decodeResponses(t, out)
	if len(resps) != 1 || resps[0].Error == nil || resps[0].Error.Code != codeMethodNotFound {
		t.Fatalf("应返回 -32601：%+v", resps)
	}
}

// ─── 边界 ───────────────────────────────────────────────

// 空输入应立即返回 nil（客户端直接关了管道）
func TestServeStdioEmptyInput(t *testing.T) {
	s, _ := newTestServer(t)
	out, err := runStdio(t, s, "")
	if err != nil {
		t.Fatalf("空输入应干净退出：%v", err)
	}
	if out != "" {
		t.Errorf("空输入不应产生输出：%q", out)
	}
}

// 最后一行没有换行符时也必须被处理，且处理完才退出
func TestServeStdioLastLineWithoutNewline(t *testing.T) {
	s, _ := newTestServer(t)
	input := `{"jsonrpc":"2.0","id":9,"method":"ping"}` // 故意不加 \n

	out, err := runStdio(t, s, input)
	if err != nil {
		t.Fatalf("应干净退出：%v", err)
	}
	resps := decodeResponses(t, out)
	if len(resps) != 1 || string(resps[0].ID) != "9" {
		t.Fatalf("最后一行无换行也应被处理：%s", out)
	}
}

// Windows 客户端会用 \r\n，行尾的 \r 不能进 JSON 解析器
func TestServeStdioCRLF(t *testing.T) {
	s, _ := newTestServer(t)
	input := "{\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"ping\"}\r\n"

	out, err := runStdio(t, s, input)
	if err != nil {
		t.Fatalf("应干净退出：%v", err)
	}
	resps := decodeResponses(t, out)
	if len(resps) != 1 || resps[0].Error != nil {
		t.Fatalf("CRLF 行尾应被正确处理：%s", out)
	}
}

// 超长单行只影响自己：回一条错误，后续消息照常处理
func TestServeStdioLineTooLong(t *testing.T) {
	s, _ := newTestServer(t)

	// 构造一条超过 4MB 的行
	huge := `{"jsonrpc":"2.0","id":1,"method":"ping","params":{"pad":"` +
		strings.Repeat("x", stdioMaxLineBytes) + `"}}`
	input := huge + "\n" + `{"jsonrpc":"2.0","id":2,"method":"ping"}` + "\n"

	out, err := runStdio(t, s, input)
	if err != nil {
		t.Fatalf("超长行不应终止循环：%v", err)
	}
	resps := decodeResponses(t, out)
	if len(resps) != 2 {
		t.Fatalf("应有 2 条响应，实际 %d", len(resps))
	}
	if resps[0].Error == nil || resps[0].Error.Code != codeParseError {
		t.Errorf("超长行应返回解析错误：%+v", resps[0].Error)
	}
	if !strings.Contains(resps[0].Error.Message, "4MB") {
		t.Errorf("错误信息应说明上限：%s", resps[0].Error.Message)
	}
	// 后续行必须仍然正常
	if resps[1].Error != nil || string(resps[1].ID) != "2" {
		t.Errorf("超长行之后的消息应正常处理：%+v", resps[1])
	}
}

// 工具级错误仍是合法 JSON-RPC 响应（isError 归入 result，不是协议错误）
func TestServeStdioToolErrorIsResultNotProtocolError(t *testing.T) {
	s, _ := newTestServer(t)
	input := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"不存在的工具"}}` + "\n"

	out, _ := runStdio(t, s, input)
	resps := decodeResponses(t, out)
	if len(resps) != 1 {
		t.Fatalf("应有 1 条响应，实际 %d", len(resps))
	}
	if resps[0].Error != nil {
		t.Fatalf("工具级错误不应变成协议错误：%+v", resps[0].Error)
	}
	body, _ := json.Marshal(resps[0].Result)
	if !strings.Contains(string(body), "true") {
		t.Errorf("结果里应带 isError:true：%s", body)
	}
}

// ctx 取消后循环应尽快返回
// ctx 取消必须能打断「正阻塞在读取上」的循环。
//
// 这是 stdio 传输最容易写错的一点：只在循环顶部检查 ctx 是不够的，
// 若此刻停在 ReadSlice 上，取消永远不会被观察到，进程会挂死。
// 正确实现要么把读放到 goroutine 里 select，要么在取消时关掉输入。
//
// 断言分两段：
//  1. cancel 之后 ServeStdio 必须立刻返回（这是修复的核心）；
//  2. 返回后关闭管道写入端，让残留的读 goroutine 自然退出，
//     避免它泄漏到本次测试之外干扰后续测试。
func TestServeStdioContextCancel(t *testing.T) {
	s, _ := newTestServer(t)

	// 管道保持打开：没有数据可读，读方会阻塞——正是要打断的状态。
	pr, pw := io.Pipe()

	ctx, cancel := context.WithCancel(context.Background())
	var out bytes.Buffer

	done := make(chan error, 1)
	go func() {
		done <- ServeStdio(ctx, s, pr, &out)
	}()

	// 给读 goroutine 一点时间真正进入阻塞读（否则可能在取消前就还没开始读）
	time.Sleep(50 * time.Millisecond)
	cancel()

	select {
	case err := <-done:
		if err != nil && !errors.Is(err, context.Canceled) {
			t.Errorf("取消后应返回 ctx.Err()，实际：%v", err)
		}
		if err == nil {
			t.Error("取消后应返回非 nil，以便调用方区分「正常 EOF」与「被中断」")
		}
	case <-time.After(3 * time.Second):
		// 兜底：万一实现退化，别让测试永久挂住，也顺手关掉管道
		_ = pw.Close()
		t.Fatal("ctx 取消后 ServeStdio 未能及时返回：读操作不可中断")
	}

	// 关闭写入端，让残留的读 goroutine 收到 EOF 后退出。
	// 不做这一步它会在测试结束后继续阻塞，属于 goroutine 泄漏。
	if err := pw.Close(); err != nil {
		t.Errorf("关闭管道写入端失败：%v", err)
	}
	if err := pr.Close(); err != nil {
		t.Errorf("关闭管道读取端失败：%v", err)
	}
}

// ctx 已取消时启动也应立即返回，不会卡在读上
func TestServeStdioContextAlreadyCancelled(t *testing.T) {
	s, _ := newTestServer(t)

	ctx, cancel := context.WithCancel(context.Background())
	cancel() // 进函数前就取消

	// 用一个永不结束的 reader：若实现依赖读返回，这个测试会挂住
	pr, pw := io.Pipe()
	defer func() { _ = pw.Close(); _ = pr.Close() }()

	var out bytes.Buffer
	done := make(chan error, 1)
	go func() {
		done <- ServeStdio(ctx, s, pr, &out)
	}()

	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Errorf("应返回 context.Canceled，实际：%v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("ctx 已取消时 ServeStdio 仍未返回")
	}
	if out.Len() != 0 {
		t.Errorf("取消状态不应产生任何输出：%q", out.String())
	}
}

// 写入失败（例如下游管道已关闭）应返回错误而不是静默丢弃
func TestServeStdioWriteFailure(t *testing.T) {
	s, _ := newTestServer(t)
	input := `{"jsonrpc":"2.0","id":1,"method":"ping"}` + "\n"

	err := ServeStdio(context.Background(), s, strings.NewReader(input), errWriter{})
	if err == nil {
		t.Fatal("写入失败应返回错误")
	}
	if !strings.Contains(err.Error(), "stdout") {
		t.Errorf("错误信息应指明 stdout：%v", err)
	}
}

// errWriter 是总是失败的 writer。
type errWriter struct{}

func (errWriter) Write([]byte) (int, error) { return 0, fmt.Errorf("对端已关闭") }

// ─── 脱敏检查 ───────────────────────────────────────────

// stdio 输出里绝不能出现完整 token：这是协议通道，内容会被写进客户端日志
func TestServeStdioNoSecretLeak(t *testing.T) {
	s, _ := newTestServer(t)
	input := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"cf_accounts"}}` + "\n"

	out, _ := runStdio(t, s, input)
	if strings.Contains(out, "cfat_aaaaaaaaaaaaaaaaaaaa") || strings.Contains(out, "cfat_bbbbbbbbbbbbbbbbbbbb") {
		t.Error("stdio 输出泄露了完整 token")
	}
}

// 编译期确认 *accounts.Store 满足 SnapshotStore：
// 真实存储一旦丢了这些方法，MCP 的快照工具会静默降级，这里让它直接编译失败。
var _ SnapshotStore = (*accounts.Store)(nil)
