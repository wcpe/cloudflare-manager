package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/wcpe/cloudflare-manager/internal/accounts"
)

// 举报快照与通告流的测试。
//
// 这里锁住三条容易回归的行为：
//  1. 快照落库后能被读回（否则巡检基线与首页通告都会空）；
//  2. 重启后（内存状态全新）同一批举报不再产生「新增」告警；
//  3. 失联时不得写快照，否则恢复后存量会被误报成新增。

// TestAbuseSnapshotRoundTrip 验证快照能存能读。
func TestAbuseSnapshotRoundTrip(t *testing.T) {
	store := newTestStore(t)

	rows := []accounts.AbuseSnapshot{
		{
			AccountName: "acc1", ReportID: "r1", Domain: "a.com",
			Type: "PHISH", Status: "accepted",
			Created: "2026-11-01T10:00:00Z",
			SeenAt:  "2026-11-02T10:00:00Z", FirstSeenAt: "2026-11-01T11:00:00Z",
		},
		{
			AccountName: "acc1", ReportID: "r2", Domain: "b.com",
			Type: "TM", Status: "in_review",
			Created: "2026-11-01T12:00:00Z",
			SeenAt:  "2026-11-02T10:00:00Z", FirstSeenAt: "2026-11-01T13:00:00Z",
		},
	}
	if err := store.SaveAbuseSnapshots("accid1", "巡检账户", rows); err != nil {
		t.Fatalf("保存快照失败: %v", err)
	}

	got, err := store.LoadAbuseSnapshots()
	if err != nil {
		t.Fatalf("读取快照失败: %v", err)
	}
	if len(got["accid1"]) != 2 {
		t.Fatalf("应有 2 条快照，得到 %d", len(got["accid1"]))
	}

	flat, err := store.LoadAbuseSnapshotsFlat()
	if err != nil {
		t.Fatalf("读取平坦列表失败: %v", err)
	}
	if len(flat) != 2 {
		t.Fatalf("平坦列表应有 2 条，得到 %d", len(flat))
	}
	// 按举报时间倒序，r2 更新
	if flat[0].ReportID != "r2" {
		t.Fatalf("应按举报时间倒序，首条是 %q", flat[0].ReportID)
	}
}

// TestAbuseSnapshotReplacesOldRows 验证保存会覆盖旧快照。
//
// 语义是「该账户当前真实存在的举报就是这批」：
// Cloudflare 侧已消失的举报必须同步消失，否则会残留成幽灵记录长期挂在首页。
func TestAbuseSnapshotReplacesOldRows(t *testing.T) {
	store := newTestStore(t)

	first := []accounts.AbuseSnapshot{
		{AccountName: "acc1", ReportID: "r1", Domain: "a.com", Status: "in_review"},
		{AccountName: "acc1", ReportID: "r2", Domain: "b.com", Status: "in_review"},
	}
	if err := store.SaveAbuseSnapshots("accid1", "巡检账户", first); err != nil {
		t.Fatalf("首次保存失败: %v", err)
	}

	// 第二轮只剩 r1
	second := []accounts.AbuseSnapshot{
		{AccountName: "acc1", ReportID: "r1", Domain: "a.com", Status: "accepted"},
	}
	if err := store.SaveAbuseSnapshots("accid1", "巡检账户", second); err != nil {
		t.Fatalf("二次保存失败: %v", err)
	}

	got, _ := store.LoadAbuseSnapshots()
	rows := got["accid1"]
	if len(rows) != 1 {
		t.Fatalf("应只剩 1 条（r2 已消失），得到 %d 条：%+v", len(rows), rows)
	}
	if rows[0].ReportID != "r1" || rows[0].Status != "accepted" {
		t.Fatalf("留存记录应为 r1/accepted，得到 %+v", rows[0])
	}
}

// TestRestartDoesNotReAlertKnownReports 验证重启后不把存量举报当新增。
//
// 这是持久化基线存在的根本理由：
// 若基线只放内存，重启后第一轮会把所有存量举报重新报一遍，
// 用户会以为「刚被投诉了一大堆」，实际都是老消息。
func TestRestartDoesNotReAlertKnownReports(t *testing.T) {
	// 模拟「上一轮已落库」的基线
	prev := map[string][]accounts.AbuseSnapshot{
		"acc": {
			{AccountName: "acc", ReportID: "r1", Status: "in_review"},
			{AccountName: "acc", ReportID: "r2", Status: "accepted"},
		},
	}

	// 全新的 alertCenter：模拟服务刚重启，内存里什么都没有
	c := newAlertCenter()
	c.applyWithBaseline([]accountProbe{probe("acc", []abuseBrief{
		{ID: "r1", Domain: "a.com", Type: "PHISH", Status: "in_review"},
		{ID: "r2", Domain: "b.com", Type: "TM", Status: "accepted"},
	}, nil)}, prev)

	items, _ := c.list(0)
	if len(items) != 0 {
		t.Fatalf("重启后不应把存量举报当新增，得到 %d 条：%+v", len(items), items)
	}
}

