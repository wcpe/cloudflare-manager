import { useState } from 'react'
import {
  AlertTriangleIcon,
  CalendarCheckIcon,
  ChevronDownIcon,
  ChevronRightIcon,
  ClockIcon,
  HistoryIcon,
  RefreshCwIcon,
  ShieldAlertIcon,
  ShieldCheckIcon,
} from 'lucide-react'
import { api } from '@/api'
import { notifier } from '@/components/NotificationCenter'
import { useAsyncData } from '@/lib/useAsyncData'
import { Alert, AlertDescription, AlertTitle } from '@/components/ui/alert'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '@/components/ui/card'
import { Skeleton } from '@/components/ui/skeleton'
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '@/components/ui/table'

// 首页：全账户举报通告。
//
// 目的就一个——打开就能知道「我管的账户最近有没有被投诉」。
// 因此这里不做任何账户选择，直接跨账户汇总，把最需要关注的排在最前。
//
// 数据来自服务端持久化快照，不打 Cloudflare：
// 打开页面是高频操作，每次实时拉所有账户会很快触发限流。
// 新鲜度由「每 N 分钟自动巡检 + 上次巡检时间」如实告知。
//
// ---- 为什么要分层 ----
//
// 真实数据里最老的举报接近 100 天，绝大多数在 30 天以外。
// 若平铺全部，首页第一屏全是几个月前的旧账，
// 真正需要关注的近期投诉反而被淹没。
//
// 所以按举报时间分三档：
//   30 天内   默认展开 —— 这才是「最近发生了什么」
//   30-90 天  默认折叠 —— 持续观察中的
//   90 天以上 默认折叠且只给计数 —— 历史旧账

function relativeTime(value) {
  if (!value) return '从未'
  const t = new Date(value).getTime()
  if (Number.isNaN(t)) return value
  const diff = Date.now() - t
  if (diff < 0) return '刚刚'
  const sec = Math.floor(diff / 1000)
  if (sec < 60) return `${sec} 秒前`
  const min = Math.floor(sec / 60)
  if (min < 60) return `${min} 分钟前`
  const hour = Math.floor(min / 60)
  if (hour < 24) return `${hour} 小时前`
  return `${Math.floor(hour / 24)} 天前`
}

// formatAge 把「多少天前」转成好读的说法。
//
// 表格里用天数而不是绝对日期：判断「这条有多旧」时，
// 「44 天前」比「2026-10-12」快得多。
function formatAge(days) {
  if (days == null || days < 0) return '时间未知'
  if (days === 0) return '今天'
  if (days === 1) return '昨天'
  return `${days} 天前`
}

function formatTime(value) {
  if (!value) return '—'
  const d = new Date(value)
  if (Number.isNaN(d.getTime())) return value
  return d.toLocaleDateString('zh-CN')
}

function statusVariant(status) {
  if (status === 'accepted') return 'destructive'
  if (status === 'denied') return 'secondary'
  return 'outline'
}

