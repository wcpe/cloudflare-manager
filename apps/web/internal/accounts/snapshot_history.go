package accounts

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// 快照历史。
//
// 与 account_summaries 的分工：
//   account_summaries        只留最新一份，供侧边栏毫秒级渲染
//   account_snapshot_history 追加保存每一次抓取，供「和历史比」
//
// 之所以分两张表而不是给 account_summaries 加一列：
// 最新快照是「读多写一」，历史是「写多读少」，混在一起会让
// 最高频的读取路径受历史数据规模影响。

// 快照来源标记。
const (
	// TriggerManual 用户主动点刷新
	TriggerManual = "manual"
	// TriggerAuto 后台定时巡检
	TriggerAuto = "auto"
	// TriggerInitial 首次抓取（此前没有任何快照）
	TriggerInitial = "initial"
)

// HistorySnapshot 是一条历史快照记录。
type HistorySnapshot struct {
	ID int64 `json:"id"`
	// AccountID 是关联键，账户改名不变
	AccountID string `json:"accountId"`
	// Name 是账户名，仅作冗余展示
	Name      string          `json:"name"`
	Payload   json.RawMessage `json:"payload"`
	FetchedAt string          `json:"fetchedAt"`
	OK        bool            `json:"ok"`
	Trigger   string          `json:"trigger"`
}

// SnapshotDiff 是一次「与上一份快照对比」的结果。
//
// 只挑用户真正关心的指标做对比，不逐字段 diff payload：
// JSON 全量对比会产生大量无意义差异（时间戳、内部 ID 等）。
type SnapshotDiff struct {
	Name string `json:"name"`

	// 本次快照时间与用于对比的上一次快照时间
	CurrentAt  string `json:"currentAt"`
	PreviousAt string `json:"previousAt,omitempty"`
	// HasPrevious 为 false 表示这是该账户的第一份快照，无从对比
	HasPrevious bool `json:"hasPrevious"`

	// 各指标的当前值与变化量（Current - Previous）
	ZoneCount       int `json:"zoneCount"`
	ZoneCountDelta  int `json:"zoneCountDelta"`
	TunnelCount     int `json:"tunnelCount"`
	TunnelDelta     int `json:"tunnelDelta"`
	HealthyTunnels  int `json:"healthyTunnels"`
	HealthyDelta    int `json:"healthyDelta"`
	AbuseCount      int `json:"abuseCount"`
	AbuseDelta      int `json:"abuseDelta"`

	// Reachable 变化单独标记：从可用变为不可用是最重要的信号
	Reachable     bool `json:"reachable"`
	ReachableFlip bool `json:"reachableFlip"`

	// AddedZones / RemovedZones 是域名列表的具体增减，便于定位是哪个域名
	AddedZones   []string `json:"addedZones"`
	RemovedZones []string `json:"removedZones"`
}

// summaryMetrics 是从 payload 里提取出的可比对指标。
type summaryMetrics struct {
	ZoneCount      int
	Zones          []string
	TunnelCount    int
	HealthyTunnels int
	AbuseCount     int
	Reachable      bool
}

// extractMetrics 从摘要 JSON 中取出需要对比的字段。
//
// 用宽松的反序列化而非严格结构体：历史 payload 可能来自旧版本，
// 缺字段时应当降级为零值，而不是让整个对比失败。
func extractMetrics(payload json.RawMessage) summaryMetrics {
	var raw struct {
		ZoneCount      int      `json:"zoneCount"`
		Zones          []string `json:"zones"`
		TunnelCount    int      `json:"tunnelCount"`
		HealthyTunnels int      `json:"healthyTunnels"`
		AbuseCount     int      `json:"abuseReportCount"`
		Reachable      bool     `json:"reachable"`
	}
	if err := json.Unmarshal(payload, &raw); err != nil {
		return summaryMetrics{}
	}
	return summaryMetrics{
		ZoneCount:      raw.ZoneCount,
		Zones:          raw.Zones,
		TunnelCount:    raw.TunnelCount,
		HealthyTunnels: raw.HealthyTunnels,
		AbuseCount:     raw.AbuseCount,
		Reachable:      raw.Reachable,
	}
}

// AppendSnapshotHistory 追加一条历史快照。
//
// historyLimit > 0 时顺带裁剪该账户的旧记录，避免无限增长。
// 裁剪按账户维度而非全局：活跃账户保留更多历史，沉寂账户不会挤占空间。
//
// 定位与裁剪都走 account_id：改名后历史不会断链。
func (s *Store) AppendSnapshotHistory(snap HistorySnapshot, historyLimit int) error {
	accountID := strings.TrimSpace(snap.AccountID)
	if accountID == "" {
		return fmt.Errorf("account_id 不能为空")
	}
	at := snap.FetchedAt
	if at == "" {
		at = time.Now().UTC().Format(time.RFC3339)
	}
	trigger := strings.TrimSpace(snap.Trigger)
	if trigger == "" {
		trigger = TriggerManual
	}
	ok := 0
	if snap.OK {
		ok = 1
	}

	if _, err := s.db.Exec(
		`INSERT INTO account_snapshot_history (account_id, account_name, payload, fetched_at, ok, trigger)
		 VALUES (?, ?, ?, ?, ?, ?)`,
		accountID, snap.Name, string(snap.Payload), at, ok, trigger,
	); err != nil {
		return fmt.Errorf("追加快照历史失败：%w", err)
	}

	if historyLimit > 0 {
		// 只保留该账户最近的 N 条。
		// 子查询按 id 倒序取第 N 条之后的全部删除。
		if _, err := s.db.Exec(
			`DELETE FROM account_snapshot_history
			 WHERE account_id = ?
			   AND id NOT IN (
			     SELECT id FROM account_snapshot_history
			     WHERE account_id = ? ORDER BY id DESC LIMIT ?
			   )`,
			accountID, accountID, historyLimit,
		); err != nil {
			return fmt.Errorf("裁剪快照历史失败：%w", err)
		}
	}
	return nil
}

