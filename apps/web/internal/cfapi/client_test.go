package cfapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wcpe/cloudflare-manager/internal/accounts"
)

// newTestClient 启动一个桩服务器，并把客户端指向它。
func newTestClient(t *testing.T, handler http.HandlerFunc) *Client {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	c := New()
	c.BaseURL = srv.URL
	return c
}

var testAccount = accounts.Account{Name: "测试", Token: "cfut_testtoken1234567890"}

func TestDoSuccess(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Bearer "+testAccount.Token {
			t.Errorf("Authorization 头不正确: %q", got)
		}
		if r.URL.Path != "/zones" {
			t.Errorf("路径不正确: %s", r.URL.Path)
		}
		_, _ = w.Write([]byte(`{"success":true,"result":[{"id":"z1","name":"example.com"}],"result_info":{"total_count":1}}`))
	})

	result, info, err := c.Do(context.Background(), testAccount, Request{Method: http.MethodGet, Path: "/zones"})
	if err != nil {
		t.Fatalf("请求应成功: %v", err)
	}
	if !strings.Contains(string(result), "example.com") {
		t.Errorf("result 内容不符: %s", result)
	}
	if info == nil || info.TotalCount != 1 {
		t.Errorf("result_info 解析失败: %+v", info)
	}
}

func TestDoUnauthorized(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"success":false,"errors":[{"code":1000,"message":"Invalid API Token"}]}`))
	})

	_, _, err := c.Do(context.Background(), testAccount, Request{Method: http.MethodGet, Path: "/user/tokens/verify"})
	if err == nil {
		t.Fatal("401 应返回错误")
	}
	var apiErr *Error
	if !asError(err, &apiErr) {
		t.Fatalf("错误类型应为 *Error，实际 %T", err)
	}
	if apiErr.Status != http.StatusUnauthorized {
		t.Errorf("状态码应为 401，实际 %d", apiErr.Status)
	}
	if !strings.Contains(apiErr.Error(), "Invalid API Token") {
		t.Errorf("错误信息应包含 Cloudflare 原文，实际: %v", apiErr)
	}
}

func TestDoSendsQueryAndBody(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("name") != "example.com" {
			t.Errorf("query 未正确传递: %s", r.URL.RawQuery)
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("请求体解析失败: %v", err)
		}
		if body["type"] != "A" {
			t.Errorf("请求体内容不符: %+v", body)
		}
		_, _ = w.Write([]byte(`{"success":true,"result":{}}`))
	})

	q := url.Values{}
	q.Set("name", "example.com")
	_, _, err := c.Do(context.Background(), testAccount, Request{
		Method: http.MethodPost,
		Path:   "/zones/z1/dns_records",
		Query:  q,
		Body:   map[string]any{"type": "A", "name": "www.example.com"},
	})
	if err != nil {
		t.Fatalf("请求应成功: %v", err)
	}
}

func TestDoRetriesOn429ForGet(t *testing.T) {
	var calls int
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls < 3 {
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"success":false,"errors":[{"code":10000,"message":"rate limited"}]}`))
			return
		}
		_, _ = w.Write([]byte(`{"success":true,"result":"ok"}`))
	})

	_, _, err := c.Do(context.Background(), testAccount, Request{Method: http.MethodGet, Path: "/zones"})
	if err != nil {
		t.Fatalf("GET 应重试后成功: %v", err)
	}
	if calls != 3 {
		t.Errorf("期望调用 3 次，实际 %d", calls)
	}
}

func TestDoNoRetryOnWrite(t *testing.T) {
	var calls int
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"success":false,"errors":[{"code":10000,"message":"rate limited"}]}`))
	})

	_, _, err := c.Do(context.Background(), testAccount, Request{Method: http.MethodPost, Path: "/zones"})
	if err == nil {
		t.Fatal("写操作遇 429 应直接失败")
	}
	if calls != 1 {
		t.Errorf("写操作不应重试，实际调用 %d 次", calls)
	}
}

func TestDoNonJSONResponse(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte("<html>gateway error</html>"))
	})
	_, _, err := c.Do(context.Background(), testAccount, Request{Method: http.MethodGet, Path: "/zones"})
	if err == nil {
		t.Fatal("非 JSON 错误响应应返回错误")
	}
	if !strings.Contains(err.Error(), "gateway error") {
		t.Errorf("应保留响应片段，实际: %v", err)
	}
}

func TestResolveAccountIDExplicit(t *testing.T) {
	acc := accounts.Account{Name: "A", Token: "cfat_x", AccountID: "explicit123"}
	id, err := New().ResolveAccountID(context.Background(), acc)
	if err != nil {
		t.Fatalf("显式 account_id 应直接返回: %v", err)
	}
	if id != "explicit123" {
		t.Errorf("返回错误: %s", id)
	}
}

func TestResolveAccountIDRequiresExplicitForAccountToken(t *testing.T) {
	acc := accounts.Account{Name: "A", Token: "cfat_abcdefghijklmnop"}
	_, err := New().ResolveAccountID(context.Background(), acc)
	if err == nil {
		t.Fatal("账户级 token 缺 account_id 应报错")
	}
	if !strings.Contains(err.Error(), "account_id") {
		t.Errorf("错误应提示填写 account_id，实际: %v", err)
	}
}

func TestResolveAccountIDAutoDetect(t *testing.T) {
	var calls int
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		_, _ = w.Write([]byte(`{"success":true,"result":[{"id":"auto123","name":"我的账户"}]}`))
	})
	acc := accounts.Account{Name: "A", Token: "cfut_abcdefghijklmnop"}

	id, err := c.ResolveAccountID(context.Background(), acc)
	if err != nil {
		t.Fatalf("应自动探测成功: %v", err)
	}
	if id != "auto123" {
		t.Errorf("探测结果错误: %s", id)
	}

	// 第二次应命中缓存，不再发请求
	if _, err := c.ResolveAccountID(context.Background(), acc); err != nil {
		t.Fatalf("第二次调用失败: %v", err)
	}
	if calls != 1 {
		t.Errorf("应缓存结果，实际请求 %d 次", calls)
	}
}

func TestResolveAccountIDMultiple(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"success":true,"result":[{"id":"a1","name":"甲"},{"id":"a2","name":"乙"}]}`))
	})
	acc := accounts.Account{Name: "A", Token: "cfut_abcdefghijklmnop"}
	_, err := c.ResolveAccountID(context.Background(), acc)
	if err == nil {
		t.Fatal("多账户应要求显式指定")
	}
	if !strings.Contains(err.Error(), "多个账户") {
		t.Errorf("错误应说明存在多个账户，实际: %v", err)
	}
}