export function NotificationsPage({ onUnauthorized, onPickAccount }) {
  const [reloadKey, setReloadKey] = useState(0)
  const [inspecting, setInspecting] = useState(false)
  // 折叠层的展开状态。历史层默认收起，展开时才去拉明细
  const [openWatching, setOpenWatching] = useState(false)
  const [openArchive, setOpenArchive] = useState(false)
  const [archiveItems, setArchiveItems] = useState(null)

  const feed = useAsyncData(() => api.abuseFeed(), [reloadKey], {
    onUnauthorized,
    cacheKey: `abuseFeed:${reloadKey}`,
    ttl: 20_000,
  })

  const data = feed.data
  const summary = data?.summary ?? {}
  const recent = data?.recent ?? { items: [], count: 0 }
  const watching = data?.watching ?? { items: [], count: 0 }
  const archive = data?.archive ?? { items: [], count: 0 }

  async function handleInspect() {
    if (inspecting) return
    setInspecting(true)
    try {
      const res = await api.inspectNow()
      const failed = res.failed ?? 0
      if (failed > 0) {
        notifier.warning(
          `巡检完成（${res.checked}/${res.total}）`,
          `${failed} 个账户不可达，其结果未更新`,
        )
      } else {
        notifier.success('巡检完成', `已检查 ${res.checked} 个账户`)
      }
      // 历史明细可能已变化，重新拉
      setArchiveItems(null)
      setReloadKey((n) => n + 1)
    } catch (err) {
      notifier.error('巡检失败', err.message)
    } finally {
      setInspecting(false)
    }
  }

  // 展开历史层时才去取明细，避免首屏多传几百条数据
  async function toggleArchive() {
    if (openArchive) {
      setOpenArchive(false)
      return
    }
    setOpenArchive(true)
    if (archiveItems === null) {
      try {
        const res = await api.abuseFeedAll()
        setArchiveItems(res?.archive?.items ?? [])
      } catch (err) {
        notifier.error('加载历史举报失败', err.message)
        setArchiveItems([])
      }
    }
  }

  // 巡检状态提示
  const interval = data?.intervalMinutes ?? 15
  const inspectHint = data?.inspecting
    ? '巡检进行中…'
    : data?.paused
      ? '后台巡检未启动，数据不会自动更新'
      : `每 ${interval} 分钟自动巡检 · 上次 ${relativeTime(data?.lastInspectAt)}`

  return (
    <div className="min-h-0 flex-1 overflow-y-auto bg-muted/30 p-6">
      <div className="mx-auto flex max-w-5xl flex-col gap-4">
        <div className="flex flex-wrap items-start justify-between gap-3">
          <div>
            <h1 className="text-lg font-semibold tracking-tight">举报通告</h1>
            <p className="mt-0.5 flex items-center gap-1.5 text-xs text-muted-foreground">
              <ClockIcon className="size-3" />
              {inspectHint}
            </p>
          </div>
          <Button size="sm" onClick={handleInspect} disabled={inspecting || data?.inspecting}>
            <RefreshCwIcon
              className={inspecting || data?.inspecting ? 'animate-spin' : undefined}
            />
            {inspecting ? '巡检中…' : '立即巡检'}
          </Button>
        </div>

        {feed.error ? (
          <Alert variant="destructive">
            <AlertTitle>无法加载通告</AlertTitle>
            <AlertDescription>{feed.error}</AlertDescription>
          </Alert>
        ) : null}

        {feed.loading && !data ? (
          <>
            <div className="grid gap-3 sm:grid-cols-4">
              {[0, 1, 2, 3].map((i) => (
                <Skeleton key={i} className="h-20 w-full" />
              ))}
            </div>
            <Skeleton className="h-48 w-full" />
          </>
        ) : null}

        {data ? (
          <>
            <SummaryCards summary={summary} />

            {/* 最近 30 天：这是首页的主角，永远展开 */}
            <LayerCard
              title="最近 30 天"
              description="新发生的举报，需要优先确认"
              tone="recent"
              count={recent.count}
              accepted={recent.accepted}
              alwaysOpen
            >
              {recent.items.length === 0 ? (
                <EmptyRecent paused={data.paused} />
              ) : (
                <ReportTable items={recent.items} onPickAccount={onPickAccount} />
              )}
            </LayerCard>

            {/* 30-90 天：默认折叠。大多是还在审核中的存量 */}
            {watching.count > 0 ? (
              <LayerCard
                title="观察中"
                description="30 到 90 天前发生，仍未结案"
                tone="watching"
                count={watching.count}
                accepted={watching.accepted}
                open={openWatching}
                onToggle={() => setOpenWatching((v) => !v)}
              >
                <ReportTable items={watching.items} onPickAccount={onPickAccount} />
              </LayerCard>
            ) : null}

            {/* 90 天以上：默认折叠，展开才拉明细 */}
            {archive.count > 0 ? (
              <LayerCard
                title="历史旧账"
                description="90 天以前发生，仅作留档"
                tone="archive"
                count={archive.count}
                accepted={archive.accepted}
                open={openArchive}
                onToggle={toggleArchive}
              >
                {archiveItems === null ? (
                  <div className="px-3 py-4 text-xs text-muted-foreground">加载中…</div>
                ) : archiveItems.length === 0 ? (
                  <div className="px-3 py-4 text-xs text-muted-foreground">没有历史记录</div>
                ) : (
                  <ReportTable items={archiveItems} onPickAccount={onPickAccount} />
                )}
              </LayerCard>
            ) : null}
          </>
        ) : null}
      </div>
    </div>
  )
}

// EmptyRecent 是「最近 30 天没有举报」时的提示。
//
// 这个状态其实是最好的结果，要说得明确，
// 不能让人怀疑「是不是没加载出来」。
function EmptyRecent({ paused }) {
  return (
    <div className="flex flex-col items-center gap-2 px-4 py-10 text-center">
      <ShieldCheckIcon className="size-9 text-emerald-500" />
      <p className="text-sm font-medium">最近 30 天没有新举报</p>
      <p className="max-w-md text-xs text-muted-foreground">
        {paused
          ? '后台巡检未启动，这里的数据不会自动更新。点「立即巡检」可手动检查一次。'
          : '所管理的账户近期没有被投诉。后台会按周期继续巡检，出现新举报会显示在这里。'}
      </p>
    </div>
  )
}

