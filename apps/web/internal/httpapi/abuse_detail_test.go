package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

// 举报详情与处置明细的解析测试。
//
// 这两个接口都有过真实缺陷，且都是「静默返回空数据」而非报错，
// 界面上表现为整行 —，很容易被当成「本来就没有数据」而忽略：
//
//  1. mitigations：result 是对象 { "mitigations": [...] }，
//     早期把它当数组解码，永远得到 0 条。
//  2. 详情：举报理由 / 涉及作品 / urls 只在单条详情接口里有，
//     列表接口不返回，前端读 report.justification 永远是 undefined。

// abuseDetailServer 构造一个能返回举报详情与处置明细的 Server。
func abuseDetailServer(t *testing.T, stub *stubCF) *Server {
	t.Helper()
	s, _ := newAlertTestServer(t, stub)
	return s
}

// TestAbuseMitigationsParsesNestedObject 验证 mitigations 能从 result 对象里正确解析。
//
// 这是最关键的一条：真实响应是 {"mitigations":[...]}，
// 而不是扁平数组。解析错了不会报错，只会静默返回空。
func TestAbuseMitigationsParsesNestedObject(t *testing.T) {
	stub := &stubCF{
		responses: map[string]string{
			// 与 Cloudflare 实际返回一致：result 是对象，内含 mitigations 数组
			"/accounts/accid1/abuse-reports/r1/mitigations": `{
				"mitigations": [
					{"id":"m1","type":"phishing_interstitial","status":"active",
					 "effective_date":"2026-09-13T13:49:19Z","entity_type":"url_pattern","entity_id":"ah1.me"},
					{"id":"m2","type":"phishing_interstitial","status":"removed",
					 "effective_date":"2026-09-13T13:49:19Z","entity_type":"url_pattern","entity_id":"ah1.me/c/IDF/a/x"}
				]
			}`,
		},
		accountID: "accid1",
	}
	s := abuseDetailServer(t, stub)

	req := httptest.NewRequest(http.MethodGet, "/api/accounts/x/abuse-reports/r1/mitigations", nil)
	req.SetPathValue("name", "巡检账户")
	req.SetPathValue("id", "r1")
	rec := httptest.NewRecorder()
	s.handleAbuseMitigation(rec, req)

	if rec.Code != 200 {
		t.Fatalf("状态码应为 200，得到 %d：%s", rec.Code, rec.Body.String())
	}

	var resp struct {
		Mitigations []map[string]any `json:"mitigations"`
		Total       int              `json:"total"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("解析响应失败: %v", err)
	}
	if len(resp.Mitigations) != 2 {
		t.Fatalf("应解析出 2 条处置记录，得到 %d（0 条说明又把 result 当数组解了）",
			len(resp.Mitigations))
	}
	if resp.Total != 2 {
		t.Fatalf("total 应为 2，得到 %d", resp.Total)
	}

	// 每条记录必须自带 entity_id 与 status，前端靠它们渲染 URL 与状态列
	first := resp.Mitigations[0]
	if first["entity_id"] != "ah1.me" {
		t.Errorf("entity_id 未正确带出：%v", first["entity_id"])
	}
	if first["status"] != "active" {
		t.Errorf("status 未正确带出：%v", first["status"])
	}
	if first["effective_date"] == nil {
		t.Error("effective_date 缺失，前端生效时间列会显示 —")
	}
}

// TestAbuseMitigationsEmpty 验证没有处置时返回空数组而不是 null。
func TestAbuseMitigationsEmpty(t *testing.T) {
	stub := &stubCF{
		responses: map[string]string{
			"/accounts/accid1/abuse-reports/r1/mitigations": `{"mitigations":[]}`,
		},
		accountID: "accid1",
	}
	s := abuseDetailServer(t, stub)

	req := httptest.NewRequest(http.MethodGet, "/api/accounts/x/abuse-reports/r1/mitigations", nil)
	req.SetPathValue("name", "巡检账户")
	req.SetPathValue("id", "r1")
	rec := httptest.NewRecorder()
	s.handleAbuseMitigation(rec, req)

	var resp struct {
		Mitigations []map[string]any `json:"mitigations"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if resp.Mitigations == nil {
		t.Fatal("空时应返回空数组，null 会让前端 .map 报错")
	}
	if len(resp.Mitigations) != 0 {
		t.Fatalf("应为 0 条，得到 %d", len(resp.Mitigations))
	}
}

// TestAbuseReportDetailFields 验证单条详情返回列表接口没有的字段。
func TestAbuseReportDetailFields(t *testing.T) {
	stub := &stubCF{
		responses: map[string]string{
			"/accounts/accid1/abuse-reports/r1": `{
				"id":"r1","domain":"ah1.me","type":"PHISH","status":"accepted",
				"cdate":"2026-09-13T13:30:35Z",
				"justification":"这是钓鱼站点",
				"original_work":"AuthNow",
				"has_pending_notice":false,
				"urls":["https://ah1.me/","https://ah1.me/c/IDF/a/x"],
				"mitigation_summary":{"accepted_url_count":11,"active_count":1,"removed_count":10}
			}`,
		},
		accountID: "accid1",
	}
	s := abuseDetailServer(t, stub)

	req := httptest.NewRequest(http.MethodGet, "/api/accounts/x/abuse-reports/r1", nil)
	req.SetPathValue("name", "巡检账户")
	req.SetPathValue("id", "r1")
	rec := httptest.NewRecorder()
	s.handleAbuseReportDetail(rec, req)

	if rec.Code != 200 {
		t.Fatalf("状态码应为 200，得到 %d：%s", rec.Code, rec.Body.String())
	}

	var resp struct {
		Report struct {
			Justification string   `json:"justification"`
			OriginalWork  string   `json:"original_work"`
			URLs          []string `json:"urls"`
		} `json:"report"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("解析响应失败: %v", err)
	}

	if resp.Report.Justification != "这是钓鱼站点" {
		t.Errorf("举报理由未带出：%q", resp.Report.Justification)
	}
	if resp.Report.OriginalWork != "AuthNow" {
		t.Errorf("涉及作品未带出：%q", resp.Report.OriginalWork)
	}
	if len(resp.Report.URLs) != 2 {
		t.Fatalf("被举报 URL 应有 2 个，得到 %d", len(resp.Report.URLs))
	}
}

// TestAbuseReportDetailSubmitter 验证举报人信息能带出。
//
// 这个字段一度完全缺失：后端 detail 结构体里没有 submitter，
// 前端读 full.submitter 永远是 undefined，界面固定显示「Cloudflare 未提供」。
// 真实响应里它是存在的，只是被结构体丢掉了——这类缺陷不会报错，
// 只会让用户以为接口本来就不给举报人。
func TestAbuseReportDetailSubmitter(t *testing.T) {
	stub := &stubCF{
		responses: map[string]string{
			"/accounts/accid1/abuse-reports/r3": `{
				"id":"r3","domain":"reported-site.example","type":"TM","status":"accepted",
				"cdate":"2026-11-02T17:49:32Z",
				"submitter":{"name":"Jane Doe","company":"Example Inc.","email":"abuse@example.com"}
			}`,
		},
		accountID: "accid1",
	}
	s := abuseDetailServer(t, stub)

	req := httptest.NewRequest(http.MethodGet, "/api/accounts/x/abuse-reports/r3", nil)
	req.SetPathValue("name", "巡检账户")
	req.SetPathValue("id", "r3")
	rec := httptest.NewRecorder()
	s.handleAbuseReportDetail(rec, req)

	if rec.Code != 200 {
		t.Fatalf("状态码应为 200，得到 %d：%s", rec.Code, rec.Body.String())
	}

	var resp struct {
		Report struct {
			Submitter *struct {
				Name    string `json:"name"`
				Company string `json:"company"`
				Email   string `json:"email"`
			} `json:"submitter"`
		} `json:"report"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("解析响应失败: %v", err)
	}

	if resp.Report.Submitter == nil {
		t.Fatal("submitter 未带出，前端会一直显示「Cloudflare 未提供」")
	}
	if resp.Report.Submitter.Company != "Example Inc." {
		t.Errorf("举报公司应为 Example Inc.，得到 %q", resp.Report.Submitter.Company)
	}
	if resp.Report.Submitter.Name != "Jane Doe" {
		t.Errorf("举报人姓名应为 Jane Doe，得到 %q", resp.Report.Submitter.Name)
	}
}

// TestAbuseReportDetailWithoutSubmitter 验证接口不返回举报人时字段为 nil。
//
// 前端据此显示「Cloudflare 未提供」。若这里错误地返回空对象，
// 界面会显示一个空白值，看起来像加载失败。
func TestAbuseReportDetailWithoutSubmitter(t *testing.T) {
	stub := &stubCF{
		responses: map[string]string{
			"/accounts/accid1/abuse-reports/r4": `{"id":"r4","domain":"x.com","type":"PHISH"}`,
		},
		accountID: "accid1",
	}
	s := abuseDetailServer(t, stub)

	req := httptest.NewRequest(http.MethodGet, "/api/accounts/x/abuse-reports/r4", nil)
	req.SetPathValue("name", "巡检账户")
	req.SetPathValue("id", "r4")
	rec := httptest.NewRecorder()
	s.handleAbuseReportDetail(rec, req)

	if rec.Code != 200 {
		t.Fatalf("状态码应为 200，得到 %d", rec.Code)
	}

	var resp struct {
		Report struct {
			Submitter *struct{} `json:"submitter"`
		} `json:"report"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("解析响应失败: %v", err)
	}
	if resp.Report.Submitter != nil {
		t.Fatal("响应无 submitter 时期望为 null，不应是空对象")
	}
}

// TestAbuseReportDetailURLsNotNull 验证无 URL 时返回空数组。
func TestAbuseReportDetailURLsNotNull(t *testing.T) {
	stub := &stubCF{
		responses: map[string]string{
			"/accounts/accid1/abuse-reports/r2": `{"id":"r2","domain":"x.com","urls":null}`,
		},
		accountID: "accid1",
	}
	s := abuseDetailServer(t, stub)

	req := httptest.NewRequest(http.MethodGet, "/api/accounts/x/abuse-reports/r2", nil)
	req.SetPathValue("name", "巡检账户")
	req.SetPathValue("id", "r2")
	rec := httptest.NewRecorder()
	s.handleAbuseReportDetail(rec, req)

	var resp struct {
		Report struct {
			URLs []string `json:"urls"`
		} `json:"report"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if resp.Report.URLs == nil {
		t.Fatal("urls 为 null 时应返回空数组，否则前端 Array.isArray 判断会跳过渲染")
	}
}

// TestAbuseReportDetailMissingID 验证缺少单号时报 400。
func TestAbuseReportDetailMissingID(t *testing.T) {
	stub := &stubCF{responses: map[string]string{}, accountID: "accid1"}
	s := abuseDetailServer(t, stub)

	req := httptest.NewRequest(http.MethodGet, "/api/accounts/x/abuse-reports/", nil)
	req.SetPathValue("name", "巡检账户")
	req.SetPathValue("id", "")
	rec := httptest.NewRecorder()
	s.handleAbuseReportDetail(rec, req)

	if rec.Code != 400 {
		t.Fatalf("缺少单号应返回 400，得到 %d", rec.Code)
	}
}
