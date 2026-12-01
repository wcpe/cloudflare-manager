package mcp

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/wcpe/cloudflare-manager/internal/accounts"
	"github.com/wcpe/cloudflare-manager/internal/cfapi"
)

// cf_dns_write 的测试。
//
// 这是项目里唯一的写工具，测试重点不是「能不能写成功」（那是 mock 的事），
// 而是三类安全性质：
//  1. 校验顺序：斜杠名称 / 必填字段 / 只读模式都在网络请求之前拦下；
//  2. 只读模式下绝不发出写请求；
//  3. body 只含用户实际提供的字段，不塞零值覆盖既有配置。

// dnsCall 记录一次发往 Cloudflare 的请求，供断言方法与 body。
type dnsCall struct {
	Method string
	Path   string
	Body   any
}

// dnsStubCF 是能记录请求的 CloudflareAPI 桩。
//
// 与 server_test.go 的 stubCF 分开定义：那边按路径前缀返回固定响应，
// 这里需要拿到 method / body 才能验证写操作契约。
type dnsStubCF struct {
	accountID string
	calls     []dnsCall
	// responses 按路径前缀匹配返回的 result 内容
	responses map[string]string
	// err 非空时 Do 直接返回该错误，用于验证错误透传
	err error
}

func (s *dnsStubCF) Do(_ context.Context, _ accounts.Account, req cfapi.Request) (json.RawMessage, *cfapi.ResultInfo, error) {
	s.calls = append(s.calls, dnsCall{Method: req.Method, Path: req.Path, Body: req.Body})
	if s.err != nil {
		return nil, nil, s.err
	}
	best := ""
	for prefix := range s.responses {
		if strings.HasPrefix(req.Path, prefix) && len(prefix) > len(best) {
			best = prefix
		}
	}
	if best != "" {
		return json.RawMessage(`{"result":` + s.responses[best] + `}`), nil, nil
	}
	return json.RawMessage(`{"result":null}`), nil, nil
}

func (s *dnsStubCF) ResolveAccountID(_ context.Context, acc accounts.Account) (string, error) {
	if acc.AccountID != "" {
		return acc.AccountID, nil
	}
	if s.accountID != "" {
		return s.accountID, nil
	}
	return "auto-id", nil
}

func (s *dnsStubCF) ResolveZoneID(_ context.Context, _ accounts.Account, zone string) (string, error) {
	if zone == "missing.com" {
		return "", &cfapi.Error{Message: "找不到域名 missing.com"}
	}
	if len(zone) == 32 {
		return zone, nil
	}
	return "zone-" + zone, nil
}

// newDNSWriteServer 构造带单个账户的测试服务。
//
// readOnly 控制是否开启只读守卫，用于验证「只读时连 zone 都不解析」。
func newDNSWriteServer(t *testing.T, readOnly bool) (*Server, *dnsStubCF) {
	t.Helper()
	store := &stubAccounts{list: []accounts.Account{
		{Name: "测试账户", Token: "cfat_aaaaaaaaaaaaaaaaaaaa", AccountID: "acc-aaa"},
	}}
	cf := &dnsStubCF{responses: map[string]string{
		"/zones/zone-example.com/dns_records": `{"id":"rec-new","name":"www.example.com","type":"A","content":"1.2.3.4"}`,
	}}
	return NewWithOptions(store, cf, "test", Options{ReadOnly: readOnly}), cf
}

// ─── 校验顺序（关键安全性质）─────────────────────────────

