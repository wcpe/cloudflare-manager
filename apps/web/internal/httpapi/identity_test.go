package httpapi

import (
	"context"
	"testing"

	"github.com/wcpe/cloudflare-manager/internal/accounts"
	"github.com/wcpe/cloudflare-manager/internal/cfapi"
)

// 身份拉取的测试重点在于「能力边界」而非「是否跑通」：
//   - cfat_ token 下 /user 必然失败，必须能优雅回退到账户名解析
//   - 解析不出邮箱时要如实报失败，不能把空值当成成功
//   - 用户手填的值不能被自动拉取覆盖

// identityServer 构造一个只测身份拉取的 Server。
func identityServer(t *testing.T, stub *stubCF) (*Server, *accounts.Store) {
	t.Helper()
	s, store := newAlertTestServer(t, stub)
	return s, store
}

// TestFetchIdentityFromAccountName 验证 cfat_ token 下从账户名解析邮箱。
//
// 这是主路径：账户级 token 无法访问 /user（9109），
// 邮箱只能从 /accounts/{id} 的 name = "<邮箱>'s Account" 里取。
func TestFetchIdentityFromAccountName(t *testing.T) {
	stub := &stubCF{
		responses: map[string]string{
			// 注意：stubCF 按最长前缀匹配，/accounts/accid1 会命中账户信息
			"/accounts/accid1": `{"name":"Owner@Example.com's Account","id":"accid1"}`,
		},
		accountID: "accid1",
		// /user 未配置，Do 会返回 "[]"，decode 成结构体后 email 为空，走回退路径
	}
	s, _ := identityServer(t, stub)

	acc, ok, err := s.Store.Get("巡检账户")
	if err != nil || !ok {
		t.Fatalf("读取账户失败: ok=%v err=%v", ok, err)
	}

	res := s.fetchIdentity(context.Background(), acc)
	if res.Email != "Owner@Example.com" {
		t.Fatalf("邮箱应解析为 Owner@Example.com，得到 %q", res.Email)
	}
	if res.Username != "Owner" {
		t.Fatalf("用户名应为邮箱前缀 Owner，得到 %q", res.Username)
	}
}

// TestFetchIdentityNoEmailInName 验证账户名不含邮箱时如实报错。
//
// 企业账户常把 name 设成自定义名（如 "Acme Corp"），
// 这时不能瞎猜，要提示用户手填。
func TestFetchIdentityNoEmailInName(t *testing.T) {
	stub := &stubCF{
		responses: map[string]string{
			"/accounts/accid1": `{"name":"Acme Corporation","id":"accid1"}`,
		},
		accountID: "accid1",
	}
	s, _ := identityServer(t, stub)

	acc, _, _ := s.Store.Get("巡检账户")
	res := s.fetchIdentity(context.Background(), acc)

	if res.Email != "" {
		t.Fatalf("无邮箱时不应返回猜测值，得到 %q", res.Email)
	}
	if res.Error == "" {
		t.Fatal("无邮箱时应给出错误说明，否则界面无法提示用户手填")
	}
	if res.AccountName != "Acme Corporation" {
		t.Fatalf("应回传原始账户名便于排查，得到 %q", res.AccountName)
	}
}

// TestFetchIdentityUserEndpoint 验证用户级 token 能直接用 /user 的结果。
func TestFetchIdentityUserEndpoint(t *testing.T) {
	stub := &stubCF{
		responses: map[string]string{
			"/user":            `{"email":"real@person.com","username":"realuser"}`,
			"/accounts/accid1": `{"name":"ignored@example.com's Account"}`,
		},
		accountID: "accid1",
	}
	s, _ := identityServer(t, stub)

	acc, _, _ := s.Store.Get("巡检账户")
	res := s.fetchIdentity(context.Background(), acc)

	// /user 的成功结果优先于账户名解析
	if res.Email != "real@person.com" || res.Username != "realuser" {
		t.Fatalf("/user 结果应优先，得到 email=%q username=%q", res.Email, res.Username)
	}
}

// TestFetchIdentityAccountError 验证账户接口失败时如实报错。
func TestFetchIdentityAccountError(t *testing.T) {
	stub := &stubCF{
		errors: map[string]error{
			"/accounts/accid1": &cfapi.Error{Message: "token 无效", Status: 401},
		},
		accountID: "accid1",
	}
	s, _ := identityServer(t, stub)

	acc, _, _ := s.Store.Get("巡检账户")
	res := s.fetchIdentity(context.Background(), acc)

	if res.Error == "" {
		t.Fatal("接口失败时应返回错误说明")
	}
	if res.Email != "" {
		t.Fatalf("失败时不应有邮箱值，得到 %q", res.Email)
	}
}

// TestUsernameFromEmail 验证用户名推断规则。
func TestUsernameFromEmail(t *testing.T) {
	cases := map[string]string{
		"OpsTeam@example.com":    "OpsTeam",
		"a@b.c":                  "a",
		"":                       "",
		"nohost":                 "nohost", // 无 @ 时原样返回
	}
	for in, want := range cases {
		if got := usernameFromEmail(in); got != want {
			t.Errorf("usernameFromEmail(%q) = %q，期望 %q", in, got, want)
		}
	}
}

// TestManualIdentityNotOverwritten 验证手工填写的值不会被自动拉取覆盖。
//
// 这是最容易出错的地方：用户明确纠正过的邮箱，
// 如果被下一次自动拉取的推断值覆盖，等于系统在跟用户作对。
func TestManualIdentityNotOverwritten(t *testing.T) {
	stub := &stubCF{
		responses: map[string]string{
			"/accounts/accid1": `{"name":"guessed@example.com's Account"}`,
		},
		accountID: "accid1",
	}
	s, _ := identityServer(t, stub)

	// 用户手填一个真实邮箱
	manual := "correct@real.com"
	if _, err := s.Store.Update("巡检账户", accounts.Patch{Email: &manual}); err != nil {
		t.Fatalf("手工设置邮箱失败: %v", err)
	}

	// 再执行自动拉取
	res := s.fetchIdentity(context.Background(), acc0(t, s))
	if res.Email == "" {
		t.Fatal("拉取应成功拿到推断值")
	}
	if _, err := s.Store.Update("巡检账户", accounts.Patch{
		Identity: &accounts.IdentityPatch{Email: res.Email, Username: res.Username, FetchedAt: "2026-01-01T00:00:00Z"},
	}); err != nil {
		t.Fatalf("保存拉取结果失败: %v", err)
	}

	got, _, _ := s.Store.Get("巡检账户")
	if got.Email != "correct@real.com" {
		t.Fatalf("手工邮箱被覆盖了，现在是 %q", got.Email)
	}
	if got.EmailSource != accounts.SourceManual {
		t.Fatalf("来源标记应仍为 manual，得到 %q", got.EmailSource)
	}
	// 用户名没被手填过，应该被写入
	if got.Username == "" {
		t.Fatal("用户名未被自动填充")
	}
	if got.UsernameSource != accounts.SourceFetched {
		t.Fatalf("用户名来源应为 fetched，得到 %q", got.UsernameSource)
	}
}

// acc0 取测试账户，避免每个用例重复写错误处理。
func acc0(t *testing.T, s *Server) accounts.Account {
	t.Helper()
	acc, ok, err := s.Store.Get("巡检账户")
	if err != nil || !ok {
		t.Fatalf("读取账户失败: ok=%v err=%v", ok, err)
	}
	return acc
}
