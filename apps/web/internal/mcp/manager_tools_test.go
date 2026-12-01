package mcp

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/wcpe/cloudflare-manager/internal/accounts"
)

// 快照类工具的测试。
//
// 这些工具只读本地 SQLite，因此测试直接开一个临时库并写入 fixture：
// 比手写 SnapshotStore 假实现更可靠——真的走一遍 SQL，
// 才能发现「查询列名写错」「时间格式不匹配」这类最容易犯的错误。

// newSnapshotServer 创建一个带临时 SQLite 库的 Server，并写入 fixture。
//
// 返回的 Store 可用于继续追加数据（例如补写历史快照）。
func newSnapshotServer(t *testing.T) (*Server, *accounts.Store) {
	t.Helper()

	path := filepath.Join(t.TempDir(), "test.db")
	store, err := accounts.Open(path)
	if err != nil {
		t.Fatalf("打开临时数据库失败：%v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	// 两个账户：一个健康、一个有问题（失联 + Tunnel 离线 + 举报已认定）
	for _, acc := range []accounts.Account{
		{Name: "健康账户", Token: "cfat_aaaaaaaaaaaaaaaaaaaa", AccountID: "acc-healthy"},
		{Name: "问题账户", Token: "cfat_bbbbbbbbbbbbbbbbbbbb", AccountID: "acc-broken"},
	} {
		if _, err := store.Create(acc); err != nil {
			t.Fatalf("创建账户 %s 失败：%v", acc.Name, err)
		}
	}

	writeFixtureSummary(t, store, "acc-healthy", "健康账户", summaryFixture{
		ZoneCount: 3, Zones: []string{"a.com", "b.com", "c.com"},
		TunnelCount: 2, HealthyTunnels: 2, Reachable: true,
	})
	writeFixtureSummary(t, store, "acc-broken", "问题账户", summaryFixture{
		ZoneCount: 1, Zones: []string{"x.com"},
		TunnelCount: 3, HealthyTunnels: 1, Reachable: false,
		ReachErr: "token 已失效", AbuseReportCount: 2, AbuseHasPending: true,
	})

	// 举报快照：一条已认定（钓鱼）、一条审核中
	if err := store.SaveAbuseSnapshots("acc-broken", "问题账户", []accounts.AbuseSnapshot{
		{
			ReportID: "R-1", Domain: "x.com", Type: "PHISH", Status: "accepted",
			Created: time.Now().Add(-48 * time.Hour).UTC().Format(time.RFC3339),
			SeenAt:  time.Now().UTC().Format(time.RFC3339),
		},
		{
			ReportID: "R-2", Domain: "y.com", Type: "DMCA", Status: "in_review",
			Created: time.Now().Add(-24 * time.Hour).UTC().Format(time.RFC3339),
			SeenAt:  time.Now().UTC().Format(time.RFC3339),
		},
	}); err != nil {
		t.Fatalf("写入举报快照失败：%v", err)
	}

	// 历史快照：健康账户 3 天，问题账户 2 天（用于时间线与 diff）
	// 历史快照的时间点刻意离 days=1 的边界足够远：
	// 原先「问题账户」有 -1d 的点，与 cutoff（now-24h）几乎重合，
	// 几次毫秒的时钟推进就能让它在窗口内/外之间摆动，
	// 依赖它的测试因此会是 flaky 的。改成 -5d/-4d 后差距以天计，
	// days=1 必然把全部历史排除干净，「空窗口」成为确定性结论。
	healthDays := []int{-5, -4, -3}
	for i, offset := range healthDays {
		at := time.Now().UTC().AddDate(0, 0, offset).Format(time.RFC3339)
		writeHistory(t, store, accounts.HistorySnapshot{
			AccountID: "acc-healthy", Name: "健康账户",
			Payload: mustSummaryJSON(t, summaryFixture{
				ZoneCount: 2 + i, TunnelCount: 2, HealthyTunnels: 2, Reachable: true,
			}),
			FetchedAt: at, OK: true, Trigger: accounts.TriggerAuto,
		})
	}
	brokenDays := []int{-5, -4}
	for i, offset := range brokenDays {
		at := time.Now().UTC().AddDate(0, 0, offset).Format(time.RFC3339)
		writeHistory(t, store, accounts.HistorySnapshot{
			AccountID: "acc-broken", Name: "问题账户",
			Payload: mustSummaryJSON(t, summaryFixture{
				ZoneCount: 1, TunnelCount: 3, HealthyTunnels: 1 + i,
				AbuseReportCount: i + 1, Reachable: i > 0,
			}),
			FetchedAt: at, OK: true, Trigger: accounts.TriggerAuto,
		})
	}

	return New(store, &stubCF{}, "test"), store
}

// summaryFixture 描述一份摘要 payload 的可调字段。
type summaryFixture struct {
	ZoneCount        int
	Zones            []string
	TunnelCount      int
	HealthyTunnels   int
	AbuseReportCount int
	AbuseHasPending  bool
	Reachable        bool
	ReachErr         string
}

// mustSummaryJSON 把 fixture 序列化成与 httpapi.accountSummaryView 同构的 JSON。
func mustSummaryJSON(t *testing.T, f summaryFixture) json.RawMessage {
	t.Helper()
	zones := f.Zones
	if zones == nil {
		zones = []string{}
	}
	payload, err := json.Marshal(map[string]any{
		"zoneCount":        f.ZoneCount,
		"zones":            zones,
		"tunnelCount":      f.TunnelCount,
		"healthyTunnels":   f.HealthyTunnels,
		"abuseReportCount": f.AbuseReportCount,
		"abuseHasPending":  f.AbuseHasPending,
		"reachable":        f.Reachable,
		"reachErr":         f.ReachErr,
	})
	if err != nil {
		t.Fatalf("序列化摘要 fixture 失败：%v", err)
	}
	return payload
}

// writeFixtureSummary 写入"最近一次"摘要快照。
func writeFixtureSummary(t *testing.T, store *accounts.Store, accountID, name string, f summaryFixture) {
	t.Helper()
	if err := store.SaveSummary(accounts.SummarySnapshot{
		AccountID: accountID,
		Name:      name,
		Payload:   mustSummaryJSON(t, f),
		FetchedAt: time.Now().UTC().Add(-5 * time.Minute).Format(time.RFC3339),
		OK:        f.Reachable,
	}); err != nil {
		t.Fatalf("写入摘要快照失败：%v", err)
	}
}

// writeHistory 追加一条历史快照。
func writeHistory(t *testing.T, store *accounts.Store, h accounts.HistorySnapshot) {
	t.Helper()
	if err := store.AppendSnapshotHistory(h, 0); err != nil {
		t.Fatalf("写入历史快照失败：%v", err)
	}
}

// decodeToolJSON 把工具返回的文本解析回结构化数据，顺带断言不是错误结果。
func decodeToolJSON(t *testing.T, text string, isErr bool, out any) {
	t.Helper()
	if isErr {
		t.Fatalf("工具返回错误：%s", text)
	}
	if err := json.Unmarshal([]byte(text), out); err != nil {
		t.Fatalf("工具输出不是合法 JSON：%v\n原文：%s", err, text)
	}
}

// ─── cf_mgr_snapshot_summary ─────────────────────────────

func TestMgrSnapshotSummary(t *testing.T) {
	s, _ := newSnapshotServer(t)
	text, isErr := callTool(t, s, "cf_mgr_snapshot_summary", nil)

	var result mgrSummaryResult
	decodeToolJSON(t, text, isErr, &result)

	if result.Totals.Accounts != 2 {
		t.Errorf("应统计 2 个账户，实际 %d", result.Totals.Accounts)
	}
	if result.Totals.WithSnapshot != 2 {
		t.Errorf("两个账户都应有快照，实际 %d", result.Totals.WithSnapshot)
	}
	if result.Totals.Unreachable != 1 {
		t.Errorf("应有 1 个不可达账户，实际 %d", result.Totals.Unreachable)
	}
	if result.Totals.AbuseReports != 2 {
		t.Errorf("举报总数应为 2，实际 %d", result.Totals.AbuseReports)
	}
	if !strings.Contains(result.Source, "本地快照") || !strings.Contains(result.Source, "非实时") {
		t.Errorf("响应应注明数据来源：%s", result.Source)
	}

	// 健康账户的字段必须如实反映快照内容
	var healthy *mgrSnapshotRow
	for i := range result.Accounts {
		if result.Accounts[i].Name == "健康账户" {
			healthy = &result.Accounts[i]
		}
	}
	if healthy == nil {
		t.Fatal("结果里缺少健康账户")
	}
	if !healthy.Reachable || healthy.ZoneCount != 3 || healthy.HealthyTunnels != 2 {
		t.Errorf("健康账户数据不符：%+v", healthy)
	}
	if healthy.AgeMinutes < 4 || healthy.AgeMinutes > 10 {
		t.Errorf("快照距今分钟数应在 5 左右，实际 %d", healthy.AgeMinutes)
	}
	// 有历史快照时必须带上与上一次的对比
	if healthy.Diff == nil {
		t.Error("应有与上一次快照的对比结果")
	}
}

func TestMgrSnapshotSummaryAccountFilter(t *testing.T) {
	s, _ := newSnapshotServer(t)
	text, isErr := callTool(t, s, "cf_mgr_snapshot_summary", map[string]any{"account": "问题账户"})

	var result mgrSummaryResult
	decodeToolJSON(t, text, isErr, &result)
	if result.Totals.Accounts != 1 {
		t.Fatalf("过滤后应只剩 1 个账户，实际 %d", result.Totals.Accounts)
	}
	if result.Accounts[0].Name != "问题账户" {
		t.Errorf("账户不符：%s", result.Accounts[0].Name)
	}
	if result.Accounts[0].Reachable {
		t.Error("问题账户在 fixture 里是不可达的")
	}
	if result.Accounts[0].Errors["account"] == "" {
		t.Error("应带上失联原因")
	}
}

// 按 account_id 过滤应与按名称等价（账户改名后仍能定位）
func TestMgrSnapshotSummaryByAccountID(t *testing.T) {
	s, _ := newSnapshotServer(t)
	text, isErr := callTool(t, s, "cf_mgr_snapshot_summary", map[string]any{"account": "acc-healthy"})

	var result mgrSummaryResult
	decodeToolJSON(t, text, isErr, &result)
	if result.Totals.Accounts != 1 || result.Accounts[0].Name != "健康账户" {
		t.Errorf("按 account_id 过滤失败：%+v", result.Accounts)
	}
}

func TestMgrSnapshotSummaryUnknownAccount(t *testing.T) {
	s, _ := newSnapshotServer(t)
	text, isErr := callTool(t, s, "cf_mgr_snapshot_summary", map[string]any{"account": "不存在的账户"})
	if !isErr {
		t.Fatal("不存在的账户应报错")
	}
	if !strings.Contains(text, "不存在账户") {
		t.Errorf("错误信息不符：%s", text)
	}
}

// 库里完全没有快照时，要给出可操作的中文说明，而不是空 JSON 数组
func TestMgrSnapshotSummaryEmptyDatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "empty.db")
	store, err := accounts.Open(path)
	if err != nil {
		t.Fatalf("打开临时数据库失败：%v", err)
	}
	defer func() { _ = store.Close() }()

	if _, err := store.Create(accounts.Account{Name: "空账户", Token: "cfat_cccccccccccccccccccc"}); err != nil {
		t.Fatalf("创建账户失败：%v", err)
	}

	s := New(store, &stubCF{}, "test")
	text, isErr := callTool(t, s, "cf_mgr_snapshot_summary", nil)
	if isErr {
		t.Fatalf("空库不应报错：%s", text)
	}
	if !strings.Contains(text, "还没有任何账户摘要快照") {
		t.Errorf("应给出人性化说明：%s", text)
	}
	if strings.HasPrefix(strings.TrimSpace(text), "[") || strings.HasPrefix(strings.TrimSpace(text), "{") {
		t.Errorf("空库不应返回裸 JSON：%s", text)
	}
}