// 斜杠开头的记录名必须被拒绝，且不产生任何网络请求
func TestDNSWriteRejectsLeadingSlash(t *testing.T) {
	s, cf := newDNSWriteServer(t, false)
	text, isErr := callTool(t, s, "cf_dns_write", map[string]any{
		"zone": "example.com", "action": "create",
		"type": "A", "name": "/www.example.com", "content": "1.2.3.4",
	})

	if !isErr {
		t.Fatalf("斜杠开头的记录名应被拒绝：%s", text)
	}
	if !strings.Contains(text, "不能以斜杠开头") {
		t.Errorf("错误信息应说明原因：%s", text)
	}
	// 提示里应给出正确写法
	if !strings.Contains(text, "www.example.com") {
		t.Errorf("错误信息应给出正确示例：%s", text)
	}
	if len(cf.calls) != 0 {
		t.Errorf("校验失败时不应发起任何请求，实际 %d 次：%+v", len(cf.calls), cf.calls)
	}
}

// 斜杠检查先于只读检查：参数本身错了，先报参数错才有用
func TestDNSWriteSlashCheckBeforeReadOnly(t *testing.T) {
	s, cf := newDNSWriteServer(t, true) // 只读开启
	text, isErr := callTool(t, s, "cf_dns_write", map[string]any{
		"zone": "example.com", "action": "create",
		"type": "A", "name": "/bad.example.com", "content": "1.2.3.4",
	})

	if !isErr {
		t.Fatalf("应被拒绝：%s", text)
	}
	if !strings.Contains(text, "斜杠") {
		t.Errorf("应优先报斜杠错误而不是只读错误：%s", text)
	}
	if strings.Contains(text, "只读") {
		t.Errorf("不应先报只读：%s", text)
	}
	if len(cf.calls) != 0 {
		t.Errorf("不应发起请求：%+v", cf.calls)
	}
}

// 只读模式必须在任何写请求之前拦下（含 zone 解析）
func TestDNSWriteReadOnlyBlocksBeforeNetwork(t *testing.T) {
	s, cf := newDNSWriteServer(t, true)

	cases := []map[string]any{
		{"zone": "example.com", "action": "create", "type": "A", "name": "www.example.com", "content": "1.2.3.4"},
		{"zone": "example.com", "action": "update", "record_id": "rec-1", "content": "5.6.7.8"},
		{"zone": "example.com", "action": "delete", "record_id": "rec-1"},
	}
	for _, args := range cases {
		text, isErr := callTool(t, s, "cf_dns_write", args)
		if !isErr {
			t.Errorf("只读模式下 %v 应被拒绝：%s", args["action"], text)
		}
		if !strings.Contains(text, "只读模式") || !strings.Contains(text, "CF_READONLY") {
			t.Errorf("错误应说明只读模式与配置项：%s", text)
		}
	}
	if len(cf.calls) != 0 {
		t.Errorf("只读模式下不应发起任何请求（含 zone 解析），实际 %d 次：%+v",
			len(cf.calls), cf.calls)
	}
}

// 必填字段缺失的校验也必须在网络请求之前
func TestDNSWriteRequiredFieldsBeforeNetwork(t *testing.T) {
	s, cf := newDNSWriteServer(t, false)

	cases := []struct {
		args    map[string]any
		wantMsg string
	}{
		{map[string]any{"zone": "example.com", "action": "create", "name": "www.example.com", "content": "1.2.3.4"}, "type"},
		{map[string]any{"zone": "example.com", "action": "create", "type": "A", "content": "1.2.3.4"}, "name"},
		{map[string]any{"zone": "example.com", "action": "create", "type": "A", "name": "www.example.com"}, "content"},
		{map[string]any{"zone": "example.com", "action": "delete"}, "record_id"},
		{map[string]any{"zone": "example.com", "action": "update"}, "record_id"},
		{map[string]any{"zone": "example.com", "action": "update", "record_id": "rec-1"}, "至少要提供一个"},
	}
	for _, c := range cases {
		text, isErr := callTool(t, s, "cf_dns_write", c.args)
		if !isErr {
			t.Errorf("%v 应报错：%s", c.args, text)
			continue
		}
		if !strings.Contains(text, c.wantMsg) {
			t.Errorf("错误应提到 %q：%s", c.wantMsg, text)
		}
	}
	if len(cf.calls) != 0 {
		t.Errorf("参数校验失败时不应发起请求，实际 %d 次：%+v", len(cf.calls), cf.calls)
	}
}

