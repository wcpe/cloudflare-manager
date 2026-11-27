package accounts

import (
	"path/filepath"
	"testing"
)

// 多级分组的边界规则测试。
//
// 三条约束一旦失效，界面会出现「看不见但存在」的数据：
//   - 层级超限：第 4 层的分组因为缩进过头而难以辨认；
//   - 循环包含：把父拖进子会让整棵子树从界面上消失；
//   - 删除连坐：删顶级分组静默带走几十个子文件夹。

func newGroupTestStore(t *testing.T) *Store {
	t.Helper()
	dir := t.TempDir()
	store, err := Open(filepath.Join(dir, "groups.db"))
	if err != nil {
		t.Fatalf("打开数据库失败: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

// TestGroupThreeLevelsAllowed 验证 3 层结构可以建立。
func TestGroupThreeLevelsAllowed(t *testing.T) {
	s := newGroupTestStore(t)

	l1, err := s.CreateGroup("第一层", 0)
	if err != nil {
		t.Fatalf("建第一层失败: %v", err)
	}
	l2, err := s.CreateGroup("第二层", l1.ID)
	if err != nil {
		t.Fatalf("建第二层失败: %v", err)
	}
	l3, err := s.CreateGroup("第三层", l2.ID)
	if err != nil {
		t.Fatalf("建第三层失败: %v", err)
	}

	if l1.Depth != 1 || l2.Depth != 2 || l3.Depth != 3 {
		t.Fatalf("深度不对：%d / %d / %d", l1.Depth, l2.Depth, l3.Depth)
	}
}

// TestGroupFourthLevelRejected 验证第 4 层被拒绝。
func TestGroupFourthLevelRejected(t *testing.T) {
	s := newGroupTestStore(t)

	l1, _ := s.CreateGroup("一", 0)
	l2, _ := s.CreateGroup("二", l1.ID)
	l3, _ := s.CreateGroup("三", l2.ID)

	if _, err := s.CreateGroup("四", l3.ID); err != ErrGroupTooDeep {
		t.Fatalf("第 4 层应被拒绝并返回 ErrGroupTooDeep，得到 %v", err)
	}
}

// TestGroupSameNameDifferentParentAllowed 验证不同父级下可以同名。
//
// 多级结构的核心价值之一：「客户A/生产」与「客户B/生产」应当共存。
// 老的单层结构用全局唯一约束，这个场景下只能靠改名绕过。
func TestGroupSameNameDifferentParentAllowed(t *testing.T) {
	s := newGroupTestStore(t)

	cliA, _ := s.CreateGroup("客户A", 0)
	cliB, _ := s.CreateGroup("客户B", 0)

	if _, err := s.CreateGroup("生产", cliA.ID); err != nil {
		t.Fatalf("客户A 下建「生产」失败: %v", err)
	}
	if _, err := s.CreateGroup("生产", cliB.ID); err != nil {
		t.Fatalf("客户B 下建同名「生产」应允许，得到 %v", err)
	}
}

// TestGroupSameNameSameParentRejected 验证同一父级下仍然不能重名。
func TestGroupSameNameSameParentRejected(t *testing.T) {
	s := newGroupTestStore(t)

	parent, _ := s.CreateGroup("父级", 0)
	if _, err := s.CreateGroup("子", parent.ID); err != nil {
		t.Fatalf("首次创建失败: %v", err)
	}
	if _, err := s.CreateGroup("子", parent.ID); err != ErrDuplicateGroup {
		t.Fatalf("同父级重名应返回 ErrDuplicateGroup，得到 %v", err)
	}
}

// TestMoveGroupRejectsCycle 验证不能把分组移到自己的子孙下。
//
// 若允许，被移动的子树会同时是「自己的祖先」，
// 任何按 parent 链遍历的渲染都会陷入死循环或整棵消失。
func TestMoveGroupRejectsCycle(t *testing.T) {
	s := newGroupTestStore(t)

	a, _ := s.CreateGroup("A", 0)
	b, _ := s.CreateGroup("B", a.ID)
	c, _ := s.CreateGroup("C", b.ID)

	// 把 A 移到它的孙子 C 下面 → 形成环
	if _, err := s.MoveGroup(a.ID, c.ID); err != ErrGroupCycle {
		t.Fatalf("应拒绝形成环的移动，得到 %v", err)
	}
	// 移到自己下面同样不合法
	if _, err := s.MoveGroup(a.ID, a.ID); err != ErrGroupCycle {
		t.Fatalf("应拒绝移到自己下面，得到 %v", err)
	}

	// 校验结构未被破坏
	groups, err := s.ListGroups()
	if err != nil {
		t.Fatalf("读取分组失败: %v", err)
	}
	byID := map[int64]Group{}
	for _, g := range groups {
		byID[g.ID] = g
	}
	if byID[a.ID].ParentID != 0 {
		t.Errorf("A 的父级应仍为 0，得到 %d", byID[a.ID].ParentID)
	}
}

// TestMoveGroupRejectsTooDeep 验证移动后层级超限会被拒绝。
func TestMoveGroupRejectsTooDeep(t *testing.T) {
	s := newGroupTestStore(t)

	// 一条 3 层链
	a, _ := s.CreateGroup("A", 0)
	b, _ := s.CreateGroup("B", a.ID)
	c, _ := s.CreateGroup("C", b.ID)

	// 另一棵 2 层树
	x, _ := s.CreateGroup("X", 0)
	if _, err := s.CreateGroup("Y", x.ID); err != nil {
		t.Fatalf("建 Y 失败: %v", err)
	}

	// 把 2 层的 X 移到 3 层的 c 下面 → X 自己 2 层 + c 深度 3 = 5 层，超限
	if _, err := s.MoveGroup(x.ID, c.ID); err != ErrGroupTooDeep {
		t.Fatalf("层级超限应被拒绝，得到 %v", err)
	}

	// 移到 a 下面：a 深度 1 + X 子树 2 层 = 3 层，恰好合法
	if _, err := s.MoveGroup(x.ID, a.ID); err != nil {
		t.Fatalf("3 层边界内的移动应允许，得到 %v", err)
	}
}

// TestMoveGroupToRoot 验证可以移回顶级。
func TestMoveGroupToRoot(t *testing.T) {
	s := newGroupTestStore(t)

	a, _ := s.CreateGroup("A", 0)
	b, _ := s.CreateGroup("B", a.ID)

	moved, err := s.MoveGroup(b.ID, 0)
	if err != nil {
		t.Fatalf("移回顶级失败: %v", err)
	}
	if moved.ParentID != 0 || moved.Depth != 1 {
		t.Fatalf("移回顶级后应为 depth=1 parent=0，得到 depth=%d parent=%d",
			moved.Depth, moved.ParentID)
	}
}

// TestDeleteGroupPromotesChildren 验证删除父分组时子分组上提。
//
// 这是「不连带破坏」的关键：多层结构下删一个顶级分组，
// 若连带删除，会静默带走整棵子树里所有的文件夹。
func TestDeleteGroupPromotesChildren(t *testing.T) {
	s := newGroupTestStore(t)

	top, _ := s.CreateGroup("顶级", 0)
	mid, _ := s.CreateGroup("中间", top.ID)
	leaf, _ := s.CreateGroup("叶子", mid.ID)

	// 删中间层
	if err := s.DeleteGroup(mid.ID); err != nil {
		t.Fatalf("删除中间分组失败: %v", err)
	}

	groups, err := s.ListGroups()
	if err != nil {
		t.Fatalf("读取分组失败: %v", err)
	}
	byID := map[int64]Group{}
	for _, g := range groups {
		byID[g.ID] = g
	}

	// 叶子应当上提到 top 下面，而不是被删除
	got, ok := byID[leaf.ID]
	if !ok {
		t.Fatal("子分组被连带删除了——应当上提而不是删除")
	}
	if got.ParentID != top.ID {
		t.Errorf("子分组应上提到 id=%d 下，得到 parent=%d", top.ID, got.ParentID)
	}
	if got.Depth != 2 {
		t.Errorf("上提后深度应为 2，得到 %d", got.Depth)
	}
}

// TestDeleteGroupMovesAccountsToRoot 验证删除分组时账户移回顶层而非删除。
func TestDeleteGroupMovesAccountsToRoot(t *testing.T) {
	s := newGroupTestStore(t)

	g, _ := s.CreateGroup("某组", 0)
	if _, err := s.Create(Account{
		Name: "acc1", Token: "cfat_aaaaaaaaaaaaaaaaaaaa", AccountID: "aid1",
	}); err != nil {
		t.Fatalf("建账户失败: %v", err)
	}
	if err := s.ReorderAccounts([]AccountOrder{{Name: "acc1", GroupID: g.ID, Position: 1}}); err != nil {
		t.Fatalf("移入分组失败: %v", err)
	}

	if err := s.DeleteGroup(g.ID); err != nil {
		t.Fatalf("删除分组失败: %v", err)
	}

	acc, ok, err := s.Get("acc1")
	if err != nil || !ok {
		t.Fatalf("账户不应被删除: ok=%v err=%v", ok, err)
	}
	if acc.GroupID != 0 {
		t.Errorf("账户应移回顶层，得到 groupID=%d", acc.GroupID)
	}
}

// TestGroupDepthSurvivesReload 验证深度由数据库关系算出，不依赖缓存。
//
// 深度是派生数据，若存成列就有与 parent_id 不一致的风险；
// 这里确认它是每次从关系实时算出的。
func TestGroupDepthSurvivesReload(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "reload.db")

	store, err := Open(path)
	if err != nil {
		t.Fatalf("打开失败: %v", err)
	}
	a, _ := store.CreateGroup("A", 0)
	b, _ := store.CreateGroup("B", a.ID)
	if _, err := store.CreateGroup("C", b.ID); err != nil {
		t.Fatalf("建 C 失败: %v", err)
	}
	_ = store.Close()

	store2, err := Open(path)
	if err != nil {
		t.Fatalf("重新打开失败: %v", err)
	}
	defer func() { _ = store2.Close() }()

	groups, err := store2.ListGroups()
	if err != nil {
		t.Fatalf("读取失败: %v", err)
	}
	byID := map[int64]Group{}
	for _, g := range groups {
		byID[g.ID] = g
	}
	if byID[a.ID].Depth != 1 || byID[b.ID].Depth != 2 {
		t.Fatalf("重新打开后深度计算错误：A=%d B=%d",
			byID[a.ID].Depth, byID[b.ID].Depth)
	}
}