// ─── cf_mgr_alerts ──────────────────────────────────────

func TestMgrAlerts(t *testing.T) {
	s, _ := newSnapshotServer(t)
	text, isErr := callTool(t, s, "cf_mgr_alerts", nil)

	var result mgrAlertsResult
	decodeToolJSON(t, text, isErr, &result)

	if result.Total != len(result.Alerts) {
		t.Errorf("total 应与明细条数一致：%d vs %d", result.Total, len(result.Alerts))
	}
	if result.Total == 0 {
		t.Fatal("fixture 里有失联、Tunnel 离线、已认定举报，不应为空")
	}

	kinds := map[string]int{}
	for _, a := range result.Alerts {
		kinds[a.Kind]++
	}
	// 问题账户：失联（critical）+ Tunnel 离线（warning）+ 2 条举报
	if kinds["account_unreachable"] != 1 {
		t.Errorf("应有 1 条账户失联告警，实际 %d", kinds["account_unreachable"])
	}
	if kinds["tunnel_down"] != 1 {
		t.Errorf("应有 1 条 Tunnel 离线告警，实际 %d", kinds["tunnel_down"])
	}
	if kinds["abuse_accepted"] != 1 || kinds["abuse_new"] != 1 {
		t.Errorf("举报告警分类不符：%+v", kinds)
	}
	// 健康账户不该产生任何告警
	for _, a := range result.Alerts {
		if a.Account == "健康账户" {
			t.Errorf("健康账户不应有告警：%+v", a)
		}
	}
	if !strings.Contains(result.Source, "本地快照") {
		t.Errorf("应注明数据来源：%s", result.Source)
	}
}

