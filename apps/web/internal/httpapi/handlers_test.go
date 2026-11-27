package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wcpe/cloudflare-manager/internal/accounts"
	"github.com/wcpe/cloudflare-manager/internal/auth"
	"github.com/wcpe/cloudflare-manager/internal/cfapi"
)

// 桩 Cloudflare 客户端，按路径返回预设响应
type stubCF struct {
	responses map[string]string // path 前缀 -> result JSON
	errors    map[string]error
	accountID string
	// graphqlData 是 GraphQL 查询返回的 data 片段
	graphqlData string
}

func (s *stubCF) Do(_ context.Context, _ accounts.Account, req cfapi.Request) (json.RawMessage, *cfapi.ResultInfo, error) {
	for prefix, err := range s.errors {
		if strings.HasPrefix(req.Path, prefix) {
			return nil, nil, err
		}
	}
	// 选最长匹配的前缀：更具体的路径应优先，
	// 否则 "/cfd_tunnel" 会先于 "/cfd_tunnel/xxx/configurations" 命中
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

func (s *stubCF) ResolveAccountID(_ context.Context, _ accounts.Account) (string, error) {
	if s.accountID != "" {
		return s.accountID, nil
	}
	return "test-account-id", nil
}

// DoGraphQL 返回预置的 data 片段。
// 测试里用 graphqlData 指定，未设置时返回空对象。
func (s *stubCF) DoGraphQL(_ context.Context, _ accounts.Account, _ string, _ map[string]any) (json.RawMessage, error) {
	if err, ok := s.errors["/graphql"]; ok {
		return nil, err
	}
	if s.graphqlData != "" {
		return json.RawMessage(s.graphqlData), nil
	}
	return json.RawMessage(`{}`), nil
}

func (s *stubCF) ResolveZoneID(_ context.Context, _ accounts.Account, zone string) (string, error) {
	if zone == "missing.com" {
		return "", &cfapi.Error{Message: "找不到域名 missing.com"}
	}
	return "test-zone-id", nil
}

// 测试用的服务器与登录后的 Cookie
type testEnv struct {
	srv    *httptest.Server
	client *http.Client
	cookie *http.Cookie
	mgr    *auth.Manager
	cf     *stubCF
	store  *accounts.Store
}

func newTestEnv(t *testing.T) *testEnv {
	t.Helper()

	dir := t.TempDir()
	store, err := accounts.Open(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatalf("打开数据库失败: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	// 预置两个账户，供各端点测试使用
	for _, a := range []accounts.Account{
		{Name: "账户一", Token: "cfat_aaaaaaaaaaaaaaaaaaa", AccountID: "acc1"},
		{Name: "账户二", Token: "cfat_bbbbbbbbbbbbbbbbbbb", AccountID: "acc2"},
	} {
		if _, err := store.Create(a); err != nil {
			t.Fatalf("预置账户失败: %v", err)
		}
	}

	mgr, pw, err := auth.NewManager(filepath.Join(dir, "users.json"))
	if err != nil {
		t.Fatalf("初始化认证失败: %v", err)
	}

	cf := &stubCF{
		responses: map[string]string{
			"/zones/test-zone-id/dns_records":                   `[{"id":"r1","type":"A","name":"www.example.com","content":"1.2.3.4","proxied":true,"ttl":1}]`,
			"/zones":                                            `[{"id":"test-zone-id","name":"example.com","status":"active","type":"full","name_servers":["ns1"]}]`,
			"/accounts/test-account-id/cfd_tunnel/":             `{"source":"cloudflare","config":{"ingress":[{"hostname":"a.example.com","service":"http://localhost:8080"}]}}`,
			"/accounts/test-account-id/cfd_tunnel":              `[{"id":"t1","name":"home","status":"healthy","tun_type":"cfd_tunnel","config_src":"cloudflare","connections":[{"id":"c1"}]}]`,
			"/accounts/test-account-id/abuse-reports/submitted": `{"reports":[]}`,
			"/accounts/test-account-id/abuse-reports":           `{"reports":null}`,
		},
		accountID: "test-account-id",
	}

	s := &Server{
		Store: store,
		CF:    cf,
		Auth:  mgr,
		Log:   newLogger(),
	}

	ts := httptest.NewServer(s.Handler())
	t.Cleanup(ts.Close)

	// 登录取得 Cookie
	body := fmt.Sprintf(`{"username":"admin","password":%q}`, pw)
	resp, err := http.Post(ts.URL+"/api/login", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatalf("登录请求失败: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("登录应成功，实际状态码 %d", resp.StatusCode)
	}

	var got *http.Cookie
	for _, c := range resp.Cookies() {
		if c.Name == sessionCookie {
			got = c
		}
	}
	if got == nil {
		t.Fatal("登录后应下发会话 Cookie")
	}

	jar := &cookieJar{cookie: got}
	return &testEnv{
		srv:    ts,
		client: &http.Client{Transport: &jarTransport{jar: jar}},
		cookie: got,
		mgr:    mgr,
		cf:     cf,
		store:  store,
	}
}

// 简单的 Cookie 注入传输层，模拟浏览器
type cookieJar struct{ cookie *http.Cookie }

type jarTransport struct{ jar *cookieJar }

func (t *jarTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if t.jar != nil && t.jar.cookie != nil {
		req.AddCookie(t.jar.cookie)
	}
	return http.DefaultTransport.RoundTrip(req)
}

func (e *testEnv) get(t *testing.T, path string) (*http.Response, map[string]any) {
	t.Helper()
	resp, err := e.client.Get(e.srv.URL + path)
	if err != nil {
		t.Fatalf("请求 %s 失败: %v", path, err)
	}
	t.Cleanup(func() { _ = resp.Body.Close() })

	var body map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&body)
	return resp, body
}

func TestUnauthenticatedReturns401(t *testing.T) {
	env := newTestEnv(t)
	// 不带 Cookie 的干净客户端
	clean := &http.Client{}

	paths := []string{
		"/api/me",
		"/api/accounts",
		"/api/accounts/账户一/zones",
		"/api/accounts/账户一/tunnels",
		"/api/accounts/账户一/abuse-reports",
	}
	for _, p := range paths {
		resp, err := clean.Get(env.srv.URL + p)
		if err != nil {
			t.Fatalf("请求 %s 失败: %v", p, err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("%s 未登录应返回 401，实际 %d", p, resp.StatusCode)
		}
	}
}

func TestAccountsNotLeakingToken(t *testing.T) {
	env := newTestEnv(t)
	resp, body := env.get(t, "/api/accounts")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("应返回 200，实际 %d", resp.StatusCode)
	}

	raw, _ := json.Marshal(body)
	text := string(raw)
	if strings.Contains(text, "cfat_aaaaaaaaaaaaaaaaaaa") {
		t.Error("响应中不应出现完整 token")
	}
	if !strings.Contains(text, "…") {
		t.Error("应包含脱敏后的 token")
	}

	list := body["accounts"].([]any)
	if len(list) != 2 {
		t.Errorf("应返回 2 个账户，实际 %d", len(list))
	}
	first := list[0].(map[string]any)
	if first["kind"] != "cfat" {
		t.Errorf("cfat_ token 应标记为 cfat，实际 %v", first["kind"])
	}
}

func TestZones(t *testing.T) {
	env := newTestEnv(t)
	resp, body := env.get(t, "/api/accounts/账户一/zones")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("应返回 200，实际 %d", resp.StatusCode)
	}
	zones := body["zones"].([]any)
	if len(zones) != 1 {
		t.Fatalf("应返回 1 个域名，实际 %d", len(zones))
	}
	if zones[0].(map[string]any)["name"] != "example.com" {
		t.Errorf("域名不符: %v", zones[0])
	}
}

func TestDNSRequiresZoneParam(t *testing.T) {
	env := newTestEnv(t)
	resp, body := env.get(t, "/api/accounts/账户一/dns")
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("缺 zone 应返回 400，实际 %d", resp.StatusCode)
	}
	msg := body["error"].(map[string]any)["message"].(string)
	if !strings.Contains(msg, "zone") {
		t.Errorf("错误信息应提到 zone，实际: %s", msg)
	}
}

func TestDNSRecords(t *testing.T) {
	env := newTestEnv(t)
	resp, body := env.get(t, "/api/accounts/账户一/dns?zone=example.com")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("应返回 200，实际 %d", resp.StatusCode)
	}
	records := body["records"].([]any)
	if len(records) != 1 {
		t.Fatalf("应返回 1 条记录，实际 %d", len(records))
	}
	rec := records[0].(map[string]any)
	if rec["type"] != "A" || rec["content"] != "1.2.3.4" {
		t.Errorf("记录内容不符: %v", rec)
	}
}