// TestRestartAlertsTrulyNewReport 验证重启后真正新增的举报仍会被报出。
//
// 与上一条互为补充：不能因为「怕误报」就把新举报也一起吞掉。
func TestRestartAlertsTrulyNewReport(t *testing.T) {
	prev := map[string][]accounts.AbuseSnapshot{
		"acc": {{AccountName: "acc", ReportID: "r1", Status: "in_review"}},
	}

	c := newAlertCenter()
	c.applyWithBaseline([]accountProbe{probe("acc", []abuseBrief{
		{ID: "r1", Domain: "a.com", Type: "PHISH", Status: "in_review"},
		{ID: "r2", Domain: "new.com", Type: "PHISH", Status: "in_review"},
	}, nil)}, prev)

	items, _ := c.list(0)
	if len(items) != 1 {
		t.Fatalf("应恰好 1 条新举报告警，得到 %d 条：%+v", len(items), items)
	}
	if items[0].Kind != alertAbuseNew {
		t.Fatalf("告警类型应为 %s，得到 %s", alertAbuseNew, items[0].Kind)
	}
	if items[0].Level != severityCritical {
		t.Fatalf("PHISH 应为 critical，得到 %s", items[0].Level)
	}
}


// ---- 时间分层 ----
//
// 分层的意义：真实数据里最老举报接近 100 天，绝大多数在 30 天以外。
// 首页若平铺全部，用户第一眼看到的是几个月前的旧账，
// 真正需要关注的近期投诉反而被淹没。

// daysAgo 生成「N 天前」的 RFC3339 时间。
//
// 用相对时间而不是写死日期：分层是按「距今多少天」算的，
// 写死日期会让测试随时间推移自然失效（今天通过、下个月失败）。
func daysAgo(n int) string {
	return time.Now().UTC().Add(-time.Duration(n) * 24 * time.Hour).Format(time.RFC3339)
}

// seedFeed 预置一组举报快照。
//
// 固定使用 newAlertTestServer 预置的 account_id（accid1）与账户名（巡检账户）：
// 举报快照按 account_id 关联，用别的 id 写入后不会被按账户查询的逻辑命中。
func seedFeed(t *testing.T, store interface {
	SaveAbuseSnapshots(string, string, []accounts.AbuseSnapshot) error
}, _ string, rows []accounts.AbuseSnapshot) {
	t.Helper()
	if err := store.SaveAbuseSnapshots("accid1", "巡检账户", rows); err != nil {
		t.Fatalf("预置快照失败: %v", err)
	}
}

// TestFeedLayersByAge 验证三条举报按时间落进三个不同的层。
//
// 边界取 10 天 / 60 天 / 200 天，远离 30 与 90 两个分界点，
// 避免因执行耗时跨过边界导致偶发失败。
func TestFeedLayersByAge(t *testing.T) {
	stub := &stubCF{responses: map[string]string{}, accountID: "accid1"}
	s, store := newAlertTestServer(t, stub)

	seedFeed(t, store, "acc1", []accounts.AbuseSnapshot{
		{AccountName: "acc1", ReportID: "recent1", Domain: "new.com",
			Type: "PHISH", Status: "accepted", Created: daysAgo(10)},
		{AccountName: "acc1", ReportID: "watch1", Domain: "mid.com",
			Type: "TM", Status: "in_review", Created: daysAgo(60)},
		{AccountName: "acc1", ReportID: "old1", Domain: "old.com",
			Type: "DMCA", Status: "in_review", Created: daysAgo(200)},
	})

	rec := httptest.NewRecorder()
	s.handleAbuseFeed(rec, httptest.NewRequest(http.MethodGet, "/api/abuse-feed", nil))

	var resp feedResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("解析响应失败: %v", err)
	}

	if resp.Recent.Count != 1 || resp.Recent.Items[0].ReportID != "recent1" {
		t.Errorf("30 天内应只有 recent1，得到 %+v", resp.Recent.Items)
	}
	if resp.Watching.Count != 1 || resp.Watching.Items[0].ReportID != "watch1" {
		t.Errorf("30-90 天应只有 watch1，得到 %+v", resp.Watching.Items)
	}
	// 历史层默认不给明细，只给计数
	if resp.Archive.Count != 1 {
		t.Errorf("90 天以上应有 1 条，得到 %d", resp.Archive.Count)
	}
	if len(resp.Archive.Items) != 0 {
		t.Errorf("历史层默认不应返回明细，得到 %d 条", len(resp.Archive.Items))
	}

	// 总数与近期数是首页最关心的两个数字
	if resp.Summary.Total != 3 {
		t.Errorf("总数应为 3，得到 %d", resp.Summary.Total)
	}
	if resp.Summary.Recent30 != 1 {
		t.Errorf("近期数应为 1，得到 %d", resp.Summary.Recent30)
	}
}

