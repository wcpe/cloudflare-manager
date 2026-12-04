import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import {
  AlertTriangleIcon,
  GlobeIcon,
  Loader2Icon,
  NetworkIcon,
  SearchIcon,
} from 'lucide-react'
import { api } from '@/api'
import { Badge } from '@/components/ui/badge'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'
import { Input } from '@/components/ui/input'

// 跨账户全局搜索。
//
// 用 Cmd/Ctrl+K 唤起，输入后防抖 300ms 再请求，避免每敲一个字就打服务端。
// 结果分三类：域名 / DNS 记录 / Tunnel，点击可跳到对应账户与面板。
// 共享空数组常量，避免 `?? []` 每次渲染产生新引用导致 useMemo 失效。
const EMPTY_LIST = []

export function GlobalSearch({ open, onOpenChange, accounts, onPick }) {
  const [query, setQuery] = useState('')
  const [results, setResults] = useState(null)
  const [loading, setLoading] = useState(false)
  const [error, setError] = useState('')
  const [activeIndex, setActiveIndex] = useState(0)
  // 防抖计时器，避免快速输入时连发请求
  const timer = useRef(null)
  const listRef = useRef(null)

  // 打开时重置
  useEffect(() => {
    if (open) {
      setQuery('')
      setResults(null)
      setError('')
      setActiveIndex(0)
    }
  }, [open])

  const doSearch = useCallback(async (q) => {
    if (q.trim().length < 2) {
      setResults(null)
      setLoading(false)
      return
    }
    setLoading(true)
    setError('')
    try {
      const res = await api.globalSearch(q.trim())
      setResults(res)
      setActiveIndex(0)
    } catch (err) {
      setError(err?.message ?? '搜索失败')
      setResults(null)
    } finally {
      setLoading(false)
    }
  }, [])

  // 输入防抖
  useEffect(() => {
    if (timer.current) clearTimeout(timer.current)
    if (!open) return undefined
    timer.current = setTimeout(() => doSearch(query), 300)
    return () => {
      if (timer.current) clearTimeout(timer.current)
    }
  }, [query, open, doSearch])

  const list = results?.results ?? EMPTY_LIST

  // 按 kind 分组，便于阅读
  const grouped = useMemo(() => {
    const g = { zone: [], dns: [], tunnel: [] }
    for (const r of list) {
      if (g[r.kind]) g[r.kind].push(r)
    }
    return g
  }, [list])

  const flat = useMemo(() => [...grouped.zone, ...grouped.dns, ...grouped.tunnel], [grouped])

  // 键盘导航：上下选择 + 回车跳转
  function handleKeyDown(e) {
    if (e.key === 'ArrowDown') {
      e.preventDefault()
      setActiveIndex((i) => Math.min(i + 1, flat.length - 1))
    } else if (e.key === 'ArrowUp') {
      e.preventDefault()
      setActiveIndex((i) => Math.max(i - 1, 0))
    } else if (e.key === 'Enter') {
      e.preventDefault()
      if (flat[activeIndex]) {
        onPick?.(flat[activeIndex])
        onOpenChange(false)
      }
    }
  }

  // 让选中项滚进视野
  useEffect(() => {
    const el = listRef.current?.querySelector(`[data-index="${activeIndex}"]`)
    el?.scrollIntoView({ block: 'nearest' })
  }, [activeIndex])

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="top-24 max-w-2xl translate-y-0 p-0" showCloseButton={false}>
        <DialogHeader className="sr-only">
          <DialogTitle>全局搜索</DialogTitle>
          <DialogDescription>跨全部账户搜索域名、DNS 记录与 Tunnel</DialogDescription>
        </DialogHeader>

        <div className="flex items-center gap-2 border-b px-3 py-2">
          <SearchIcon className="size-4 shrink-0 text-muted-foreground" />
          <Input
            autoFocus
            value={query}
            onChange={(e) => setQuery(e.target.value)}
            onKeyDown={handleKeyDown}
            placeholder="搜索域名、DNS 记录、Tunnel（至少 2 个字符）"
            className="h-8 border-0 bg-transparent shadow-none focus-visible:ring-0"
          />
          {loading ? (
            <Loader2Icon className="size-4 shrink-0 animate-spin text-muted-foreground" />
          ) : null}
          <kbd className="shrink-0 rounded border px-1.5 py-0.5 text-[10px] text-muted-foreground">
            ESC
          </kbd>
        </div>

        <div ref={listRef} className="max-h-96 overflow-y-auto">
          {error ? (
            <div className="px-3 py-6 text-center text-xs text-destructive">{error}</div>
          ) : null}

          {!error && query.trim().length < 2 ? (
            <div className="px-3 py-6 text-center text-xs text-muted-foreground">
              输入至少 2 个字符开始搜索
              <div className="mt-2 flex justify-center gap-2 text-[10px]">
                {accounts.slice(0, 4).map((a) => (
                  <Badge key={a.name} variant="outline" className="text-[10px]">
                    {a.name}
                  </Badge>
                ))}
                {accounts.length > 4 ? (
                  <span className="text-muted-foreground">等 {accounts.length} 个账户</span>
                ) : null}
              </div>
            </div>
          ) : null}

          {!error && results && flat.length === 0 && !loading ? (
            <div className="px-3 py-6 text-center text-xs text-muted-foreground">
              没有找到与「{query}」匹配的域名、DNS 记录或 Tunnel
            </div>
          ) : null}

          {!error && flat.length > 0 ? (
            <ul className="py-1">
              {['zone', 'dns', 'tunnel'].map((kind) => {
                const items = grouped[kind]
                if (items.length === 0) return null
                return (
                  <li key={kind}>
                    <div className="px-3 py-1 text-[10px] font-medium tracking-wide text-muted-foreground uppercase">
                      {kind === 'zone' ? '域名' : kind === 'dns' ? 'DNS 记录' : 'Tunnel'}（
                      {items.length}）
                    </div>
                    <ul>
                      {items.map((r) => {
                        const globalIndex = flat.indexOf(r)
                        const selected = globalIndex === activeIndex
                        return (
                          <li
                            key={`${r.kind}-${r.account}-${r.name}-${r.recordId ?? r.tunnelId ?? ''}`}
                          >
                            <button
                              type="button"
                              data-index={globalIndex}
                              onMouseEnter={() => setActiveIndex(globalIndex)}
                              onClick={() => {
                                onPick?.(r)
                                onOpenChange(false)
                              }}
                              className={`flex w-full items-center gap-2 px-3 py-1.5 text-left text-xs transition-colors ${
                                selected ? 'bg-accent' : 'hover:bg-accent/50'
                              }`}
                            >
                              <KindIcon kind={r.kind} />
                              <span className="min-w-0 flex-1">
                                <span className="block truncate font-mono">{r.name}</span>
                                <span className="block truncate text-[10px] text-muted-foreground">
                                  {r.detail}
                                </span>
                              </span>
                              <Badge variant="outline" className="shrink-0 text-[10px]">
                                {r.account}
                              </Badge>
                            </button>
                          </li>
                        )
                      })}
                    </ul>
                  </li>
                )
              })}
            </ul>
          ) : null}

          {results?.truncated ? (
            <div className="px-3 py-2 text-center text-[10px] text-amber-600">
              结果过多，仅显示前 {results.total} 条，请补充更精确的搜索词
            </div>
          ) : null}

          {results?.errors?.length > 0 ? (
            <div className="border-t px-3 py-2 text-[10px] text-destructive">
              {results.errors.length} 个账户搜索失败：{results.errors[0]}
            </div>
          ) : null}
        </div>

        <div className="flex items-center gap-3 border-t px-3 py-1.5 text-[10px] text-muted-foreground">
          <span>↑↓ 选择</span>
          <span>Enter 打开</span>
          <span>Esc 关闭</span>
          {results ? <span className="ml-auto">共 {results.total} 条结果</span> : null}
        </div>
      </DialogContent>
    </Dialog>
  )
}

function KindIcon({ kind }) {
  const cls = 'size-3.5 shrink-0 text-muted-foreground'
  if (kind === 'zone') return <GlobeIcon className={cls} />
  if (kind === 'dns') return <AlertTriangleIcon className={cls} />
  return <NetworkIcon className={cls} />
}
