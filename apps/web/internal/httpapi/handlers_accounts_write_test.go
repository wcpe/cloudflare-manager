package httpapi

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wcpe/cloudflare-manager/internal/accounts"
	"github.com/wcpe/cloudflare-manager/internal/auth"
)

// newWriteEnv 构造一个使用真实 SQLite 存储（临时目录）的测试环境。
// 用真实存储而不是内存桩，是为了让写操作的语义（唯一约束、事务、
// 删最后一个的拒绝）与生产完全一致。
func newWriteEnv(t *testing.T) (*Server, *accounts.Store, *auth.Manager, string) {
	t.Helper()

	store, err := accounts.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("打开数据库失败: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	if _, err := store.Create(accounts.Account{
		Name: "已有账户", Token: "cfat_aaaaaaaaaaaaaaaaaaaa", AccountID: "acc-aaa",
	}); err != nil {
		t.Fatalf("预置账户失败: %v", err)
	}

	mgr, pw, err := auth.NewManager(filepath.Join(t.TempDir(), "users.json"))
	if err != nil {
		t.Fatalf("初始化认证失败: %v", err)
	}

	s := &Server{
		Store: store,
		CF:    &stubCF{accountID: "probed-id"},
		Auth:  mgr,
		Log:   newLogger(),
	}
	return s, store, mgr, pw
}

// doRequest 用已登录的会话发起请求。
func doRequest(t *testing.T, s *Server, pw, method, path, body string) (int, map[string]any) {
	t.Helper()
	sess, err := s.Auth.Login("admin", pw, "127.0.0.1")
	if err != nil {
		t.Fatalf("登录失败: %v", err)
	}

	req, _ := http.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.AddCookie(&http.Cookie{Name: sessionCookie, Value: sess.Token})

	rec := newRecorder()
	s.Handler().ServeHTTP(rec, req)

	var parsed map[string]any
	if rec.body.Len() > 0 {
		_ = json.Unmarshal([]byte(rec.body.String()), &parsed)
	}
	return rec.status, parsed
}

// recorder 是一个最小的 ResponseWriter 实现。
type recorder struct {
	header http.Header
	status int
	body   strings.Builder
}

func newRecorder() *recorder {
	return &recorder{header: make(http.Header), status: http.StatusOK}
}

func (r *recorder) Header() http.Header { return r.header }

func (r *recorder) Write(b []byte) (int, error) { return r.body.Write(b) }

func (r *recorder) WriteHeader(code int) { r.status = code }

// ─── 新增账户 ────────────────────────────────────────────

func TestCreateAccount(t *testing.T) {
	s, store, _, pw := newWriteEnv(t)

	status, body := doRequest(t, s, pw, http.MethodPost, "/api/accounts",
		`{"name":"新账户","token":"cfat_bbbbbbbbbbbbbbbbbbbb","account_id":"acc-bbb","note":"测试"}`)
	if status != http.StatusCreated {
		t.Fatalf("应返回 201，实际 %d：%v", status, body)
	}

	acc := body["account"].(map[string]any)
	if acc["name"] != "新账户" {
		t.Errorf("名称不符: %v", acc["name"])
	}
	masked := acc["tokenMasked"].(string)
	if strings.Contains(masked, "cfat_bbbbbbbbbbbbbbbbbbbb") {
		t.Error("响应泄露了完整 token")
	}
	if !strings.Contains(masked, "…") {
		t.Errorf("应脱敏: %s", masked)
	}

	if n, _ := store.Count(); n != 2 {
		t.Errorf("库中应有 2 个账户，实际 %d", n)
	}
}

func TestCreateAccountDuplicateName(t *testing.T) {
	s, _, _, pw := newWriteEnv(t)
	status, body := doRequest(t, s, pw, http.MethodPost, "/api/accounts",
		`{"name":"已有账户","token":"cfat_cccccccccccccccccccc","account_id":"acc-ccc"}`)
	if status != http.StatusConflict {
		t.Fatalf("重名应返回 409，实际 %d：%v", status, body)
	}
}

func TestCreateAccountEmptyName(t *testing.T) {
	s, _, _, pw := newWriteEnv(t)
	status, _ := doRequest(t, s, pw, http.MethodPost, "/api/accounts",
		`{"name":"  ","token":"cfat_cccccccccccccccccccc","account_id":"acc-ccc"}`)
	if status != http.StatusBadRequest {
		t.Errorf("空名称应返回 400，实际 %d", status)
	}
}

func TestCreateAccountSlashInName(t *testing.T) {
	s, _, _, pw := newWriteEnv(t)
	status, _ := doRequest(t, s, pw, http.MethodPost, "/api/accounts",
		`{"name":"a/b","token":"cfat_cccccccccccccccccccc","account_id":"acc-ccc"}`)
	if status != http.StatusBadRequest {
		t.Errorf("含斜杠的名称应返回 400，实际 %d", status)
	}
}

