package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/wcpe/cloudflare-manager/internal/accounts"
)

// R2 凭据测试的重点是**不泄露**：
// Secret Access Key 等同密码，任何默认输出里出现明文都算缺陷。

// r2TestServer 构造一个用于 R2 测试的 Server。
func r2TestServer(t *testing.T) *Server {
	t.Helper()
	stub := &stubCF{responses: map[string]string{}, accountID: "accid1"}
	s, _ := newAlertTestServer(t, stub)
	return s
}

// TestR2UpsertAndListMasked 验证保存后列表默认脱敏。
func TestR2UpsertAndListMasked(t *testing.T) {
	s := r2TestServer(t)

	const secret = "FAKE0000000000000000000000000000000000000000000000000000000000ffff"
	saved, err := s.Store.UpsertR2(accounts.R2Credential{
		AccountID: "accid1",
		AccessKey: "FAKE00000000000000000000abcdef01",
		SecretKey: secret,
		Note:      "主存储桶",
	})
	if err != nil {
		t.Fatalf("保存失败: %v", err)
	}
	// 端点未填时应自动推导
	want := "https://accid1.r2.cloudflarestorage.com"
	if saved.Endpoint != want {
		t.Fatalf("端点应自动推导为 %q，得到 %q", want, saved.Endpoint)
	}

	// 默认列表必须脱敏
	rec := httptest.NewRecorder()
	s.handleListR2(rec, httptest.NewRequest("GET", "/api/r2-credentials", nil))
	if rec.Code != 200 {
		t.Fatalf("状态码应为 200，得到 %d", rec.Code)
	}

	body := rec.Body.String()
	if strings.Contains(body, secret) {
		t.Fatal("默认列表泄露了完整 Secret Access Key")
	}
	if !strings.Contains(body, "…") {
		t.Fatal("应返回脱敏形式（含省略号）")
	}
}

// TestR2RevealReturnsPlaintext 验证 reveal=true 才返回明文。
func TestR2RevealReturnsPlaintext(t *testing.T) {
	s := r2TestServer(t)
	const secret = "abcdef1234567890abcdef1234567890"
	if _, err := s.Store.UpsertR2(accounts.R2Credential{
		AccountID: "accid1", AccessKey: "accesskey12345678", SecretKey: secret,
	}); err != nil {
		t.Fatalf("保存失败: %v", err)
	}

	rec := httptest.NewRecorder()
	s.handleListR2(rec, httptest.NewRequest("GET", "/api/r2-credentials?reveal=true", nil))

	if !strings.Contains(rec.Body.String(), secret) {
		t.Fatal("reveal=true 时应返回明文，供复制使用")
	}
}

// TestR2UpsertIsIdempotent 验证同一 accountId 重复保存视为更新而非插入两份。
func TestR2UpsertIsIdempotent(t *testing.T) {
	s := r2TestServer(t)

	for _, secret := range []string{"firstsecret0001", "secondsecret002"} {
		if _, err := s.Store.UpsertR2(accounts.R2Credential{
			AccountID: "accid1", AccessKey: "key0000000000001", SecretKey: secret,
		}); err != nil {
			t.Fatalf("保存失败: %v", err)
		}
	}

	all, err := s.Store.ListR2()
	if err != nil {
		t.Fatalf("读取失败: %v", err)
	}
	if len(all) != 1 {
		t.Fatalf("同一账户应只有一份凭据，实际 %d 份", len(all))
	}
	if all["accid1"].SecretKey != "secondsecret002" {
		t.Fatal("重复保存应覆盖为最新值")
	}
}

// TestR2Validation 验证必填字段校验。
func TestR2Validation(t *testing.T) {
	s := r2TestServer(t)

	cases := []struct {
		name string
		c    accounts.R2Credential
	}{
		{"缺 account_id", accounts.R2Credential{AccessKey: "k", SecretKey: "s"}},
		{"缺 Access Key", accounts.R2Credential{AccountID: "a", SecretKey: "s"}},
		{"缺 Secret", accounts.R2Credential{AccountID: "a", AccessKey: "k"}},
	}
	for _, tc := range cases {
		if _, err := s.Store.UpsertR2(tc.c); err == nil {
			t.Errorf("%s 应报错，但没有", tc.name)
		}
	}
}