func TestResolveZoneIDByName(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"success":true,"result":[
			{"id":"other","name":"other.com"},
			{"id":"target","name":"Example.COM"}
		]}`))
	})
	acc := accounts.Account{Name: "A", Token: "cfut_x1234567890abcd"}
	id, err := c.ResolveZoneID(context.Background(), acc, "example.com")
	if err != nil {
		t.Fatalf("应解析成功: %v", err)
	}
	if id != "target" {
		t.Errorf("应大小写不敏感匹配，得到 %s", id)
	}
}

func TestResolveZoneIDDirect(t *testing.T) {
	// 已经是 zone_id 时不应发起任何请求
	c := New()
	c.BaseURL = "http://127.0.0.1:1" // 不可达地址，若发起请求必然失败
	acc := accounts.Account{Name: "A", Token: "cfut_x1234567890abcd"}
	id, err := c.ResolveZoneID(context.Background(), acc, "1ae45e906d380349c028ec8b6bbfb2e3")
	if err != nil {
		t.Fatalf("32 位 hex 应直接返回: %v", err)
	}
	if id != "1ae45e906d380349c028ec8b6bbfb2e3" {
		t.Errorf("返回值错误: %s", id)
	}
}

func TestResolveZoneIDNotFound(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"success":true,"result":[]}`))
	})
	acc := accounts.Account{Name: "某账户", Token: "cfut_x1234567890abcd"}
	_, err := c.ResolveZoneID(context.Background(), acc, "missing.com")
	if err == nil {
		t.Fatal("找不到域名应报错")
	}
	if !strings.Contains(err.Error(), "找不到域名") {
		t.Errorf("错误信息不符: %v", err)
	}
}

func TestIsZoneID(t *testing.T) {
	if !isZoneID("1ae45e906d380349c028ec8b6bbfb2e3") {
		t.Error("合法 zone_id 应被识别")
	}
	for _, bad := range []string{"", "short", "ZZZZ5e906d380349c028ec8b6bbfb2e3", "1ae45e906d380349c028ec8b6bbfb2e"} {
		if isZoneID(bad) {
			t.Errorf("非法值 %q 不应被识别为 zone_id", bad)
		}
	}
}

// asError 是 errors.As 的简化包装，避免测试中反复引入 errors 包。
func asError(err error, target **Error) bool {
	if e, ok := err.(*Error); ok {
		*target = e
		return true
	}
	return false
}

// TestDoIsRateLimited 验证真实客户端的出站请求确实受限流器约束。
//
// 单元测试只验证了限流器本身；这里确认 Do 真的调用了它。
// 若哪天有人把 limiter.wait 删掉，这条会失败。
func TestDoIsRateLimited(t *testing.T) {
	var calls int32
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		_, _ = w.Write([]byte(`{"success":true,"result":[],"result_info":{"total_count":0}}`))
	})
	// 用很小的桶与很低速率，让等待可观测
	c.limiter = newRateLimiter(5, 2, 10)

	ctx := context.Background()
	start := time.Now()

	// 连发 5 次：前 2 次走突发，后 3 次各约 200ms
	for i := 0; i < 5; i++ {
		if _, _, err := c.Do(ctx, testAccount, Request{Method: "GET", Path: "/zones"}); err != nil {
			t.Fatalf("第 %d 次请求失败: %v", i+1, err)
		}
	}
	elapsed := time.Since(start)

	if got := atomic.LoadInt32(&calls); got != 5 {
		t.Fatalf("应发出 5 次请求，实际 %d", got)
	}
	// 5 次 @5/秒，突发 2 → 至少需等 3 个令牌 ≈ 600ms
	if elapsed < 400*time.Millisecond {
		t.Fatalf("请求应被限速拖慢，实际只用了 %v（说明限流没生效）", elapsed)
	}
}

// TestDo429ThrottlesClient 验证 429 会让全局速率下降。
func TestDo429ThrottlesClient(t *testing.T) {
	var attempts int32
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		n := atomic.AddInt32(&attempts, 1)
		if n == 1 {
			// 第一次返回 429，触发降速
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"success":false,"errors":[{"code":10000,"message":"rate limited"}]}`))
			return
		}
		_, _ = w.Write([]byte(`{"success":true,"result":[],"result_info":{"total_count":0}}`))
	})

	before, _ := c.limiter.stats()
	_, _, err := c.Do(context.Background(), testAccount, Request{Method: "GET", Path: "/zones"})
	if err != nil {
		t.Fatalf("重试后应成功: %v", err)
	}

	after, _ := c.limiter.stats()
	if after >= before {
		t.Fatalf("收到 429 后速率应下降，从 %v 变成 %v", before, after)
	}
}