// 账户级 token 缺 account_id 时无法定位账户，必须在写入前拒绝
func TestCreateAccountTokenRequiresAccountID(t *testing.T) {
	s, _, _, pw := newWriteEnv(t)
	status, body := doRequest(t, s, pw, http.MethodPost, "/api/accounts",
		`{"name":"缺ID","token":"cfat_cccccccccccccccccccc"}`)
	if status != http.StatusBadRequest {
		t.Fatalf("cfat_ 缺 account_id 应返回 400，实际 %d", status)
	}
	msg := body["error"].(map[string]any)["message"].(string)
	if !strings.Contains(msg, "account_id") {
		t.Errorf("错误应提到 account_id: %s", msg)
	}
}

// 用户级 token 允许不填 account_id，运行时自动探测
func TestCreateAccountUserTokenNoAccountID(t *testing.T) {
	s, store, _, pw := newWriteEnv(t)
	status, _ := doRequest(t, s, pw, http.MethodPost, "/api/accounts",
		`{"name":"用户级","token":"cfut_dddddddddddddddddd"}`)
	if status != http.StatusCreated {
		t.Fatalf("cfut_ 可不填 account_id，实际 %d", status)
	}
	got, ok, _ := store.Get("用户级")
	if !ok || got.AccountID != "" {
		t.Errorf("账户应保存且 account_id 为空: %+v", got)
	}
}

// ─── 修改账户 ────────────────────────────────────────────

func TestUpdateAccountNote(t *testing.T) {
	s, store, _, pw := newWriteEnv(t)

	status, body := doRequest(t, s, pw, http.MethodPatch, "/api/accounts/已有账户",
		`{"note":"新备注"}`)
	if status != http.StatusOK {
		t.Fatalf("应返回 200，实际 %d：%v", status, body)
	}

	got, _, _ := store.Get("已有账户")
	if got.Note != "新备注" {
		t.Errorf("备注未更新: %s", got.Note)
	}
	// token 与 account_id 不应被动到
	if got.Token != "cfat_aaaaaaaaaaaaaaaaaaaa" || got.AccountID != "acc-aaa" {
		t.Errorf("其他字段被意外修改: %+v", got)
	}
}

func TestUpdateAccountToken(t *testing.T) {
	s, store, _, pw := newWriteEnv(t)
	status, _ := doRequest(t, s, pw, http.MethodPatch, "/api/accounts/已有账户",
		`{"token":"cfat_eeeeeeeeeeeeeeeeeeee"}`)
	if status != http.StatusOK {
		t.Fatalf("应返回 200，实际 %d", status)
	}
	got, _, _ := store.Get("已有账户")
	if got.Token != "cfat_eeeeeeeeeeeeeeeeeeee" {
		t.Errorf("token 未更新: %s", got.Token)
	}
}

func TestUpdateAccountEmptyTokenRejected(t *testing.T) {
	s, _, _, pw := newWriteEnv(t)
	status, _ := doRequest(t, s, pw, http.MethodPatch, "/api/accounts/已有账户",
		`{"token":""}`)
	if status != http.StatusBadRequest {
		t.Errorf("空 token 应返回 400，实际 %d", status)
	}
}

func TestUpdateAccountRename(t *testing.T) {
	s, store, _, pw := newWriteEnv(t)
	status, _ := doRequest(t, s, pw, http.MethodPatch, "/api/accounts/已有账户",
		`{"name":"改名后"}`)
	if status != http.StatusOK {
		t.Fatalf("应返回 200，实际 %d", status)
	}
	if _, ok, _ := store.Get("改名后"); !ok {
		t.Error("新名称应可查到")
	}
}

func TestUpdateAccountRenameConflict(t *testing.T) {
	s, store, _, pw := newWriteEnv(t)
	_, _ = store.Create(accounts.Account{Name: "B", Token: "cfat_bbbbbbbbbbbbbbbbbbbb", AccountID: "b"})

	status, _ := doRequest(t, s, pw, http.MethodPatch, "/api/accounts/已有账户", `{"name":"B"}`)
	if status != http.StatusConflict {
		t.Errorf("改名冲突应返回 409，实际 %d", status)
	}
}

func TestUpdateAccountNotFound(t *testing.T) {
	s, _, _, pw := newWriteEnv(t)
	status, _ := doRequest(t, s, pw, http.MethodPatch, "/api/accounts/不存在", `{"note":"x"}`)
	if status != http.StatusNotFound {
		t.Errorf("不存在应返回 404，实际 %d", status)
	}
}

// 改 token 后若变成 cfat_ 但没有 account_id，应拒绝
func TestUpdateAccountTokenKindChangeRequiresID(t *testing.T) {
	s, store, _, pw := newWriteEnv(t)
	_, _ = store.Create(accounts.Account{Name: "用户级", Token: "cfut_dddddddddddddddddd"})

	status, body := doRequest(t, s, pw, http.MethodPatch, "/api/accounts/用户级",
		`{"token":"cfat_ffffffffffffffffffff"}`)
	if status != http.StatusBadRequest {
		t.Fatalf("应返回 400，实际 %d：%v", status, body)
	}
}

// ─── 删除账户 ────────────────────────────────────────────