func TestDNSZoneNotFound(t *testing.T) {
	env := newTestEnv(t)
	resp, body := env.get(t, "/api/accounts/账户一/dns?zone=missing.com")
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("域名不存在应返回 400，实际 %d", resp.StatusCode)
	}
	msg := body["error"].(map[string]any)["message"].(string)
	if !strings.Contains(msg, "找不到域名") {
		t.Errorf("错误信息不符: %s", msg)
	}
}

func TestTunnels(t *testing.T) {
	env := newTestEnv(t)
	resp, body := env.get(t, "/api/accounts/账户一/tunnels")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("应返回 200，实际 %d", resp.StatusCode)
	}
	tunnels := body["tunnels"].([]any)
	if len(tunnels) != 1 {
		t.Fatalf("应返回 1 个 Tunnel，实际 %d", len(tunnels))
	}
	tun := tunnels[0].(map[string]any)
	if tun["status"] != "healthy" {
		t.Errorf("状态不符: %v", tun["status"])
	}
	if tun["connections"].(float64) != 1 {
		t.Errorf("连接数不符: %v", tun["connections"])
	}
}

func TestTunnelConfig(t *testing.T) {
	env := newTestEnv(t)
	resp, body := env.get(t, "/api/accounts/账户一/tunnels/t1/config")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("应返回 200，实际 %d", resp.StatusCode)
	}
	if body["source"] != "cloudflare" {
		t.Errorf("source 应为 cloudflare，实际 %v", body["source"])
	}
	if body["config"] == nil {
		t.Error("应返回 ingress 配置")
	}
}

