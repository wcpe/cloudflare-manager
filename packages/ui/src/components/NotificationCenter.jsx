import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import {
  AlertTriangleIcon,
  BellIcon,
  CircleCheckIcon,
  InfoIcon,
  OctagonXIcon,
  ShieldAlertIcon,
  Trash2Icon,
  WifiOffIcon,
} from 'lucide-react'
import { api } from '@/api'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import {
  Empty,
  EmptyDescription,
  EmptyHeader,
  EmptyMedia,
  EmptyTitle,
} from '@/components/ui/empty'
import { ScrollArea } from '@/components/ui/scroll-area'
import { Separator } from '@/components/ui/separator'
import { toast } from '@/components/ui/sonner'

// 通知中心：记录本次会话内发生过的两件事。
//
//   1. 操作结果 —— 你点了什么、成没成功（notifier.*）
//   2. 巡检告警 —— 系统自己发现的变化（新举报、Tunnel 掉线、账户失联）
//
// 与 toast 的分工：
//   toast 是一次性的、很容易被忽略的即时反馈
//   通知中心是可回溯的历史，用来回答「刚才到底发生了什么」
//
// 只存在内存里。这些是运行期事件而非业务数据，刷新后重来是合理的。

let seq = 0

// 全局单实例的状态。通知中心挂在页眉，但写入点散落在各个业务组件，
// 用一个模块级 store + 订阅避免引入 Context 的成本。
const store = {
  items: [],
  listeners: new Set(),
}

function emit() {
  for (const fn of store.listeners) fn()
}

function push(item) {
  seq += 1
  const entry = { ...item, id: seq, at: Date.now(), read: false }
  // 最新的放最前，最多保留 200 条避免无限增长
  store.items = [entry, ...store.items].slice(0, 200)
  emit()
  return entry
}

// notify 是写入「操作结果」通知的统一入口。
// 同时触发 toast（即时反馈）和记录到通知中心（可回溯）。
export function notify(type, message, description) {
  push({ source: 'action', type, message, description })

  // toast 的细节交给 sonner 自己处理，这里只做映射
  const fn =
    {
      success: toast.success,
      error: toast.error,
      warning: toast.warning,
      info: toast.info,
    }[type] ?? toast.info

  fn(message, description ? { description } : undefined)
}

// 供业务代码直接使用
export const notifier = {
  success: (msg, desc) => notify('success', msg, desc),
  error: (msg, desc) => notify('error', msg, desc),
  warning: (msg, desc) => notify('warning', msg, desc),
  info: (msg, desc) => notify('info', msg, desc),
}

// 巡检告警的级别映射到通知类型，复用同一套图标与配色。
const ALERT_TYPE = {
  critical: 'error',
  warning: 'warning',
  info: 'info',
}

const ALERT_POLL_MS = 60_000

// useAlerts 轮询巡检告警。
//
// 首次拉取不带 since，拿到的是留存的历史告警——只放进列表，不弹 toast，
// 因为它们可能已经是几天前的事，弹出来只会打扰。
// 之后带 since 取增量，每条都弹一次 toast，这样用户切到别的窗口也能被提醒。
function useAlerts(onUnauthorized) {
  const latestRef = useRef(0)
  // 首次拉取尚未完成时，任何拿到的告警都算「存量」，不要弹
  const primedRef = useRef(false)

  useEffect(() => {
    let cancelled = false

    async function pull() {
      try {
        const data = await api.alerts(primedRef.current ? latestRef.current : 0)
        if (cancelled) return

        const items = data?.alerts ?? []
        if (data?.latest != null) latestRef.current = Math.max(latestRef.current, data.latest)

        if (primedRef.current) {
          for (const a of items) {
            push({
              source: 'alert',
              type: ALERT_TYPE[a.level] ?? 'info',
              message: a.title,
              description: a.detail,
              account: a.account,
              kind: a.kind,
              subject: a.subject,
              level: a.level,
            })
            // 增量告警才弹 toast，且错误级才用 toast.error
            const fn =
              { error: toast.error, warning: toast.warning }[ALERT_TYPE[a.level]] ?? toast.info
            fn(a.title, a.detail ? { description: a.detail } : undefined)
          }
        } else {
          // 存量告警直接进列表，并标记为已读
          for (const a of items) {
            push({
              source: 'alert',
              type: ALERT_TYPE[a.level] ?? 'info',
              message: a.title,
              description: a.detail,
              account: a.account,
              kind: a.kind,
              subject: a.subject,
              level: a.level,
              read: true,
            })
          }
          primedRef.current = true
        }
      } catch {
        // 巡检告警是可选的增强信息，拉取失败静默重试即可，
        // 不要用 toast 打扰——真正致命的问题（会话失效）由其他请求负责提示。
      }
    }

    pull()
    const timer = setInterval(pull, ALERT_POLL_MS)
    return () => {
      cancelled = true
      clearInterval(timer)
    }
  }, [onUnauthorized])
}

// useNotifications 订阅通知列表。
function useNotifications() {
  const [, force] = useState(0)

  useEffect(() => {
    const fn = () => force((n) => n + 1)
    store.listeners.add(fn)
    return () => store.listeners.delete(fn)
  }, [])

  return store.items
}

