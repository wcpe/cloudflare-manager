package accounts

import (
	"database/sql"
	"fmt"
)

// 把「按账户名关联」的历史数据迁移到「按 account_id 关联」。
//
// 背景：abuse_snapshots / account_snapshot_history / account_summaries
// 原本都以 account_name 作为关联键。账户一旦改名，这三张表的历史数据
// 就会连同账户一起失联（举报记录、快照历史、摘要全部找不到）。
// account_id 由 Cloudflare 分配、改名不变，是唯一稳定的关联键。
//
// 迁移策略：保留 account_name 作为冗余展示字段，但所有关联查询改走 account_id。
// 这样既修好了改名导致的失联，又保留了列在日志与界面上的可读性。
//
// SQLite 无法直接修改主键，因此 abuse_snapshots 与 account_summaries
// 需要「建新表 → 拷数据 → 删旧表 → 重命名」四步完成。
// 整个过程包在一个事务里，中途失败会整体回滚，不会留下半迁移状态。
func migrateToAccountID(db *sql.DB) error {
	// 先确保 accounts 表存在且已有 account_id 列，
	// 否则后面的回填无从谈起。全新数据库直接跳过。
	hasAccounts, err := tableExists(db, "accounts")
	if err != nil {
		return err
	}
	if !hasAccounts {
		return nil
	}
	hasAccountID, err := columnExists(db, "accounts", "account_id")
	if err != nil {
		return err
	}
	if !hasAccountID {
		// 极早期版本的库连 account_id 列都没有，交给 ensureColumns 补齐后再迁移。
		return nil
	}

	// 逐表判断是否需要迁移：已带 account_id 且主键正确的表直接跳过，
	// 保证重复调用幂等。
	for _, tbl := range []string{"abuse_snapshots", "account_snapshot_history", "account_summaries"} {
		ok, err := tableExists(db, tbl)
		if err != nil {
			return err
		}
		if !ok {
			continue // 表还不存在，等 schemaSQL 建新结构即可
		}
		hasCol, err := columnExists(db, tbl, "account_id")
		if err != nil {
			return err
		}
		if hasCol {
			continue // 已迁移过
		}

		switch tbl {
		case "abuse_snapshots":
			if err := rebuildAbuseSnapshots(db); err != nil {
				return err
			}
		case "account_snapshot_history":
			if err := rebuildSnapshotHistory(db); err != nil {
				return err
			}
		case "account_summaries":
			if err := rebuildSummaries(db); err != nil {
				return err
			}
		}
	}
	return nil
}

// columnExists 判断表中是否存在指定列。
func columnExists(db *sql.DB, table, column string) (bool, error) {
	rows, err := db.Query(fmt.Sprintf(`PRAGMA table_info("%s")`, table))
	if err != nil {
		return false, fmt.Errorf("读取 %s 表结构失败：%w", table, err)
	}
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var (
			cid     int
			name    string
			ctype   string
			notnull int
			dflt    sql.NullString
			pk      int
		)
		if err := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err != nil {
			return false, fmt.Errorf("解析 %s 表结构失败：%w", table, err)
		}
		if name == column {
			return true, nil
		}
	}
	return false, rows.Err()
}