// 缺失 zone 与未知 action 同样在本地拦下
func TestDNSWriteZoneAndActionValidation(t *testing.T) {
	s, cf := newDNSWriteServer(t, false)

	if text, isErr := callTool(t, s, "cf_dns_write", map[string]any{"action": "create"}); !isErr {
		t.Errorf("缺 zone 应报错：%s", text)
	} else if !strings.Contains(text, "zone") {
		t.Errorf("错误应提到 zone：%s", text)
	}

	if text, isErr := callTool(t, s, "cf_dns_write", map[string]any{"zone": "example.com", "action": "rename"}); !isErr {
		t.Errorf("未知 action 应报错：%s", text)
	} else if !strings.Contains(text, "未知的 action") {
		t.Errorf("错误应说明未知 action：%s", text)
	}

	if text, isErr := callTool(t, s, "cf_dns_write", map[string]any{"zone": "example.com"}); !isErr {
		t.Errorf("缺 action 应报错：%s", text)
	} else if !strings.Contains(text, "必须提供 action") {
		t.Errorf("错误应提示提供 action：%s", text)
	}

	if len(cf.calls) != 0 {
		t.Errorf("不应发起请求：%+v", cf.calls)
	}
}

// ─── 三个分支的请求契约 ─────────────────────────────────

// create：POST 到 /zones/{id}/dns_records，body 含全部提供字段
func TestDNSWriteCreateRequest(t *testing.T) {
	s, cf := newDNSWriteServer(t, false)
	text, isErr := callTool(t, s, "cf_dns_write", map[string]any{
		"zone": "example.com", "action": "create",
		"type": "A", "name": "www.example.com", "content": "1.2.3.4",
		"proxied": true, "ttl": float64(120), "priority": float64(10),
	})
	if isErr {
		t.Fatalf("create 不应失败：%s", text)
	}

	if len(cf.calls) != 1 {
		t.Fatalf("应恰好 1 次请求，实际 %d", len(cf.calls))
	}
	call := cf.calls[0]
	if call.Method != http.MethodPost {
		t.Errorf("create 应使用 POST，实际 %s", call.Method)
	}
	if call.Path != "/zones/zone-example.com/dns_records" {
		t.Errorf("路径不符：%s", call.Path)
	}

	body, ok := call.Body.(map[string]any)
	if !ok {
		t.Fatalf("body 应为 map，实际 %T", call.Body)
	}
	for _, key := range []string{"type", "name", "content", "proxied", "ttl", "priority"} {
		if _, exists := body[key]; !exists {
			t.Errorf("body 缺少 %s：%v", key, body)
		}
	}

	// 响应里的记录 ID 应被回传，便于后续操作
	var result dnsWriteResult
	if err := json.Unmarshal([]byte(text), &result); err != nil {
		t.Fatalf("输出不是合法 JSON：%v\n%s", err, text)
	}
	if result.RecordID != "rec-new" {
		t.Errorf("应从响应取回记录 ID，实际 %q", result.RecordID)
	}
}

// create 只带了必填字段时，body 里不应出现 proxied/ttl/priority
func TestDNSWriteCreateMinimalBody(t *testing.T) {
	s, cf := newDNSWriteServer(t, false)
	_, isErr := callTool(t, s, "cf_dns_write", map[string]any{
		"zone": "example.com", "action": "create",
		"type": "A", "name": "www.example.com", "content": "1.2.3.4",
	})
	if isErr {
		t.Fatal("最小 create 不应失败")
	}

	body := cf.calls[0].Body.(map[string]any)
	if len(body) != 3 {
		t.Errorf("body 应只含 3 个必填字段，实际 %v", body)
	}
	for _, absent := range []string{"proxied", "ttl", "priority"} {
		if _, exists := body[absent]; exists {
			t.Errorf("未提供的 %s 不应出现在 body 里：%v", absent, body)
		}
	}
}