func TestMgrAlertsAccountFilter(t *testing.T) {
	s, _ := newSnapshotServer(t)
	text, isErr := callTool(t, s, "cf_mgr_alerts", map[string]any{"account": "健康账户"})
	if isErr {
		t.Fatalf("不应报错：%s", text)
	}
	// 健康账户没有任何告警，应返回人性化说明
	if !strings.Contains(text, "没有发现需要关注的告警") {
		t.Errorf("应说明无告警：%s", text)
	}
}

// since 用相对时长过滤：fixture 里没有历史行落在窗口外，
// 收窄到 1 小时应把「首次发现时间为几天前」的举报全部滤掉。
func TestMgrAlertsSinceFilter(t *testing.T) {
	s, _ := newSnapshotServer(t)

	// 先把举报的首次发现时间改成 10 天前，确保它能被 3d 窗口滤掉
	store := mustSnapshotStore(t, s)
	if err := store.SaveAbuseSnapshots("acc-broken", "问题账户", []accounts.AbuseSnapshot{
		{
			ReportID: "R-old", Domain: "old.com", Type: "PHISH", Status: "accepted",
			Created:     time.Now().Add(-240 * time.Hour).UTC().Format(time.RFC3339),
			FirstSeenAt: time.Now().Add(-240 * time.Hour).UTC().Format(time.RFC3339),
			SeenAt:      time.Now().UTC().Format(time.RFC3339),
		},
	}); err != nil {
		t.Fatalf("改写举报快照失败：%v", err)
	}

	text, isErr := callTool(t, s, "cf_mgr_alerts", map[string]any{"since": "3d"})

	var result mgrAlertsResult
	decodeToolJSON(t, text, isErr, &result)
	for _, a := range result.Alerts {
		if a.Kind == "abuse_accepted" || a.Kind == "abuse_new" {
			t.Errorf("10 天前的举报应被 3d 窗口滤掉：%+v", a)
		}
	}
	if result.Window == "" {
		t.Error("带 since 时应在响应里标明窗口")
	}
	// 前提校验：确实存在被滤掉的东西，否则这个测试没有意义。
	// 不带 since 时应当能看到那条 10 天前的举报告警。
	allText, allErr := callTool(t, s, "cf_mgr_alerts", nil)
	var all mgrAlertsResult
	decodeToolJSON(t, allText, allErr, &all)
	sawOld := false
	for _, a := range all.Alerts {
		if a.Subject == "old.com" {
			sawOld = true
		}
	}
	if !sawOld {
		t.Fatal("不带窗口时本应看到 old.com 的举报告警；测试前提不成立")
	}
}

