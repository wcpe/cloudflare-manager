package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wcpe/cloudflare-manager/internal/accounts"
	"github.com/wcpe/cloudflare-manager/internal/cfapi"
)

// ─── 测试桩 ──────────────────────────────────────────────

type stubAccounts struct {
	list []accounts.Account
	err  error
}

func (s *stubAccounts) Load() ([]accounts.Account, error) { return s.list, s.err }
func (s *stubAccounts) Path() string                      { return filepath.Join("tmp", "accounts.json") }

type stubCF struct {
	responses map[string]string
	accountID string
	// calls 记录收到的请求路径，用于断言账户切换
	calls []string
}

func (s *stubCF) Do(_ context.Context, _ accounts.Account, req cfapi.Request) (json.RawMessage, *cfapi.ResultInfo, error) {
	s.calls = append(s.calls, req.Path)
	best := ""
	for prefix := range s.responses {
		if strings.HasPrefix(req.Path, prefix) && len(prefix) > len(best) {
			best = prefix
		}
	}
	if best != "" {
		return json.RawMessage(s.responses[best]), nil, nil
	}
	return json.RawMessage(`[]`), nil, nil
}

func (s *stubCF) ResolveAccountID(_ context.Context, acc accounts.Account) (string, error) {
	if acc.AccountID != "" {
		return acc.AccountID, nil
	}
	if s.accountID != "" {
		return s.accountID, nil
	}
	return "auto-id", nil
}

func (s *stubCF) ResolveZoneID(_ context.Context, _ accounts.Account, zone string) (string, error) {
	if zone == "missing.com" {
		return "", &cfapi.Error{Message: "找不到域名 missing.com"}
	}
	if len(zone) == 32 {
		return zone, nil
	}
	return "zone-" + zone, nil
}

func newTestServer(t *testing.T) (*Server, *stubCF) {
	t.Helper()
	store := &stubAccounts{list: []accounts.Account{
		{Name: "公司A", Token: "cfat_aaaaaaaaaaaaaaaaaaaa", AccountID: "acc-aaa"},
		{Name: "公司B", Token: "cfat_bbbbbbbbbbbbbbbbbbbb", AccountID: "acc-bbb"},
	}}
	cf := &stubCF{
		responses: map[string]string{
			"/accounts/acc-aaa/cfd_tunnel":        `[{"id":"t1","name":"aaa-tunnel","status":"healthy","connections":[{"id":"c1"}]}]`,
			"/accounts/acc-bbb/cfd_tunnel":        `[{"id":"t2","name":"bbb-tunnel","status":"down"}]`,
			"/zones/zone-example.com/dns_records": `[{"id":"r1","type":"A","name":"www.example.com","content":"1.2.3.4"}]`,
			"/accounts/acc-aaa/abuse-reports":     `{"reports":null}`,
		},
	}
	return New(store, cf, "test"), cf
}

// callTool 是测试辅助：直接调用工具并取回文本。
func callTool(t *testing.T, s *Server, name string, args map[string]any) (string, bool) {
	t.Helper()
	result := s.callTool(context.Background(), name, args)
	if len(result.Content) == 0 {
		t.Fatal("工具结果没有内容")
	}
	return result.Content[0].Text, result.IsError
}

// ─── 协议层 ──────────────────────────────────────────────

func TestInitialize(t *testing.T) {
	s, _ := newTestServer(t)
	raw := []byte(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`)
	resp := s.Handle(context.Background(), raw)
	if resp == nil || resp.Error != nil {
		t.Fatalf("initialize 应成功: %+v", resp)
	}
	init, ok := resp.Result.(initializeResult)
	if !ok {
		t.Fatalf("结果类型不符: %T", resp.Result)
	}
	if init.ProtocolVersion != "2025-06-18" {
		t.Errorf("协议版本不符: %s", init.ProtocolVersion)
	}
	if init.ServerInfo.Name != "cloudflare-multi-account-mcp" {
		t.Errorf("服务名不符: %s", init.ServerInfo.Name)
	}
}

func TestInitializeUnsupportedProtocol(t *testing.T) {
	s, _ := newTestServer(t)
	raw := []byte(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"1900-01-01"}}`)
	resp := s.Handle(context.Background(), raw)
	init := resp.Result.(initializeResult)
	// 不支持的版本应回退到服务端支持的最新版
	if init.ProtocolVersion != supportedProtocols[0] {
		t.Errorf("应回退到 %s，实际 %s", supportedProtocols[0], init.ProtocolVersion)
	}
}