// update：PATCH 到 /zones/{id}/dns_records/{recordID}
func TestDNSWriteUpdateRequest(t *testing.T) {
	s, cf := newDNSWriteServer(t, false)
	text, isErr := callTool(t, s, "cf_dns_write", map[string]any{
		"zone": "example.com", "action": "update",
		"record_id": "rec-1", "content": "9.9.9.9",
	})
	if isErr {
		t.Fatalf("update 不应失败：%s", text)
	}

	call := cf.calls[0]
	if call.Method != http.MethodPatch {
		t.Errorf("update 应使用 PATCH，实际 %s", call.Method)
	}
	if call.Path != "/zones/zone-example.com/dns_records/rec-1" {
		t.Errorf("路径不符：%s", call.Path)
	}

	// 关键：只改 content 时，body 里不能出现 type/name/proxied 等
	// 否则会把未提及的配置一并覆盖（例如把代理状态关掉）
	body := call.Body.(map[string]any)
	if len(body) != 1 {
		t.Errorf("body 应只含 content，实际 %v", body)
	}
	if body["content"] != "9.9.9.9" {
		t.Errorf("content 不符：%v", body["content"])
	}
	for _, absent := range []string{"type", "name", "proxied", "ttl", "priority"} {
		if _, exists := body[absent]; exists {
			t.Errorf("update 不应补上未提供的 %s：%v", absent, body)
		}
	}
}

// update 显式传 proxied=false 是合法意图，必须保留（不能当成"没提供"）
func TestDNSWriteUpdateKeepsExplicitFalse(t *testing.T) {
	s, cf := newDNSWriteServer(t, false)
	_, isErr := callTool(t, s, "cf_dns_write", map[string]any{
		"zone": "example.com", "action": "update",
		"record_id": "rec-1", "proxied": false, "ttl": float64(0),
	})
	if isErr {
		t.Fatal("只改 proxied 不应失败")
	}

	body := cf.calls[0].Body.(map[string]any)
	// proxied=false 与 ttl=0 都必须保留：显式传 false 的意图是"关掉代理"
	if v, exists := body["proxied"]; !exists || v != false {
		t.Errorf("显式 proxied=false 应保留：%v", body)
	}
	if v, exists := body["ttl"]; !exists || v != float64(0) {
		t.Errorf("显式 ttl=0 应保留：%v", body)
	}
}

// delete：DELETE 到 /zones/{id}/dns_records/{recordID}，不带 body
func TestDNSWriteDeleteRequest(t *testing.T) {
	s, cf := newDNSWriteServer(t, false)
	text, isErr := callTool(t, s, "cf_dns_write", map[string]any{
		"zone": "example.com", "action": "delete", "record_id": "rec-1",
	})
	if isErr {
		t.Fatalf("delete 不应失败：%s", text)
	}

	call := cf.calls[0]
	if call.Method != http.MethodDelete {
		t.Errorf("delete 应使用 DELETE，实际 %s", call.Method)
	}
	if call.Path != "/zones/zone-example.com/dns_records/rec-1" {
		t.Errorf("路径不符：%s", call.Path)
	}
	if call.Body != nil {
		t.Errorf("delete 不应带 body：%v", call.Body)
	}
	if !strings.Contains(text, "已删除") {
		t.Errorf("结果应说明已删除：%s", text)
	}
}

// ─── 其它 ───────────────────────────────────────────────