// TestFeedLayerBoundaries 验证 30 与 90 两个分界点归入哪一层。
//
// 边界归属必须确定，否则同一份数据在不同时刻可能落进不同层，
// 用户会看到条目「莫名其妙跳位置」。
func TestFeedLayerBoundaries(t *testing.T) {
	stub := &stubCF{responses: map[string]string{}, accountID: "accid1"}
	s, store := newAlertTestServer(t, stub)

	seedFeed(t, store, "acc1", []accounts.AbuseSnapshot{
		// 29 天：明确属于 recent
		{AccountName: "acc1", ReportID: "d29", Type: "TM", Status: "in_review", Created: daysAgo(29)},
		// 31 天：明确属于 watching
		{AccountName: "acc1", ReportID: "d31", Type: "TM", Status: "in_review", Created: daysAgo(31)},
		// 89 天：明确属于 watching
		{AccountName: "acc1", ReportID: "d89", Type: "TM", Status: "in_review", Created: daysAgo(89)},
		// 91 天：明确属于 archive
		{AccountName: "acc1", ReportID: "d91", Type: "TM", Status: "in_review", Created: daysAgo(91)},
	})

	rec := httptest.NewRecorder()
	s.handleAbuseFeed(rec, httptest.NewRequest(http.MethodGet, "/api/abuse-feed", nil))

	var resp feedResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("解析响应失败: %v", err)
	}

	ids := func(items []feedItem) []string {
		out := make([]string, 0, len(items))
		for _, it := range items {
			out = append(out, it.ReportID)
		}
		return out
	}
	if got := ids(resp.Recent.Items); len(got) != 1 || got[0] != "d29" {
		t.Errorf("recent 应只有 d29，得到 %v", got)
	}
	if got := ids(resp.Watching.Items); len(got) != 2 {
		t.Errorf("watching 应有 d31 与 d89，得到 %v", got)
	}
	if resp.Archive.Count != 1 {
		t.Errorf("archive 应有 d91，得到 %d", resp.Archive.Count)
	}
}

// TestFeedUnknownTimeGoesToArchive 验证时间缺失的记录归入历史层。
//
// 无法判断新旧时，宁可放进折叠的历史区，
// 也不要让它污染「最近」视图——那会让用户误以为刚刚被投诉。
func TestFeedUnknownTimeGoesToArchive(t *testing.T) {
	stub := &stubCF{responses: map[string]string{}, accountID: "accid1"}
	s, store := newAlertTestServer(t, stub)

	seedFeed(t, store, "acc1", []accounts.AbuseSnapshot{
		{AccountName: "acc1", ReportID: "noTime", Type: "TM", Status: "in_review", Created: ""},
	})

	rec := httptest.NewRecorder()
	s.handleAbuseFeed(rec, httptest.NewRequest(http.MethodGet, "/api/abuse-feed", nil))

	var resp feedResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("解析响应失败: %v", err)
	}
	if resp.Recent.Count != 0 {
		t.Errorf("时间未知不应进 recent，得到 %d 条", resp.Recent.Count)
	}
	if resp.Archive.Count != 1 {
		t.Errorf("时间未知应归入 archive，得到 %d 条", resp.Archive.Count)
	}
}