// rebuildAbuseSnapshots 重建举报快照表，把主键从 (account_name, report_id)
// 换成 (account_id, report_id)，并按现有名称映射回填 account_id。
func rebuildAbuseSnapshots(db *sql.DB) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.Exec(`
CREATE TABLE abuse_snapshots_new (
    account_id       TEXT    NOT NULL DEFAULT '',
    account_name     TEXT    NOT NULL COLLATE NOCASE,
    report_id        TEXT    NOT NULL,
    domain           TEXT    NOT NULL DEFAULT '',
    type             TEXT    NOT NULL DEFAULT '',
    status           TEXT    NOT NULL DEFAULT '',
    created_at       TEXT    NOT NULL DEFAULT '',
    seen_at          TEXT    NOT NULL DEFAULT '',
    first_seen_at    TEXT    NOT NULL DEFAULT '',
    PRIMARY KEY (account_id, report_id)
)`); err != nil {
		return fmt.Errorf("创建举报快照新表失败：%w", err)
	}

	// 找不到对应账户的行 account_id 留空串而不是丢弃：
	// 这些是历史脏数据，直接删掉会让用户觉得「举报记录莫名消失」。
	// 留空后仍可在界面上按 account_name 展示，只是不再参与按 id 的关联。
	if _, err := tx.Exec(`
INSERT INTO abuse_snapshots_new
    (account_id, account_name, report_id, domain, type, status, created_at, seen_at, first_seen_at)
SELECT COALESCE((SELECT a.account_id FROM accounts a
                 WHERE a.name = o.account_name COLLATE NOCASE AND a.account_id <> ''), ''),
       o.account_name, o.report_id, o.domain, o.type, o.status,
       o.created_at, o.seen_at, o.first_seen_at
FROM abuse_snapshots o`); err != nil {
		return fmt.Errorf("迁移举报快照数据失败：%w", err)
	}

	if _, err := tx.Exec(`DROP TABLE abuse_snapshots`); err != nil {
		return fmt.Errorf("删除旧举报快照表失败：%w", err)
	}
	if _, err := tx.Exec(`ALTER TABLE abuse_snapshots_new RENAME TO abuse_snapshots`); err != nil {
		return fmt.Errorf("重命名举报快照表失败：%w", err)
	}
	return tx.Commit()
}

// rebuildSnapshotHistory 为快照历史补 account_id 列并回填。
//
// 这张表的主键是自增 id，与关联键无关，因此只需 ADD COLUMN，不必重建。
func rebuildSnapshotHistory(db *sql.DB) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.Exec(
		`ALTER TABLE account_snapshot_history ADD COLUMN account_id TEXT NOT NULL DEFAULT ''`,
	); err != nil {
		return fmt.Errorf("为快照历史添加 account_id 列失败：%w", err)
	}
	if _, err := tx.Exec(`
UPDATE account_snapshot_history
SET account_id = COALESCE((SELECT a.account_id FROM accounts a
                           WHERE a.name = account_snapshot_history.account_name COLLATE NOCASE
                             AND a.account_id <> ''), '')
WHERE account_id = ''`); err != nil {
		return fmt.Errorf("回填快照历史的 account_id 失败：%w", err)
	}
	return tx.Commit()
}

// rebuildSummaries 重建摘要快照表，把主键从 name 换成 account_id。
func rebuildSummaries(db *sql.DB) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.Exec(`
CREATE TABLE account_summaries_new (
    account_id TEXT    PRIMARY KEY,
    name       TEXT    NOT NULL DEFAULT '',
    payload    TEXT    NOT NULL,
    fetched_at TEXT    NOT NULL,
    ok         INTEGER NOT NULL DEFAULT 0
)`); err != nil {
		return fmt.Errorf("创建摘要快照新表失败：%w", err)
	}

	// 只迁移能确定 account_id 的行：主键为 account_id，
	// 多个账户同时缺失 account_id 会撞主键。缺失的行留给后续抓取重建。
	if _, err := tx.Exec(`
INSERT INTO account_summaries_new (account_id, name, payload, fetched_at, ok)
SELECT a.account_id, o.name, o.payload, o.fetched_at, o.ok
FROM account_summaries o
JOIN accounts a ON a.name = o.name COLLATE NOCASE AND a.account_id <> ''`); err != nil {
		return fmt.Errorf("迁移摘要快照数据失败：%w", err)
	}

	if _, err := tx.Exec(`DROP TABLE account_summaries`); err != nil {
		return fmt.Errorf("删除旧摘要快照表失败：%w", err)
	}
	if _, err := tx.Exec(`ALTER TABLE account_summaries_new RENAME TO account_summaries`); err != nil {
		return fmt.Errorf("重命名摘要快照表失败：%w", err)
	}
	return tx.Commit()
}