// 非法 since 必须报错，而不是默默忽略过滤条件
func TestMgrAlertsInvalidSince(t *testing.T) {
	s, _ := newSnapshotServer(t)
	text, isErr := callTool(t, s, "cf_mgr_alerts", map[string]any{"since": "昨天"})
	if !isErr {
		t.Fatalf("非法 since 应报错，实际返回：%s", text)
	}
	if !strings.Contains(text, "无法解析") {
		t.Errorf("错误信息应说明解析失败：%s", text)
	}
}

// ─── cf_mgr_abuse_timeline ──────────────────────────────

func TestMgrAbuseTimeline(t *testing.T) {
	s, _ := newSnapshotServer(t)
	text, isErr := callTool(t, s, "cf_mgr_abuse_timeline", nil)

	var result mgrTimelineResult
	decodeToolJSON(t, text, isErr, &result)

	if result.Days != 30 {
		t.Errorf("days 默认应为 30，实际 %d", result.Days)
	}
	if len(result.Accounts) != 2 {
		t.Fatalf("应包含 2 个账户，实际 %d", len(result.Accounts))
	}

	var broken *mgrTimelineAccount
	for i := range result.Accounts {
		if result.Accounts[i].Name == "问题账户" {
			broken = &result.Accounts[i]
		}
	}
	if broken == nil {
		t.Fatal("结果里缺少问题账户")
	}
	if len(broken.Points) != 2 {
		t.Errorf("问题账户应有 2 个时间线点（2 天历史），实际 %d", len(broken.Points))
	}
	if len(broken.Reports) != 2 {
		t.Errorf("问题账户应有 2 条举报明细，实际 %d", len(broken.Reports))
	}
	// 时间线按日期升序
	if len(broken.Points) == 2 && broken.Points[0].Date > broken.Points[1].Date {
		t.Error("时间线应升序排列")
	}
	// 举报类型与状态要翻译成中文
	for _, r := range broken.Reports {
		if r.TypeLabel == "" || r.TypeLabel == r.Type {
			t.Errorf("举报类型未翻译：%+v", r)
		}
		if r.StatusLabel == "" {
			t.Errorf("举报状态未翻译：%+v", r)
		}
	}
}