func TestNotificationReturnsNil(t *testing.T) {
	s, _ := newTestServer(t)
	// 无 id 的初始化通知不应产生响应
	raw := []byte(`{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	if resp := s.Handle(context.Background(), raw); resp != nil {
		t.Errorf("通知不应返回响应，实际: %+v", resp)
	}
}

func TestUnknownMethod(t *testing.T) {
	s, _ := newTestServer(t)
	raw := []byte(`{"jsonrpc":"2.0","id":1,"method":"resources/list"}`)
	resp := s.Handle(context.Background(), raw)
	if resp.Error == nil || resp.Error.Code != codeMethodNotFound {
		t.Errorf("应返回 -32601，实际: %+v", resp.Error)
	}
}

func TestParseError(t *testing.T) {
	s, _ := newTestServer(t)
	resp := s.Handle(context.Background(), []byte(`{invalid json`))
	if resp.Error == nil || resp.Error.Code != codeParseError {
		t.Errorf("应返回 -32700，实际: %+v", resp.Error)
	}
}

func TestToolsList(t *testing.T) {
	s, _ := newTestServer(t)
	raw := []byte(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
	resp := s.Handle(context.Background(), raw)
	result := resp.Result.(map[string]any)
	tools := result["tools"].([]toolDefinition)

	if len(tools) != 7 {
		t.Fatalf("应有 7 个工具，实际 %d", len(tools))
	}
	names := make(map[string]bool)
	for _, tl := range tools {
		names[tl.Name] = true
		if tl.InputSchema == nil {
			t.Errorf("工具 %s 缺少 inputSchema", tl.Name)
		}
	}
	for _, want := range []string{"cf_accounts", "cf_request", "cf_tunnels", "cf_tunnel_config", "cf_dns_list", "cf_abuse_reports", "cf_search"} {
		if !names[want] {
			t.Errorf("缺少工具 %s", want)
		}
	}
}

// ─── 多账户切换（核心能力）────────────────────────────────

func TestAccountsList(t *testing.T) {
	s, _ := newTestServer(t)
	text, isErr := callTool(t, s, "cf_accounts", nil)
	if isErr {
		t.Fatalf("不应失败: %s", text)
	}
	if !strings.Contains(text, "公司A") || !strings.Contains(text, "公司B") {
		t.Errorf("应列出两个账户: %s", text)
	}
	// 绝不能泄露完整 token
	if strings.Contains(text, "cfat_aaaaaaaaaaaaaaaaaaaa") {
		t.Error("不应包含完整 token")
	}
	if !strings.Contains(text, "…") {
		t.Error("应显示脱敏后的 token")
	}
}

func TestRequireAccountAmbiguous(t *testing.T) {
	s, _ := newTestServer(t)
	text, isErr := callTool(t, s, "cf_tunnels", map[string]any{})
	if !isErr {
		t.Fatal("多账户未指定时应报错")
	}
	if !strings.Contains(text, "请用 account 参数指定") {
		t.Errorf("错误信息应提示指定账户: %s", text)
	}
}

func TestRequireAccountNotFound(t *testing.T) {
	s, _ := newTestServer(t)
	text, isErr := callTool(t, s, "cf_tunnels", map[string]any{"account": "不存在"})
	if !isErr {
		t.Fatal("不存在的账户应报错")
	}
	if !strings.Contains(text, "不存在账户") {
		t.Errorf("错误信息不符: %s", text)
	}
}

// 这是核心测试：同一服务实例内按名称切换到不同账户
func TestAccountSwitching(t *testing.T) {
	s, cf := newTestServer(t)

	textA, errA := callTool(t, s, "cf_tunnels", map[string]any{"account": "公司A"})
	if errA {
		t.Fatalf("账户A 调用失败: %s", textA)
	}
	if !strings.Contains(textA, "aaa-tunnel") {
		t.Errorf("应返回账户A 的 Tunnel: %s", textA)
	}

	textB, errB := callTool(t, s, "cf_tunnels", map[string]any{"account": "公司B"})
	if errB {
		t.Fatalf("账户B 调用失败: %s", textB)
	}
	if !strings.Contains(textB, "bbb-tunnel") {
		t.Errorf("应返回账户B 的 Tunnel: %s", textB)
	}

	// 两次调用应打到不同的账户路径
	if len(cf.calls) < 2 {
		t.Fatalf("应有至少 2 次调用，实际 %d", len(cf.calls))
	}
	if !strings.Contains(cf.calls[0], "acc-aaa") {
		t.Errorf("第一次应打到 acc-aaa: %s", cf.calls[0])
	}
	if !strings.Contains(cf.calls[1], "acc-bbb") {
		t.Errorf("第二次应打到 acc-bbb: %s", cf.calls[1])
	}
}

func TestSingleAccountAutoSelect(t *testing.T) {
	store := &stubAccounts{list: []accounts.Account{
		{Name: "唯一", Token: "cfat_cccccccccccccccccccc", AccountID: "acc-one"},
	}}
	cf := &stubCF{responses: map[string]string{
		"/accounts/acc-one/cfd_tunnel": `[{"id":"t1","name":"only"}]`,
	}}
	s := New(store, cf, "test")

	// 只有一个账户时无需指定 account
	text, isErr := callTool(t, s, "cf_tunnels", map[string]any{})
	if isErr {
		t.Fatalf("单账户应自动选用: %s", text)
	}
	if !strings.Contains(text, "only") {
		t.Errorf("结果不符: %s", text)
	}
}

func TestAccountByID(t *testing.T) {
	s, _ := newTestServer(t)
	// 用 account_id 而非名称定位
	text, isErr := callTool(t, s, "cf_tunnels", map[string]any{"account": "acc-bbb"})
	if isErr {
		t.Fatalf("应能按 account_id 定位: %s", text)
	}
	if !strings.Contains(text, "bbb-tunnel") {
		t.Errorf("结果不符: %s", text)
	}
}

// ─── 各工具 ──────────────────────────────────────────────

func TestDNSList(t *testing.T) {
	s, _ := newTestServer(t)
	text, isErr := callTool(t, s, "cf_dns_list", map[string]any{
		"account": "公司A", "zone": "example.com",
	})
	if isErr {
		t.Fatalf("不应失败: %s", text)
	}
	if !strings.Contains(text, "www.example.com") || !strings.Contains(text, "1.2.3.4") {
		t.Errorf("DNS 记录不符: %s", text)
	}
}

func TestDNSListRequiresZone(t *testing.T) {
	s, _ := newTestServer(t)
	text, isErr := callTool(t, s, "cf_dns_list", map[string]any{"account": "公司A"})
	if !isErr {
		t.Fatal("缺 zone 应报错")
	}
	if !strings.Contains(text, "zone") {
		t.Errorf("错误应提到 zone: %s", text)
	}
}

func TestDNSListZoneNotFound(t *testing.T) {
	s, _ := newTestServer(t)
	text, isErr := callTool(t, s, "cf_dns_list", map[string]any{
		"account": "公司A", "zone": "missing.com",
	})
	if !isErr {
		t.Fatal("域名不存在应报错")
	}
	if !strings.Contains(text, "找不到域名") {
		t.Errorf("错误信息不符: %s", text)
	}
}

func TestAbuseReportsEmpty(t *testing.T) {
	s, _ := newTestServer(t)
	text, isErr := callTool(t, s, "cf_abuse_reports", map[string]any{"account": "公司A"})
	if isErr {
		t.Fatalf("不应失败: %s", text)
	}
	// reports: null 应被解释为「没有举报」而非错误
	if !strings.Contains(text, "没有任何生效中的滥用举报") {
		t.Errorf("空举报的说明不符: %s", text)
	}
}

func TestTunnelConfig(t *testing.T) {
	store := &stubAccounts{list: []accounts.Account{
		{Name: "A", Token: "cfat_aaaaaaaaaaaaaaaaaaaa", AccountID: "acc-aaa"},
	}}
	cf := &stubCF{responses: map[string]string{
		// 名称查找需要列表响应；用 UUID 可跳过查找
		"/accounts/acc-aaa/cfd_tunnel/f70ff985-a4ef-4643-bbbc-4a0ed4fc8415/configurations": `{"source":"cloudflare","config":{"ingress":[{"hostname":"a.example.com","service":"http://localhost:8080"}]}}`,
	}}
	s := New(store, cf, "test")

	text, isErr := callTool(t, s, "cf_tunnel_config", map[string]any{
		"tunnel": "f70ff985-a4ef-4643-bbbc-4a0ed4fc8415",
	})
	if isErr {
		t.Fatalf("不应失败: %s", text)
	}
	if !strings.Contains(text, "a.example.com") {
		t.Errorf("应包含 ingress 规则: %s", text)
	}
}

func TestTunnelConfigLocalSource(t *testing.T) {
	store := &stubAccounts{list: []accounts.Account{
		{Name: "A", Token: "cfat_aaaaaaaaaaaaaaaaaaaa", AccountID: "acc-aaa"},
	}}
	cf := &stubCF{responses: map[string]string{
		"/accounts/acc-aaa/cfd_tunnel/f70ff985-a4ef-4643-bbbc-4a0ed4fc8415/configurations": `{"source":"local"}`,
	}}
	s := New(store, cf, "test")

	text, isErr := callTool(t, s, "cf_tunnel_config", map[string]any{
		"tunnel": "f70ff985-a4ef-4643-bbbc-4a0ed4fc8415",
	})
	if isErr {
		t.Fatalf("不应失败: %s", text)
	}
	if !strings.Contains(text, "本地配置") {
		t.Errorf("local 模式应给出说明: %s", text)
	}
}

func TestRequestTool(t *testing.T) {
	store := &stubAccounts{list: []accounts.Account{
		{Name: "A", Token: "cfat_aaaaaaaaaaaaaaaaaaaa", AccountID: "acc-aaa"},
	}}
	cf := &stubCF{responses: map[string]string{
		"/accounts/acc-aaa/tokens/verify": `{"id":"tok1","status":"active"}`,
	}}
	s := New(store, cf, "test")

	// 路径中的 {account_id} 占位符应被自动替换
	text, isErr := callTool(t, s, "cf_request", map[string]any{
		"path": "/accounts/{account_id}/tokens/verify",
	})
	if isErr {
		t.Fatalf("不应失败: %s", text)
	}
	if !strings.Contains(text, "active") {
		t.Errorf("结果不符: %s", text)
	}
	if len(cf.calls) == 0 || !strings.Contains(cf.calls[0], "acc-aaa") {
		t.Errorf("占位符未替换: %v", cf.calls)
	}
}

func TestRequestToolRequiresPath(t *testing.T) {
	s, _ := newTestServer(t)
	text, isErr := callTool(t, s, "cf_request", map[string]any{"account": "公司A"})
	if !isErr {
		t.Fatal("缺 path 应报错")
	}
	if !strings.Contains(text, "path") {
		t.Errorf("错误应提到 path: %s", text)
	}
}

// ─── search 工具 ─────────────────────────────────────────

func TestSearchByKeyword(t *testing.T) {
	s, _ := newTestServer(t)
	text, isErr := callTool(t, s, "cf_search", map[string]any{"keyword": "tunnel"})
	if isErr {
		t.Fatalf("不应失败: %s", text)
	}
	if !strings.Contains(text, "cfd_tunnel") {
		t.Errorf("应找到 Tunnel 端点: %s", text)
	}
	if !strings.Contains(text, "账户级") {
		t.Errorf("应标注作用域: %s", text)
	}
}

func TestSearchChineseKeyword(t *testing.T) {
	s, _ := newTestServer(t)
	text, isErr := callTool(t, s, "cf_search", map[string]any{"keyword": "缓存"})
	if isErr {
		t.Fatalf("不应失败: %s", text)
	}
	if !strings.Contains(text, "purge_cache") {
		t.Errorf("中文关键词应能匹配: %s", text)
	}
}

func TestSearchByMethod(t *testing.T) {
	s, _ := newTestServer(t)
	text, _ := callTool(t, s, "cf_search", map[string]any{"keyword": "dns", "method": "DELETE"})
	if !strings.Contains(text, "DELETE") {
		t.Errorf("应只返回 DELETE: %s", text)
	}
	if strings.Contains(text, "GET    /zones/{zone_id}/dns_records") {
		t.Error("不应包含 GET 端点")
	}
}

func TestSearchNoMatch(t *testing.T) {
	s, _ := newTestServer(t)
	text, isErr := callTool(t, s, "cf_search", map[string]any{"keyword": "zzzznonexistent"})
	if isErr {
		t.Fatal("无匹配不算错误")
	}
	if !strings.Contains(text, "没有匹配") {
		t.Errorf("应说明无匹配: %s", text)
	}
}

func TestSearchScopeFilter(t *testing.T) {
	s, _ := newTestServer(t)
	text, _ := callTool(t, s, "cf_search", map[string]any{"scope": "zones", "keyword": "dns"})
	if strings.Contains(text, "/accounts/") {
		t.Error("zones 作用域不应包含账户级端点")
	}
	if !strings.Contains(text, "/zones/") {
		t.Error("应包含域名级端点")
	}
}

func TestSearchLimit(t *testing.T) {
	s, _ := newTestServer(t)
	text, _ := callTool(t, s, "cf_search", map[string]any{"keyword": "dns", "limit": 2})
	if !strings.Contains(text, "已显示前 2 条") {
		t.Errorf("应提示截断: %s", text)
	}
}

// ─── 辅助函数 ────────────────────────────────────────────

func TestIsUUID(t *testing.T) {
	valid := "f70ff985-a4ef-4643-bbbc-4a0ed4fc8415"
	if !isUUID(valid) {
		t.Error("合法 UUID 应被识别")
	}
	for _, bad := range []string{"", "not-a-uuid", "f70ff985a4ef4643bbbc4a0ed4fc8415", "f70ff985-a4ef-4643-bbbc-4a0ed4fc841"} {
		if isUUID(bad) {
			t.Errorf("%q 不应被识别为 UUID", bad)
		}
	}
}

func TestPadRight(t *testing.T) {
	if got := padRight("GET", 6); got != "GET   " {
		t.Errorf("补齐失败: %q", got)
	}
	if got := padRight("DELETE", 6); got != "DELETE" {
		t.Errorf("超长不应截断: %q", got)
	}
}

func TestTruncate(t *testing.T) {
	long := strings.Repeat("x", 100)
	got := truncate(long, 10)
	if !strings.Contains(got, "已截断") {
		t.Errorf("超长应标注截断: %q", got)
	}
	short := "abc"
	if truncate(short, 10) != short {
		t.Error("未超长不应改动")
	}
}

func TestMockAccountLoadError(t *testing.T) {
	store := &stubAccounts{err: fmt.Errorf("找不到数据库文件：%s", "x")}
	s := New(store, &stubCF{}, "test")
	text, isErr := callTool(t, s, "cf_tunnels", map[string]any{"account": "任意"})
	if !isErr {
		t.Fatal("账户加载失败应报错")
	}
	if !strings.Contains(text, "CF_DB_PATH") {
		t.Errorf("应提示数据目录或 CF_DB_PATH: %s", text)
	}
}