// NotificationBell 是页眉右侧的铃铛按钮。
export function NotificationBell({ onUnauthorized }) {
  const [open, setOpen] = useState(false)
  const items = useNotifications()
  useAlerts(onUnauthorized)

  const unread = useMemo(() => items.filter((i) => !i.read).length, [items])
  // 未读里是否有需要立刻处理的，用来决定角标颜色
  const hasCritical = useMemo(
    () => items.some((i) => !i.read && (i.level === 'critical' || i.type === 'error')),
    [items],
  )

  const markAllRead = useCallback(() => {
    store.items = store.items.map((i) => ({ ...i, read: true }))
    emit()
  }, [])

  const clearAll = useCallback(() => {
    store.items = []
    emit()
  }, [])

  // 展开时自动把全部标记为已读。
  // 延迟一点，让用户先看到未读高亮再淡出。
  useEffect(() => {
    if (open && unread > 0) {
      const t = setTimeout(markAllRead, 900)
      return () => clearTimeout(t)
    }
    return undefined
  }, [open, unread, markAllRead])

  return (
    <div className="relative">
      <Button
        variant="ghost"
        size="icon-sm"
        aria-label={unread > 0 ? `通知（${unread} 条未读）` : '通知'}
        aria-expanded={open}
        onClick={() => setOpen((v) => !v)}
        className="relative"
      >
        <BellIcon />
        {unread > 0 ? (
          <span
            className={`absolute -top-0.5 -right-0.5 flex min-w-4 items-center justify-center rounded-full px-1 text-[10px] leading-4 font-medium ${
              hasCritical
                ? 'bg-destructive text-destructive-foreground'
                : 'bg-primary text-primary-foreground'
            }`}
          >
            {unread > 99 ? '99+' : unread}
          </span>
        ) : null}
      </Button>

      {open ? (
        <>
          {/* 点击外部关闭 */}
          <div className="fixed inset-0 z-40" onClick={() => setOpen(false)} />
          <div
            className="absolute top-full right-0 z-50 mt-2 flex max-h-[32rem] w-96 flex-col overflow-hidden rounded-lg border bg-popover text-popover-foreground shadow-lg"
            role="dialog"
            aria-label="通知中心"
          >
            <div className="flex items-center justify-between px-3 py-2">
              <span className="flex items-center gap-2 text-xs font-medium">
                通知
                {items.length > 0 ? (
                  <Badge variant="secondary" className="h-4 px-1.5 text-[10px]">
                    {items.length}
                  </Badge>
                ) : null}
              </span>
              {items.length > 0 ? (
                <Button
                  variant="ghost"
                  size="xs"
                  className="text-muted-foreground"
                  onClick={clearAll}
                >
                  <Trash2Icon />
                  清空
                </Button>
              ) : null}
            </div>
            <Separator />

            {items.length === 0 ? (
              <Empty className="border-0 p-6">
                <EmptyHeader>
                  <EmptyMedia variant="icon">
                    <BellIcon />
                  </EmptyMedia>
                  <EmptyTitle className="text-sm">还没有通知</EmptyTitle>
                  <EmptyDescription className="text-xs">
                    操作结果与巡检告警都会记录在这里。
                    <br />
                    有新举报、Tunnel 掉线或账户异常时会主动提醒。
                  </EmptyDescription>
                </EmptyHeader>
              </Empty>
            ) : (
              <ScrollArea className="max-h-[26rem]">
                <ul className="flex flex-col">
                  {items.map((item) => (
                    <li
                      key={item.id}
                      className={`flex gap-2 border-b border-border/50 px-3 py-2 last:border-b-0 ${
                        item.read ? '' : 'bg-accent/40'
                      }`}
                    >
                      <TypeIcon type={item.type} source={item.source} kind={item.kind} />
                      <div className="min-w-0 flex-1">
                        <div className="text-xs leading-snug">{item.message}</div>
                        {item.description ? (
                          <div className="mt-0.5 text-[11px] break-words text-muted-foreground">
                            {item.description}
                          </div>
                        ) : null}
                        <div className="mt-0.5 flex items-center gap-1.5 text-[10px] text-muted-foreground">
                          <span>{formatAgo(item.at)}</span>
                          {item.account ? (
                            <>
                              <span>·</span>
                              <span className="truncate">{item.account}</span>
                            </>
                          ) : null}
                          {item.source === 'alert' ? (
                            <>
                              <span>·</span>
                              <span className="text-primary">巡检</span>
                            </>
                          ) : null}
                        </div>
                      </div>
                    </li>
                  ))}
                </ul>
              </ScrollArea>
            )}
          </div>
        </>
      ) : null}
    </div>
  )
}

// TypeIcon 按通知类型选图标。巡检告警额外区分「举报」与「连接」两类，
// 让用户扫一眼就知道是哪类问题。
function TypeIcon({ type, source, kind }) {
  const cls = 'mt-0.5 size-3.5 shrink-0'

  if (source === 'alert') {
    if (kind?.startsWith('abuse')) {
      return <ShieldAlertIcon className={`${cls} text-destructive`} />
    }
    if (kind?.startsWith('tunnel')) {
      return <WifiOffIcon className={`${cls} text-amber-600`} />
    }
    if (kind?.startsWith('account')) {
      return <OctagonXIcon className={`${cls} text-destructive`} />
    }
  }

  switch (type) {
    case 'success':
      return <CircleCheckIcon className={`${cls} text-emerald-600`} />
    case 'error':
      return <OctagonXIcon className={`${cls} text-destructive`} />
    case 'warning':
      return <AlertTriangleIcon className={`${cls} text-amber-600`} />
    default:
      return <InfoIcon className={`${cls} text-muted-foreground`} />
  }
}

function formatAgo(ts) {
  const diff = Date.now() - ts
  const min = Math.floor(diff / 60_000)
  if (min < 1) return '刚刚'
  if (min < 60) return `${min} 分钟前`
  const hour = Math.floor(min / 60)
  if (hour < 24) return `${hour} 小时前`
  return `${Math.floor(hour / 24)} 天前`
}
