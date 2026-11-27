package httpapi

import (
	"sync"
	"time"
)

// 资源数据的 TTL 分档。
//
// 依据是「这类数据多久才可能变一次」：
//   - 账户基本信息（邮箱、account_id）：几乎不变，可以放很久
//   - 域名列表：接入/移除域名是低频操作
//   - Tunnel 连接状态：会随 cloudflared 上下线变化，需要短一些
//   - 举报：Cloudflare 侧审核流程以天为单位，业务上不需要秒级刷新
//
// 取太长会让用户改完配置看不到变化，取太短则等于没缓存。
const (
	// ttlAccountInfo 账户基本信息。手工操作，几乎不变。
	ttlAccountInfo = 10 * time.Minute
	// ttlZones 域名列表。接入新域名是低频操作，2 分钟足够。
	ttlZones = 2 * time.Minute
	// ttlTunnels Tunnel 列表与连接数。连接掉线需要较快反映出来。
	ttlTunnels = 30 * time.Second
	// ttlAbuse 举报。审核流程以天计，1 分钟绰绰有余。
	ttlAbuse = 1 * time.Minute
	// ttlAnalytics 流量趋势。GraphQL 查询较慢，历史数据也不会回溯变化，
	// 5 分钟足够，且能显著减少 GraphQL 调用次数。
	ttlAnalytics = 5 * time.Minute
)

// cacheEntry 是单条缓存记录。
type cacheEntry[T any] struct {
	value     T
	expiresAt time.Time
	// err 也一并缓存：token 失效这类错误在 TTL 内重试也不会有不同结果，
	// 反复打 Cloudflare 只会浪费配额并拖慢界面。
	err error
}

// ttlCache 是带过期时间的并发安全缓存。
//
// 只做内存缓存：数据本身来自 Cloudflare，落盘没有意义，
// 进程重启后重拉一次是合理的。
type ttlCache[T any] struct {
	mu      sync.RWMutex
	entries map[string]cacheEntry[T]
	// 单次清理的最大条目数，避免长时间运行后 map 无限增长
	maxEntries int
}

func newTTLCache[T any](maxEntries int) *ttlCache[T] {
	if maxEntries <= 0 {
		maxEntries = 1024
	}
	return &ttlCache[T]{
		entries:    make(map[string]cacheEntry[T]),
		maxEntries: maxEntries,
	}
}

// get 读取未过期的缓存。命中返回 (value, err, true)。
func (c *ttlCache[T]) get(key string) (T, error, bool) {
	c.mu.RLock()
	entry, ok := c.entries[key]
	c.mu.RUnlock()
	if !ok {
		var zero T
		return zero, nil, false
	}
	if time.Now().After(entry.expiresAt) {
		// 过期就删掉，读到过期数据比没有更糟
		c.mu.Lock()
		delete(c.entries, key)
		c.mu.Unlock()
		var zero T
		return zero, nil, false
	}
	return entry.value, entry.err, true
}

// set 写入缓存。err 也一并缓存。
func (c *ttlCache[T]) set(key string, value T, err error, ttl time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()

	// 超限时先做一次轻量清理：删掉所有已过期项
	if len(c.entries) >= c.maxEntries {
		now := time.Now()
		for k, e := range c.entries {
			if now.After(e.expiresAt) {
				delete(c.entries, k)
			}
		}
		// 清理后仍然超限，说明 TTL 内条目太多，直接放弃写入避免无界增长
		if len(c.entries) >= c.maxEntries {
			return
		}
	}

	c.entries[key] = cacheEntry[T]{
		value:     value,
		expiresAt: time.Now().Add(ttl),
		err:       err,
	}
}

// invalidate 删除指定 key。
func (c *ttlCache[T]) invalidate(key string) {
	c.mu.Lock()
	delete(c.entries, key)
	c.mu.Unlock()
}

// invalidatePrefix 删除所有以 prefix 开头的 key。
// 用于「某个账户的凭据变了，清掉它名下的全部派生数据」。
func (c *ttlCache[T]) invalidatePrefix(prefix string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for k := range c.entries {
		if len(k) >= len(prefix) && k[:len(prefix)] == prefix {
			delete(c.entries, k)
		}
	}
}

// clear 清空全部缓存。
func (c *ttlCache[T]) clear() {
	c.mu.Lock()
	c.entries = make(map[string]cacheEntry[T])
	c.mu.Unlock()
}

// 各类资源的缓存实例。key 都带上账户名，便于按账户前缀整体失效。
var (
	accountInfoCache = newTTLCache[accountInfoResult](256)
	zonesCache       = newTTLCache[zonesResult](256)
	tunnelsCache     = newTTLCache[tunnelsResult](256)
	abuseCache       = newTTLCache[abuseResult](256)
	// 完整域名列表（含状态、NS 等字段），供 /api/accounts/:name/zones 使用
	zonesListCache = newTTLCache[[]map[string]any](256)
	// 域名流量趋势，供 /api/accounts/:name/analytics 使用
	analyticsCache = newTTLCache[[]analyticsPoint](256)
)

// accountInfoResult 是账户基本信息查询的缓存值。
type accountInfoResult struct {
	// Cloudflare 侧的账户名，用于解析邮箱
	Name string
}

// zonesResult 是域名列表查询的缓存值。
type zonesResult struct {
	Zones []zoneSummary
}

type zoneSummary struct {
	ID   string
	Name string
}

// tunnelsResult 是 Tunnel 列表查询的缓存值。
type tunnelsResult struct {
	Total   int
	Healthy int
	// Items 保留每条 Tunnel 的状态与连接数，供巡检告警判断掉线/恢复
	Items []tunnelAlert
}

// abuseResult 是举报查询的缓存值。
//
// Reports 保留每条举报的关键字段而不只是计数：巡检告警需要知道
// 「是不是新举报」「是哪条举报」，只有计数无法判断。
type abuseResult struct {
	Count      int
	HasPending bool
	// Reports 按 Cloudflare 返回顺序（最新在前）保存精简后的举报条目
	Reports []abuseBrief
}

// abuseBrief 是巡检与告警所需的举报最小信息集。
type abuseBrief struct {
	ID     string `json:"id"`
	Domain string `json:"domain"`
	Type   string `json:"type"`
	Status string `json:"status"`
	// Created 是举报受理时间，用于展示「多久之前」
	Created string `json:"created"`
}

// tunnelAlert 是 Tunnel 巡检结果。
type tunnelAlert struct {
	Name      string
	Status    string
	Conns     int
	Healthy   bool
	CreatedAt string
}

// invalidateAccountCaches 清掉某个账户名下的全部派生缓存。
// 在账户凭据或配置变更后调用，避免继续用旧 token 的结果。
func invalidateAccountCaches(accountName string) {
	prefix := accountName + "|"
	accountInfoCache.invalidatePrefix(prefix)
	zonesCache.invalidatePrefix(prefix)
	zonesListCache.invalidatePrefix(prefix)
	analyticsCache.invalidatePrefix(prefix)
	tunnelsCache.invalidatePrefix(prefix)
	abuseCache.invalidatePrefix(prefix)
}

// clearAllCaches 清空全部缓存。测试与登出时使用。
func clearAllCaches() {
	accountInfoCache.clear()
	zonesCache.clear()
	zonesListCache.clear()
	analyticsCache.clear()
	tunnelsCache.clear()
	abuseCache.clear()
}
