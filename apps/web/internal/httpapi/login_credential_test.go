package httpapi

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/wcpe/cloudflare-manager/internal/accounts"
)

// 控制台登录凭据（明文备忘）的测试重点：
//
//  1. 密码必须能原样存取——含特殊字符时不能被 TrimSpace 或转义破坏；
//  2. 但**不能**出现在账户列表里，否则打开页面就整批泄露；
//  3. 只有在显式的 login-credential 接口里才返回明文。

// TestLoginCredentialRoundTrip 验证密码含特殊字符时能原样存取。
//
// 真实密码可能含 ] > / , # = 之类字符，任何一步 trim/转义都会静默改坏它。
func TestLoginCredentialRoundTrip(t *testing.T) {
	stub := &stubCF{responses: map[string]string{}, accountID: "accid1"}
	s, _ := newAlertTestServer(t, stub)

	const pw = "jb/#Yt3yYzk=Vy7Q]>/,"
	if _, err := s.Store.Update("巡检账户", accounts.Patch{
		LoginEmail:    ptrString("owner@example.com"),
		LoginPassword: ptrString(pw),
	}); err != nil {
		t.Fatalf("保存登录凭据失败: %v", err)
	}

	acc, ok, err := s.Store.Get("巡检账户")
	if err != nil || !ok {
		t.Fatalf("读取账户失败: ok=%v err=%v", ok, err)
	}
	if acc.LoginPassword != pw {
		t.Fatalf("密码被改动：期望 %q，实际 %q", pw, acc.LoginPassword)
	}
	if acc.LoginEmail != "owner@example.com" {
		t.Fatalf("登录邮箱不对：%q", acc.LoginEmail)
	}
}

// TestLoginPasswordNotInAccountList 验证密码不出现在账户列表响应里。
//
// 这是最关键的安全约束：列表接口会在每次打开页面时被调用，
// 明文密码若混在里面，等于整批泄露到浏览器与 DevTools。
func TestLoginPasswordNotInAccountList(t *testing.T) {
	stub := &stubCF{responses: map[string]string{}, accountID: "accid1"}
	s, _ := newAlertTestServer(t, stub)

	const pw = "SuperSecret!Passw0rd"
	if _, err := s.Store.Update("巡检账户", accounts.Patch{
		LoginEmail:    ptrString("owner@example.com"),
		LoginPassword: ptrString(pw),
	}); err != nil {
		t.Fatalf("保存失败: %v", err)
	}

	rec := httptest.NewRecorder()
	s.handleAccounts(rec, httptest.NewRequest("GET", "/api/accounts", nil))
	body := rec.Body.String()

	if strings.Contains(body, pw) {
		t.Fatal("账户列表泄露了明文登录密码")
	}
	// 但要能看出「有没有存过」，否则界面无法提示
	if !strings.Contains(body, `"hasLoginPassword":true`) {
		t.Fatalf("应返回 hasLoginPassword 标记，实际：%s", body)
	}
	if !strings.Contains(body, "owner@example.com") {
		t.Fatal("登录邮箱应正常返回（它本身不是秘密）")
	}
}