// zone 无法解析时错误应透传，且不继续发写请求
func TestDNSWriteZoneNotFound(t *testing.T) {
	s, cf := newDNSWriteServer(t, false)
	text, isErr := callTool(t, s, "cf_dns_write", map[string]any{
		"zone": "missing.com", "action": "create",
		"type": "A", "name": "www.missing.com", "content": "1.2.3.4",
	})
	if !isErr {
		t.Fatalf("域名不存在应报错：%s", text)
	}
	if !strings.Contains(text, "找不到域名") {
		t.Errorf("错误信息不符：%s", text)
	}
	// ResolveZoneID 不算写请求，但写请求本身不该发出
	for _, c := range cf.calls {
		if c.Method != http.MethodGet {
			t.Errorf("zone 解析失败后不应发写请求：%+v", c)
		}
	}
}

// 多账户未指定时应要求显式指定（与其它工具一致的语义）
func TestDNSWriteRequiresAccountWhenAmbiguous(t *testing.T) {
	store := &stubAccounts{list: []accounts.Account{
		{Name: "A", Token: "cfat_aaaaaaaaaaaaaaaaaaaa", AccountID: "acc-a"},
		{Name: "B", Token: "cfat_bbbbbbbbbbbbbbbbbbbb", AccountID: "acc-b"},
	}}
	cf := &dnsStubCF{}
	s := New(store, cf, "test")

	text, isErr := callTool(t, s, "cf_dns_write", map[string]any{
		"zone": "example.com", "action": "create",
		"type": "A", "name": "www.example.com", "content": "1.2.3.4",
	})
	if !isErr {
		t.Fatalf("多账户未指定应报错：%s", text)
	}
	if !strings.Contains(text, "请用 account 参数指定") {
		t.Errorf("错误应提示指定账户：%s", text)
	}
	if len(cf.calls) != 0 {
		t.Errorf("不应发起请求：%+v", cf.calls)
	}
}

// 工具描述必须包含写操作风险提示
func TestDNSWriteToolWarnsAboutMutation(t *testing.T) {
	tl := dnsWriteTool()
	if !strings.Contains(tl.Description, "写操作") {
		t.Error("描述应标明这是写操作")
	}
	if !strings.Contains(tl.Description, "真实改动线上解析") {
		t.Error("描述应警告会真实改动线上解析")
	}
	if !strings.Contains(tl.Description, "CF_READONLY") {
		t.Error("描述应说明只读模式会被拒绝")
	}

	// schema 必须声明 zone 与 action 必填，且 action 限定三个枚举值
	required, _ := tl.InputSchema["required"].([]string)
	if len(required) != 2 {
		t.Errorf("required 应为 [zone action]，实际 %v", tl.InputSchema["required"])
	}
	props, _ := tl.InputSchema["properties"].(map[string]any)
	action, _ := props["action"].(map[string]any)
	enum, _ := action["enum"].([]string)
	if len(enum) != 3 {
		t.Errorf("action 应有 3 个枚举值，实际 %v", enum)
	}
}

// buildDNSBody 的单元测试：空串视为未提供，显式零值保留
func TestBuildDNSBody(t *testing.T) {
	body := buildDNSBody(map[string]any{
		"type":     "  A  ", // 前后空白应被裁掉
		"name":     "",      // 空串视为未提供
		"content":  "1.2.3.4",
		"proxied":  false, // 显式 false 必须保留
		"ttl":      float64(0),
		"priority": nil, // nil 视为未提供
	})

	if body["type"] != "A" {
		t.Errorf("type 应裁掉空白，实际 %v", body["type"])
	}
	if _, exists := body["name"]; exists {
		t.Errorf("空串不应进入 body：%v", body)
	}
	if _, exists := body["priority"]; exists {
		t.Errorf("nil 不应进入 body：%v", body)
	}
	if v, exists := body["proxied"]; !exists || v != false {
		t.Errorf("显式 false 应保留：%v", body)
	}
	if v, exists := body["ttl"]; !exists || v != float64(0) {
		t.Errorf("显式 0 应保留：%v", body)
	}
}

// ─── 只读守卫：cf_request 也是写入通道 ───────────────────

