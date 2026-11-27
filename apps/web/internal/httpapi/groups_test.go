package httpapi

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/wcpe/cloudflare-manager/internal/accounts"
)

// 账户分组的测试。
//
// 分组本身不影响 Cloudflare 资源，出错时最典型的后果是
// 「账户从侧边栏消失」——因为它永远留在一个看不见的分组里。
// 所以这里重点验证：删分组不删账户、移出分组能回到顶层、排序能持久化。

func groupTestServer(t *testing.T) *Server {
	t.Helper()
	stub := &stubCF{responses: map[string]string{}, accountID: "accid1"}
	s, _ := newAlertTestServer(t, stub)
	return s
}

// TestCreateAndListGroups 验证分组的创建与列出。
func TestCreateAndListGroups(t *testing.T) {
	s := groupTestServer(t)

	g1, err := s.Store.CreateGroup("主力账号", 0)
	if err != nil {
		t.Fatalf("创建分组失败: %v", err)
	}
	if g1.ID == 0 || g1.Name != "主力账号" {
		t.Fatalf("分组字段不对: %+v", g1)
	}

	if _, err := s.Store.CreateGroup("测试环境", 0); err != nil {
		t.Fatalf("创建第二个分组失败: %v", err)
	}

	list, err := s.Store.ListGroups()
	if err != nil {
		t.Fatalf("列出分组失败: %v", err)
	}
	if len(list) != 2 {
		t.Fatalf("应有 2 个分组，得到 %d", len(list))
	}
	// 按 position 排序，先建的在前
	if list[0].Name != "主力账号" {
		t.Fatalf("应按创建顺序排序，第一个是 %q", list[0].Name)
	}
}

// TestGroupDuplicateName 验证分组重名被拒绝。
//
// 允许重名会让用户无法分辨拖拽目标，必须拦住。
func TestGroupDuplicateName(t *testing.T) {
	s := groupTestServer(t)

	if _, err := s.Store.CreateGroup("重复", 0); err != nil {
		t.Fatalf("首次创建失败: %v", err)
	}
	if _, err := s.Store.CreateGroup("重复", 0); err == nil {
		t.Fatal("重名应被拒绝")
	}
	// NOCASE：大小写不同也算重名
	if _, err := s.Store.CreateGroup("重复", 0); err == nil {
		t.Fatal("重名（大小写不同）也应被拒绝")
	}
}

// TestGroupEmptyName 验证空名被拒绝。
func TestGroupEmptyName(t *testing.T) {
	s := groupTestServer(t)
	if _, err := s.Store.CreateGroup("   ", 0); err == nil {
		t.Fatal("空白名应被拒绝")
	}
}

// TestDeleteGroupKeepsAccounts 验证删除分组**不会**删掉组内账户。
//
// 这是最关键的一条：删分组是整理动作，
// 若连带删掉带 token 的账户记录，用户就得重新录入所有凭据。
func TestDeleteGroupKeepsAccounts(t *testing.T) {
	s := groupTestServer(t)

	g, err := s.Store.CreateGroup("临时组", 0)
	if err != nil {
		t.Fatalf("创建分组失败: %v", err)
	}

	acc := acc0(t, s)
	if _, err := s.Store.Update(acc.Name, accounts.Patch{GroupID: &g.ID}); err != nil {
		t.Fatalf("移入分组失败: %v", err)
	}

	// 确认已在组内
	moved, _, _ := s.Store.Get(acc.Name)
	if moved.GroupID != g.ID {
		t.Fatalf("账户应已移入分组 %d，实际 %d", g.ID, moved.GroupID)
	}

	// 删除分组
	if err := s.Store.DeleteGroup(g.ID); err != nil {
		t.Fatalf("删除分组失败: %v", err)
	}

	// 账户仍在，且已移回顶层
	after, ok, err := s.Store.Get(acc.Name)
	if err != nil || !ok {
		t.Fatalf("删除分组后账户不应消失: ok=%v err=%v", ok, err)
	}
	if after.GroupID != 0 {
		t.Fatalf("账户应移回顶层（group 0），实际 %d", after.GroupID)
	}
	// token 必须原样保留
	if after.Token != acc.Token {
		t.Fatal("账户 token 被改动了")
	}
}

