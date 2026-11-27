package accounts

import (
	"database/sql"
	"errors"
	"time"
)

// 举报快照的持久化。
//
// 巡检靠「本轮结果与上一轮比对」发现新举报。基线只放内存会有两个问题：
//   - 服务重启后基线为空，重启期间出现的新举报不会有任何提醒（静默漏报）；
//   - 若把首轮当作基线，那么重启后告警列表是空的，用户会以为「没有新举报」，
//     而实际上可能正是这段时间被投诉了。
//
// 落库后基线跨重启延续：重启不会漏报，也不会把存量重新报一遍。
//
// 另外这张表本身就是「首页通告」的数据源：
// 不必每次打开页面都打 Cloudflare，直接从库里取最近状态即可。

// AbuseSnapshot 是一条已持久化的举报记录。
type AbuseSnapshot struct {
	AccountName string `json:"accountName"`
	ReportID    string `json:"reportId"`
	Domain      string `json:"domain"`
	Type        string `json:"type"`
	Status      string `json:"status"`
	// Created 是 Cloudflare 侧的举报发生时间（cdate）。
	Created string `json:"created"`
	// SeenAt 是本条最后一次被巡检看到的时间。
	// 与 Created 的区别很重要：Created 是举报何时发生，
	// SeenAt 是我们何时确认它仍然存在。
	SeenAt string `json:"seenAt"`
	// FirstSeenAt 是本条第一次被我们看到的时刻。
	// 首页用 SeenAt 与当前时间的差判断快照新鲜度，
	// 用 FirstSeenAt 与上轮巡检时间比较判断「是否新出现」。
	FirstSeenAt string `json:"firstSeenAt"`
}

// SaveAbuseSnapshots 用一批新记录覆盖指定账户的旧快照。
//
// 语义是「该账户当前真实存在的举报就是这批」：
// 先删除该账户的旧行再插入新行，因此 Cloudflare 侧已消失的举报
// 会同步从库里清掉，不会残留成幽灵记录。
//
// 整个过程在一个事务里完成，避免中途失败留下「删了旧的没写新的」。
//
// accountID 是关联键（改名不变）；accountName 仅作冗余展示。
func (s *Store) SaveAbuseSnapshots(accountID, accountName string, rows []AbuseSnapshot) error {
	if accountID == "" {
		return errors.New("account_id 不能为空")
	}

	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.Exec(`DELETE FROM abuse_snapshots WHERE account_id = ?`, accountID); err != nil {
		return err
	}

	now := time.Now().UTC().Format(time.RFC3339)
	for _, r := range rows {
		if r.ReportID == "" {
			// 没有单号的记录无法作为基线，跳过而不是让整批失败
			continue
		}
		seen := r.SeenAt
		if seen == "" {
			seen = now
		}
		first := r.FirstSeenAt
		if first == "" {
			first = seen
		}
		// 行内自带的账户名以调用方参数为准，避免调用方漏填导致写入空值
		name := r.AccountName
		if name == "" {
			name = accountName
		}
		if _, err := tx.Exec(`
INSERT INTO abuse_snapshots
    (account_id, account_name, report_id, domain, type, status, created_at, seen_at, first_seen_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			accountID, name, r.ReportID, r.Domain, r.Type, r.Status, r.Created, seen, first,
		); err != nil {
			return err
		}
	}

	return tx.Commit()
}

// LoadAbuseSnapshots 读取全部账户的举报快照，按 account_id 分组。
//
// 读失败返回空 map 而非 error：快照只是加速与基线手段，
// 读不到时后退成「以本轮结果为新基线」即可，不该阻断巡检。
func (s *Store) LoadAbuseSnapshots() (map[string][]AbuseSnapshot, error) {
	rows, err := s.db.Query(`
SELECT account_id, account_name, report_id, domain, type, status, created_at, seen_at, first_seen_at
FROM abuse_snapshots`)
	if err != nil {
		return map[string][]AbuseSnapshot{}, err
	}
	defer func() { _ = rows.Close() }()

	out := make(map[string][]AbuseSnapshot)
	for rows.Next() {
		var r AbuseSnapshot
		var accountID string
		if err := rows.Scan(&accountID, &r.AccountName, &r.ReportID, &r.Domain, &r.Type,
			&r.Status, &r.Created, &r.SeenAt, &r.FirstSeenAt); err != nil {
			return out, err
		}
		out[accountID] = append(out[accountID], r)
	}
	return out, rows.Err()
}

// LoadAbuseSnapshotsFlat 返回全部举报快照的平坦列表，按举报时间倒序。
//
// 首页通告流用这个：它要跨账户展示，分组结构反而是负担。
func (s *Store) LoadAbuseSnapshotsFlat() ([]AbuseSnapshot, error) {
	rows, err := s.db.Query(`
SELECT account_id, account_name, report_id, domain, type, status, created_at, seen_at, first_seen_at
FROM abuse_snapshots
ORDER BY CASE WHEN created_at = '' THEN 1 ELSE 0 END, created_at DESC`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var out []AbuseSnapshot
	for rows.Next() {
		var r AbuseSnapshot
		var accountID string
		if err := rows.Scan(&accountID, &r.AccountName, &r.ReportID, &r.Domain, &r.Type,
			&r.Status, &r.Created, &r.SeenAt, &r.FirstSeenAt); err != nil {
			return out, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// deleteAbuseSnapshotsTx 在事务内清理某账户的举报快照。
//
// 账户被删除时必须一并清理，否则重建账户会命中旧快照，
// 把已经不存在的举报当成现状展示。
//
// 用 account_id 而非账户名定位：改名后仍能正确清理。
func deleteAbuseSnapshotsTx(tx *sql.Tx, accountID string) error {
	if accountID == "" {
		return nil
	}
	_, err := tx.Exec(`DELETE FROM abuse_snapshots WHERE account_id = ?`, accountID)
	return err
}