// TestR2DeleteCascadesWithAccount 验证删除账户时其 R2 凭据一并清理。
func TestR2DeleteCascadesWithAccount(t *testing.T) {
	s := r2TestServer(t)

	// 先拿到测试账户的 account_id
	acc := acc0(t, s)
	if _, err := s.Store.UpsertR2(accounts.R2Credential{
		AccountID: acc.AccountID, AccessKey: "key0000000000001", SecretKey: "secret0000000001",
	}); err != nil {
		t.Fatalf("保存 R2 失败: %v", err)
	}

	// 现有只有一个账户，Delete 会因「至少保留一个」而失败，这本身也是期望行为
	if _, err := s.Store.Delete(acc.Name); err == nil {
		t.Fatal("删除最后一个账户应被拒绝")
	}

	// 补一个账户后再删，验证 R2 被级联清理
	if _, err := s.Store.Create(accounts.Account{
		Name: "第二个", Token: "cfat_bbbbbbbbbbbbbbbbbbbb", AccountID: "acc2",
	}); err != nil {
		t.Fatalf("创建第二个账户失败: %v", err)
	}
	if _, err := s.Store.Delete(acc.Name); err != nil {
		t.Fatalf("删除账户失败: %v", err)
	}

	all, err := s.Store.ListR2()
	if err != nil {
		t.Fatalf("读取 R2 失败: %v", err)
	}
	if _, still := all[acc.AccountID]; still {
		t.Fatal("账户已删除，其 R2 凭据应一并清理，否则会留下孤儿行")
	}
}

// TestR2HTTPUpsertAndList 走 HTTP 层验证完整链路。
func TestR2HTTPUpsertAndList(t *testing.T) {
	s := r2TestServer(t)

	body := `{"accessKey":"FAKE00000000000000000000abcdef01",
	          "secretKey":"FAKE0000000000000000000000000000000000000000000000000000000000ffff",
	          "note":"测试"}`
	req := httptest.NewRequest(http.MethodPut, "/api/r2-credentials/accid1", strings.NewReader(body))
	req.SetPathValue("accountId", "accid1")
	rec := httptest.NewRecorder()
	s.handleUpsertR2(rec, req)

	if rec.Code != 200 {
		t.Fatalf("保存应成功，得到 %d：%s", rec.Code, rec.Body.String())
	}
	// 保存的响应也不应回显明文 Secret
	if strings.Contains(rec.Body.String(), "FAKE0000000000000000000000000000000000000000000000000000000000ffff") {
		t.Fatal("保存响应泄露了明文 Secret")
	}

	// 列表应能看到这条
	listRec := httptest.NewRecorder()
	s.handleListR2(listRec, httptest.NewRequest("GET", "/api/r2-credentials", nil))
	var resp struct {
		Credentials []r2View `json:"credentials"`
	}
	if err := json.Unmarshal(listRec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("解析列表失败: %v", err)
	}
	if len(resp.Credentials) != 1 {
		t.Fatalf("应列出 1 条凭据，得到 %d", len(resp.Credentials))
	}
	if resp.Credentials[0].AccountID != "accid1" {
		t.Fatalf("accountId 不对: %q", resp.Credentials[0].AccountID)
	}
}

// TestR2DeleteEndpoint 验证删除接口。
func TestR2DeleteEndpoint(t *testing.T) {
	s := r2TestServer(t)
	if _, err := s.Store.UpsertR2(accounts.R2Credential{
		AccountID: "accid1", AccessKey: "key0000000000001", SecretKey: "secret0000000001",
	}); err != nil {
		t.Fatalf("保存失败: %v", err)
	}

	req := httptest.NewRequest(http.MethodDelete, "/api/r2-credentials/accid1", nil)
	req.SetPathValue("accountId", "accid1")
	rec := httptest.NewRecorder()
	s.handleDeleteR2(rec, req)
	if rec.Code != 200 {
		t.Fatalf("删除应成功，得到 %d", rec.Code)
	}

	// 再删一次应返回 404
	rec2 := httptest.NewRecorder()
	req2 := httptest.NewRequest(http.MethodDelete, "/api/r2-credentials/accid1", nil)
	req2.SetPathValue("accountId", "accid1")
	s.handleDeleteR2(rec2, req2)
	if rec2.Code != 404 {
		t.Fatalf("重复删除应返回 404，得到 %d", rec2.Code)
	}
}

// TestR2SecretMasking 验证脱敏函数不泄露短密钥。
func TestR2SecretMasking(t *testing.T) {
	cases := []string{"", "abc", "12345678", "123456789"}
	for _, in := range cases {
		got := accounts.R2Credential{SecretKey: in}.Masked().SecretKey
		if strings.Contains(got, in) && len(in) > 4 {
			t.Errorf("短密钥 %q 未被充分脱敏，得到 %q", in, got)
		}
	}
}