// cf_request 能对任意端点发任意方法，是唯一能绕过 cf_dns_write 守卫的通道。
// 只读模式下必须把非安全方法全部拦下，否则 CF_READONLY 形同虚设。
func TestRequestReadOnlyBlocksWriteMethods(t *testing.T) {
	s, cf := newDNSWriteServer(t, true) // 只读开启

	for _, method := range []string{"POST", "PUT", "PATCH", "DELETE", "post", "delete"} {
		text, isErr := callTool(t, s, "cf_request", map[string]any{
			"method": method,
			"path":   "/accounts/{account_id}/dns_records",
		})
		if !isErr {
			t.Errorf("只读模式下 %s 应被拒绝：%s", method, text)
			continue
		}
		if !strings.Contains(text, "只读模式") || !strings.Contains(text, "CF_READONLY") {
			t.Errorf("%s 的拒绝信息应说明只读模式与配置项：%s", method, text)
		}
	}
	if len(cf.calls) != 0 {
		t.Errorf("只读模式下不应发起任何请求，实际 %d 次：%+v", len(cf.calls), cf.calls)
	}
}

// 只读模式下 GET/HEAD/OPTIONS 必须放行（只读模式不该妨碍正常查询）
func TestRequestReadOnlyAllowsSafeMethods(t *testing.T) {
	s, cf := newDNSWriteServer(t, true)

	for _, method := range []string{"GET", "get", "HEAD", "OPTIONS"} {
		text, isErr := callTool(t, s, "cf_request", map[string]any{
			"method": method,
			"path":   "/accounts/{account_id}/tokens/verify",
		})
		if isErr {
			t.Errorf("只读模式下 %s 应放行，实际被拒：%s", method, text)
		}
	}
	if len(cf.calls) != len([]string{"GET", "get", "HEAD", "OPTIONS"}) {
		t.Errorf("每个安全方法都应真正发出请求，实际 %d 次", len(cf.calls))
	}
}

// 未指定 method 时默认 GET，只读模式下应放行
func TestRequestReadOnlyDefaultMethodIsGet(t *testing.T) {
	s, cf := newDNSWriteServer(t, true)
	_, isErr := callTool(t, s, "cf_request", map[string]any{
		"path": "/accounts/{account_id}/tokens/verify",
	})
	if isErr {
		t.Error("缺省 method 视为 GET，只读模式下应放行")
	}
	if len(cf.calls) != 1 {
		t.Errorf("应发出 1 次请求，实际 %d", len(cf.calls))
	}
}

// 只读守卫必须在 ResolveAccountID 之前：否则路径里的 {account_id}
// 会先触发一次网络调用，白白消耗配额。
func TestRequestReadOnlyBlocksBeforeResolvingAccount(t *testing.T) {
	store := &stubAccounts{list: []accounts.Account{
		// 故意不给 AccountID，让 ResolveAccountID 成为可观察的网络调用
		{Name: "无 ID 账户", Token: "cfat_aaaaaaaaaaaaaaaaaaaa"},
	}}
	cf := &dnsStubCF{}
	s := NewWithOptions(store, cf, "test", Options{ReadOnly: true})

	text, isErr := callTool(t, s, "cf_request", map[string]any{
		"method": "POST",
		"path":   "/accounts/{account_id}/dns_records",
	})
	if !isErr {
		t.Fatalf("应被只读模式拒绝：%s", text)
	}
	if len(cf.calls) != 0 {
		t.Errorf("被拒绝时不应触发任何请求（含 account_id 解析）：%+v", cf.calls)
	}
}

// 非只读模式下写方法照常放行（守卫不能误伤正常用法）
func TestRequestWritableWhenNotReadOnly(t *testing.T) {
	s, cf := newDNSWriteServer(t, false)
	_, isErr := callTool(t, s, "cf_request", map[string]any{
		"method": "DELETE",
		"path":   "/accounts/{account_id}/dns_records/rec-1",
	})
	if isErr {
		t.Fatal("非只读模式下 DELETE 应放行")
	}
	if len(cf.calls) != 1 {
		t.Errorf("应发出 1 次请求，实际 %d", len(cf.calls))
	}
}