// TestLoginCredentialEndpoint 验证专门接口能返回明文，并明确标注存储形式。
func TestLoginCredentialEndpoint(t *testing.T) {
	stub := &stubCF{responses: map[string]string{}, accountID: "accid1"}
	s, _ := newAlertTestServer(t, stub)

	const pw = "p@ss with space"
	if _, err := s.Store.Update("巡检账户", accounts.Patch{
		LoginEmail:    ptrString("owner@example.com"),
		LoginPassword: ptrString(pw),
	}); err != nil {
		t.Fatalf("保存失败: %v", err)
	}

	req := httptest.NewRequest("GET", "/api/accounts/x/login-credential", nil)
	req.SetPathValue("name", "巡检账户")
	rec := httptest.NewRecorder()
	s.handleLoginCredential(rec, req)

	if rec.Code != 200 {
		t.Fatalf("状态码应为 200，得到 %d：%s", rec.Code, rec.Body.String())
	}

	var resp struct {
		Email    string `json:"email"`
		Password string `json:"password"`
		Storage  string `json:"storage"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if resp.Password != pw {
		t.Fatalf("密码不对：期望 %q，实际 %q", pw, resp.Password)
	}
	if resp.Email != "owner@example.com" {
		t.Fatalf("邮箱不对：%q", resp.Email)
	}
	// 必须如实告知是明文存储，不能让人误以为已加密
	if resp.Storage != "plaintext" {
		t.Fatalf("storage 应标注为 plaintext，得到 %q", resp.Storage)
	}
}

// TestLoginCredential404 验证账户不存在时返回 404。
func TestLoginCredential404(t *testing.T) {
	stub := &stubCF{responses: map[string]string{}, accountID: "accid1"}
	s, _ := newAlertTestServer(t, stub)

	req := httptest.NewRequest("GET", "/api/accounts/x/login-credential", nil)
	req.SetPathValue("name", "不存在的账户")
	rec := httptest.NewRecorder()
	s.handleLoginCredential(rec, req)

	if rec.Code != 404 {
		t.Fatalf("应为 404，得到 %d", rec.Code)
	}
}

// TestLoginPasswordUpdateKeepsOldWhenOmitted 验证不传密码时保持原值。
//
// 「只改备注」不应该把密码清空——表单里密码留空表示不修改。
func TestLoginPasswordUpdateKeepsOldWhenOmitted(t *testing.T) {
	stub := &stubCF{responses: map[string]string{}, accountID: "accid1"}
	s, _ := newAlertTestServer(t, stub)

	if _, err := s.Store.Update("巡检账户", accounts.Patch{
		LoginPassword: ptrString("OriginalPass123"),
	}); err != nil {
		t.Fatalf("保存失败: %v", err)
	}

	// 只改备注，不动密码
	if _, err := s.Store.Update("巡检账户", accounts.Patch{
		Remark: ptrString("仅更新备注"),
	}); err != nil {
		t.Fatalf("更新备注失败: %v", err)
	}

	acc, _, _ := s.Store.Get("巡检账户")
	if acc.LoginPassword != "OriginalPass123" {
		t.Fatalf("密码被意外清空或改动：%q", acc.LoginPassword)
	}
	if acc.Remark != "仅更新备注" {
		t.Fatalf("备注未更新：%q", acc.Remark)
	}
}

// TestLoginCredentialOptional 验证登录凭据是**可选**的，不是必填。
//
// 这是一个备忘功能：大多数账户不会填，只有需要时补上。
// 因此留空必须能正常创建与读取，不能被当成校验失败。
func TestLoginCredentialOptional(t *testing.T) {
	stub := &stubCF{responses: map[string]string{}, accountID: "accid1"}
	s, _ := newAlertTestServer(t, stub)

	// 完全不传 login 字段
	created, err := s.Store.Create(accounts.Account{
		Name:      "无凭据账户",
		Token:     "cfat_dddddddddddddddddddd",
		AccountID: "accnologin",
	})
	if err != nil {
		t.Fatalf("不填登录凭据应能成功创建，却报错: %v", err)
	}
	if created.LoginEmail != "" || created.LoginPassword != "" {
		t.Fatalf("留空时应为空值，得到 %q / %q", created.LoginEmail, created.LoginPassword)
	}

	// 列表里应标记为「没有密码」，而不是报错或缺字段
	acc, ok, err := s.Store.Get("无凭据账户")
	if err != nil || !ok {
		t.Fatalf("读取失败: ok=%v err=%v", ok, err)
	}
	view := toView(acc)
	if view.HasLoginPassword {
		t.Fatal("未填密码时 hasLoginPassword 应为 false")
	}
	if view.LoginEmail != "" {
		t.Fatalf("未填邮箱时应为空，得到 %q", view.LoginEmail)
	}

	// 之后想补也可以随时补上
	if _, err := s.Store.Update("无凭据账户", accounts.Patch{
		LoginEmail:    ptrString("later@example.com"),
		LoginPassword: ptrString("LaterPass123"),
	}); err != nil {
		t.Fatalf("后补登录凭据失败: %v", err)
	}
	acc2, _, _ := s.Store.Get("无凭据账户")
	if acc2.LoginPassword != "LaterPass123" {
		t.Fatalf("后补的密码未生效：%q", acc2.LoginPassword)
	}
}

// TestLoginCredentialSurvivesCreate 验证创建账户时可以直接带上登录凭据。
func TestLoginCredentialSurvivesCreate(t *testing.T) {
	stub := &stubCF{responses: map[string]string{}, accountID: "accid1"}
	s, _ := newAlertTestServer(t, stub)

	const pw = "createPass$123"
	created, err := s.Store.Create(accounts.Account{
		Name:          "新账户",
		Token:         "cfat_cccccccccccccccccccc",
		AccountID:     "accnew",
		LoginEmail:    "new@example.com",
		LoginPassword: pw,
	})
	if err != nil {
		t.Fatalf("创建失败: %v", err)
	}
	if created.LoginPassword != pw {
		t.Fatalf("创建返回的密码不对：%q", created.LoginPassword)
	}

	// 重新读出确认已落库
	acc, ok, _ := s.Store.Get("新账户")
	if !ok {
		t.Fatal("创建后读不到账户")
	}
	if acc.LoginPassword != pw {
		t.Fatalf("落库后密码不对：%q", acc.LoginPassword)
	}
}

// ptrString 是取字符串地址的小工具，便于构造 Patch。
func ptrString(s string) *string { return &s }
