package cfapi

import (
	"context"
	"sync"
	"time"
)

// 全局限流：控制对 Cloudflare API 的总请求速率。
//
// 为什么需要：账户数量增长后，几个地方会集中打请求
// （页面加载的账户摘要、后台巡检、批量拉取身份），
// 每个账户 4 次调用，6 个账户就是 24 次。Cloudflare 官方限制约为
// 每 5 分钟 1200 次（≈4 次/秒），一旦超限会返回 429 并可能临时封禁。
//
// 因此把限流放在**客户端内部**而不是各个调用点：
// 任何新增的调用路径都会自动受控，不必每个功能自己记得限速。
//
// 采用令牌桶（token bucket）而非固定间隔延时：
//   - 固定间隔会让偶发的单次请求也必须等满一个周期，交互变迟钝；
//   - 令牌桶允许在配额内突发（例如打开页面时立刻发出 3 个请求），
//     又不会在长时间内超过平均速率。
//
// 另外限制并发在飞数：即便速率合规，瞬间并发过多也会让对端看到尖峰。

// 限流参数。
//
// 取值依据：Cloudflare 的公开限制约为 1200 请求/5 分钟，
// 折算 4 次/秒。这里取 3 次/秒，留出 25% 余量给
// 浏览器直连、其他工具共用同一个 token 等本程序之外的流量。
const (
	// rateLimitPerSecond 是平均每秒允许的请求数
	rateLimitPerSecond = 3.0
	// rateLimitBurst 是允许的瞬时突发量。取 5 是为了让
	// 「打开一个账户的面板」这类需要连续 4 次调用的操作能立即开始，
	// 而不必排队等 1 秒以上。
	rateLimitBurst = 5
	// maxConcurrent 是同时在飞的请求上限。速率合规时并发通常打不到这个数，
	// 它主要用于兜底：防止某个慢请求堆积时并发无限增长。
	maxConcurrent = 3
)

// rateLimiter 是令牌桶 + 并发信号量的组合限流器。
type rateLimiter struct {
	mu     sync.Mutex
	tokens float64
	last   time.Time
	// refillPerSec 每秒补充的令牌数
	refillPerSec float64
	burst        float64

	// sem 限制同时在飞的请求数
	sem chan struct{}

	// now 便于测试替换时钟
	now func() time.Time
}

func newRateLimiter(perSec float64, burst int, concurrent int) *rateLimiter {
	if perSec <= 0 {
		perSec = rateLimitPerSecond
	}
	if burst <= 0 {
		burst = rateLimitBurst
	}
	if concurrent <= 0 {
		concurrent = maxConcurrent
	}
	return &rateLimiter{
		tokens:       float64(burst), // 启动时给满桶，避免第一次调用就等
		last:         time.Now(),
		refillPerSec: perSec,
		burst:        float64(burst),
		sem:          make(chan struct{}, concurrent),
		now:          time.Now,
	}
}

// wait 阻塞直到可以发起一次请求。遵守 ctx 取消。
//
// 两步顺序很重要：先拿令牌（控制速率），再抢并发槽。
// 反过来的话，槽位会被等待中的请求长期占用，降低吞吐。
func (l *rateLimiter) wait(ctx context.Context) error {
	if err := l.takeToken(ctx); err != nil {
		return err
	}

	select {
	case l.sem <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// release 归还并发槽。必须与 wait 配对，放在 defer 里。
func (l *rateLimiter) release() {
	select {
	case <-l.sem:
	default:
	}
}

// takeToken 从桶里取一个令牌，不足时等待补充。
func (l *rateLimiter) takeToken(ctx context.Context) error {
	for {
		l.mu.Lock()
		now := l.now()
		// 按经过时间补充令牌，上限为桶容量
		elapsed := now.Sub(l.last).Seconds()
		if elapsed > 0 {
			l.tokens += elapsed * l.refillPerSec
			if l.tokens > l.burst {
				l.tokens = l.burst
			}
			l.last = now
		}

		if l.tokens >= 1 {
			l.tokens--
			l.mu.Unlock()
			return nil
		}

		// 需要等多久才有 1 个令牌
		need := time.Duration((1 - l.tokens) / l.refillPerSec * float64(time.Second))
		l.mu.Unlock()

		// 至少等 1ms，避免浮点误差导致忙等
		if need < time.Millisecond {
			need = time.Millisecond
		}

		select {
		case <-time.After(need):
			// 回来后重新计算，期间可能被别的协程抢先
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// throttle 在收到 429 后主动降低速率。
//
// 为什么不只是「等一会儿再重试」：429 说明我们的估算已经超出对端能接受的程度，
// 若仍按原速继续，重试后往往很快又撞上限，形成反复触发。
// 这里按比例收敛并清空桶内令牌，让后续请求自然放缓；
// 速率只降不升（除非重启），因为一次被封号的代价远高于慢一点。
func (l *rateLimiter) throttle() {
	l.mu.Lock()
	defer l.mu.Unlock()

	// 每次收到 429 就把速率打八折，最低降到 0.5/秒
	l.refillPerSec *= 0.8
	if l.refillPerSec < 0.5 {
		l.refillPerSec = 0.5
	}
	// 清空已有令牌，避免紧接着又突发一串
	l.tokens = 0
	l.last = l.now()
}

// stats 返回当前速率与在飞数，便于诊断与测试。
func (l *rateLimiter) stats() (perSec float64, inflight int) {
	l.mu.Lock()
	perSec = l.refillPerSec
	l.mu.Unlock()
	return perSec, len(l.sem)
}

// snapshot 返回当前可用的令牌数，仅用于测试与诊断。
func (l *rateLimiter) snapshot() (tokens float64, inflight int) {
	l.mu.Lock()
	tokens = l.tokens
	l.mu.Unlock()
	return tokens, len(l.sem)
}