// days 窗口必须真的过滤：fixture 的历史点在 -3d ~ -5d，
// 用 days=1 必然把全部历史排除干净，工具应返回明确的「空窗口」说明。
//
// 这里不做「可能为空也可能不为空」的模糊断言：窗口边界与 fixture 时间
// 相差以天计，结论是确定的，模糊断言会让测试在失效时仍然通过。
func TestMgrAbuseTimelineDaysWindow(t *testing.T) {
	s, _ := newSnapshotServer(t)

	text, isErr := callTool(t, s, "cf_mgr_abuse_timeline", map[string]any{"days": 1})
	if isErr {
		t.Fatalf("不应报错：%s", text)
	}
	if !strings.Contains(text, "没有任何举报记录或历史快照") {
		t.Fatalf("days=1 应把 -3d 及更早的历史全部排除，返回空窗口说明；实际：%s", text)
	}
	// 说明里应带上窗口天数，便于确认过滤条件真的被应用了
	if !strings.Contains(text, "1 天") {
		t.Errorf("空窗口说明应提到回看天数：%s", text)
	}

	// 对照组：窗口放大到 7 天后同样的数据必须能被看到，
	// 否则上面的「空」可能只是工具根本没读到数据。
	wide, wideErr := callTool(t, s, "cf_mgr_abuse_timeline", map[string]any{"days": 7})
	var result mgrTimelineResult
	decodeToolJSON(t, wide, wideErr, &result)
	totalPoints := 0
	for _, acc := range result.Accounts {
		totalPoints += len(acc.Points)
	}
	if totalPoints == 0 {
		t.Fatal("days=7 时应能看到 fixture 的历史点，否则空窗口断言没有意义")
	}
}

func TestMgrAbuseTimelineAccountFilter(t *testing.T) {
	s, _ := newSnapshotServer(t)
	text, isErr := callTool(t, s, "cf_mgr_abuse_timeline", map[string]any{"account": "健康账户"})

	var result mgrTimelineResult
	decodeToolJSON(t, text, isErr, &result)
	if len(result.Accounts) != 1 || result.Accounts[0].Name != "健康账户" {
		t.Errorf("过滤失败：%+v", result.Accounts)
	}
	// 健康账户没有举报，但仍应有历史点
	if len(result.Accounts[0].Reports) != 0 {
		t.Errorf("健康账户不应有举报：%+v", result.Accounts[0].Reports)
	}
}

// 完全没有数据的窗口应返回说明文字而不是空结构
func TestMgrAbuseTimelineEmptyWindow(t *testing.T) {
	path := filepath.Join(t.TempDir(), "empty2.db")
	store, err := accounts.Open(path)
	if err != nil {
		t.Fatalf("打开临时数据库失败：%v", err)
	}
	defer func() { _ = store.Close() }()
	if _, err := store.Create(accounts.Account{Name: "无数据", Token: "cfat_dddddddddddddddddddd", AccountID: "acc-none"}); err != nil {
		t.Fatalf("创建账户失败：%v", err)
	}

	s := New(store, &stubCF{}, "test")
	text, isErr := callTool(t, s, "cf_mgr_abuse_timeline", nil)
	if isErr {
		t.Fatalf("不应报错：%s", text)
	}
	if !strings.Contains(text, "没有任何举报记录或历史快照") {
		t.Errorf("应给出人性化说明：%s", text)
	}
}

