import {
  ArrowDownIcon,
  ArrowUpIcon,
  ClockIcon,
  HistoryIcon,
} from 'lucide-react'
import { api } from '@/api'
import { useAsyncData } from '@/lib/useAsyncData'
import { Badge } from '@/components/ui/badge'
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card'
import { Skeleton } from '@/components/ui/skeleton'

// 快照变化对比。
//
// 回答的问题：「和上次抓取比，这个账户有什么变化」。
// 每次刷新或后台巡检都会追加一条快照，所以这里能看到域名增减、
// Tunnel 掉线、举报新增这类随时间发生的实际变化，
// 而不是只看当前值的静态快照。

// Delta 后缀：把变化量渲染成带箭头与颜色的标记。
function Delta({ value, invert = false }) {
  if (!value) return null

  // invert 用于「减少才是好事」的场景吗，当前没有这种指标，
  // 保留参数以便将来扩展（例如费用类指标）。
  const positive = value > 0
  const good = invert ? !positive : positive

  const Icon = positive ? ArrowUpIcon : ArrowDownIcon
  return (
    <span
      className={`inline-flex items-center gap-0.5 text-[11px] font-medium ${
        good ? 'text-emerald-600' : 'text-amber-600'
      }`}
    >
      <Icon className="size-3" />
      {Math.abs(value)}
    </span>
  )
}

// formatTime 把 RFC3339 转成本地可读时间。
function formatTime(v) {
  if (!v) return '—'
  const d = new Date(v)
  if (Number.isNaN(d.getTime())) return v
  return d.toLocaleString('zh-CN')
}

// formatAgo 给出相对时间，便于快速判断数据新鲜度。
function formatAgo(v) {
  if (!v) return ''
  const d = new Date(v)
  if (Number.isNaN(d.getTime())) return ''
  const min = Math.floor((Date.now() - d.getTime()) / 60_000)
  if (min < 1) return '刚刚'
  if (min < 60) return `${min} 分钟前`
  const hour = Math.floor(min / 60)
  if (hour < 24) return `${hour} 小时前`
  return `${Math.floor(hour / 24)} 天前`
}

