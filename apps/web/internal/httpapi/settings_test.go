package httpapi

import (
	"encoding/json"
	"net/http/httptest"
	"testing"

	"github.com/wcpe/cloudflare-manager/internal/cfapi"
)

// 设置接口的测试。
//
// 这个接口是用户确认「服务读的是哪份数据库」的唯一入口，
// 路径返回错误会让人误以为账户丢了，因此必须逐字段核对。

// TestSettingsReturnsDatabasePath 验证数据库路径与数据规模被正确返回。
func TestSettingsReturnsDatabasePath(t *testing.T) {
	stub := &stubCF{responses: map[string]string{}, accountID: "accid1"}
	s, store := newAlertTestServer(t, stub)
	s.Version = "v-test"

	rec := httptest.NewRecorder()
	s.handleSettings(rec, httptest.NewRequest("GET", "/api/settings", nil))

	if rec.Code != 200 {
		t.Fatalf("状态码应为 200，得到 %d，body=%s", rec.Code, rec.Body.String())
	}

	var got map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("解析响应失败: %v", err)
	}

	// 数据库路径必须与服务实际使用的一致，否则用户会去看错文件
	// （这里历史上就出过：侧边栏展示路径与实际打开的库不是同一个）
	if got["databasePath"] != store.Path() {
		t.Fatalf("databasePath 期望 %q，得到 %v", store.Path(), got["databasePath"])
	}
	if got["version"] != "v-test" {
		t.Fatalf("version 期望 v-test，得到 %v", got["version"])
	}
	// 预置了 1 个账户，数量应与之相符
	if count, ok := got["accountCount"].(float64); !ok || int(count) != 1 {
		t.Fatalf("accountCount 期望 1，得到 %v", got["accountCount"])
	}
	if got["goVersion"] == "" || got["platform"] == "" || got["serverTime"] == "" {
		t.Fatalf("运行环境字段缺失: %v", got)
	}
}

// TestSettingsRateLimitStats 验证限流状态被带出。
//
// 关键点：PerSecond 是「当前生效速率」，可能已被 429 降速而低于配置值，
// 设置页据此提示用户。若这里错把配置值当生效值返回，降速就永远看不出来。
func TestSettingsRateLimitStats(t *testing.T) {
	// 用真实客户端，stubCF 不实现 RateLimitStats
	client := cfapi.New()
	s := &Server{Store: newTestStore(t), CF: client, Log: newLogger()}

	rec := httptest.NewRecorder()
	s.handleSettings(rec, httptest.NewRequest("GET", "/api/settings", nil))

	if rec.Code != 200 {
		t.Fatalf("状态码应为 200，得到 %d", rec.Code)
	}

	var got struct {
		RateLimit *struct {
			PerSecond           float64 `json:"perSecond"`
			ConfiguredPerSecond float64 `json:"configuredPerSecond"`
			Burst               int     `json:"burst"`
			MaxConcurrent       int     `json:"maxConcurrent"`
		} `json:"rateLimit"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("解析响应失败: %v", err)
	}
	if got.RateLimit == nil {
		t.Fatal("真实客户端应返回 rateLimit 字段")
	}
	// 尚未触发 429，生效速率应等于配置速率
	if got.RateLimit.PerSecond != got.RateLimit.ConfiguredPerSecond {
		t.Fatalf("初始状态生效速率应等于配置速率，得到 %v vs %v",
			got.RateLimit.PerSecond, got.RateLimit.ConfiguredPerSecond)
	}
	if got.RateLimit.ConfiguredPerSecond != 3 {
		t.Fatalf("配置速率应为 3/秒，得到 %v", got.RateLimit.ConfiguredPerSecond)
	}
	if got.RateLimit.Burst != 5 {
		t.Fatalf("突发上限应为 5，得到 %d", got.RateLimit.Burst)
	}
	if got.RateLimit.MaxConcurrent != 3 {
		t.Fatalf("并发上限应为 3，得到 %d", got.RateLimit.MaxConcurrent)
	}
}

// TestSettingsWithoutRateLimitCapability 验证替身实现缺少该能力时不影响其他字段。
//
// 测试里普遍使用 stubCF，若强制要求它实现限流查询，
// 这个接口就会在测试环境 500，掩盖真正的字段问题。
func TestSettingsWithoutRateLimitCapability(t *testing.T) {
	stub := &stubCF{responses: map[string]string{}, accountID: "accid1"}
	s, _ := newAlertTestServer(t, stub)

	rec := httptest.NewRecorder()
	s.handleSettings(rec, httptest.NewRequest("GET", "/api/settings", nil))

	if rec.Code != 200 {
		t.Fatalf("缺少可选能力时仍应返回 200，得到 %d", rec.Code)
	}
	var got map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("解析响应失败: %v", err)
	}
	if got["databasePath"] == "" {
		t.Fatal("即使没有限流信息，数据库路径也必须返回")
	}
	if _, ok := got["rateLimit"]; ok {
		t.Fatal("替身不支持限流查询时不应出现 rateLimit 字段")
	}
}
