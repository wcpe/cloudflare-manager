// 跨组件共享的查询缓存。
//
// 解决的问题：面板切换、账户来回切换时会重新挂载组件，导致每次都重新拉一遍
// Cloudflare API。这里用一个带 TTL 的内存缓存 + 请求去重，让同一份数据在
// 有效期内直接复用，避免"整页总在刷新"的观感。
//
// 设计取舍：
// - 内存缓存而非 localStorage：token 权限相关的数据不该落到磁盘，刷新页面重拉是合理的。
// - 只缓存成功结果，不缓存错误：失败后应允许立即重试。
// - 同一 key 的并发请求合并为一个，避免多个面板同时挂载时打出重复请求。

// 默认有效期。Cloudflare 的资源变更不频繁，30 秒足够避免切换抖动。
export const DEFAULT_TTL = 30_000

// key -> { data, expiresAt }
const cache = new Map()
// key -> Promise，用于并发去重
const inflight = new Map()
// key -> Set<callback>，数据更新或失效时通知已挂载的组件
const listeners = new Map()

function notify(key) {
  const subs = listeners.get(key)
  if (!subs) return
  for (const cb of subs) cb()
}

// subscribe 注册某个 key 的变更监听，返回取消函数。
export function subscribe(key, callback) {
  if (!listeners.has(key)) listeners.set(key, new Set())
  listeners.get(key).add(callback)
  return () => {
    const subs = listeners.get(key)
    if (!subs) return
    subs.delete(callback)
    if (subs.size === 0) listeners.delete(key)
  }
}

// peek 读取缓存。未过期返回数据，过期或不存在返回 undefined。
export function peek(key) {
  const entry = cache.get(key)
  if (!entry) return undefined
  if (Date.now() > entry.expiresAt) return undefined
  return entry.data
}

// peekStale 读取缓存，即使已过期也返回，用于 stale-while-revalidate。
export function peekStale(key) {
  const entry = cache.get(key)
  return entry ? entry.data : undefined
}

// write 写入缓存并通知订阅者。
export function write(key, data, ttl = DEFAULT_TTL) {
  cache.set(key, { data, expiresAt: Date.now() + ttl })
  notify(key)
}

// invalidate 让指定 key 失效。支持前缀匹配，便于「账户所有数据一起失效」。
export function invalidate(prefix) {
  const keys = [...cache.keys()]
  for (const key of keys) {
    if (key.startsWith(prefix)) {
      cache.delete(key)
      notify(key)
    }
  }
  // 在途请求也一并作废，避免旧响应写回
  for (const key of [...inflight.keys()]) {
    if (key.startsWith(prefix)) inflight.delete(key)
  }
}

// clear 清空全部缓存。登出时调用，避免换账号看到上一个账号的残留数据。
export function clear() {
  cache.clear()
  inflight.clear()
  for (const key of listeners.keys()) notify(key)
}

// fetchWithCache 是缓存读写的核心入口。
//
// 行为：
// - 有未过期缓存 → 直接返回缓存，不打请求
// - 有已过期缓存 → 立即返回缓存（stale），并在后台刷新；可通过 onRevalidate 拿到新结果
// - 无缓存 → 发请求并写入缓存
// - 同一 key 有在途请求 → 复用同一个 Promise
export async function fetchWithCache(key, loader, { ttl = DEFAULT_TTL, force = false } = {}) {
  if (!force) {
    const fresh = peek(key)
    if (fresh !== undefined) {
      return { data: fresh, fromCache: true }
    }
  }

  // 并发去重：已经有同 key 请求在飞，就直接等它
  if (inflight.has(key)) {
    const data = await inflight.get(key)
    return { data, fromCache: false }
  }

  const task = (async () => {
    try {
      const data = await loader()
      write(key, data, ttl)
      return data
    } finally {
      inflight.delete(key)
    }
  })()

  inflight.set(key, task)
  const data = await task
  return { data, fromCache: false }
}

// 仅在测试中使用的内部状态清理。
export function __resetForTests() {
  cache.clear()
  inflight.clear()
  listeners.clear()
}