func TestDeleteAccount(t *testing.T) {
	s, store, _, pw := newWriteEnv(t)
	_, _ = store.Create(accounts.Account{Name: "B", Token: "cfat_bbbbbbbbbbbbbbbbbbbb", AccountID: "b"})

	status, body := doRequest(t, s, pw, http.MethodDelete, "/api/accounts/已有账户", "")
	if status != http.StatusOK {
		t.Fatalf("应返回 200，实际 %d：%v", status, body)
	}

	if _, ok, _ := store.Get("已有账户"); ok {
		t.Error("账户应已删除")
	}
	if n, _ := store.Count(); n != 1 {
		t.Errorf("应剩 1 个，实际 %d", n)
	}
}

// 删到只剩 0 个会让服务无法工作，应拒绝
func TestDeleteLastAccountRejected(t *testing.T) {
	s, _, _, pw := newWriteEnv(t)
	status, body := doRequest(t, s, pw, http.MethodDelete, "/api/accounts/已有账户", "")
	if status != http.StatusBadRequest {
		t.Fatalf("删除唯一账户应返回 400，实际 %d：%v", status, body)
	}
	msg := body["error"].(map[string]any)["message"].(string)
	if !strings.Contains(msg, "至少保留一个账户") {
		t.Errorf("错误信息不符: %s", msg)
	}
}

func TestDeleteAccountNotFound(t *testing.T) {
	s, store, _, pw := newWriteEnv(t)
	_, _ = store.Create(accounts.Account{Name: "B", Token: "cfat_bbbbbbbbbbbbbbbbbbbb", AccountID: "b"})
	status, _ := doRequest(t, s, pw, http.MethodDelete, "/api/accounts/不存在", "")
	if status != http.StatusNotFound {
		t.Errorf("不存在应返回 404，实际 %d", status)
	}
}

// ─── 认证边界 ────────────────────────────────────────────

func TestWriteEndpointsRequireAuth(t *testing.T) {
	s, _, _, _ := newWriteEnv(t)
	cases := []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodPost, "/api/accounts", `{"name":"x","token":"cfut_xxxxxxxxxxxxxxxx"}`},
		{http.MethodPatch, "/api/accounts/已有账户", `{"note":"x"}`},
		{http.MethodDelete, "/api/accounts/已有账户", ""},
		{http.MethodPost, "/api/accounts/verify-token", `{"token":"cfut_xxxxxxxxxxxxxxxx"}`},
	}
	for _, tc := range cases {
		req, _ := http.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
		req.Header.Set("Content-Type", "application/json")
		rec := newRecorder()
		s.Handler().ServeHTTP(rec, req)
		if rec.status != http.StatusUnauthorized {
			t.Errorf("%s %s 未登录应返回 401，实际 %d", tc.method, tc.path, rec.status)
		}
	}
}

// ─── token 校验接口 ──────────────────────────────────────

func TestVerifyTokenEmptyRejected(t *testing.T) {
	s, _, _, pw := newWriteEnv(t)
	status, _ := doRequest(t, s, pw, http.MethodPost, "/api/accounts/verify-token", `{"token":""}`)
	if status != http.StatusBadRequest {
		t.Errorf("空 token 应返回 400，实际 %d", status)
	}
}

// cfat_ 无 account_id 时无法校验，应明确提示而不是报错
func TestVerifyAccountTokenNeedsAccountID(t *testing.T) {
	s, _, _, pw := newWriteEnv(t)
	status, body := doRequest(t, s, pw, http.MethodPost, "/api/accounts/verify-token",
		`{"token":"cfat_bbbbbbbbbbbbbbbbbbbb"}`)
	if status != http.StatusOK {
		t.Fatalf("应返回 200，实际 %d", status)
	}
	if body["valid"] != false {
		t.Errorf("应标记为无效: %v", body)
	}
	if body["needsAccountID"] != true {
		t.Errorf("应提示需要 account_id: %v", body)
	}
}

// ─── 规模：上百个账户是改用 SQLite 的核心理由 ────────────

func TestCreateManyAccountsViaAPI(t *testing.T) {
	s, store, _, pw := newWriteEnv(t)

	for i := 0; i < 30; i++ {
		body := `{"name":"批量账户` + itoa(i) + `","token":"cfat_token` + itoa(i) + `aaaaaaaaaaaa","account_id":"acc` + itoa(i) + `"}`
		status, resp := doRequest(t, s, pw, http.MethodPost, "/api/accounts", body)
		if status != http.StatusCreated {
			t.Fatalf("第 %d 个创建失败: %d %v", i, status, resp)
		}
	}

	n, _ := store.Count()
	if n != 31 { // 30 个新增 + 1 个预置
		t.Errorf("应有 31 个账户，实际 %d", n)
	}

	// 列表接口应能返回全部
	status, resp := doRequest(t, s, pw, http.MethodGet, "/api/accounts", "")
	if status != http.StatusOK {
		t.Fatalf("列表应成功: %d", status)
	}
	list := resp["accounts"].([]any)
	if len(list) != 31 {
		t.Errorf("列表应返回 31 个，实际 %d", len(list))
	}
}

// itoa 避免为测试引入 strconv
func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [12]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}