export function SnapshotDiffCard({ account, refreshToken = 0 }) {
  const data = useAsyncData(
    () => api.snapshotHistory(account.name, { limit: 1, diff: true }),
    [account.name, refreshToken],
    { cacheKey: `snapshotDiff:${account.name}` },
  )

  if (data.loading) return <Skeleton className="h-32 w-full" />

  if (data.error) {
    return (
      <Card>
        <CardHeader>
          <CardTitle className="flex items-center gap-2 text-sm">
            <HistoryIcon className="size-4" />
            和历史对比
          </CardTitle>
        </CardHeader>
        <CardContent>
          <p className="text-xs text-muted-foreground">读取快照历史失败：{data.error}</p>
        </CardContent>
      </Card>
    )
  }

  const diff = data.data?.diff

  // 没有任何历史：新账户或刚启动服务，属于正常状态
  if (!diff) {
    return (
      <Card>
        <CardHeader>
          <CardTitle className="flex items-center gap-2 text-sm">
            <HistoryIcon className="size-4" />
            和历史对比
          </CardTitle>
        </CardHeader>
        <CardContent>
          <p className="text-xs text-muted-foreground">
            还没有快照记录。点「刷新」抓取一次后，之后的每次刷新都会留下记录，用于对比变化。
          </p>
        </CardContent>
      </Card>
    )
  }

  // 只有一份快照：还没有可对比的基线
  if (!diff.hasPrevious) {
    return (
      <Card>
        <CardHeader>
          <CardTitle className="flex items-center gap-2 text-sm">
            <HistoryIcon className="size-4" />
            和历史对比
          </CardTitle>
        </CardHeader>
        <CardContent className="flex flex-col gap-1">
          <p className="text-xs text-muted-foreground">
            已有 1 份快照（{formatTime(diff.currentAt)}）。
            再刷新一次就能看到变化了。
          </p>
        </CardContent>
      </Card>
    )
  }

  const rows = [
    { label: '域名', value: diff.zoneCount, delta: diff.zoneCountDelta },
    { label: 'Tunnel', value: diff.tunnelCount, delta: diff.tunnelDelta },
    { label: 'Tunnel 正常', value: diff.healthyTunnels, delta: diff.healthyDelta },
    { label: '举报', value: diff.abuseCount, delta: diff.abuseDelta },
  ]

  const noChange = rows.every((r) => !r.delta)

  return (
    <Card>
      <CardHeader>
        <CardTitle className="flex items-center gap-2 text-sm">
          <HistoryIcon className="size-4" />
          和历史对比
          {noChange ? (
            <Badge variant="secondary" className="h-4 px-1.5 text-[10px]">
              无变化
            </Badge>
          ) : (
            <Badge variant="outline" className="h-4 px-1.5 text-[10px]">
              有变化
            </Badge>
          )}
        </CardTitle>
      </CardHeader>

      <CardContent className="flex flex-col gap-3">
        <div className="flex items-center gap-1.5 text-[11px] text-muted-foreground">
          <ClockIcon className="size-3" />
          对比 {formatAgo(diff.currentAt)} 与 {formatAgo(diff.previousAt)}
        </div>

        <div className="grid gap-2 sm:grid-cols-4">
          {rows.map((r) => (
            <div key={r.label} className="rounded-md border p-2">
              <div className="text-[11px] text-muted-foreground">{r.label}</div>
              <div className="flex items-baseline gap-1.5">
                <span className="text-sm font-medium">{r.value ?? '—'}</span>
                <Delta value={r.delta} />
              </div>
            </div>
          ))}
        </div>

        {/* 可达性翻转是最重要的信号，单独突出 */}
        {diff.reachableFlip ? (
          <div
            className={`rounded-md px-2 py-1.5 text-xs ${
              diff.reachable
                ? 'bg-emerald-500/10 text-emerald-700 dark:text-emerald-400'
                : 'bg-destructive/10 text-destructive'
            }`}
          >
            账户可用状态变化：{diff.reachable ? '已恢复可用' : '变为不可用'}
          </div>
        ) : null}

        {/* 具体哪个域名增删，比单纯的数量变化更有用 */}
        {diff.addedZones?.length ? (
          <div className="flex flex-wrap items-center gap-1 text-xs">
            <ArrowUpIcon className="size-3 text-emerald-600" />
            <span className="text-muted-foreground">新增域名：</span>
            {diff.addedZones.map((z) => (
              <Badge key={z} variant="secondary" className="h-4 px-1.5 text-[10px]">
                {z}
              </Badge>
            ))}
          </div>
        ) : null}

        {diff.removedZones?.length ? (
          <div className="flex flex-wrap items-center gap-1 text-xs">
            <ArrowDownIcon className="size-3 text-amber-600" />
            <span className="text-muted-foreground">移除域名：</span>
            {diff.removedZones.map((z) => (
              <Badge key={z} variant="outline" className="h-4 px-1.5 text-[10px]">
                {z}
              </Badge>
            ))}
          </div>
        ) : null}
      </CardContent>
    </Card>
  )
}

// SnapshotHistoryList 展示某账户的快照时间线。
export function SnapshotHistoryList({ account, limit = 20, refreshToken = 0 }) {
  const data = useAsyncData(
    () => api.snapshotHistory(account.name, { limit }),
    [account.name, limit, refreshToken],
    { cacheKey: `snapshotHistory:${account.name}:${limit}` },
  )

  if (data.loading) return <Skeleton className="h-40 w-full" />

  if (data.error) {
    return <p className="text-xs text-muted-foreground">读取历史失败：{data.error}</p>
  }

  const list = data.data?.history ?? []

  if (list.length === 0) {
    return (
      <p className="text-xs text-muted-foreground">
        还没有快照记录。每次刷新都会追加一条。
      </p>
    )
  }

  const triggerLabel = {
    manual: '手动刷新',
    auto: '后台巡检',
    initial: '首次抓取',
  }

  return (
    <div className="flex flex-col gap-1">
      {list.map((h) => (
        <div
          key={h.id}
          className="flex items-center justify-between gap-2 rounded border px-2 py-1 text-xs"
        >
          <span className="flex items-center gap-1.5">
            <span className="font-mono text-[11px]">{formatTime(h.fetchedAt)}</span>
            <Badge variant="outline" className="h-4 px-1.5 text-[10px]">
              {triggerLabel[h.trigger] ?? h.trigger}
            </Badge>
            {!h.ok ? (
              <Badge variant="destructive" className="h-4 px-1.5 text-[10px]">
                不完整
              </Badge>
            ) : null}
          </span>
          <span className="text-muted-foreground">{formatAgo(h.fetchedAt)}</span>
        </div>
      ))}
    </div>
  )
}
