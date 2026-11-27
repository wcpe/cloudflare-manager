package accounts

import (
	"path/filepath"
	"strings"
	"testing"
)

// newTestStore 创建一个绑定到临时目录的存储，测试结束自动关闭。
func newTestStore(t *testing.T) *Store {
	t.Helper()
	store, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("打开数据库失败: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

// 插入一个账户并返回，失败则终止测试。
func mustCreate(t *testing.T, s *Store, name, token, accountID string) Account {
	t.Helper()
	acc, err := s.Create(Account{Name: name, Token: token, AccountID: accountID})
	if err != nil {
		t.Fatalf("创建账户 %s 失败: %v", name, err)
	}
	return acc
}

// ─── 创建 ────────────────────────────────────────────────

func TestCreateAndLoad(t *testing.T) {
	s := newTestStore(t)
	mustCreate(t, s, "账户A", "cfat_aaaaaaaaaaaaaaaaaaaa", "acc-a")
	mustCreate(t, s, "账户B", "cfut_bbbbbbbbbbbbbbbbbbbb", "")

	list, err := s.Load()
	if err != nil {
		t.Fatalf("加载失败: %v", err)
	}
	if len(list) != 2 {
		t.Fatalf("应有 2 个账户，实际 %d", len(list))
	}
	// 按名称排序，账户A 在前
	if list[0].Name != "账户A" || list[0].AccountID != "acc-a" {
		t.Errorf("第一个账户字段不符: %+v", list[0])
	}
}

func TestCreateRoundTripPreservesAllFields(t *testing.T) {
	s := newTestStore(t)
	original := Account{
		Name:      "往返测试",
		Token:     "cfat_1234567890abcdefghij",
		AccountID: "0123456789abcdef0123456789abcdef",
		Note:      "含中文与特殊字符 !@#$%^&*()",
	}
	created, err := s.Create(original)
	if err != nil {
		t.Fatalf("创建失败: %v", err)
	}

	got, ok, err := s.Get(created.Name)
	if err != nil || !ok {
		t.Fatalf("查找失败: %v ok=%v", err, ok)
	}
	if got.Name != original.Name || got.Token != original.Token ||
		got.AccountID != original.AccountID || got.Note != original.Note {
		t.Errorf("往返后有字段不一致:\n原始: %+v\n读取: %+v", original, got)
	}
}

func TestCreateRejectsEmptyName(t *testing.T) {
	s := newTestStore(t)
	if _, err := s.Create(Account{Name: "  ", Token: "cfat_aaaaaaaaaaaaaaaaaaaa"}); err == nil {
		t.Fatal("空名称应被拒绝")
	}
}

func TestCreateRejectsEmptyToken(t *testing.T) {
	s := newTestStore(t)
	if _, err := s.Create(Account{Name: "A", Token: "   "}); err == nil {
		t.Fatal("空 token 应被拒绝")
	}
}

func TestCreateRejectsDuplicateName(t *testing.T) {
	s := newTestStore(t)
	mustCreate(t, s, "同名", "cfat_aaaaaaaaaaaaaaaaaaaa", "")

	_, err := s.Create(Account{Name: "同名", Token: "cfat_bbbbbbbbbbbbbbbbbbbb"})
	if err != ErrDuplicateName {
		t.Errorf("重名应返回 ErrDuplicateName，实际: %v", err)
	}
}

// 名称唯一约束是 NOCASE，大小写不同也算冲突
func TestCreateDuplicateNameCaseInsensitive(t *testing.T) {
	s := newTestStore(t)
	mustCreate(t, s, "MyAccount", "cfat_aaaaaaaaaaaaaaaaaaaa", "")

	_, err := s.Create(Account{Name: "myaccount", Token: "cfat_bbbbbbbbbbbbbbbbbbbb"})
	if err != ErrDuplicateName {
		t.Errorf("大小写不同的重名应被拒绝，实际: %v", err)
	}
}

func TestCreateAcceptsChineseName(t *testing.T) {
	s := newTestStore(t)
	mustCreate(t, s, "公司A", "cfat_aaaaaaaaaaaaaaaaaaaa", "")
	mustCreate(t, s, "個人帳戶", "cfat_bbbbbbbbbbbbbbbbbbbb", "")

	list, _ := s.Load()
	if len(list) != 2 {
		t.Fatalf("应有 2 个账户，实际 %d", len(list))
	}
	// 中文按 Unicode 码点排序，個人 在 公司 之前
	names := []string{list[0].Name, list[1].Name}
	if !contains(names, "公司A") || !contains(names, "個人帳戶") {
		t.Errorf("中文名称未正确保存: %v", names)
	}
}

func contains(list []string, target string) bool {
	for _, v := range list {
		if v == target {
			return true
		}
	}
	return false
}

// ─── 查找 ────────────────────────────────────────────────

func TestGetByName(t *testing.T) {
	s := newTestStore(t)
	mustCreate(t, s, "目标账户", "cfat_aaaaaaaaaaaaaaaaaaaa", "acc-target")

	got, ok, err := s.Get("目标账户")
	if err != nil || !ok {
		t.Fatalf("应找到账户: %v ok=%v", err, ok)
	}
	if got.AccountID != "acc-target" {
		t.Errorf("字段不符: %+v", got)
	}
}

func TestGetByNameCaseInsensitive(t *testing.T) {
	s := newTestStore(t)
	mustCreate(t, s, "MyAccount", "cfat_aaaaaaaaaaaaaaaaaaaa", "")

	if _, ok, _ := s.Get("myaccount"); !ok {
		t.Error("按名称查找应忽略大小写")
	}
}

func TestGetByAccountID(t *testing.T) {
	s := newTestStore(t)
	mustCreate(t, s, "账户A", "cfat_aaaaaaaaaaaaaaaaaaaa", "0123456789abcdef0123456789abcdef")

	got, ok, err := s.Get("0123456789abcdef0123456789abcdef")
	if err != nil || !ok {
		t.Fatalf("应能按 account_id 查找: %v ok=%v", err, ok)
	}
	if got.Name != "账户A" {
		t.Errorf("查到的账户不符: %+v", got)
	}
}

func TestGetNotFound(t *testing.T) {
	s := newTestStore(t)
	mustCreate(t, s, "A", "cfat_aaaaaaaaaaaaaaaaaaaa", "")

	if _, ok, err := s.Get("不存在"); err != nil || ok {
		t.Errorf("不存在的账户应返回 ok=false: err=%v ok=%v", err, ok)
	}
	if _, ok, _ := s.Get(""); ok {
		t.Error("空选择器不应匹配")
	}
}

// ─── 更新 ────────────────────────────────────────────────

func strPtr(s string) *string { return &s }

func TestUpdateNote(t *testing.T) {
	s := newTestStore(t)
	mustCreate(t, s, "A", "cfat_aaaaaaaaaaaaaaaaaaaa", "acc-a")

	got, err := s.Update("A", Patch{Note: strPtr("新备注")})
	if err != nil {
		t.Fatalf("更新失败: %v", err)
	}
	if got.Note != "新备注" {
		t.Errorf("备注未更新: %s", got.Note)
	}
	// token 与 account_id 不应被动到
	if got.Token != "cfat_aaaaaaaaaaaaaaaaaaaa" || got.AccountID != "acc-a" {
		t.Errorf("其他字段被意外修改: %+v", got)
	}
}

func TestUpdateTokenAndName(t *testing.T) {
	s := newTestStore(t)
	mustCreate(t, s, "旧名", "cfat_aaaaaaaaaaaaaaaaaaaa", "")

	got, err := s.Update("旧名", Patch{
		Name:  strPtr("新名"),
		Token: strPtr("cfat_bbbbbbbbbbbbbbbbbbbb"),
	})
	if err != nil {
		t.Fatalf("更新失败: %v", err)
	}
	if got.Name != "新名" || got.Token != "cfat_bbbbbbbbbbbbbbbbbbbb" {
		t.Errorf("更新结果不符: %+v", got)
	}

	// 用旧名应查不到，新名能查到
	if _, ok, _ := s.Get("旧名"); ok {
		t.Error("旧名不应还能查到")
	}
	if _, ok, _ := s.Get("新名"); !ok {
		t.Error("新名应可查到")
	}
}

func TestUpdateRejectsEmptyToken(t *testing.T) {
	s := newTestStore(t)
	mustCreate(t, s, "A", "cfat_aaaaaaaaaaaaaaaaaaaa", "")

	if _, err := s.Update("A", Patch{Token: strPtr("")}); err == nil {
		t.Error("空 token 应被拒绝")
	}
}

func TestUpdateRejectsEmptyName(t *testing.T) {
	s := newTestStore(t)
	mustCreate(t, s, "A", "cfat_aaaaaaaaaaaaaaaaaaaa", "")

	if _, err := s.Update("A", Patch{Name: strPtr("  ")}); err == nil {
		t.Error("空名称应被拒绝")
	}
}

func TestUpdateRenameConflict(t *testing.T) {
	s := newTestStore(t)
	mustCreate(t, s, "A", "cfat_aaaaaaaaaaaaaaaaaaaa", "")
	mustCreate(t, s, "B", "cfat_bbbbbbbbbbbbbbbbbbbb", "")

	_, err := s.Update("A", Patch{Name: strPtr("B")})
	if err != ErrDuplicateName {
		t.Errorf("改名冲突应返回 ErrDuplicateName，实际: %v", err)
	}
}

func TestUpdateNotFound(t *testing.T) {
	s := newTestStore(t)
	mustCreate(t, s, "A", "cfat_aaaaaaaaaaaaaaaaaaaa", "")

	if _, err := s.Update("不存在", Patch{Note: strPtr("x")}); err != ErrNotFound {
		t.Errorf("应返回 ErrNotFound，实际: %v", err)
	}
}

// 空 patch 应原样返回，不报错也不改动
func TestUpdateEmptyPatch(t *testing.T) {
	s := newTestStore(t)
	mustCreate(t, s, "A", "cfat_aaaaaaaaaaaaaaaaaaaa", "acc-a")

	got, err := s.Update("A", Patch{})
	if err != nil {
		t.Fatalf("空 patch 不应报错: %v", err)
	}
	if got.AccountID != "acc-a" {
		t.Errorf("空 patch 不应改动数据: %+v", got)
	}
}

// ─── 删除 ────────────────────────────────────────────────

func TestDelete(t *testing.T) {
	s := newTestStore(t)
	mustCreate(t, s, "A", "cfat_aaaaaaaaaaaaaaaaaaaa", "")
	mustCreate(t, s, "B", "cfat_bbbbbbbbbbbbbbbbbbbb", "")

	deleted, err := s.Delete("A")
	if err != nil {
		t.Fatalf("删除失败: %v", err)
	}
	if deleted.Name != "A" {
		t.Errorf("返回的被删账户不符: %+v", deleted)
	}

	list, _ := s.Load()
	if len(list) != 1 || list[0].Name != "B" {
		t.Errorf("删除后结果不符: %+v", list)
	}
}

// 删到只剩 0 个会让服务无法工作，必须拒绝
func TestDeleteLastAccount(t *testing.T) {
	s := newTestStore(t)
	mustCreate(t, s, "唯一", "cfat_aaaaaaaaaaaaaaaaaaaa", "")

	if _, err := s.Delete("唯一"); err != ErrLastAccount {
		t.Errorf("删除唯一账户应返回 ErrLastAccount，实际: %v", err)
	}

	// 账户必须还在
	list, _ := s.Load()
	if len(list) != 1 {
		t.Errorf("被拒绝的删除不应改动数据，实际剩 %d 个", len(list))
	}
}

func TestDeleteNotFound(t *testing.T) {
	s := newTestStore(t)
	mustCreate(t, s, "A", "cfat_aaaaaaaaaaaaaaaaaaaa", "")
	mustCreate(t, s, "B", "cfat_bbbbbbbbbbbbbbbbbbbb", "")

	if _, err := s.Delete("不存在"); err != ErrNotFound {
		t.Errorf("应返回 ErrNotFound，实际: %v", err)
	}
}

// ─── Count 与持久化 ──────────────────────────────────────

func TestCount(t *testing.T) {
	s := newTestStore(t)
	if n, _ := s.Count(); n != 0 {
		t.Errorf("初始应为 0，实际 %d", n)
	}

	mustCreate(t, s, "A", "cfat_aaaaaaaaaaaaaaaaaaaa", "")
	mustCreate(t, s, "B", "cfat_bbbbbbbbbbbbbbbbbbbb", "")

	if n, _ := s.Count(); n != 2 {
		t.Errorf("应有 2 个，实际 %d", n)
	}
}

// 关闭再打开同一个文件，数据必须还在
func TestPersistence(t *testing.T) {
	path := filepath.Join(t.TempDir(), "persist.db")

	store1, err := Open(path)
	if err != nil {
		t.Fatalf("首次打开失败: %v", err)
	}
	if _, err := store1.Create(Account{Name: "持久化", Token: "cfat_aaaaaaaaaaaaaaaaaaaa", AccountID: "acc-p"}); err != nil {
		t.Fatalf("创建失败: %v", err)
	}
	if err := store1.Close(); err != nil {
		t.Fatalf("关闭失败: %v", err)
	}

	store2, err := Open(path)
	if err != nil {
		t.Fatalf("二次打开失败: %v", err)
	}
	defer func() { _ = store2.Close() }()

	got, ok, err := store2.Get("持久化")
	if err != nil || !ok {
		t.Fatalf("重启后应能读到: %v ok=%v", err, ok)
	}
	if got.AccountID != "acc-p" {
		t.Errorf("数据不符: %+v", got)
	}
}

// 自动创建父目录
func TestOpenCreatesDirectory(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "deep", "test.db")
	store, err := Open(path)
	if err != nil {
		t.Fatalf("应自动创建目录: %v", err)
	}
	_ = store.Close()
}

// 中文与特殊字符在 SQLite 中应无损往返
func TestUnicodeRoundTrip(t *testing.T) {
	s := newTestStore(t)
	cases := []Account{
		{Name: "公司A", Token: "cfat_aaaaaaaaaaaaaaaaaaaa", Note: "备注：中文、emoji 🎉"},
		{Name: "company-b", Token: "cfut_bbbbbbbbbbbbbbbbbbbb", Note: "symbols !@#$%^&*()"},
	}
	for _, c := range cases {
		if _, err := s.Create(c); err != nil {
			t.Fatalf("创建 %s 失败: %v", c.Name, err)
		}
	}

	for _, c := range cases {
		got, ok, err := s.Get(c.Name)
		if err != nil || !ok {
			t.Fatalf("查找 %s 失败: %v", c.Name, err)
		}
		if got.Note != c.Note {
			t.Errorf("备注未无损往返: 期望 %q，实际 %q", c.Note, got.Note)
		}
	}
}

// ─── 大规模账户（这是改用 SQLite 的核心理由）───────────────

func TestManyAccounts(t *testing.T) {
	s := newTestStore(t)
	const n = 200

	for i := 0; i < n; i++ {
		name := "账户" + itoa(i)
		if _, err := s.Create(Account{
			Name: name, Token: "cfat_token" + itoa(i) + "aaaaaaaaaaaaaa",
			AccountID: "acc" + itoa(i),
		}); err != nil {
			t.Fatalf("创建第 %d 个账户失败: %v", i, err)
		}
	}

	count, err := s.Count()
	if err != nil {
		t.Fatalf("统计失败: %v", err)
	}
	if count != n {
		t.Errorf("应有 %d 个账户，实际 %d", n, count)
	}

	list, err := s.Load()
	if err != nil {
		t.Fatalf("加载失败: %v", err)
	}
	if len(list) != n {
		t.Errorf("加载应返回 %d 个，实际 %d", n, len(list))
	}

	// 抽查中间某个
	if _, ok, _ := s.Get("账户150"); !ok {
		t.Error("应能查到账户150")
	}
}

// itoa 是 strconv.Itoa 的简写，避免为测试引入额外 import。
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

// ─── MaskToken ───────────────────────────────────────────

func TestMaskToken(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"", "(空)"},
		{"short", "***"},
		// 用假的等长 token 验证脱敏规则：前缀 8 位 + 省略号 + 末 4 位。
		// 绝不能拿真实 token 做测试样本——那会把凭据永久写进 git 历史。
		{"cfat_FAKE00000000000000000000000000000000000abc", "cfat_FAK…0abc"},
	}
	for _, c := range cases {
		if got := MaskToken(c.in); got != c.want {
			t.Errorf("MaskToken(%q) = %q，期望 %q", c.in, got, c.want)
		}
	}
}