// ─── 辅助函数的单元测试 ──────────────────────────────────

func TestMgrParseSince(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)

	cases := []struct {
		raw     string
		wantOK  bool
		wantDur time.Duration
	}{
		{"24h", true, 24 * time.Hour},
		{"90m", true, 90 * time.Minute},
		{"7d", true, 7 * 24 * time.Hour},
		{"2w", true, 14 * 24 * time.Hour},
	}
	for _, c := range cases {
		got, ok, err := mgrParseSince(c.raw, now)
		if err != nil {
			t.Errorf("%q 不应报错：%v", c.raw, err)
			continue
		}
		if ok != c.wantOK {
			t.Errorf("%q 的 ok 不符：%v", c.raw, ok)
			continue
		}
		if diff := now.Sub(got); diff != c.wantDur {
			t.Errorf("%q 的时长不符：想要 %v，实际 %v", c.raw, c.wantDur, diff)
		}
	}

	// 空字符串表示不过滤
	if _, ok, err := mgrParseSince("", now); ok || err != nil {
		t.Errorf("空 since 应返回 ok=false 且无错误，实际 ok=%v err=%v", ok, err)
	}

	// RFC3339 绝对时间
	abs := "2026-11-01T00:00:00Z"
	got, ok, err := mgrParseSince(abs, now)
	if err != nil || !ok {
		t.Fatalf("绝对时间应被接受：ok=%v err=%v", ok, err)
	}
	if got.Format(time.RFC3339) != abs {
		t.Errorf("绝对时间解析不符：%s", got.Format(time.RFC3339))
	}
}

func TestMgrAbuseStatusLabel(t *testing.T) {
	cases := map[string]string{
		"accepted":  "已认定",
		"in_review": "审核中",
		"rejected":  "已驳回",
		"":          "未知",
		"weird":     "weird",
	}
	for in, want := range cases {
		if got := mgrAbuseStatusLabel(in); got != want {
			t.Errorf("mgrAbuseStatusLabel(%q) = %q，想要 %q", in, got, want)
		}
	}
}

func TestMgrAbuseTypeLabel(t *testing.T) {
	if got := mgrAbuseTypeLabel("PHISH"); got != "钓鱼" {
		t.Errorf("PHISH 应译为钓鱼，实际 %q", got)
	}
	if got := mgrAbuseTypeLabel(""); got != "未知类型" {
		t.Errorf("空类型应给出占位说明，实际 %q", got)
	}
}

// 不支持快照的存储要给明确提示，而不是静默返回空结果。
// 用只实现 AccountStore 的桩来验证这条降级路径。
func TestMgrToolsUnsupportedStore(t *testing.T) {
	s := New(&stubAccounts{}, &stubCF{}, "test")
	for _, tool := range []string{"cf_mgr_snapshot_summary", "cf_mgr_alerts", "cf_mgr_abuse_timeline"} {
		text, isErr := callTool(t, s, tool, nil)
		if !isErr {
			t.Errorf("%s 在存储不支持快照时应报错，实际：%s", tool, text)
		}
		if !strings.Contains(text, "不支持读取管理器本地快照") {
			t.Errorf("%s 的提示应说明原因：%s", tool, text)
		}
	}
}

// mustSnapshotStore 从 Server 取回真实的 Store（测试内部用）。
func mustSnapshotStore(t *testing.T, s *Server) *accounts.Store {
	t.Helper()
	store, ok := s.Accounts.(*accounts.Store)
	if !ok {
		t.Fatalf("测试服务器未使用真实 Store：%T", s.Accounts)
	}
	return store
}

// 上下文取消时工具仍应正常返回（只读本地，不与 ctx 竞争）
func TestMgrToolsWithCancelledContext(t *testing.T) {
	s, _ := newSnapshotServer(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	text, isErr := s.CallToolText(ctx, "cf_mgr_snapshot_summary", nil)
	if isErr {
		t.Fatalf("只读本地快照不应受 ctx 取消影响：%s", text)
	}
	if !strings.Contains(text, "本地快照") {
		t.Errorf("输出不符：%s", text)
	}
}
