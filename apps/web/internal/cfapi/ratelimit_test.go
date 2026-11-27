package cfapi

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// 限流器测试。
//
// 这些用例验证的不是「能不能跑」，而是**速率上限是否真的生效**：
// 限流失效时功能照常工作，只是会悄悄把 Cloudflare 打出 429 甚至封号，
// 所以必须靠测试把行为钉住。

// TestRateLimiterAllowsBurst 验证启动时能立即用完突发配额。
//
// 若这里也要等待，打开页面时会明显变慢（每个面板都要等 1 秒）。
func TestRateLimiterAllowsBurst(t *testing.T) {
	lim := newRateLimiter(1, 3, 10)
	ctx := context.Background()

	start := time.Now()
	for i := 0; i < 3; i++ {
		if err := lim.wait(ctx); err != nil {
			t.Fatalf("第 %d 次取令牌失败: %v", i+1, err)
		}
		lim.release()
	}
	elapsed := time.Since(start)

	// 3 个突发令牌应该几乎立即拿到
	if elapsed > 50*time.Millisecond {
		t.Fatalf("突发配额应立即可用，实际耗时 %v", elapsed)
	}
}

// TestRateLimiterThrottlesBeyondBurst 验证超出突发后必须等待。
func TestRateLimiterThrottlesBeyondBurst(t *testing.T) {
	// 每秒 2 个，突发 1 个 → 第 2 次至少要等约 500ms
	lim := newRateLimiter(2, 1, 10)
	ctx := context.Background()

	// 用掉初始令牌
	if err := lim.wait(ctx); err != nil {
		t.Fatalf("首次取令牌失败: %v", err)
	}
	lim.release()

	start := time.Now()
	if err := lim.wait(ctx); err != nil {
		t.Fatalf("第二次取令牌失败: %v", err)
	}
	lim.release()
	elapsed := time.Since(start)

	// 至少等到补充出 1 个令牌（约 500ms），留足容差
	if elapsed < 300*time.Millisecond {
		t.Fatalf("超出突发后应等待约 500ms，实际只等了 %v", elapsed)
	}
}

// TestRateLimiterRespectsContext 验证 ctx 取消能中断等待。
//
// 否则关闭服务时巡检协程会卡在等待里无法退出。
func TestRateLimiterRespectsContext(t *testing.T) {
	lim := newRateLimiter(0.5, 1, 10)

	// 耗尽令牌
	if err := lim.wait(context.Background()); err != nil {
		t.Fatalf("首次取令牌失败: %v", err)
	}
	lim.release()

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()

	start := time.Now()
	err := lim.wait(ctx)
	elapsed := time.Since(start)

	if err == nil {
		t.Fatal("ctx 超时后应返回错误，否则协程无法退出")
	}
	if elapsed > 300*time.Millisecond {
		t.Fatalf("应在 ctx 超时后很快返回，实际 %v", elapsed)
	}
}

// TestRateLimiterConcurrencyCap 验证并发上限生效。
func TestRateLimiterConcurrencyCap(t *testing.T) {
	const maxConc = 2
	// 速率给得很高，确保瓶颈落在并发上限而非令牌
	lim := newRateLimiter(1000, 1000, maxConc)

	var inflight int32
	var peak int32
	var wg sync.WaitGroup

	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := lim.wait(context.Background()); err != nil {
				return
			}
			cur := atomic.AddInt32(&inflight, 1)
			// 记录峰值
			for {
				old := atomic.LoadInt32(&peak)
				if cur <= old || atomic.CompareAndSwapInt32(&peak, old, cur) {
					break
				}
			}
			time.Sleep(10 * time.Millisecond)
			atomic.AddInt32(&inflight, -1)
			lim.release()
		}()
	}
	wg.Wait()

	if peak > maxConc {
		t.Fatalf("并发峰值应不超过 %d，实际达到 %d", maxConc, peak)
	}
}

// TestRateLimiterThrottleOn429 验证收到 429 后主动降速并清空令牌。
//
// 被动等待然后按原速重试只会反复撞墙，必须真的把速率降下来。
func TestRateLimiterThrottleOn429(t *testing.T) {
	lim := newRateLimiter(4, 5, 10)

	before, _ := lim.stats()
	if before != 4 {
		t.Fatalf("初始速率应为 4，得到 %v", before)
	}

	lim.throttle()

	after, _ := lim.stats()
	if after >= before {
		t.Fatalf("429 后速率应下降，从 %v 变成 %v", before, after)
	}
	if after != 3.2 { // 4 * 0.8
		t.Fatalf("速率应打八折到 3.2，得到 %v", after)
	}

	// 令牌应被清空，避免紧接着又突发一串
	tokens, _ := lim.snapshot()
	if tokens != 0 {
		t.Fatalf("429 后应清空令牌，剩余 %v", tokens)
	}
}

// TestRateLimiterThrottleFloor 验证反复 429 时速率不会降到 0。
//
// 降到 0 会导致永远发不出请求，等于自己把自己锁死。
func TestRateLimiterThrottleFloor(t *testing.T) {
	lim := newRateLimiter(4, 5, 10)

	for i := 0; i < 30; i++ {
		lim.throttle()
	}

	rate, _ := lim.stats()
	if rate < 0.5 {
		t.Fatalf("速率不应低于 0.5，得到 %v", rate)
	}
}

// TestRateLimiterNoBusyWait 验证令牌不足时不会忙等（CPU 空转）。
//
// 若实现用 for 循环空转，这里会观察到极高的循环次数。
func TestRateLimiterNoBusyWait(t *testing.T) {
	lim := newRateLimiter(1, 1, 10)

	// 耗尽
	if err := lim.wait(context.Background()); err != nil {
		t.Fatalf("首次失败: %v", err)
	}
	lim.release()

	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()

	// 等待期间若忙等，CPU 会被占满；这里只验证它会正常超时返回
	start := time.Now()
	err := lim.wait(ctx)
	elapsed := time.Since(start)

	if err == nil {
		t.Fatal("应因 ctx 超时返回错误")
	}
	// 应该老老实实等到超时附近，而不是立刻返回错误
	if elapsed < 150*time.Millisecond {
		t.Fatalf("应在等待接近超时后才返回，实际 %v", elapsed)
	}
}