func TestIsAccountToken(t *testing.T) {
	if !(Account{Token: "cfat_abc"}).IsAccountToken() {
		t.Error("cfat_ 应被识别")
	}
	if (Account{Token: "cfut_abc"}).IsAccountToken() {
		t.Error("cfut_ 不应被识别")
	}
	if !strings.HasPrefix("cfat_", "cfat_") {
		t.Fatal("sanity check")
	}
}

// TestAllAccountFieldsRoundTrip 验证 Account 的每个字段都能存取。
//
// 这条测试针对一个真实缺陷：accountColumns 与 scanAccount 曾漏掉
// group_id / position / login_email / login_password 四列，
// 结果这些字段永远读成零值——分组和排序看起来"保存没生效"，
// 而且不会有任何报错，极难排查。
//
// 因此这里逐字段填满再读出比对：任何一列从列清单里消失都会立刻失败。
func TestAllAccountFieldsRoundTrip(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "fields.db"))
	if err != nil {
		t.Fatalf("打开数据库失败: %v", err)
	}
	defer func() { _ = s.Close() }()

	// 先建一个分组，用于验证 group_id 真的能关联上
	g, err := s.CreateGroup("测试分组", 0)
	if err != nil {
		t.Fatalf("创建分组失败: %v", err)
	}

	want := Account{
		Name:          "全字段账户",
		Token:         "cfat_aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		AccountID:     "acc-full",
		Note:          "来源说明",
		Remark:        "用途备注",
		Email:         "owner@example.com",
		Username:      "owner",
		EmailSource:   SourceFetched,
		UsernameSource: SourceManual,
		LoginEmail:    "login@example.com",
		// 密码含特殊字符，同时验证不被 TrimSpace 破坏
		LoginPassword: " p@ss]#>,/ ",
		GroupID:       g.ID,
		Position:      7,
	}

	if _, err := s.Create(want); err != nil {
		t.Fatalf("创建账户失败: %v", err)
	}

	// 通过 Load 读回，这条路径用的是 accountColumns + scanAccount
	list, err := s.Load()
	if err != nil {
		t.Fatalf("Load 失败: %v", err)
	}
	var got *Account
	for i := range list {
		if list[i].Name == want.Name {
			got = &list[i]
			break
		}
	}
	if got == nil {
		t.Fatal("Load 读不到刚创建的账户")
	}

	// 逐字段核对
	if got.Token != want.Token {
		t.Errorf("token 不一致")
	}
	if got.AccountID != want.AccountID {
		t.Errorf("account_id: 期望 %q 实际 %q", want.AccountID, got.AccountID)
	}
	if got.Note != want.Note {
		t.Errorf("note: 期望 %q 实际 %q", want.Note, got.Note)
	}
	if got.Remark != want.Remark {
		t.Errorf("remark: 期望 %q 实际 %q", want.Remark, got.Remark)
	}
	if got.Email != want.Email {
		t.Errorf("email: 期望 %q 实际 %q", want.Email, got.Email)
	}
	if got.Username != want.Username {
		t.Errorf("username: 期望 %q 实际 %q", want.Username, got.Username)
	}
	if got.EmailSource != want.EmailSource {
		t.Errorf("email_source: 期望 %q 实际 %q", want.EmailSource, got.EmailSource)
	}
	if got.UsernameSource != want.UsernameSource {
		t.Errorf("username_source: 期望 %q 实际 %q", want.UsernameSource, got.UsernameSource)
	}
	if got.LoginEmail != want.LoginEmail {
		t.Errorf("login_email: 期望 %q 实际 %q", want.LoginEmail, got.LoginEmail)
	}
	if got.LoginPassword != want.LoginPassword {
		t.Errorf("login_password: 期望 %q 实际 %q", want.LoginPassword, got.LoginPassword)
	}
	// 这两项是关键：曾因漏列而永远为 0
	if got.GroupID != want.GroupID {
		t.Errorf("group_id: 期望 %d 实际 %d（列清单可能漏了 group_id）",
			want.GroupID, got.GroupID)
	}
	if got.Position != want.Position {
		t.Errorf("position: 期望 %d 实际 %d（列清单可能漏了 position）",
			want.Position, got.Position)
	}
	if got.CreatedAt == "" || got.UpdatedAt == "" {
		t.Error("时间戳未被填充")
	}

	// Get 走的是同一套列清单，也要一致
	byName, ok, err := s.Get(want.Name)
	if err != nil || !ok {
		t.Fatalf("Get 失败: ok=%v err=%v", ok, err)
	}
	if byName.GroupID != want.GroupID || byName.Position != want.Position {
		t.Errorf("Get 读到的分组/排序不对: group=%d pos=%d",
			byName.GroupID, byName.Position)
	}
	if byName.LoginPassword != want.LoginPassword {
		t.Errorf("Get 读到的密码不对: %q", byName.LoginPassword)
	}
}