// SummaryCards 是四个关键数字。
function SummaryCards({ summary }) {
  const newToday = summary.newToday ?? 0
  const recent30 = summary.recent30 ?? 0

  const cards = [
    {
      label: '今天发生',
      value: newToday,
      icon: CalendarCheckIcon,
      // 今天就有新举报是最该立刻知道的
      tone: newToday > 0 ? 'text-destructive' : 'text-emerald-600',
      hint: summary.today ? `${summary.today} 当天` : undefined,
    },
    {
      label: '最近 30 天',
      value: recent30,
      icon: ShieldAlertIcon,
      tone: recent30 > 0 ? 'text-amber-600' : 'text-emerald-600',
    },
    {
      label: '已认定',
      value: summary.accepted ?? 0,
      icon: AlertTriangleIcon,
      tone: (summary.accepted ?? 0) > 0 ? 'text-destructive' : 'text-foreground',
    },
    {
      label: '累计总数',
      value: summary.total ?? 0,
      icon: HistoryIcon,
      tone: 'text-muted-foreground',
    },
  ]

  return (
    <div className="grid grid-cols-2 gap-3 sm:grid-cols-4">
      {cards.map((c) => {
        const Icon = c.icon
        return (
          <Card key={c.label} size="sm">
            <CardContent className="flex items-center justify-between gap-2">
              <div className="flex min-w-0 flex-col gap-0.5">
                <span className="text-[11px] text-muted-foreground">{c.label}</span>
                <span className={`text-2xl font-semibold tabular-nums ${c.tone}`}>
                  {c.value}
                </span>
                {c.hint ? (
                  <span className="text-[10px] text-muted-foreground">{c.hint}</span>
                ) : null}
              </div>
              <Icon className="size-5 shrink-0 text-muted-foreground/60" />
            </CardContent>
          </Card>
        )
      })}
    </div>
  )
}

// LayerCard 是分层展示的容器：可折叠，标题带计数。
function LayerCard({
  title,
  description,
  tone,
  count,
  accepted,
  alwaysOpen,
  open,
  onToggle,
  children,
}) {
  // alwaysOpen 的层没有折叠按钮，直接展开
  const expanded = alwaysOpen || open

  const toneClass = {
    recent: 'border-amber-500/40',
    watching: 'border-border',
    archive: 'border-border',
  }[tone]

  return (
    <Card className={`overflow-hidden p-0 ${toneClass}`}>
      <CardHeader className="px-4 py-3">
        {alwaysOpen ? (
          <div className="flex items-center gap-2">
            <CardTitle className="text-sm">{title}</CardTitle>
            <Badge variant="outline" className="tabular-nums">
              {count}
            </Badge>
            <CardDescription className="text-xs">{description}</CardDescription>
          </div>
        ) : (
          <button
            type="button"
            className="flex w-full items-center gap-2 text-left"
            onClick={onToggle}
            aria-expanded={expanded}
          >
            {expanded ? (
              <ChevronDownIcon className="size-4 shrink-0 text-muted-foreground" />
            ) : (
              <ChevronRightIcon className="size-4 shrink-0 text-muted-foreground" />
            )}
            <CardTitle className="text-sm">{title}</CardTitle>
            <Badge variant="outline" className="tabular-nums">
              {count}
            </Badge>
            {/* 折叠时也要能看出这里面有没有「已认定」的风险 */}
            {!expanded && accepted > 0 ? (
              <Badge variant="destructive" className="tabular-nums">
                已认定 {accepted}
              </Badge>
            ) : null}
            <CardDescription className="ml-auto text-xs">{description}</CardDescription>
          </button>
        )}
      </CardHeader>
      {expanded ? <div className="border-t">{children}</div> : null}
    </Card>
  )
}

// ReportTable 列出每条举报。
//
// 排序在服务端完成（critical 优先 + 时间倒序），这里直接渲染：
// 前端再排一次会和服务端口径不一致，出问题时难判断以谁为准。
function ReportTable({ items, onPickAccount }) {
  return (
    <Table className="table-fixed">
      <TableHeader>
        <TableRow>
          <TableHead className="w-32">账户</TableHead>
          <TableHead>域名</TableHead>
          <TableHead className="w-16">类型</TableHead>
          <TableHead className="w-16">状态</TableHead>
          <TableHead className="w-20">距今</TableHead>
          <TableHead className="w-20">举报日期</TableHead>
        </TableRow>
      </TableHeader>
      <TableBody>
        {items.map((it) => (
          <TableRow key={`${it.account}:${it.reportId}`}>
            <TableCell className="max-w-32">
              <button
                type="button"
                className="block w-full truncate text-left text-xs hover:underline"
                title={it.account}
                onClick={() => onPickAccount?.(it.account)}
              >
                {it.account}
              </button>
            </TableCell>
            <TableCell className="text-xs">
              <span className="block truncate" title={it.domain}>
                {it.domain || '—'}
              </span>
            </TableCell>
            <TableCell>
              <Badge variant="secondary" className="whitespace-nowrap">
                {it.typeLabel}
              </Badge>
            </TableCell>
            <TableCell>
              <Badge variant={statusVariant(it.status)} className="whitespace-nowrap">
                {it.statusLabel}
              </Badge>
            </TableCell>
            <TableCell className="text-[11px] whitespace-nowrap text-muted-foreground">
              {formatAge(it.ageDays)}
            </TableCell>
            <TableCell className="text-[11px] whitespace-nowrap text-muted-foreground">
              {formatTime(it.created)}
            </TableCell>
          </TableRow>
        ))}
      </TableBody>
    </Table>
  )
}