func TestTunnelConfigLocalSource(t *testing.T) {
	env := newTestEnv(t)
	env.cf.responses["/accounts/test-account-id/cfd_tunnel/"] = `{"source":"local"}`
	resp, body := env.get(t, "/api/accounts/账户一/tunnels/t1/config")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("应返回 200，实际 %d", resp.StatusCode)
	}
	if body["note"] == nil {
		t.Error("local 模式应给出说明")
	}
}

func TestAbuseReportsEmpty(t *testing.T) {
	env := newTestEnv(t)
	resp, body := env.get(t, "/api/accounts/账户一/abuse-reports")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("应返回 200，实际 %d", resp.StatusCode)
	}
	if body["empty"] != true {
		t.Errorf("reports 为 null 时应标记 empty=true，实际 %v", body["empty"])
	}
}

func TestAbuseReportsInvalidAction(t *testing.T) {
	env := newTestEnv(t)
	resp, _ := env.get(t, "/api/accounts/账户一/abuse-reports?action=invalid")
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("非法 action 应返回 400，实际 %d", resp.StatusCode)
	}
}

func TestAbuseReportsInvalidStatus(t *testing.T) {
	env := newTestEnv(t)
	resp, _ := env.get(t, "/api/accounts/账户一/abuse-reports?status=bogus")
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("非法 status 应返回 400，实际 %d", resp.StatusCode)
	}
}

func TestAbuseReportsInvalidType(t *testing.T) {
	env := newTestEnv(t)
	resp, _ := env.get(t, "/api/accounts/账户一/abuse-reports?type=BOGUS")
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("非法 type 应返回 400，实际 %d", resp.StatusCode)
	}
}

func TestUnknownAccount404(t *testing.T) {
	env := newTestEnv(t)
	resp, _ := env.get(t, "/api/accounts/不存在的账户/zones")
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("未知账户应返回 404，实际 %d", resp.StatusCode)
	}
}

func TestUnsupportedMethodReturns405(t *testing.T) {
	env := newTestEnv(t)
	// PUT 未被注册到任何 /api 路径，应返回 405 而非 404，
	// 这样客户端能区分「方法不对」与「路径不存在」
	for _, tc := range []struct {
		method string
		path   string
	}{
		{http.MethodPut, "/api/accounts"},
		{http.MethodPut, "/api/accounts/账户一"},
		{http.MethodDelete, "/api/me"},
	} {
		req, _ := http.NewRequest(tc.method, env.srv.URL+tc.path, nil)
		req.AddCookie(env.cookie)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("%s %s 请求失败: %v", tc.method, tc.path, err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusMethodNotAllowed {
			t.Errorf("%s %s 应返回 405，实际 %d", tc.method, tc.path, resp.StatusCode)
		}
	}
}

// 未配置可写存储时，写操作应明确返回 501 而不是静默失败或 500
// 写操作在登录后应真实生效，落库并返回 201。
// 这里同时验证「新增的账户能被后续读取看到」，确保存储真的被写入。
func TestCreateAccountPersists(t *testing.T) {
	env := newTestEnv(t)
	req, _ := http.NewRequest(http.MethodPost, env.srv.URL+"/api/accounts",
		strings.NewReader(`{"name":"持久化账户","token":"cfut_xxxxxxxxxxxxxxxx","note":"来自测试"}`))
	req.Header.Set("Content-Type", "application/json")
	req.AddCookie(env.cookie)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("请求失败: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("应返回 201，实际 %d", resp.StatusCode)
	}

	// 通过存储直接确认落库
	got, ok, err := env.store.Get("持久化账户")
	if err != nil {
		t.Fatalf("查询失败: %v", err)
	}
	if !ok {
		t.Fatal("新增的账户应已落库")
	}
	if got.Note != "来自测试" {
		t.Errorf("备注不符: %s", got.Note)
	}
}

func TestUnknownAPIPath404(t *testing.T) {
	env := newTestEnv(t)
	resp, _ := env.get(t, "/api/not-a-real-endpoint")
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("未知 API 路径应返回 404，实际 %d", resp.StatusCode)
	}
}

