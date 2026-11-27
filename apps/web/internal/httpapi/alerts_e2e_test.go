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

// 巡检链路的端到端测试。
//
// 前面的 alerts_test.go 只验证「给定快照差分，是否产出正确的告警」，
// 但整条链路还有两段没被覆盖：
//   - probeAccount 能否把 Cloudflare 响应正确翻译成 accountProbe
//   - handleAlerts 能否把告警中心的内容按 since 语义交给前端
//
// 这两段断掉时，告警会静默失效——用户什么也收不到，却不会有任何报错。
// 这里用 stubCF + httptest 把整条链路串起来，不去碰真实的 Cloudflare 账户。

// newAlertTestServer 构造一个只用于巡检测试的 Server。
// 账户库里预置一个账户，Cloudflare 侧由 stubCF 模拟。
func newAlertTestServer(t *testing.T, stub *stubCF) (*Server, *accounts.Store) {
	t.Helper()

	// 清掉包级 TTL 缓存，避免上一个用例的数据串进来
	clearAllCaches()
	t.Cleanup(clearAllCaches)

	dir := t.TempDir()
	store, err := accounts.Open(filepath.Join(dir, "alert.db"))
	if err != nil {
		t.Fatalf("打开数据库失败: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	if _, err := store.Create(accounts.Account{
		Name:      "巡检账户",
		Token:     "cfat_aaaaaaaaaaaaaaaaaaaa",
		AccountID: "accid1",
	}); err != nil {
		t.Fatalf("预置账户失败: %v", err)
	}

	s := &Server{
		Store:  store,
		CF:     stub,
		Log:    newLogger(),
		Alerts: newAlertCenter(),
	}
	// 测试用手动调用模拟巡检协程在工作，因此把它标记为运行中——
	// 与 StartAlertInspector 建立的状态一致，接口才会报告 paused=false。
	s.alertHub().setRunning(true)

	return s, store
}

// alertStub 构造一个能正常返回账户信息、Tunnel 与举报的 Cloudflare 桩。
// reports 是 abuse-reports 接口返回的 reports 数组内容。
func alertStub(tunnels, reports string) *stubCF {
	return &stubCF{
		responses: map[string]string{
			// 更具体的路径必须存在，stubCF 按最长前缀匹配
			"/accounts/accid1/cfd_tunnel": tunnels,
			"/accounts/accid1/abuse-reports": reports,
			// 账户基本信息：用于验证 token 可用与解析邮箱
			"/accounts/accid1": `{"name":"owner@example.com's Account"}`,
		},
		accountID: "accid1",
	}
}

// runInspection 跑一轮完整巡检（采集 + 差分）。
func runInspection(t *testing.T, s *Server) {
	t.Helper()
	list, err := s.Store.Load()
	if err != nil {
		t.Fatalf("读取账户失败: %v", err)
	}
	probes := make([]accountProbe, 0, len(list))
	for _, acc := range list {
		probes = append(probes, s.probeAccount(context.Background(), acc))
	}
	s.alertHub().apply(probes)
}

// TestInspectionEndToEnd 验证完整链路：Cloudflare 新举报 -> 巡检 -> 接口可读。
//
// 这是「用户真的会收到通知」这条承诺的最小证明。
func TestInspectionEndToEnd(t *testing.T) {
	const emptyReports = `{"reports":null}`
	const oneReport = `{"reports":[{"id":"r-new","domain":"bad.example","type":"PHISH","status":"accepted","created":"2026-11-21T00:00:00Z"}]}`
	const healthyTunnel = `[{"name":"t1","status":"healthy","created_at":"2026-11-20T00:00:00Z","connections":[{"id":"c1"}]}]`

	stub := alertStub(healthyTunnel, emptyReports)
	s, _ := newAlertTestServer(t, stub)

	// 第一轮：基线。此时没有举报。
	runInspection(t, s)
	if items, _ := s.alertHub().list(0); len(items) != 0 {
		t.Fatalf("基线不应产生告警，得到 %d 条：%+v", len(items), items)
	}

	// 模拟 Cloudflare 侧出现一条举报。
	// 必须清缓存，否则 1 分钟的 ttlAbuse 会让巡检看到旧数据——
	// 顺带也验证了缓存在巡检路径上确实生效。
	stub.responses["/accounts/accid1/abuse-reports"] = oneReport
	invalidateAccountCaches("巡检账户")

	// 第二轮：应产出一条新举报告警。
	runInspection(t, s)

	items, latest := s.alertHub().list(0)
	if len(items) != 1 {
		t.Fatalf("应产生 1 条告警，得到 %d 条：%+v", len(items), items)
	}
	got := items[0]
	if got.Kind != alertAbuseNew {
		t.Errorf("告警类型应为 %s，得到 %s", alertAbuseNew, got.Kind)
	}
	if got.Account != "巡检账户" {
		t.Errorf("告警账户应为「巡检账户」，得到 %s", got.Account)
	}
	if got.Subject != "bad.example" {
		t.Errorf("告警对象应为 bad.example，得到 %s", got.Subject)
	}
	// PHISH 应被判定为最紧急级别
	if got.Level != severityCritical {
		t.Errorf("钓鱼举报应为 %s，得到 %s", severityCritical, got.Level)
	}
	if latest != got.ID {
		t.Errorf("latest 应等于最后一条的 id，得到 %d 期望 %d", latest, got.ID)
	}

	// 第三轮：再跑一次，数据未变，不应重复告警。
	runInspection(t, s)
	if after, _ := s.alertHub().list(0); len(after) != 1 {
		t.Fatalf("数据未变不应重复告警，得到 %d 条", len(after))
	}
}