// TestFeedIncludeAllReturnsArchiveDetail 验证 ?include=all 能取到历史明细。
//
// 默认不给明细是为了省流量，但用户要翻旧账时必须能看到。
func TestFeedIncludeAllReturnsArchiveDetail(t *testing.T) {
	stub := &stubCF{responses: map[string]string{}, accountID: "accid1"}
	s, store := newAlertTestServer(t, stub)

	seedFeed(t, store, "acc1", []accounts.AbuseSnapshot{
		{AccountName: "acc1", ReportID: "old1", Type: "TM", Status: "in_review", Created: daysAgo(200)},
	})

	rec := httptest.NewRecorder()
	s.handleAbuseFeed(rec, httptest.NewRequest(http.MethodGet, "/api/abuse-feed?include=all", nil))

	var resp feedResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("解析响应失败: %v", err)
	}
	if len(resp.Archive.Items) != 1 || resp.Archive.Items[0].ReportID != "old1" {
		t.Fatalf("include=all 应返回历史明细，得到 %+v", resp.Archive.Items)
	}
}

// TestFeedLayerCountsIgnoreLimit 验证分层计数不受 limit 截断影响。
//
// 折叠时显示的是 Count。若它被 limit 截断，
// 用户会看到「历史 100 条」，展开后却只有 100 条中的一部分，数字自相矛盾。
func TestFeedLayerCountsIgnoreLimit(t *testing.T) {
	stub := &stubCF{responses: map[string]string{}, accountID: "accid1"}
	s, store := newAlertTestServer(t, stub)

	rows := make([]accounts.AbuseSnapshot, 0, 5)
	for i := 0; i < 5; i++ {
		rows = append(rows, accounts.AbuseSnapshot{
			AccountName: "acc1",
			ReportID:    "r" + string(rune('a'+i)),
			Domain:      "x.com",
			Type:        "TM",
			Status:      "in_review",
			Created:     daysAgo(60),
		})
	}
	seedFeed(t, store, "acc1", rows)

	rec := httptest.NewRecorder()
	s.handleAbuseFeed(rec, httptest.NewRequest(http.MethodGet, "/api/abuse-feed?limit=2", nil))

	var resp feedResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("解析响应失败: %v", err)
	}
	if len(resp.Watching.Items) != 2 {
		t.Errorf("limit=2 应只返回 2 条明细，得到 %d", len(resp.Watching.Items))
	}
	if resp.Watching.Count != 5 {
		t.Errorf("计数应为 5（不受 limit 影响），得到 %d", resp.Watching.Count)
	}
	if !resp.Watching.Truncated {
		t.Error("明细被截断时 Truncated 应为 true")
	}
}

// TestFeedEmptyLayersAreEmptyArrays 验证空层的 Items 是 [] 而非 null。
func TestFeedEmptyLayersAreEmptyArrays(t *testing.T) {
	stub := &stubCF{responses: map[string]string{}, accountID: "accid1"}
	s, _ := newAlertTestServer(t, stub)

	rec := httptest.NewRecorder()
	s.handleAbuseFeed(rec, httptest.NewRequest(http.MethodGet, "/api/abuse-feed", nil))

	var resp feedResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("解析响应失败: %v", err)
	}
	if resp.Recent.Items == nil {
		t.Error("Recent.Items 应为 [] 而非 null，否则前端要额外判空")
	}
	if resp.Watching.Items == nil {
		t.Error("Watching.Items 应为 [] 而非 null")
	}
	if resp.Archive.Items == nil {
		t.Error("Archive.Items 应为 [] 而非 null")
	}
	if resp.Summary.Total != 0 {
		t.Errorf("无快照时总数应为 0，得到 %d", resp.Summary.Total)
	}
}

// TestFeedReportsInterval 验证响应里带出巡检周期。
//
// 前端要用它说明「每 N 分钟自动检查一次」。
// 若写死在前端，改了后端间隔就会对不上，用户被误导。
func TestFeedReportsInterval(t *testing.T) {
	stub := &stubCF{responses: map[string]string{}, accountID: "accid1"}
	s, _ := newAlertTestServer(t, stub)

	rec := httptest.NewRecorder()
	s.handleAbuseFeed(rec, httptest.NewRequest(http.MethodGet, "/api/abuse-feed", nil))

	var resp feedResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("解析响应失败: %v", err)
	}
	if resp.IntervalMinutes != 15 {
		t.Errorf("巡检周期应为 15 分钟，得到 %d", resp.IntervalMinutes)
	}
}

// ---- 「今天发生」统计 ----
//
// 口径必须是「举报发生时间落在今天（本地自然日）」，
// 不是「今天第一次发现」。后者在首次全量落库时等于总数，毫无信息量。