// ListSnapshotHistory 返回某账户的历史快照，按时间从新到旧。
//
// 入参是 account_id：账户改名后仍能查到完整历史。
func (s *Store) ListSnapshotHistory(accountID string, limit int) ([]HistorySnapshot, error) {
	accountID = strings.TrimSpace(accountID)
	if accountID == "" {
		return nil, fmt.Errorf("account_id 不能为空")
	}
	if limit <= 0 {
		limit = 50
	}

	rows, err := s.db.Query(
		`SELECT id, account_id, account_name, payload, fetched_at, ok, trigger
		 FROM account_snapshot_history
		 WHERE account_id = ? ORDER BY id DESC LIMIT ?`,
		accountID, limit,
	)
	if err != nil {
		return nil, fmt.Errorf("查询快照历史失败：%w", err)
	}
	defer func() { _ = rows.Close() }()

	out := make([]HistorySnapshot, 0, limit)
	for rows.Next() {
		var h HistorySnapshot
		var payload string
		var ok int
		if err := rows.Scan(&h.ID, &h.AccountID, &h.Name, &payload, &h.FetchedAt, &ok, &h.Trigger); err != nil {
			return nil, fmt.Errorf("解析快照历史行失败：%w", err)
		}
		h.Payload = json.RawMessage(payload)
		h.OK = ok != 0
		out = append(out, h)
	}
	return out, rows.Err()
}

// DiffLatestSnapshot 把最新一条历史快照与它之前的一条做对比。
//
// 没有任何历史时返回 (nil, nil)：调用方据此显示「还没有可对比的基线」，
// 而不是报错——首次使用时没有历史是正常状态。
//
// 入参是 account_id。
func (s *Store) DiffLatestSnapshot(accountID string) (*SnapshotDiff, error) {
	recent, err := s.ListSnapshotHistory(accountID, 2)
	if err != nil {
		return nil, err
	}
	if len(recent) == 0 {
		return nil, nil
	}

	cur := recent[0]
	curM := extractMetrics(cur.Payload)

	diff := &SnapshotDiff{
		Name:           cur.Name,
		CurrentAt:      cur.FetchedAt,
		ZoneCount:      curM.ZoneCount,
		TunnelCount:    curM.TunnelCount,
		HealthyTunnels: curM.HealthyTunnels,
		AbuseCount:     curM.AbuseCount,
		Reachable:      curM.Reachable,
		AddedZones:     []string{},
		RemovedZones:   []string{},
	}

	if len(recent) < 2 {
		return diff, nil
	}

	prev := recent[1]
	prevM := extractMetrics(prev.Payload)

	diff.HasPrevious = true
	diff.PreviousAt = prev.FetchedAt
	diff.ZoneCountDelta = curM.ZoneCount - prevM.ZoneCount
	diff.TunnelDelta = curM.TunnelCount - prevM.TunnelCount
	diff.HealthyDelta = curM.HealthyTunnels - prevM.HealthyTunnels
	diff.AbuseDelta = curM.AbuseCount - prevM.AbuseCount
	diff.ReachableFlip = curM.Reachable != prevM.Reachable
	diff.AddedZones = diffStringSet(prevM.Zones, curM.Zones)
	diff.RemovedZones = diffStringSet(curM.Zones, prevM.Zones)

	return diff, nil
}

// diffStringSet 返回在 b 中但不在 a 中的元素。
func diffStringSet(a, b []string) []string {
	seen := make(map[string]struct{}, len(a))
	for _, v := range a {
		seen[v] = struct{}{}
	}
	out := make([]string, 0)
	for _, v := range b {
		if _, ok := seen[v]; !ok {
			out = append(out, v)
		}
	}
	return out
}

// DeleteSnapshotHistory 删除某账户的全部历史快照。账户被删除时调用。
//
// 按 account_id 删除：即使该账户已被改名也能清干净。
func (s *Store) DeleteSnapshotHistory(accountID string) error {
	if strings.TrimSpace(accountID) == "" {
		return nil
	}
	if _, err := s.db.Exec(
		`DELETE FROM account_snapshot_history WHERE account_id = ?`, accountID); err != nil {
		return fmt.Errorf("删除快照历史失败：%w", err)
	}
	return nil
}

// deleteSnapshotHistoryTx 在事务内删除某账户的历史快照，用于删除账户时一并清理。
//
// 漏掉这一步会在库里留下再也关联不上的历史行，重建账户时会命中旧数据。
func deleteSnapshotHistoryTx(tx *sql.Tx, accountID string) error {
	if strings.TrimSpace(accountID) == "" {
		return nil
	}
	if _, err := tx.Exec(
		`DELETE FROM account_snapshot_history WHERE account_id = ?`, accountID); err != nil {
		return fmt.Errorf("清理快照历史失败：%w", err)
	}
	return nil
}