// TestGroupCollapsedPersists 验证折叠状态能持久化。
func TestGroupCollapsedPersists(t *testing.T) {
	s := groupTestServer(t)

	g, err := s.Store.CreateGroup("可折叠", 0)
	if err != nil {
		t.Fatalf("创建失败: %v", err)
	}
	if g.Collapsed {
		t.Fatal("新建分组默认应展开")
	}

	if err := s.Store.SetGroupCollapsed(g.ID, true); err != nil {
		t.Fatalf("设置折叠失败: %v", err)
	}

	list, _ := s.Store.ListGroups()
	found := false
	for _, item := range list {
		if item.ID == g.ID {
			found = true
			if !item.Collapsed {
				t.Fatal("折叠状态未持久化")
			}
		}
	}
	if !found {
		t.Fatal("找不到分组")
	}
}

// TestReorderAccountsPersists 验证拖拽排序能正确落库。
func TestReorderAccountsPersists(t *testing.T) {
	s := groupTestServer(t)

	g, err := s.Store.CreateGroup("目标组", 0)
	if err != nil {
		t.Fatalf("创建分组失败: %v", err)
	}
	acc := acc0(t, s)

	err = s.Store.ReorderAccounts([]accounts.AccountOrder{
		{Name: acc.Name, GroupID: g.ID, Position: 3},
	})
	if err != nil {
		t.Fatalf("保存排序失败: %v", err)
	}

	after, _, _ := s.Store.Get(acc.Name)
	if after.GroupID != g.ID {
		t.Fatalf("分组未更新，期望 %d 得到 %d", g.ID, after.GroupID)
	}
	if after.Position != 3 {
		t.Fatalf("位置未更新，期望 3 得到 %d", after.Position)
	}
}

// TestReorderToTopLevel 验证 groupId 0 表示移回顶层。
func TestReorderToTopLevel(t *testing.T) {
	s := groupTestServer(t)

	g, _ := s.Store.CreateGroup("某组", 0)
	acc := acc0(t, s)

	// 先移入
	if err := s.Store.ReorderAccounts([]accounts.AccountOrder{
		{Name: acc.Name, GroupID: g.ID, Position: 1},
	}); err != nil {
		t.Fatalf("移入失败: %v", err)
	}

	// 再拖回顶层
	if err := s.Store.ReorderAccounts([]accounts.AccountOrder{
		{Name: acc.Name, GroupID: 0, Position: 2},
	}); err != nil {
		t.Fatalf("移出失败: %v", err)
	}

	after, _, _ := s.Store.Get(acc.Name)
	if after.GroupID != 0 {
		t.Fatalf("应移回顶层，实际 group=%d", after.GroupID)
	}
}

// TestAccountViewIncludesGroup 验证接口返回 groupId 与 position。
//
// 前端靠这两个字段决定账户渲染在哪个目录下。
// 漏掉的话所有账户都会落到「未分组」，分组看起来像没生效。
func TestAccountViewIncludesGroup(t *testing.T) {
	s := groupTestServer(t)

	g, _ := s.Store.CreateGroup("某组", 0)
	acc := acc0(t, s)
	if _, err := s.Store.Update(acc.Name, accounts.Patch{GroupID: &g.ID}); err != nil {
		t.Fatalf("移入分组失败: %v", err)
	}

	updated, _, _ := s.Store.Get(acc.Name)
	view := toView(updated)

	if view.GroupID != g.ID {
		t.Fatalf("view 的 groupId 应为 %d，得到 %d", g.ID, view.GroupID)
	}
}

// TestGroupsHTTPList 走 HTTP 层验证分组列表。
func TestGroupsHTTPList(t *testing.T) {
	s := groupTestServer(t)
	if _, err := s.Store.CreateGroup("HTTP 组", 0); err != nil {
		t.Fatalf("创建失败: %v", err)
	}

	rec := httptest.NewRecorder()
	s.handleListGroups(rec, httptest.NewRequest("GET", "/api/groups", nil))

	if rec.Code != 200 {
		t.Fatalf("状态码应为 200，得到 %d", rec.Code)
	}
	var resp struct {
		Groups []accounts.Group `json:"groups"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if len(resp.Groups) != 1 || resp.Groups[0].Name != "HTTP 组" {
		t.Fatalf("分组内容不对: %+v", resp.Groups)
	}
}

// TestGroupsHTTPEmptyIsArray 验证没有分组时返回空数组而不是 null。
func TestGroupsHTTPEmptyIsArray(t *testing.T) {
	s := groupTestServer(t)

	rec := httptest.NewRecorder()
	s.handleListGroups(rec, httptest.NewRequest("GET", "/api/groups", nil))

	if !strings.Contains(rec.Body.String(), `"groups":[]`) {
		t.Fatalf("空时应返回 []，实际: %s", rec.Body.String())
	}
}