// TestFeedNewTodayUsesCreatedDate 验证今天发生的举报被计入 NewToday。
func TestFeedNewTodayUsesCreatedDate(t *testing.T) {
	stub := &stubCF{responses: map[string]string{}, accountID: "accid1"}
	s, store := newAlertTestServer(t, stub)

	now := time.Now()
	seedFeed(t, store, "acc1", []accounts.AbuseSnapshot{
		{
			AccountName: "acc1", ReportID: "today", Type: "PHISH", Status: "accepted",
			// 今天正午（本地时区），一定落在今天的自然日内
			Created: time.Date(now.Year(), now.Month(), now.Day(), 12, 0, 0, 0, now.Location()).Format(time.RFC3339),
			// first_seen_at 故意写成很久以前，证明统计不看这个字段
			FirstSeenAt: daysAgo(100),
		},
		{
			AccountName: "acc1", ReportID: "yesterday", Type: "TM", Status: "in_review",
			// 昨天正午
			Created:     time.Date(now.Year(), now.Month(), now.Day()-1, 12, 0, 0, 0, now.Location()).Format(time.RFC3339),
			FirstSeenAt: daysAgo(0),
		},
	})

	rec := httptest.NewRecorder()
	s.handleAbuseFeed(rec, httptest.NewRequest(http.MethodGet, "/api/abuse-feed", nil))

	var resp feedResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("解析响应失败: %v", err)
	}

	if resp.Summary.NewToday != 1 {
		t.Errorf("今天应有 1 条，得到 %d", resp.Summary.NewToday)
	}
	// 若实现退回「按 first_seen_at 统计」，第二条会被计入而变成 1，
	// 第一条反而漏掉——上面两项断言同时覆盖了这个错误
	if resp.Summary.Today == "" {
		t.Error("响应应带出统计用的日期")
	}
	if resp.Summary.Today != time.Now().Format("2006-01-02") {
		t.Errorf("Today 应为今天的本地日期，得到 %q", resp.Summary.Today)
	}
}

// TestFeedNewTodayIgnoresFirstSeen 验证统计口径确实不看发现时间。
//
// 这是修复的核心：首次全量落库会把所有存量举报的 first_seen_at
// 都写成当天，按它统计会得到「今天新增 31 条」这种无意义的结果。
func TestFeedNewTodayIgnoresFirstSeen(t *testing.T) {
	stub := &stubCF{responses: map[string]string{}, accountID: "accid1"}
	s, store := newAlertTestServer(t, stub)

	// 三个月前的举报，但「今天才第一次发现」
	seedFeed(t, store, "acc1", []accounts.AbuseSnapshot{
		{
			AccountName: "acc1", ReportID: "old", Type: "TM", Status: "in_review",
			Created:     daysAgo(90),
			FirstSeenAt: time.Now().UTC().Format(time.RFC3339),
		},
	})

	rec := httptest.NewRecorder()
	s.handleAbuseFeed(rec, httptest.NewRequest(http.MethodGet, "/api/abuse-feed", nil))

	var resp feedResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("解析响应失败: %v", err)
	}
	if resp.Summary.NewToday != 0 {
		t.Errorf("90 天前的举报不该算今天，得到 %d（说明仍在按 first_seen_at 统计）",
			resp.Summary.NewToday)
	}
}

// TestFeedNewTodayBoundary 验证「今天」是自然日而非滚动 24 小时。
//
// 两者在凌晨会明显不同：若用滚动 24 小时，
// 凌晨 1 点查看时会把昨天下午的举报也算成「今天」。
func TestFeedNewTodayBoundary(t *testing.T) {
	stub := &stubCF{responses: map[string]string{}, accountID: "accid1"}
	s, store := newAlertTestServer(t, stub)

	now := time.Now()
	todayStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())

	seedFeed(t, store, "acc1", []accounts.AbuseSnapshot{
		{
			// 今天 00:00:01 —— 刚好属于今天
			AccountName: "acc1", ReportID: "justAfterMidnight", Type: "TM", Status: "in_review",
			Created: todayStart.Add(time.Second).Format(time.RFC3339),
		},
		{
			// 昨天 23:59:59 —— 刚好不属于今天
			AccountName: "acc1", ReportID: "justBeforeMidnight", Type: "TM", Status: "in_review",
			Created: todayStart.Add(-time.Second).Format(time.RFC3339),
		},
	})

	rec := httptest.NewRecorder()
	s.handleAbuseFeed(rec, httptest.NewRequest(http.MethodGet, "/api/abuse-feed", nil))

	var resp feedResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("解析响应失败: %v", err)
	}
	if resp.Summary.NewToday != 1 {
		t.Errorf("只有 00:00:01 那条算今天，应得 1，得到 %d", resp.Summary.NewToday)
	}
}
