package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wcpe/cloudflare-manager/internal/accounts"
	"github.com/wcpe/cloudflare-manager/internal/cfapi"
)

// snapshot_save 的测试。
//
// 关注点是「采集器写出的快照与 serve 巡检同形状、落对三张表」：
// cf_mgr_* / cf_find_account 不区分快照来源，字段一旦漂移，
// 同一份数据在 CLI --save 与巡检两条路径下就会长得不一样。

// newSnapshotTestStore 打开一个临时库。
func newSnapshotTestStore(t *testing.T) *accounts.Store {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "test.db")
	store, err := accounts.Open(dbPath)
	if err != nil {
		t.Fatalf("打开测试库失败：%v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

// fakeCFServer 返回一个桩 Cloudflare API，按路径回不同的固定响应。
// 账户信息/zones/tunnel/abuse 四个端点各一份有代表性的数据。
func fakeCFServer(t *testing.T, accountID string) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.Path
		switch {
		case path == "/accounts/"+accountID:
			_, _ = w.Write([]byte(`{"success":true,"result":{"id":"` + accountID + `","name":"user@example.com's Account"}}`))
		case path == "/zones":
			_, _ = w.Write([]byte(`{"success":true,"result":[{"id":"z1","name":"example.com"},{"id":"z2","name":"test.com"}]}`))
		case path == "/accounts/"+accountID+"/cfd_tunnel":
			_, _ = w.Write([]byte(`{"success":true,"result":[
				{"id":"t1","name":"web","status":"healthy","connections":[{"id":"c1"}]},
				{"id":"t2","name":"down","status":"down","connections":[]}
			]}`))
		case path == "/accounts/"+accountID+"/abuse-reports":
			_, _ = w.Write([]byte(`{"success":true,"result":{"reports":[
				{"id":"r1","domain":"example.com","type":"DMCA","status":"accepted","cdate":"2024-01-01T00:00:00Z","has_pending_notice":true}
			]}}`))
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"success":false,"errors":[{"code":404,"message":"not found"}]}`))
		}
	}))
}

// 采集器应把三类资源写进快照，且 payload 形状与 accountSummaryView 对齐。
func TestSaveAccountSnapshotWritesAllTables(t *testing.T) {
	store := newSnapshotTestStore(t)
	accountID := "acc-123"
	srv := fakeCFServer(t, accountID)
	defer srv.Close()

	cf := cfapi.New()
	cf.BaseURL = srv.URL

	acc := accounts.Account{Name: "user@example.com", Token: "cfat_test", AccountID: accountID}
	at, err := saveAccountSnapshot(context.Background(), store, cf, acc)
	if err != nil {
		t.Fatalf("saveAccountSnapshot 应成功：%v", err)
	}
	if at == "" {
		t.Error("应返回 fetchedAt")
	}

	// 1) 最新快照表：能读回，且关键字段形状正确
	summaries, err := store.LoadSummaries()
	if err != nil {
		t.Fatalf("读取快照失败：%v", err)
	}
	snap, ok := summaries[accountID]
	if !ok {
		t.Fatalf("快照应已写入 accountID=%s", accountID)
	}

	var payload map[string]any
	if err := json.Unmarshal(snap.Payload, &payload); err != nil {
		t.Fatalf("快照 payload 不是合法 JSON：%v", err)
	}

	// 形状一致性：这些字段是 cf_mgr_* 工具读取时依赖的，
	// 与 httpapi accountSummaryView 的 json tag 一一对应。
	for _, field := range []string{
		"name", "accountId", "reachable",
		"zoneCount", "zones", "zonesMore",
		"tunnelCount", "healthyTunnels",
		"abuseReportCount", "abuseHasPending",
	} {
		if _, present := payload[field]; !present {
			t.Errorf("快照缺少字段 %q（与 accountSummaryView 形状不一致）", field)
		}
	}

	// 数值口径：2 域名、2 Tunnel（1 健康）、1 举报且待处理
	if got := payload["zoneCount"]; got != float64(2) {
		t.Errorf("zoneCount 应为 2，实际 %v", got)
	}
	if got := payload["tunnelCount"]; got != float64(2) {
		t.Errorf("tunnelCount 应为 2，实际 %v", got)
	}
	if got := payload["healthyTunnels"]; got != float64(1) {
		t.Errorf("healthyTunnels 应为 1（status=healthy 且有连接），实际 %v", got)
	}
	if got := payload["abuseReportCount"]; got != float64(1) {
		t.Errorf("abuseReportCount 应为 1，实际 %v", got)
	}
	if got := payload["abuseHasPending"]; got != true {
		t.Errorf("abuseHasPending 应为 true（status=accepted），实际 %v", got)
	}
	if got := payload["reachable"]; got != true {
		t.Errorf("reachable 应为 true，实际 %v", got)
	}

	// 2) 历史表：应追加一条 manual 触发的记录
	history, err := store.ListSnapshotHistory(accountID, 10)
	if err != nil {
		t.Fatalf("读取历史失败：%v", err)
	}
	if len(history) == 0 {
		t.Error("快照历史应已追加")
	} else if history[0].Trigger != accounts.TriggerManual {
		t.Errorf("历史 trigger 应为 manual，实际 %q", history[0].Trigger)
	}

	// 3) 举报快照表：r1 应落库
	abuseSnaps, err := store.LoadAbuseSnapshots()
	if err != nil {
		t.Fatalf("读取举报快照失败：%v", err)
	}
	rows := abuseSnaps[accountID]
	if len(rows) != 1 {
		t.Fatalf("举报快照应有 1 条，实际 %d", len(rows))
	}
	if rows[0].ReportID != "r1" || rows[0].Domain != "example.com" {
		t.Errorf("举报快照内容不符：%+v", rows[0])
	}
}

// 账户不可达（token 失效）时仍应写库，但标记为不完整。
func TestSaveAccountSnapshotUnreachable(t *testing.T) {
	store := newSnapshotTestStore(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"success":false,"errors":[{"code":1000,"message":"Invalid API Token"}]}`))
	}))
	defer srv.Close()

	cf := cfapi.New()
	cf.BaseURL = srv.URL

	// 预置 accountID，避免还得先解析（那样 401 会让我们连 ID 都拿不到）
	acc := accounts.Account{Name: "bad", Token: "cfat_bad", AccountID: "acc-x"}
	if _, err := saveAccountSnapshot(context.Background(), store, cf, acc); err != nil {
		t.Fatalf("账户不可达不应导致整体失败：%v", err)
	}

	summaries, _ := store.LoadSummaries()
	snap, ok := summaries["acc-x"]
	if !ok {
		t.Fatal("即便不可达也应写入快照（标记不完整）")
	}
	if snap.OK {
		t.Error("不可达的快照应标记为不完整（OK=false）")
	}

	var payload map[string]any
	_ = json.Unmarshal(snap.Payload, &payload)
	if payload["reachable"] != false {
		t.Errorf("reachable 应为 false，实际 %v", payload["reachable"])
	}
}

