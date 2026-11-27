package accounts

import (
	"encoding/json"
	"path/filepath"
	"testing"
)

// 快照历史的存储测试。
//
// 重点是有没有真的建表与写入：
// 曾经出现过「代码引用了 account_snapshot_history 表但 schemaSQL 里没有建表语句」
// 的情况——编译和单元测试都过，运行时才在 INSERT 时报 no such table。
// 所以这里必须走真实的 Open()（含建表），而不是手工造表。

// newSnapshotStore 用真实 Open 建库，确保 schemaSQL 被完整执行。
func newSnapshotStore(t *testing.T) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "snap.db"))
	if err != nil {
		t.Fatalf("打开数据库失败: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

// summaryPayload 造一份最小可用的摘要 JSON。
func summaryPayload(zoneCount, tunnel, healthy, abuse int, reachable bool) json.RawMessage {
	zones := []string{"a.com", "b.com"}
	if zoneCount < len(zones) {
		zones = zones[:zoneCount]
	}
	v := map[string]any{
		"name":             "acc",
		"zoneCount":        zoneCount,
		"zones":            zones,
		"tunnelCount":      tunnel,
		"healthyTunnels":   healthy,
		"abuseReportCount": abuse,
		"reachable":        reachable,
	}
	b, _ := json.Marshal(v)
	return b
}

// TestSnapshotHistoryTableExists 验证建表语句确实存在于 schema 中。
//
// 直接 INSERT 一条即可：若表不存在会立刻报错。
func TestSnapshotHistoryTableExists(t *testing.T) {
	s := newSnapshotStore(t)

	err := s.AppendSnapshotHistory(HistorySnapshot{
		AccountID: "accid",
		Name:    "acc",
		Payload: summaryPayload(1, 1, 1, 0, true),
		OK:      true,
		Trigger: TriggerManual,
	}, 0)
	if err != nil {
		t.Fatalf("写入历史失败（表可能不存在）：%v", err)
	}
}

// TestAppendAndListHistory 验证追加与按时间倒序读取。
func TestAppendAndListHistory(t *testing.T) {
	s := newSnapshotStore(t)

	for i, trigger := range []string{TriggerInitial, TriggerAuto, TriggerManual} {
		err := s.AppendSnapshotHistory(HistorySnapshot{
			AccountID: "accid",
			Name:      "acc",
			Payload:   summaryPayload(i+1, 1, 1, i, true),
			FetchedAt: "2026-11-2" + string(rune('0'+i)) + "T00:00:00Z",
			OK:        true,
			Trigger:   trigger,
		}, 0)
		if err != nil {
			t.Fatalf("第 %d 次写入失败: %v", i, err)
		}
	}

	list, err := s.ListSnapshotHistory("accid", 10)
	if err != nil {
		t.Fatalf("读取历史失败: %v", err)
	}
	if len(list) != 3 {
		t.Fatalf("应有 3 条历史，得到 %d", len(list))
	}
	// 必须按新的在前
	if list[0].Trigger != TriggerManual {
		t.Errorf("第一条应是最新的 manual，得到 %q", list[0].Trigger)
	}
	if list[2].Trigger != TriggerInitial {
		t.Errorf("最后一条应是最早的 initial，得到 %q", list[2].Trigger)
	}
}

// TestHistoryLimitTrimsOld 验证超出上限时裁剪最旧的记录。
func TestHistoryLimitTrimsOld(t *testing.T) {
	s := newSnapshotStore(t)

	for i := 0; i < 6; i++ {
		if err := s.AppendSnapshotHistory(HistorySnapshot{
			AccountID: "accid",
		Name:    "acc",
			Payload: summaryPayload(i, 0, 0, 0, true),
		}, 3); err != nil {
			t.Fatalf("写入失败: %v", err)
		}
	}

	list, err := s.ListSnapshotHistory("accid", 10)
	if err != nil {
		t.Fatalf("读取失败: %v", err)
	}
	if len(list) != 3 {
		t.Fatalf("上限 3 应只保留 3 条，得到 %d", len(list))
	}
}

// TestDiffLatestSnapshot 验证最新与上一条的对比。
func TestDiffLatestSnapshot(t *testing.T) {
	s := newSnapshotStore(t)

	// 上一份：2 域名、2 Tunnel 全健康、1 举报
	if err := s.AppendSnapshotHistory(HistorySnapshot{
		AccountID: "accid",
			Name:      "acc",
		Payload:   summaryPayload(2, 2, 2, 1, true),
		FetchedAt: "2026-11-20T00:00:00Z",
		OK:        true,
	}, 0); err != nil {
		t.Fatalf("写入基线失败: %v", err)
	}

	// 最新：1 域名（少一个）、2 Tunnel 只有 1 健康、举报 3 条（多 2）
	if err := s.AppendSnapshotHistory(HistorySnapshot{
		AccountID: "accid",
			Name:      "acc",
		Payload:   summaryPayload(1, 2, 1, 3, true),
		FetchedAt: "2026-11-21T00:00:00Z",
		OK:        true,
	}, 0); err != nil {
		t.Fatalf("写入最新失败: %v", err)
	}

	diff, err := s.DiffLatestSnapshot("accid")
	if err != nil {
		t.Fatalf("对比失败: %v", err)
	}
	if diff == nil {
		t.Fatal("有两条历史时应返回对比结果")
	}
	if !diff.HasPrevious {
		t.Fatal("应标记存在上一份快照")
	}

	if diff.ZoneCountDelta != -1 {
		t.Errorf("域名变化应为 -1，得到 %d", diff.ZoneCountDelta)
	}
	if diff.HealthyDelta != -1 {
		t.Errorf("健康 Tunnel 变化应为 -1，得到 %d", diff.HealthyDelta)
	}
	if diff.AbuseDelta != 2 {
		t.Errorf("举报变化应为 +2，得到 %d", diff.AbuseDelta)
	}
	// 域名从 [a.com] 变成 [a.com b.com]？取决于 min 逻辑；
	// 这里只要求字段非 nil，具体增减由 TestDiffZoneLists 覆盖
	if diff.AddedZones == nil || diff.RemovedZones == nil {
		t.Error("增减域名列表应为空数组而非 nil")
	}
}

// TestDiffZoneLists 验证具体域名的增减能被识别。
func TestDiffZoneLists(t *testing.T) {
	s := newSnapshotStore(t)

	mk := func(zones []string) json.RawMessage {
		b, _ := json.Marshal(map[string]any{
			"zoneCount": len(zones),
			"zones":     zones,
			"reachable": true,
		})
		return b
	}

	if err := s.AppendSnapshotHistory(HistorySnapshot{
		AccountID: "accid", Name: "acc", Payload: mk([]string{"keep.com", "gone.com"}),
	}, 0); err != nil {
		t.Fatal(err)
	}
	if err := s.AppendSnapshotHistory(HistorySnapshot{
		AccountID: "accid", Name: "acc", Payload: mk([]string{"keep.com", "new.com"}),
	}, 0); err != nil {
		t.Fatal(err)
	}

	diff, err := s.DiffLatestSnapshot("accid")
	if err != nil || diff == nil {
		t.Fatalf("对比失败: %v", err)
	}
	if len(diff.AddedZones) != 1 || diff.AddedZones[0] != "new.com" {
		t.Errorf("新增域名应识别为 new.com，得到 %v", diff.AddedZones)
	}
	if len(diff.RemovedZones) != 1 || diff.RemovedZones[0] != "gone.com" {
		t.Errorf("移除域名应识别为 gone.com，得到 %v", diff.RemovedZones)
	}
}

// TestDiffWithoutHistory 验证没有任何历史时不报错，返回 nil。
func TestDiffWithoutHistory(t *testing.T) {
	s := newSnapshotStore(t)

	diff, err := s.DiffLatestSnapshot("不存在")
	if err != nil {
		t.Fatalf("无历史不应报错: %v", err)
	}
	if diff != nil {
		t.Fatal("无历史时应返回 nil，让界面显示「还没有基线」")
	}
}

// TestDeleteSnapshotHistory 验证账户删除时清理历史。
func TestDeleteSnapshotHistory(t *testing.T) {
	s := newSnapshotStore(t)

	if err := s.AppendSnapshotHistory(HistorySnapshot{
		AccountID: "accid", Name: "acc", Payload: summaryPayload(1, 0, 0, 0, true),
	}, 0); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteSnapshotHistory("accid"); err != nil {
		t.Fatalf("删除失败: %v", err)
	}

	list, err := s.ListSnapshotHistory("accid", 10)
	if err != nil {
		t.Fatalf("读取失败: %v", err)
	}
	if len(list) != 0 {
		t.Fatalf("删除后应为空，得到 %d 条", len(list))
	}
}
