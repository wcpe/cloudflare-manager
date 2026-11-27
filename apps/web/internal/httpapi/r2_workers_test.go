package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/wcpe/cloudflare-manager/internal/cfapi"
)

// R2 与 Workers 的接口测试。
//
// 重点是「未开通 R2」这种状态：它不是错误，
// 若当成错误返回 5xx，前端就只能显示一个失败提示，
// 用户不会知道其实是自己没启用 R2。

// r2Server 构造用于 R2/Workers 测试的 Server。
func r2Server(t *testing.T, stub *stubCF) *Server {
	t.Helper()
	s, _ := newAlertTestServer(t, stub)
	return s
}

// TestR2BucketsWithData 验证正常返回桶列表与 S3 端点。
func TestR2BucketsWithData(t *testing.T) {
	stub := &stubCF{
		responses: map[string]string{
			"/accounts/accid1/r2/buckets/indufar-app/usage": `{"objectCount":"40","payloadSize":"77302023","metadataSize":"1408"}`,
			"/accounts/accid1/r2/buckets/indufar-app": `{"name":"indufar-app","location":"ENAM",
				"storage_class":"Standard","jurisdiction":"default"}`,
			"/accounts/accid1/r2/buckets": `{"buckets":[{"name":"indufar-app","creation_date":"2026-09-26T16:49:16Z"}]}`,
		},
		accountID: "accid1",
	}
	s := r2Server(t, stub)

	req := httptest.NewRequest(http.MethodGet, "/api/accounts/x/r2/buckets", nil)
	req.SetPathValue("name", "巡检账户")
	rec := httptest.NewRecorder()
	s.handleR2Buckets(rec, req)

	if rec.Code != 200 {
		t.Fatalf("状态码应为 200，得到 %d：%s", rec.Code, rec.Body.String())
	}

	var resp r2BucketsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("解析响应失败: %v", err)
	}

	if !resp.Enabled {
		t.Error("有桶时应标记 enabled=true")
	}
	if len(resp.Buckets) != 1 {
		t.Fatalf("应有 1 个桶，得到 %d", len(resp.Buckets))
	}
	b := resp.Buckets[0]
	if b.Name != "indufar-app" {
		t.Errorf("桶名不对: %q", b.Name)
	}
	// 详情与用量来自额外请求，必须被合并进来
	if b.Location != "ENAM" {
		t.Errorf("地域未合并: %q", b.Location)
	}
	if b.StorageClass != "Standard" {
		t.Errorf("存储类别未合并: %q", b.StorageClass)
	}
	if b.ObjectCount != 40 {
		t.Errorf("对象数应为 40，得到 %d", b.ObjectCount)
	}
	if b.PayloadSize != 77302023 {
		t.Errorf("用量字节数不对: %d", b.PayloadSize)
	}
	// S3 端点必须按 account_id 生成，用户直接复制去配 S3 客户端
	want := "https://accid1.r2.cloudflarestorage.com"
	if resp.Endpoint != want {
		t.Errorf("S3 端点应为 %q，得到 %q", want, resp.Endpoint)
	}
}

// TestR2BucketsNotEnabled 验证未开通 R2 时返回 200 + enabled=false。
//
// 这是本功能最容易做错的地方：Cloudflare 用错误码 10042 表达
// 「你还没开通 R2」，但这属于账户配置状态，不该报成接口故障。
func TestR2BucketsNotEnabled(t *testing.T) {
	stub := &stubCF{
		errors: map[string]error{
			"/accounts/accid1/r2/buckets": &cfapi.Error{
				Message: "Please enable R2 through the Cloudflare Dashboard.",
				Status:  403,
			},
		},
		accountID: "accid1",
	}
	s := r2Server(t, stub)

	req := httptest.NewRequest(http.MethodGet, "/api/accounts/x/r2/buckets", nil)
	req.SetPathValue("name", "巡检账户")
	rec := httptest.NewRecorder()
	s.handleR2Buckets(rec, req)

	// 关键：必须是 200，不是 4xx/5xx
	if rec.Code != 200 {
		t.Fatalf("未开通 R2 应返回 200（账户状态而非错误），得到 %d：%s",
			rec.Code, rec.Body.String())
	}

	var resp r2BucketsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("解析响应失败: %v", err)
	}
	if resp.Enabled {
		t.Fatal("未开通时应标记 enabled=false")
	}
	if resp.Reason == "" {
		t.Fatal("未开通时应给出原因，否则界面无法引导用户去开通")
	}
	if resp.Buckets == nil {
		t.Error("buckets 应为空数组而非 null")
	}
}