// parseCLIFlags 的解析规则。
func TestParseCLIFlags(t *testing.T) {
	cases := []struct {
		name      string
		args      []string
		wantPos   int
		wantSave  bool
		wantError bool
	}{
		{"仅账户", []string{"示例账户"}, 1, false, false},
		{"账户+save", []string{"示例账户", "--save"}, 1, true, false},
		{"save在前", []string{"--save", "示例账户"}, 1, true, false},
		{"仅save", []string{"--save"}, 0, true, false},
		{"空", []string{}, 0, false, false},
		{"未知选项", []string{"--sav"}, 0, false, true},
		{"未知选项2", []string{"--json"}, 0, false, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			pos, save, _, err := parseCLIFlags(c.args)
			if c.wantError && err == nil {
				t.Errorf("%v 应报未知选项错误", c.args)
			}
			if !c.wantError && err != nil {
				t.Errorf("%v 不应报错：%v", c.args, err)
			}
			if len(pos) != c.wantPos {
				t.Errorf("%v 位置参数应为 %d，实际 %d", c.args, c.wantPos, len(pos))
			}
			if save != c.wantSave {
				t.Errorf("%v save 应为 %v，实际 %v", c.args, c.wantSave, save)
			}
		})
	}
}

// 未知 -- 选项必须在 CLI 层被拒绝（用法错误 2），而不是静默忽略。
func TestRunTunnelsUnknownFlag(t *testing.T) {
	testEnv(t)
	code, stdout, stderr := runCLI(t, "tunnels", "--json")
	if code != 2 {
		t.Errorf("未知选项应返回用法错误码 2，实际 %d", code)
	}
	if !strings.Contains(stderr, "未知选项") {
		t.Errorf("stderr 应说明未知选项：%s", stderr)
	}
	if strings.TrimSpace(stdout) != "" {
		t.Errorf("用法错误不应往 stdout 写数据：%q", stdout)
	}
}

// help 输出必须提到 --save，否则用户无从发现它。
func TestUsageMentionsSave(t *testing.T) {
	var b strings.Builder
	printUsage(&b)
	if !strings.Contains(b.String(), "--save") {
		t.Errorf("用法说明应包含 --save：%s", b.String())
	}
}
