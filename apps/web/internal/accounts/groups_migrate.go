package accounts

import (
	"database/sql"
	"fmt"
)

// 分组表从「单层 + 全局唯一名」升级到「多层 + 同级唯一名」的迁移。
//
// 为什么必须重建表而不是 ALTER：
// 老表的 name 列带表级 UNIQUE 约束，SQLite 无法用 ALTER TABLE 删掉它。
// 多级结构下「客户A/生产」与「客户B/生产」必须能共存，
// 所以只能把表重建成「无表级 UNIQUE + 联合唯一索引」。
//
// 迁移策略（幂等，重复执行安全）：
//  1. 检查老表有没有 parent_id 列；有则说明已完成迁移，直接返回；
//  2. 无则开事务：重命名老表 → 按新结构建表 → 拷贝数据（parent_id=0）
//     → 删掉老表 → 重建索引。
//
// 现有分组全部成为顶级分组（parent_id=0），账户归属完全不变。

// migrateGroupsToHierarchy 把分组表升级为支持多级。
func migrateGroupsToHierarchy(db *sql.DB) error {
	exists, err := tableExists(db, "account_groups")
	if err != nil {
		return err
	}
	if !exists {
		// 全新数据库：表还不存在，交给后面的 schemaSQL 按新结构创建。
		// 这里若继续往下走，ALTER TABLE 会因「无此表」失败。
		return nil
	}

	hasParent, err := tableHasColumn(db, "account_groups", "parent_id")
	if err != nil {
		return err
	}
	if hasParent {
		// 已经是新结构，无需迁移
		return nil
	}

	tx, err := db.Begin()
	if err != nil {
		return fmt.Errorf("开启分组迁移事务失败：%w", err)
	}
	defer func() { _ = tx.Rollback() }()

	// 老表改名。用带前缀的临时名，避免与业务表重名。
	if _, err := tx.Exec(`ALTER TABLE account_groups RENAME TO account_groups_old`); err != nil {
		return fmt.Errorf("重命名旧分组表失败：%w", err)
	}

	// 按新结构建表（同 schemaSQL 中的定义）
	if _, err := tx.Exec(`
CREATE TABLE account_groups (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    name       TEXT    NOT NULL COLLATE NOCASE,
    parent_id  INTEGER NOT NULL DEFAULT 0,
    position   INTEGER NOT NULL DEFAULT 0,
    collapsed  INTEGER NOT NULL DEFAULT 0,
    created_at TEXT    NOT NULL,
    updated_at TEXT    NOT NULL
)`); err != nil {
		return fmt.Errorf("创建新分组表失败：%w", err)
	}

	// 拷贝数据，全部落在顶级。id 保持不变，
	// 因为 accounts.group_id 引用的就是它，重排 id 会让账户失联。
	if _, err := tx.Exec(`
INSERT INTO account_groups (id, name, parent_id, position, collapsed, created_at, updated_at)
SELECT id, name, 0, position, collapsed, created_at, updated_at FROM account_groups_old`); err != nil {
		return fmt.Errorf("迁移分组数据失败：%w", err)
	}

	if _, err := tx.Exec(`DROP TABLE account_groups_old`); err != nil {
		return fmt.Errorf("清理旧分组表失败：%w", err)
	}

	// 重建索引（老表的索引随 DROP 一起消失）
	if _, err := tx.Exec(`CREATE INDEX IF NOT EXISTS idx_group_parent ON account_groups(parent_id)`); err != nil {
		return fmt.Errorf("重建分组索引失败：%w", err)
	}

	return tx.Commit()
}

// tableExists 判断表是否已存在。
//
// 不能用 PRAGMA table_info 代替：表不存在时它返回空结果集而不报错，
// 会把「表还没有」误判成「表存在但没有这一列」。
func tableExists(db *sql.DB, table string) (bool, error) {
	var name string
	err := db.QueryRow(
		`SELECT name FROM sqlite_master WHERE type = 'table' AND name = ?`, table).Scan(&name)
	if err != nil {
		if err == sql.ErrNoRows {
			return false, nil
		}
		return false, fmt.Errorf("检查 %s 表是否存在失败：%w", table, err)
	}
	return true, nil
}

// tableHasColumn 判断某表是否有指定列。
//
// 表不存在时返回 false + nil：调用方据此走「建表」路径，
// 而不是把「表还没建」当成错误。
func tableHasColumn(db *sql.DB, table, column string) (bool, error) {
	rows, err := db.Query(`PRAGMA table_info(` + table + `)`)
	if err != nil {
		return false, fmt.Errorf("读取 %s 表结构失败：%w", table, err)
	}
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		// PRAGMA table_info 的列：cid, name, type, notnull, dflt_value, pk
		var (
			cid       int
			name      string
			ctype     string
			notNull   int
			dfltValue sql.NullString
			pk        int
		)
		if err := rows.Scan(&cid, &name, &ctype, &notNull, &dfltValue, &pk); err != nil {
			return false, fmt.Errorf("读取 %s 列信息失败：%w", table, err)
		}
		if name == column {
			return true, rows.Err()
		}
	}
	return false, rows.Err()
}
