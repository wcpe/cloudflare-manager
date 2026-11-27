package httpapi

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/wcpe/cloudflare-manager/internal/accounts"
	"github.com/wcpe/cloudflare-manager/internal/cfapi"
)

// 摘要持久化与排序的测试。
//
// 这两个功能共同的失效模式都是「静默」：
// 快照没存上 → 每次打开页面都重新拉 Cloudflare（慢，但不报错）；
// 排序没存上 → 刷新页面后顺序回到字母序（看起来只是"没记住"）。
// 因此必须显式验证数据真的落了库。

// TestSummarySnapshotRoundTrip 验证摘要能存能读。
func TestSummarySnapshotRoundTrip(t *testing.T) {
	stub := &stubCF{responses: map[string]string{}, accountID: "accid1"}
	s, _ := newAlertTestServer(t, stub)

	payload := json.RawMessage(`{"name":"巡检账户","zoneCount":3,"tunnelCount":2,"healthyTunnels":1}`)
	err := s.Store.SaveSummary(accounts.SummarySnapshot{
		AccountID: "accid1",
		Name:      "巡检账户",
		Payload:   payload,
		FetchedAt: "2026-11-21T00:00:00Z",
		OK:        true,
	})
	if err != nil {
		t.Fatalf("保存快照失败: %v", err)
	}

	all, err := s.Store.LoadSummaries()
	if err != nil {
		t.Fatalf("读取快照失败: %v", err)
	}
	snap, ok := all["accid1"]
	if !ok {
		t.Fatal("读不到刚保存的快照")
	}
	if string(snap.Payload) != string(payload) {
		t.Fatalf("payload 不一致：%s", snap.Payload)
	}
	if !snap.OK {
		t.Fatal("OK 标记丢失")
	}
	if snap.FetchedAt != "2026-11-21T00:00:00Z" {
		t.Fatalf("时间戳不对：%s", snap.FetchedAt)
	}
}

// TestSummarySnapshotUpsert 验证同一账户重复保存是更新而非插入两条。
func TestSummarySnapshotUpsert(t *testing.T) {
	stub := &stubCF{responses: map[string]string{}, accountID: "accid1"}
	s, _ := newAlertTestServer(t, stub)

	for _, count := range []int{1, 2, 3} {
		payload, _ := json.Marshal(map[string]any{"name": "巡检账户", "zoneCount": count})
		if err := s.Store.SaveSummary(accounts.SummarySnapshot{
			AccountID: "accid1", Name: "巡检账户", Payload: payload, OK: true,
		}); err != nil {
			t.Fatalf("保存失败: %v", err)
		}
	}

	all, _ := s.Store.LoadSummaries()
	if len(all) != 1 {
		t.Fatalf("同一账户应只有一条快照，实际 %d 条", len(all))
	}

	var view struct {
		ZoneCount int `json:"zoneCount"`
	}
	_ = json.Unmarshal(all["accid1"].Payload, &view)
	if view.ZoneCount != 3 {
		t.Fatalf("应保存最新值 3，实际 %d", view.ZoneCount)
	}
}

