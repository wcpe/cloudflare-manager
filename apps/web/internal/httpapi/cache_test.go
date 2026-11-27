package httpapi

import (
	"errors"
	"testing"
	"time"

	"github.com/wcpe/cloudflare-manager/internal/cfapi"
)

// TestTTLCacheBasic 验证写入后能读到、过期后读不到。
func TestTTLCacheBasic(t *testing.T) {
	c := newTTLCache[int](8)

	// 未写入时应 miss
	if _, _, ok := c.get("k"); ok {
		t.Fatal("空缓存不应命中")
	}

	c.set("k", 42, nil, time.Minute)

	v, err, ok := c.get("k")
	if !ok {
		t.Fatal("刚写入的缓存应命中")
	}
	if v != 42 || err != nil {
		t.Fatalf("读到的值不对：v=%d err=%v", v, err)
	}
}

// TestTTLCacheExpiry 验证过期后再读会 miss。
func TestTTLCacheExpiry(t *testing.T) {
	c := newTTLCache[int](8)

	// 用极短 TTL，然后等它过期
	c.set("k", 1, nil, 10*time.Millisecond)
	if _, _, ok := c.get("k"); !ok {
		t.Fatal("过期前应命中")
	}

	time.Sleep(30 * time.Millisecond)

	if _, _, ok := c.get("k"); ok {
		t.Fatal("过期后不应命中")
	}
}

// TestTTLCacheCachesError 验证错误也会被缓存（避免反复打失效的 token）。
func TestTTLCacheCachesError(t *testing.T) {
	c := newTTLCache[int](8)

	wantErr := errors.New("token 无效")
	c.set("k", 0, wantErr, time.Minute)

	_, err, ok := c.get("k")
	if !ok {
		t.Fatal("带错误的缓存也应命中")
	}
	if !errors.Is(err, wantErr) {
		t.Fatalf("错误未被缓存，得到 %v", err)
	}
}

// TestTTLCacheInvalidatePrefix 验证按前缀批量失效。
func TestTTLCacheInvalidatePrefix(t *testing.T) {
	c := newTTLCache[string](16)

	c.set("A|zones", "a-zones", nil, time.Minute)
	c.set("A|tunnels", "a-tunnels", nil, time.Minute)
	c.set("B|zones", "b-zones", nil, time.Minute)

	c.invalidatePrefix("A|")

	// A 的两个都应失效
	if _, _, ok := c.get("A|zones"); ok {
		t.Error("A|zones 应已失效")
	}
	if _, _, ok := c.get("A|tunnels"); ok {
		t.Error("A|tunnels 应已失效")
	}
	// B 的必须保留
	if v, _, ok := c.get("B|zones"); !ok || v != "b-zones" {
		t.Error("B|zones 不应被误删")
	}
}

// TestTTLCacheInvalidateSingle 验证单键失效。
func TestTTLCacheInvalidateSingle(t *testing.T) {
	c := newTTLCache[int](8)

	c.set("k1", 1, nil, time.Minute)
	c.set("k2", 2, nil, time.Minute)

	c.invalidate("k1")

	if _, _, ok := c.get("k1"); ok {
		t.Error("k1 应已失效")
	}
	if _, _, ok := c.get("k2"); !ok {
		t.Error("k2 不应受影响")
	}
}

// TestTTLCacheMaxEntries 验证超限时会清理过期项，不会无界增长。
func TestTTLCacheMaxEntries(t *testing.T) {
	c := newTTLCache[int](3)

	// 先塞满，且都很快过期
	for i := 0; i < 3; i++ {
		c.set(string(rune('a'+i)), i, nil, 10*time.Millisecond)
	}
	// 等它们过期
	time.Sleep(30 * time.Millisecond)

	// 再写入时应该能清理掉旧的，腾出空间
	c.set("new", 99, nil, time.Minute)

	v, _, ok := c.get("new")
	if !ok || v != 99 {
		t.Fatal("清理过期项后应能写入新值")
	}
}

// TestCacheTTLDurations 确认各档 TTL 处于合理区间。
// 太短等于没缓存，太长会让用户改完配置看不到变化。
func TestCacheTTLDurations(t *testing.T) {
	cases := []struct {
		name string
		ttl  time.Duration
		min  time.Duration
		max  time.Duration
	}{
		{"账户信息", ttlAccountInfo, 30 * time.Second, time.Hour},
		{"域名", ttlZones, 30 * time.Second, 10 * time.Minute},
		{"Tunnel", ttlTunnels, 10 * time.Second, 2 * time.Minute},
		{"举报", ttlAbuse, 10 * time.Second, 10 * time.Minute},
	}

	for _, c := range cases {
		if c.ttl < c.min || c.ttl > c.max {
			t.Errorf("%s 的 TTL %v 超出合理区间 [%v, %v]", c.name, c.ttl, c.min, c.max)
		}
	}
}

// TestIsTransientError 验证瞬时错误与确定性错误的区分。
// 瞬时错误不缓存（应允许重试），确定性错误缓存（避免反复打）。
func TestIsTransientError(t *testing.T) {
	if isTransientError(nil) {
		t.Error("nil 不应视为瞬时错误")
	}

	// 5xx 与网络层错误是瞬时的
	if !isTransientError(&cfapi.Error{Status: 502}) {
		t.Error("502 应视为瞬时错误")
	}
	if !isTransientError(&cfapi.Error{Status: 0}) {
		t.Error("status=0（网络层）应视为瞬时错误")
	}

	// 4xx 是确定性的，不该反复重试
	if isTransientError(&cfapi.Error{Status: 403}) {
		t.Error("403 不应视为瞬时错误")
	}
	if isTransientError(&cfapi.Error{Status: 401}) {
		t.Error("401 不应视为瞬时错误")
	}
}