func TestLogoutInvalidatesSession(t *testing.T) {
	env := newTestEnv(t)

	req, _ := http.NewRequest(http.MethodPost, env.srv.URL+"/api/logout", nil)
	req.AddCookie(env.cookie)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("登出请求失败: %v", err)
	}
	_ = resp.Body.Close()

	// 登出后再用原 Cookie 访问应 401
	req2, _ := http.NewRequest(http.MethodGet, env.srv.URL+"/api/accounts", nil)
	req2.AddCookie(env.cookie)
	resp2, err := http.DefaultClient.Do(req2)
	if err != nil {
		t.Fatalf("请求失败: %v", err)
	}
	defer func() { _ = resp2.Body.Close() }()
	if resp2.StatusCode != http.StatusUnauthorized {
		t.Errorf("登出后应返回 401，实际 %d", resp2.StatusCode)
	}
}

func TestLoginRateLimit(t *testing.T) {
	dir := t.TempDir()
	store, err := accounts.Open(filepath.Join(dir, "empty.db"))
	if err != nil {
		t.Fatalf("打开数据库失败: %v", err)
	}
	defer func() { _ = store.Close() }()
	mgr, _, err := auth.NewManager(filepath.Join(dir, "users.json"))
	if err != nil {
		t.Fatalf("初始化失败: %v", err)
	}

	s := &Server{Store: store, CF: &stubCF{}, Auth: mgr, Log: newLogger()}
	ts := httptest.NewServer(s.Handler())
	defer ts.Close()

	body := `{"username":"admin","password":"wrong"}`
	var lastStatus int
	for i := 0; i < 6; i++ {
		resp, err := http.Post(ts.URL+"/api/login", "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatalf("请求失败: %v", err)
		}
		lastStatus = resp.StatusCode
		_ = resp.Body.Close()
	}
	if lastStatus != http.StatusTooManyRequests {
		t.Errorf("连续失败 6 次后应返回 429，实际 %d", lastStatus)
	}
}

func TestSecurityHeaders(t *testing.T) {
	env := newTestEnv(t)
	resp, _ := env.get(t, "/api/accounts")

	checks := map[string]string{
		"X-Content-Type-Options": "nosniff",
		"X-Frame-Options":        "DENY",
		"Cache-Control":          "no-store",
	}
	for header, want := range checks {
		if got := resp.Header.Get(header); got != want {
			t.Errorf("%s 应为 %q，实际 %q", header, want, got)
		}
	}
}

func TestAccountTokenWithoutAccountID(t *testing.T) {
	dir := t.TempDir()
	store, err := accounts.Open(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatalf("打开数据库失败: %v", err)
	}
	defer func() { _ = store.Close() }()

	// 预置一个缺 account_id 的 cfat_ 账户
	if _, err := store.Create(accounts.Account{
		Name: "缺ID", Token: "cfat_cccccccccccccccccc",
	}); err != nil {
		t.Fatalf("预置账户失败: %v", err)
	}

	mgr, pw, _ := auth.NewManager(filepath.Join(dir, "users.json"))
	s := &Server{
		Store: store,
		CF:    &stubCF{accountID: "x"},
		Auth:  mgr,
		Log:   newLogger(),
	}
	ts := httptest.NewServer(s.Handler())
	defer ts.Close()

	// 登录
	resp, err := http.Post(ts.URL+"/api/login", "application/json",
		strings.NewReader(fmt.Sprintf(`{"username":"admin","password":%q}`, pw)))
	if err != nil {
		t.Fatalf("登录失败: %v", err)
	}
	var cookie *http.Cookie
	for _, c := range resp.Cookies() {
		if c.Name == sessionCookie {
			cookie = c
		}
	}
	_ = resp.Body.Close()

	req, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/accounts/缺ID/zones", nil)
	req.AddCookie(cookie)
	resp2, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("请求失败: %v", err)
	}
	defer func() { _ = resp2.Body.Close() }()

	if resp2.StatusCode != http.StatusBadRequest {
		t.Fatalf("账户级 token 缺 account_id 应返回 400，实际 %d", resp2.StatusCode)
	}
	var body map[string]any
	_ = json.NewDecoder(resp2.Body).Decode(&body)
	msg := body["error"].(map[string]any)["message"].(string)
	if !strings.Contains(msg, "account_id") {
		t.Errorf("错误信息应提示 account_id，实际: %s", msg)
	}
}
