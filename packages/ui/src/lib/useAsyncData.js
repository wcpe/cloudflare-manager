import { useCallback, useEffect, useRef, useState } from 'react'
import { UnauthorizedError } from '@/api'
import {
  fetchWithCache,
  invalidate,
  peekStale,
  subscribe,
  DEFAULT_TTL,
} from '@/lib/queryCache'

// 统一的数据加载 hook，处理 loading / error / 数据三态。
//
// 传了 cacheKey 时会走共享缓存：
// - 已有未过期数据时直接显示，不闪骨架屏
// - 切换面板/账户回来时命中缓存，不会重复打 Cloudflare
// - 过期后先用旧数据渲染，再后台刷新（stale-while-revalidate）
//
// 不传 cacheKey 时退化为原来的每次挂载都请求的行为。
export function useAsyncData(loader, deps, options = {}) {
  const { onUnauthorized, cacheKey, ttl = DEFAULT_TTL } = options

  // 初始状态优先读缓存，避免切回来时闪一下骨架屏
  const [state, setState] = useState(() => {
    if (!cacheKey) return { loading: true, error: null, data: null }
    const cached = peekStale(cacheKey)
    return cached === undefined
      ? { loading: true, error: null, data: null }
      : { loading: false, error: null, data: cached }
  })

  const requestId = useRef(0)
  // 把 loader 放进 ref，这样 run 的依赖只由 deps + cacheKey 决定，
  // 调用方不必为了稳定的 loader 引用额外包 useCallback。
  const loaderRef = useRef(loader)
  loaderRef.current = loader

  const run = useCallback(
    async (opts = {}) => {
      const force = Boolean(opts?.force)
      const current = ++requestId.current

      // 无缓存或强制刷新时才进入 loading 态；有旧数据时保持显示
      setState((prev) => {
        if (prev.data === null) return { loading: true, error: null, data: null }
        return prev
      })

      try {
        let data
        if (cacheKey) {
          const result = await fetchWithCache(cacheKey, () => loaderRef.current(), {
            ttl,
            force,
          })
          data = result.data
        } else {
          data = await loaderRef.current()
        }
        if (current !== requestId.current) return
        setState({ loading: false, error: null, data })
      } catch (err) {
        if (current !== requestId.current) return
        if (err instanceof UnauthorizedError && onUnauthorized) {
          onUnauthorized()
          return
        }
        setState({ loading: false, error: err.message ?? String(err), data: null })
      }
    },
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [...deps, cacheKey, ttl],
  )

  useEffect(() => {
    run()
    return () => {
      // 组件卸载或依赖变化时让在途结果失效
      requestId.current += 1
    }
  }, [run])

  // 缓存被别处失效时（例如改了 DNS 记录后 invalidate 前缀），自动重新拉取
  useEffect(() => {
    if (!cacheKey) return undefined
    return subscribe(cacheKey, () => {
      const cached = peekStale(cacheKey)
      if (cached === undefined) {
        run({ force: true })
      } else {
        setState((prev) =>
          prev.loading ? prev : { loading: false, error: null, data: cached },
        )
      }
    })
  }, [cacheKey, run])

  const reload = useCallback(() => run({ force: true }), [run])

  return { ...state, reload }
}

// 让某个键失效。组件在写操作后调用，通知所有引用该数据的视图刷新。
export { invalidate }