// TestInspectionReportsThroughHTTP 验证告警能通过 /api/alerts 交付给前端，
// 且 since 增量语义正确。
func TestInspectionReportsThroughHTTP(t *testing.T) {
	stub := alertStub(
		`[{"name":"t1","status":"healthy","connections":[{"id":"c1"}]}]`,
		`{"reports":null}`,
	)
	s, _ := newAlertTestServer(t, stub)

	// 基线 + 一条新举报
	runInspection(t, s)
	stub.responses["/accounts/accid1/abuse-reports"] =
		`{"reports":[{"id":"r1","domain":"x.example","type":"DMCA","status":"in_review"}]}`
	invalidateAccountCaches("巡检账户")
	runInspection(t, s)

	// 首次拉取（不带 since）：拿到全部留存告警
	rec := httptest.NewRecorder()
	s.handleAlerts(rec, httptest.NewRequest("GET", "/api/alerts", nil))
	if rec.Code != 200 {
		t.Fatalf("状态码应为 200，得到 %d", rec.Code)
	}

	var body struct {
		Alerts []alertItem `json:"alerts"`
		Latest int64       `json:"latest"`
		Paused bool        `json:"paused"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("解析响应失败: %v", err)
	}
	if len(body.Alerts) != 1 {
		t.Fatalf("应返回 1 条告警，得到 %d", len(body.Alerts))
	}
	if body.Latest == 0 {
		t.Fatal("latest 不应为 0")
	}
	if body.Paused {
		t.Error("告警中心已初始化，paused 应为 false")
	}

	// 带上已读到的 latest：应得到空增量，避免前端重复弹 toast
	rec2 := httptest.NewRecorder()
	s.handleAlerts(rec2, httptest.NewRequest("GET", "/api/alerts?since="+itoaTest(int(body.Latest)), nil))

	var body2 struct {
		Alerts []alertItem `json:"alerts"`
		Latest int64       `json:"latest"`
	}
	if err := json.Unmarshal(rec2.Body.Bytes(), &body2); err != nil {
		t.Fatalf("解析增量响应失败: %v", err)
	}
	if len(body2.Alerts) != 0 {
		t.Fatalf("since 之后的增量应为空，得到 %d 条", len(body2.Alerts))
	}
}

// TestInspectionTunnelDownEndToEnd 验证 Tunnel 从健康变为离线时能产出告警。
func TestInspectionTunnelDownEndToEnd(t *testing.T) {
	stub := alertStub(
		`[{"name":"home","status":"healthy","connections":[{"id":"c1"}]}]`,
		`{"reports":null}`,
	)
	s, _ := newAlertTestServer(t, stub)

	runInspection(t, s)
	if items, _ := s.alertHub().list(0); len(items) != 0 {
		t.Fatalf("基线不应产生告警，得到 %d 条", len(items))
	}

	// cloudflared 掉线：status 变 down 且连接清空
	stub.responses["/accounts/accid1/cfd_tunnel"] =
		`[{"name":"home","status":"down","connections":[]}]`
	invalidateAccountCaches("巡检账户")

	runInspection(t, s)

	items, _ := s.alertHub().list(0)
	if len(items) != 1 {
		t.Fatalf("应产生 1 条掉线告警，得到 %d 条：%+v", len(items), items)
	}
	if items[0].Kind != alertTunnelDown {
		t.Errorf("告警类型应为 %s，得到 %s", alertTunnelDown, items[0].Kind)
	}
	if items[0].Subject != "home" {
		t.Errorf("告警对象应为 home，得到 %s", items[0].Subject)
	}
	// 掉线是可恢复的运维问题，不该按最高级别打扰
	if items[0].Level != severityWarning {
		t.Errorf("掉线应为 %s，得到 %s", severityWarning, items[0].Level)
	}
}

// TestInspectionTokenInvalidKeepsQuiet 验证 token 失效时不会刷屏。
//
// 账户不可达后每轮巡检都会失败，但告警只应在「从可达变为不可达」时报一次。
func TestInspectionTokenInvalidKeepsQuiet(t *testing.T) {
	stub := alertStub(
		`[{"name":"home","status":"healthy","connections":[{"id":"c1"}]}]`,
		`{"reports":null}`,
	)
	s, _ := newAlertTestServer(t, stub)

	// 基线：一切正常
	runInspection(t, s)
	if items, _ := s.alertHub().list(0); len(items) != 0 {
		t.Fatalf("基线不应产生告警，得到 %d 条", len(items))
	}

	// 模拟 token 被吊销：账户信息查询返回 401。
	// stubCF 按路径前缀匹配 errors，所以要指定最具体的路径。
	stub.errors = map[string]error{
		"/accounts/accid1": &cfapi.Error{Message: "token 无效", Status: 401},
	}
	invalidateAccountCaches("巡检账户")

	// 第一轮失败：从可达变为不可达，应报一次
	runInspection(t, s)
	first, _ := s.alertHub().list(0)
	if len(first) != 1 {
		t.Fatalf("失联应恰好产生 1 条告警，得到 %d 条：%+v", len(first), first)
	}
	if first[0].Kind != alertReachDown {
		t.Errorf("告警类型应为 %s，得到 %s", alertReachDown, first[0].Kind)
	}

	// 持续失败两轮：不应再增加
	invalidateAccountCaches("巡检账户")
	runInspection(t, s)
	invalidateAccountCaches("巡检账户")
	runInspection(t, s)

	after, _ := s.alertHub().list(0)
	if len(after) != 1 {
		t.Fatalf("持续失败不应重复告警，从 1 条增长到 %d 条：%+v", len(after), after)
	}
}

// TestInspectionRecoveryAfterFailure 验证账户从失联恢复后报一次「已恢复」，
// 且不会把期间的存量举报误判为新举报。
func TestInspectionRecoveryAfterFailure(t *testing.T) {
	stub := alertStub(
		`[{"name":"home","status":"healthy","connections":[{"id":"c1"}]}]`,
		`{"reports":[{"id":"r1","domain":"a.example","type":"DMCA","status":"in_review"}]}`,
	)
	s, _ := newAlertTestServer(t, stub)

	// 基线：已有一条举报，不告警
	runInspection(t, s)
	if items, _ := s.alertHub().list(0); len(items) != 0 {
		t.Fatalf("基线不应产生告警，得到 %d 条", len(items))
	}

	// token 失效一轮
	stub.errors = map[string]error{
		"/accounts/accid1": &cfapi.Error{Message: "token 无效", Status: 401},
	}
	invalidateAccountCaches("巡检账户")
	runInspection(t, s)

	// 恢复：举报数据与基线完全相同
	delete(stub.errors, "/accounts/accid1")
	invalidateAccountCaches("巡检账户")
	runInspection(t, s)

	items, _ := s.alertHub().list(0)
	// 期望恰好 2 条：失联 + 恢复。存量举报不能被当成新举报。
	if len(items) != 2 {
		t.Fatalf("应恰好 2 条告警（失联+恢复），得到 %d 条：%+v", len(items), items)
	}
	kinds := map[string]int{}
	for _, it := range items {
		kinds[it.Kind]++
	}
	if kinds[alertReachDown] != 1 || kinds[alertReachUp] != 1 {
		t.Fatalf("告警类型不对：%+v", kinds)
	}
	if kinds[alertAbuseNew] != 0 {
		t.Fatalf("存量举报被误判为新举报：%+v", items)
	}
}