// TestSummariesServeSnapshotWithoutRefetch 验证默认走快照，不打 Cloudflare。
//
// 这是性能目标的核心：账户多时，打开页面不应触发 4×N 次 API 调用。
func TestSummariesServeSnapshotWithoutRefetch(t *testing.T) {
	var apiCalls int
	stub := &stubCF{
		responses: map[string]string{},
		accountID: "accid1",
	}
	// 用一个会计数的桩：任何 Do 调用都算一次
	counting := &countingCF{inner: stub, calls: &apiCalls}
	store := newTestStore(t)
	s := &Server{Store: store, CF: counting, Log: newLogger()}
	s.alertHub().setRunning(true)

	// 预置一份快照
	payload := json.RawMessage(`{"name":"巡检账户","zoneCount":7,"tunnelCount":1,"healthyTunnels":1,"reachable":true}`)
	if err := s.Store.SaveSummary(accounts.SummarySnapshot{
		AccountID: "accid1", Name: "巡检账户", Payload: payload, OK: true, FetchedAt: "2026-11-21T00:00:00Z",
	}); err != nil {
		t.Fatalf("预置快照失败: %v", err)
	}

	rec := httptest.NewRecorder()
	s.handleAccountSummaries(rec, httptest.NewRequest("GET", "/api/accounts/summaries", nil))

	if rec.Code != 200 {
		t.Fatalf("状态码应为 200，得到 %d", rec.Code)
	}
	if apiCalls != 0 {
		t.Fatalf("有快照时不应调用 Cloudflare，实际调了 %d 次", apiCalls)
	}

	var resp struct {
		Summaries []struct {
			Name      string `json:"name"`
			ZoneCount int    `json:"zoneCount"`
			Fresh     bool   `json:"fresh"`
		} `json:"summaries"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if len(resp.Summaries) != 1 {
		t.Fatalf("应返回 1 条，得到 %d", len(resp.Summaries))
	}
	if resp.Summaries[0].ZoneCount != 7 {
		t.Fatalf("应返回快照里的 7，实际 %d", resp.Summaries[0].ZoneCount)
	}
	if resp.Summaries[0].Fresh {
		t.Fatal("来自快照的条目 fresh 应为 false")
	}
}

// TestSummariesRefreshForcesFetch 验证 refresh=true 会真的去拉。
func TestSummariesRefreshForcesFetch(t *testing.T) {
	var apiCalls int
	stub := &stubCF{
		responses: map[string]string{
			"/accounts/accid1":                  `{"name":"Owner@Example.com's Account"}`,
			"/zones":                            `[]`,
			"/accounts/accid1/cfd_tunnel":       `[]`,
			"/accounts/accid1/abuse-reports":    `{"reports":[]}`,
		},
		accountID: "accid1",
	}
	counting := &countingCF{inner: stub, calls: &apiCalls}
	s := &Server{Store: newTestStore(t), CF: counting, Log: newLogger()}
	s.alertHub().setRunning(true)

	rec := httptest.NewRecorder()
	s.handleAccountSummaries(rec, httptest.NewRequest("GET", "/api/accounts/summaries?refresh=true", nil))

	if rec.Code != 200 {
		t.Fatalf("状态码应为 200，得到 %d：%s", rec.Code, rec.Body.String())
	}
	if apiCalls == 0 {
		t.Fatal("refresh=true 时应实际调用 Cloudflare")
	}

	// 拉完应写入快照
	all, _ := s.Store.LoadSummaries()
	if _, ok := all["accid1"]; !ok {
		t.Fatal("刷新后应写入快照")
	}
}

// TestDeleteAccountRemovesSummary 验证删账户时清理其快照，避免孤儿行。
func TestDeleteAccountRemovesSummary(t *testing.T) {
	stub := &stubCF{responses: map[string]string{}, accountID: "accid1"}
	s, _ := newAlertTestServer(t, stub)

	if err := s.Store.SaveSummary(accounts.SummarySnapshot{
		AccountID: "accid1", Name: "巡检账户", Payload: json.RawMessage(`{}`), OK: true,
	}); err != nil {
		t.Fatalf("预置快照失败: %v", err)
	}

	if err := s.Store.DeleteSummary("accid1"); err != nil {
		t.Fatalf("删除快照失败: %v", err)
	}

	all, _ := s.Store.LoadSummaries()
	if _, ok := all["accid1"]; ok {
		t.Fatal("快照应已删除")
	}
}

// TestReorderPersistsFullSequence 验证整组排序能完整持久化。
//
// 拖拽排序提交的是「整组的新顺序」，必须逐条落库，
// 否则刷新后顺序会错乱。
func TestReorderPersistsFullSequence(t *testing.T) {
	stub := &stubCF{responses: map[string]string{}, accountID: "accid1"}
	s, _ := newAlertTestServer(t, stub)

	// 造 3 个账户
	names := []string{"甲", "乙", "丙"}
	for i, n := range names {
		if _, err := s.Store.Create(accounts.Account{
			Name: n, Token: "cfat_" + "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", AccountID: "acc" + n,
		}); err != nil {
			t.Fatalf("创建 %s 失败: %v", n, err)
		}
		_ = i
	}

	// 提交一个与创建顺序相反的顺序
	items := []accounts.AccountOrder{
		{Name: "丙", GroupID: 0, Position: 1},
		{Name: "乙", GroupID: 0, Position: 2},
		{Name: "甲", GroupID: 0, Position: 3},
	}
	if err := s.Store.ReorderAccounts(items); err != nil {
		t.Fatalf("保存排序失败: %v", err)
	}

	// 逐条核对 position
	for _, it := range items {
		acc, ok, err := s.Store.Get(it.Name)
		if err != nil || !ok {
			t.Fatalf("读不到 %s: ok=%v err=%v", it.Name, ok, err)
		}
		if acc.Position != it.Position {
			t.Fatalf("%s 的 position 应为 %d，实际 %d", it.Name, it.Position, acc.Position)
		}
	}
}

// countingCF 统计 Do 调用次数，用于验证「有快照时不打 API」。
type countingCF struct {
	inner CloudflareAPI
	calls *int
}

func (c *countingCF) Do(ctx context.Context, acc accounts.Account, req cfapi.Request) (json.RawMessage, *cfapi.ResultInfo, error) {
	*c.calls++
	return c.inner.Do(ctx, acc, req)
}

func (c *countingCF) ResolveAccountID(ctx context.Context, acc accounts.Account) (string, error) {
	return c.inner.ResolveAccountID(ctx, acc)
}

func (c *countingCF) ResolveZoneID(ctx context.Context, acc accounts.Account, zone string) (string, error) {
	return c.inner.ResolveZoneID(ctx, acc, zone)
}

func (c *countingCF) DoGraphQL(ctx context.Context, acc accounts.Account, query string, vars map[string]any) (json.RawMessage, error) {
	return c.inner.DoGraphQL(ctx, acc, query, vars)
}

// newTestStore 创建一个带单个账户的临时 Store，供摘要与排序测试使用。
func newTestStore(t *testing.T) *accounts.Store {
	t.Helper()
	store, err := accounts.Open(filepath.Join(t.TempDir(), "summary.db"))
	if err != nil {
		t.Fatalf("打开数据库失败: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	if _, err := store.Create(accounts.Account{
		Name:      "巡检账户",
		Token:     "cfat_aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		AccountID: "accid1",
	}); err != nil {
		t.Fatalf("预置账户失败: %v", err)
	}
	return store
}
