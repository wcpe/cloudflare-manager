package accounts

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// 账户摘要的本地快照。
//
// 背景：侧边栏摘要要打 4 次 Cloudflare API（账户信息/域名/Tunnel/举报），
// 只缓存在内存里有两个问题：
//   1. 服务重启后必须重新拉完全部账户才能渲染，账户多时侧边栏空白很久；
//   2. 内存缓存过期后，界面会瞬间没有数据可显示（只能闪骨架屏）。
//
// 因此把最近一次成功的摘要落到 SQLite：
// 重启后先渲染旧快照，再后台刷新覆盖。用户始终看到「有数据」的状态，
// 只是可能标注为「几分钟前」。

// SummarySnapshot 是一条已持久化的账户摘要。
type SummarySnapshot struct {
	// AccountID 是关联键。Cloudflare 分配，账户改名不变。
	AccountID string `json:"accountId"`
	// Name 是账户名，仅作冗余展示：主键换成 account_id 之后，
	// 界面与日志仍需要直接读到名字，避免每次反查 accounts 表。
	Name string `json:"name"`
	// Payload 是摘要的完整 JSON，与 HTTP 层结构同构。
	// 用 RawMessage 而非具体类型，避免 accounts 包反向依赖 httpapi。
	Payload   json.RawMessage `json:"payload"`
	FetchedAt string          `json:"fetchedAt"`
	// OK 表示这份快照来自一次全部成功的抓取。
	// 部分失败（如举报接口超时）也会保存，但标记为不完整，
	// 让界面能提示「这份数据不全」。
	OK bool `json:"ok"`
}

// SaveSummary 保存或更新单个账户的摘要快照。
//
// 以 account_id 为主键：账户改名后摘要依然对得上，不必重新抓取。
func (s *Store) SaveSummary(snap SummarySnapshot) error {
	if snap.AccountID == "" {
		return errors.New("account_id 不能为空")
	}
	at := snap.FetchedAt
	if at == "" {
		at = time.Now().UTC().Format(time.RFC3339)
	}
	ok := 0
	if snap.OK {
		ok = 1
	}

	_, err := s.db.Exec(
		`INSERT INTO account_summaries (account_id, name, payload, fetched_at, ok)
		 VALUES (?, ?, ?, ?, ?)
		 ON CONFLICT(account_id) DO UPDATE SET
		   name       = excluded.name,
		   payload    = excluded.payload,
		   fetched_at = excluded.fetched_at,
		   ok         = excluded.ok`,
		snap.AccountID, snap.Name, string(snap.Payload), at, ok,
	)
	if err != nil {
		return fmt.Errorf("保存账户摘要失败：%w", err)
	}
	return nil
}

// LoadSummaries 读取全部摘要快照，返回 account_id -> snapshot。
//
// 读失败时返回空 map 而不是错误：快照只是加速手段，
// 读不到就当作没有，让上层重新去拉，不该因此阻断整个侧边栏。
func (s *Store) LoadSummaries() (map[string]SummarySnapshot, error) {
	rows, err := s.db.Query(
		`SELECT account_id, name, payload, fetched_at, ok FROM account_summaries`)
	if err != nil {
		return map[string]SummarySnapshot{}, fmt.Errorf("读取账户摘要失败：%w", err)
	}
	defer func() { _ = rows.Close() }()

	out := make(map[string]SummarySnapshot)
	for rows.Next() {
		var snap SummarySnapshot
		var payload string
		var ok int
		if err := rows.Scan(&snap.AccountID, &snap.Name, &payload, &snap.FetchedAt, &ok); err != nil {
			return out, fmt.Errorf("读取摘要行失败：%w", err)
		}
		snap.Payload = json.RawMessage(payload)
		snap.OK = ok != 0
		out[snap.AccountID] = snap
	}
	if err := rows.Err(); err != nil {
		return out, fmt.Errorf("遍历摘要失败：%w", err)
	}
	return out, nil
}

// DeleteSummary 删除某个账户的摘要快照。账户被删除时调用。
func (s *Store) DeleteSummary(accountID string) error {
	if accountID == "" {
		return nil
	}
	if _, err := s.db.Exec(`DELETE FROM account_summaries WHERE account_id = ?`, accountID); err != nil {
		return fmt.Errorf("删除账户摘要失败：%w", err)
	}
	return nil
}

// deleteSummaryTx 在事务内删除摘要，用于删除账户时一并清理。
func deleteSummaryTx(tx *sql.Tx, accountID string) error {
	if accountID == "" {
		return nil
	}
	if _, err := tx.Exec(`DELETE FROM account_summaries WHERE account_id = ?`, accountID); err != nil {
		return fmt.Errorf("清理账户摘要失败：%w", err)
	}
	return nil
}