// 两条写入通道的拒绝措辞必须一致，否则用户会以为它们是不同的开关
func TestReadOnlyRejectionWordingConsistent(t *testing.T) {
	ro, _ := newDNSWriteServer(t, true)

	dnsText, _ := callTool(t, ro, "cf_dns_write", map[string]any{
		"zone": "example.com", "action": "delete", "record_id": "rec-1",
	})
	reqText, _ := callTool(t, ro, "cf_request", map[string]any{
		"method": "DELETE", "path": "/zones/x/dns_records/y",
	})

	for _, text := range []string{dnsText, reqText} {
		if !strings.Contains(text, "已启用只读模式（CF_READONLY），拒绝执行") {
			t.Errorf("拒绝措辞应统一：%s", text)
		}
		if !strings.Contains(text, "取消该环境变量后重启服务") {
			t.Errorf("应给出可操作的建议：%s", text)
		}
	}
}

// 只读守卫必须在 requireAccount 之前：只读是配置层面的拒绝，
// 与账户是否存在无关。若排在账户解析之后，只读模式下会先报
// 「账户不存在」，既误导用户，也让守卫覆盖面取决于账户解析结果。
func TestRequestReadOnlyPrecedesAccountLookup(t *testing.T) {
	s, cf := newDNSWriteServer(t, true)

	// 故意传一个不存在的账户：若只读守卫在前，应报只读；
	// 若账户解析在前，会报「不存在账户」——用错误内容区分两者。
	text, isErr := callTool(t, s, "cf_request", map[string]any{
		"account": "根本不存在的账户",
		"method":  "POST",
		"path":    "/accounts/{account_id}/dns_records",
	})
	if !isErr {
		t.Fatalf("应被拒绝：%s", text)
	}
	if strings.Contains(text, "不存在账户") {
		t.Errorf("只读守卫应排在账户解析之前，实际先报了账户错误：%s", text)
	}
	if !strings.Contains(text, "只读模式") {
		t.Errorf("应报只读模式：%s", text)
	}
	if len(cf.calls) != 0 {
		t.Errorf("不应发起任何请求：%+v", cf.calls)
	}
}

// cf_dns_write 的守卫同样排在账户解析之前（两条写入通道顺序一致）
func TestDNSWriteReadOnlyPrecedesAccountLookup(t *testing.T) {
	s, _ := newDNSWriteServer(t, true)

	text, isErr := callTool(t, s, "cf_dns_write", map[string]any{
		"account":   "根本不存在的账户",
		"zone":      "example.com",
		"action":    "delete",
		"record_id": "rec-1",
	})
	if !isErr {
		t.Fatalf("应被拒绝：%s", text)
	}
	if strings.Contains(text, "不存在账户") {
		t.Errorf("只读守卫应排在账户解析之前：%s", text)
	}
	if !strings.Contains(text, "只读模式") {
		t.Errorf("应报只读模式：%s", text)
	}
}

// isSafeHTTPMethod 的边界：只有三个安全方法
func TestIsSafeHTTPMethod(t *testing.T) {
	safe := []string{"GET", "get", "Head", "OPTIONS", "options"}
	for _, m := range safe {
		if !isSafeHTTPMethod(m) {
			t.Errorf("%s 应被视为安全方法", m)
		}
	}
	// 未知方法一律视为写操作：这是有意的保守选择
	unsafe := []string{"POST", "PUT", "PATCH", "DELETE", "", "TRACE", "CONNECT", "WEIRD"}
	for _, m := range unsafe {
		if isSafeHTTPMethod(m) {
			t.Errorf("%s 不应被视为安全方法", m)
		}
	}
}
