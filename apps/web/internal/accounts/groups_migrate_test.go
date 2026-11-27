package accounts

import (
	"database/sql"
	"path/filepath"
	"testing"
)

// 分组表升级为多层结构的迁移测试。
//
// 这是高风险改动：迁移要重建表，一旦出错用户的账户分组关系会全部丢失。
// 因此重点验证三件事：
//  1. 老库升级后分组数量与 id 不变（accounts.group_id 引用的是 id）；
//  2. 重复打开数据库不会重复迁移；
//  3. 全新数据库能直接按新结构创建。

// createLegacyGroupTable 构造一个「单层结构」的老库。
//
// 结构与升级前完全一致：name 带表级 UNIQUE、没有 parent_id。
func createLegacyGroupTable(t *testing.T, path string) {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatalf("打开数据库失败: %v", err)
	}
	defer func() { _ = db.Close() }()

	if _, err := db.Exec(`
CREATE TABLE account_groups (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    name       TEXT    NOT NULL UNIQUE COLLATE NOCASE,
    position   INTEGER NOT NULL DEFAULT 0,
    collapsed  INTEGER NOT NULL DEFAULT 0,
    created_at TEXT    NOT NULL,
    updated_at TEXT    NOT NULL
)`); err != nil {
		t.Fatalf("建老表失败: %v", err)
	}

	// 三条分组，模拟真实数据
	rows := []struct {
		id   int64
		name string
		pos  int
		col  int
	}{
		{1, "主力账号", 1, 0},
		{4, "未命名分组", 4, 1},
		{5, "公司B", 5, 0},
	}
	for _, r := range rows {
		if _, err := db.Exec(
			`INSERT INTO account_groups (id, name, position, collapsed, created_at, updated_at)
			 VALUES (?, ?, ?, ?, '2026-11-01T00:00:00Z', '2026-11-01T00:00:00Z')`,
			r.id, r.name, r.pos, r.col); err != nil {
			t.Fatalf("插入老分组失败: %v", err)
		}
	}
}

// TestMigrateGroupsFromLegacy 验证老库升级后数据完整。
func TestMigrateGroupsFromLegacy(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "legacy.db")
	createLegacyGroupTable(t, path)

	// 用真实 Open 触发迁移
	store, err := Open(path)
	if err != nil {
		t.Fatalf("打开老库失败（迁移应当自动完成）: %v", err)
	}
	defer func() { _ = store.Close() }()

	groups, err := store.ListGroups()
	if err != nil {
		t.Fatalf("迁移后读取分组失败: %v", err)
	}
	if len(groups) != 3 {
		t.Fatalf("应有 3 个分组，得到 %d", len(groups))
	}

	// id 必须保持原值：accounts.group_id 指向的就是它
	byID := map[int64]Group{}
	for _, g := range groups {
		byID[g.ID] = g
	}
	for _, want := range []struct {
		id   int64
		name string
		col  bool
	}{
		{1, "主力账号", false},
		{4, "未命名分组", true},
		{5, "公司B", false},
	} {
		g, ok := byID[want.id]
		if !ok {
			t.Errorf("分组 id=%d 丢失", want.id)
			continue
		}
		if g.Name != want.name {
			t.Errorf("id=%d 名称应为 %q，得到 %q", want.id, want.name, g.Name)
		}
		if g.Collapsed != want.col {
			t.Errorf("id=%d 折叠状态应为 %v，得到 %v", want.id, want.col, g.Collapsed)
		}
		// 老分组全部成为顶级，深度为 1
		if g.ParentID != 0 {
			t.Errorf("id=%d 应成为顶级分组，parentID=%d", want.id, g.ParentID)
		}
		if g.Depth != 1 {
			t.Errorf("id=%d 深度应为 1，得到 %d", want.id, g.Depth)
		}
	}
}

// TestMigrateGroupsIdempotent 验证重复打开不会再次迁移。
//
// 迁移逻辑若不带幂等判断，第二次启动会去 ALTER 一个已经是新结构的表，
// 或者更糟：把已经有 parent_id 的数据又清成顶级。
func TestMigrateGroupsIdempotent(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "legacy.db")
	createLegacyGroupTable(t, path)

	// 第一次打开：触发迁移
	store, err := Open(path)
	if err != nil {
		t.Fatalf("首次打开失败: %v", err)
	}
	// 迁移后建一个二级分组，用来检验第二次打开是否把它重置了
	child, err := store.CreateGroup("子分组", 1)
	if err != nil {
		t.Fatalf("创建子分组失败: %v", err)
	}
	_ = store.Close()

	// 第二次打开：应识别为已迁移，不做任何改动
	store2, err := Open(path)
	if err != nil {
		t.Fatalf("二次打开失败: %v", err)
	}
	defer func() { _ = store2.Close() }()

	groups, err := store2.ListGroups()
	if err != nil {
		t.Fatalf("二次打开后读取分组失败: %v", err)
	}
	if len(groups) != 4 {
		t.Fatalf("应有 4 个分组，得到 %d", len(groups))
	}

	found := false
	for _, g := range groups {
		if g.ID == child.ID {
			found = true
			if g.ParentID != 1 {
				t.Errorf("子分组的父级被重置：期望 1，得到 %d", g.ParentID)
			}
			if g.Depth != 2 {
				t.Errorf("子分组深度应为 2，得到 %d", g.Depth)
			}
		}
	}
	if !found {
		t.Error("子分组在二次打开后丢失")
	}
}

// TestMigrateGroupsFreshDatabase 验证全新数据库不需要迁移也能正常建表。
//
// 这条覆盖一个真实踩过的坑：PRAGMA table_info 对不存在的表返回空集而不报错，
// 早期实现因此把「表还没有」误判成「需要迁移」，随后 ALTER TABLE 直接失败，
// 表现为任何全新环境都无法启动。
func TestMigrateGroupsFreshDatabase(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "fresh.db")

	store, err := Open(path)
	if err != nil {
		t.Fatalf("全新数据库应当能直接打开: %v", err)
	}
	defer func() { _ = store.Close() }()

	groups, err := store.ListGroups()
	if err != nil {
		t.Fatalf("读取分组失败: %v", err)
	}
	if len(groups) != 0 {
		t.Fatalf("新库不应有分组，得到 %d", len(groups))
	}

	// 能正常创建顶级分组即说明结构正确
	if _, err := store.CreateGroup("第一个", 0); err != nil {
		t.Fatalf("新建分组失败: %v", err)
	}
}