// TestR2BucketsEmpty 验证已开通但没有桶时返回空列表且 enabled=true。
func TestR2BucketsEmpty(t *testing.T) {
	stub := &stubCF{
		responses: map[string]string{
			"/accounts/accid1/r2/buckets": `{"buckets":[]}`,
		},
		accountID: "accid1",
	}
	s := r2Server(t, stub)

	req := httptest.NewRequest(http.MethodGet, "/api/accounts/x/r2/buckets", nil)
	req.SetPathValue("name", "巡检账户")
	rec := httptest.NewRecorder()
	s.handleR2Buckets(rec, req)

	var resp r2BucketsResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if !resp.Enabled {
		t.Error("已开通（没有报 10042）时应 enabled=true")
	}
	if len(resp.Buckets) != 0 {
		t.Fatalf("应为 0 个桶，得到 %d", len(resp.Buckets))
	}
	if resp.Buckets == nil {
		t.Error("buckets 应为空数组而非 null")
	}
}

// TestWorkerScripts 验证 Workers 列表与路由聚合。
func TestWorkerScripts(t *testing.T) {
	stub := &stubCF{
		responses: map[string]string{
			"/accounts/accid1/workers/scripts": `[
				{"id":"qr-redirect","created_on":"2026-09-26T17:01:41Z",
				 "modified_on":"2026-09-26T17:08:24Z","usage_model":"standard",
				 "has_modules":true,"last_deployed_from":"api",
				 "handlers":["fetch"],
				 "routes":[{"pattern":"ah4.me/company/*"},{"pattern":"ah4.me/"}]}
			]`,
		},
		accountID: "accid1",
	}
	s := r2Server(t, stub)

	req := httptest.NewRequest(http.MethodGet, "/api/accounts/x/workers/scripts", nil)
	req.SetPathValue("name", "巡检账户")
	rec := httptest.NewRecorder()
	s.handleWorkerScripts(rec, req)

	if rec.Code != 200 {
		t.Fatalf("状态码应为 200，得到 %d：%s", rec.Code, rec.Body.String())
	}

	var resp struct {
		Scripts []workerScript `json:"scripts"`
		Total   int            `json:"total"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("解析响应失败: %v", err)
	}

	if resp.Total != 1 {
		t.Fatalf("应有 1 个脚本，得到 %d", resp.Total)
	}
	w := resp.Scripts[0]
	if w.ID != "qr-redirect" {
		t.Errorf("脚本名不对: %q", w.ID)
	}
	if !w.HasModules {
		t.Error("hasModules 应为 true")
	}
	// 路由必须被拍平成字符串数组，前端直接渲染
	if len(w.Routes) != 2 {
		t.Fatalf("应有 2 条路由，得到 %d", len(w.Routes))
	}
	if w.Routes[0] != "ah4.me/company/*" {
		t.Errorf("路由内容不对: %q", w.Routes[0])
	}
}

// TestWorkerScriptsEmpty 验证没有脚本时返回空数组。
func TestWorkerScriptsEmpty(t *testing.T) {
	stub := &stubCF{
		responses: map[string]string{"/accounts/accid1/workers/scripts": `[]`},
		accountID: "accid1",
	}
	s := r2Server(t, stub)

	req := httptest.NewRequest(http.MethodGet, "/api/accounts/x/workers/scripts", nil)
	req.SetPathValue("name", "巡检账户")
	rec := httptest.NewRecorder()
	s.handleWorkerScripts(rec, req)

	var resp struct {
		Scripts []workerScript `json:"scripts"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if resp.Scripts == nil {
		t.Fatal("空列表应为 [] 而非 null，否则前端 .map 会报错")
	}
	if len(resp.Scripts) != 0 {
		t.Fatalf("应为 0 个脚本，得到 %d", len(resp.Scripts))
	}
}

// TestIsR2NotEnabled 验证未开通 R2 的识别。
func TestIsR2NotEnabled(t *testing.T) {
	cases := []struct {
		msg  string
		want bool
	}{
		{"Please enable R2 through the Cloudflare Dashboard.", true},
		{"error code 10042", true},
		{"token 无效", false},
		{"", false},
	}
	for _, c := range cases {
		var err error
		if c.msg != "" {
			err = &cfapi.Error{Message: c.msg}
		}
		if got := isR2NotEnabled(err); got != c.want {
			t.Errorf("isR2NotEnabled(%q) = %v，期望 %v", c.msg, got, c.want)
		}
	}
}

// TestParseI64 验证用量字段的字符串转数字。
func TestParseI64(t *testing.T) {
	cases := map[string]int64{
		"40":         40,
		"77302023":   77302023,
		"":           0,
		"abc":        0,
		" 123 ":      123,
		"0":          0,
	}
	for in, want := range cases {
		if got := parseI64(in); got != want {
			t.Errorf("parseI64(%q) = %d，期望 %d", in, got, want)
		}
	}
}
