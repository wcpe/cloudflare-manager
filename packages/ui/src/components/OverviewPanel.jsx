import { api } from '@/api'
import { useAsyncData } from '@/lib/useAsyncData'
import { SnapshotDiffCard } from '@/components/SnapshotDiffCard'
import { Badge } from '@/components/ui/badge'
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '@/components/ui/card'
import { Alert, AlertDescription, AlertTitle } from '@/components/ui/alert'
import { Skeleton } from '@/components/ui/skeleton'
import { Separator } from '@/components/ui/separator'
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '@/components/ui/table'

// 概览：一次性汇总域名数、Tunnel 数与举报数，并列出域名明细。
// 三个请求并行发出，任一失败不影响其他卡片的展示。
export function OverviewPanel({ account, onUnauthorized, refreshToken = 0 }) {
  const accountName = account.name

  const summary = useAsyncData(
    async () => {
      const [zones, tunnels, abuse] = await Promise.allSettled([
        api.zones(accountName),
        api.tunnels(accountName),
        api.abuseReports(accountName),
      ])
      return { zones, tunnels, abuse }
    },
    [accountName, refreshToken],
    { onUnauthorized, cacheKey: `overview:${accountName}` },
  )

  if (summary.loading) {
    return (
      <div className="grid gap-4 sm:grid-cols-3">
        {[0, 1, 2].map((i) => (
          <Skeleton key={i} className="h-24 w-full" />
        ))}
      </div>
    )
  }

  if (summary.error) {
    return (
      <Alert variant="destructive">
        <AlertTitle>加载概览失败</AlertTitle>
        <AlertDescription>{summary.error}</AlertDescription>
      </Alert>
    )
  }

  const { zones, tunnels, abuse } = summary.data

  return (
    <div className="flex flex-col gap-4">
      <div className="grid gap-4 sm:grid-cols-3">
        <StatCard
          title="域名"
          result={zones}
          render={(data) => data.zones?.length ?? 0}
          detail={(data) => (data.zones ?? []).map((z) => z.name).join('、') || '无'}
        />
        <StatCard
          title="Tunnel"
          result={tunnels}
          render={(data) => data.tunnels?.length ?? 0}
          detail={(data) => {
            const list = data.tunnels ?? []
            if (list.length === 0) return '无'
            const healthy = list.filter((t) => t.status === 'healthy').length
            return `${healthy} 个正常`
          }}
        />
        <StatCard
          title="滥用举报"
          result={abuse}
          render={(data) => (data.empty ? 0 : (data.reports?.length ?? 0))}
          detail={() => '仅统计针对本账户的举报'}
        />
      </div>

      {/* 和上一次抓取比，这个账户发生了什么变化 */}
      <SnapshotDiffCard account={account} refreshToken={refreshToken} />

      <Card>
        <CardHeader>
          <CardTitle>域名列表</CardTitle>
          <CardDescription>该账户下接入的全部域名及其状态</CardDescription>
        </CardHeader>
        <Separator />
        <CardContent className="pt-4">
          <ZoneTable result={zones} />
        </CardContent>
      </Card>

      <Card>
        <CardHeader>
          <CardTitle>账户信息</CardTitle>
        </CardHeader>
        <Separator />
        <CardContent className="pt-4">
          <dl className="grid gap-4 sm:grid-cols-2">
            <Field label="名称" value={account.name} />
            <Field label="account_id" value={account.accountId || '（未配置）'} mono />
            <Field
              label="token 类型"
              value={account.kind === 'cfat' ? '账户级（cfat）' : '用户级（cfut）'}
            />
            <Field label="token" value={account.tokenMasked} mono />
            {account.note ? (
              <div className="sm:col-span-2">
                <Field label="备注" value={account.note} />
              </div>
            ) : null}
          </dl>
        </CardContent>
      </Card>
    </div>
  )
}

// ZoneTable 展示域名明细。
function ZoneTable({ result }) {
  if (result.status === 'rejected') {
    return (
      <p className="text-xs text-destructive">
        {result.reason?.message ?? '加载域名失败'}
      </p>
    )
  }

  const list = result.value?.zones ?? []
  if (list.length === 0) {
    return (
      <p className="text-xs text-muted-foreground">
        该账户尚未接入任何域名，或 token 缺少 Zone: Read 权限。
      </p>
    )
  }

  return (
    <div className="rounded-lg border">
      <Table>
        <TableHeader>
          <TableRow>
            <TableHead>域名</TableHead>
            <TableHead className="w-24">状态</TableHead>
            <TableHead className="w-24">类型</TableHead>
            <TableHead className="w-24">暂停</TableHead>
            <TableHead>Zone ID</TableHead>
          </TableRow>
        </TableHeader>
        <TableBody>
          {list.map((zone) => (
            <TableRow key={zone.id}>
              <TableCell className="font-medium">{zone.name}</TableCell>
              <TableCell>
                <Badge variant={zone.status === 'active' ? 'default' : 'secondary'}>
                  {zone.status === 'active' ? '已激活' : zone.status}
                </Badge>
              </TableCell>
              <TableCell className="text-xs text-muted-foreground">{zone.type}</TableCell>
              <TableCell>
                {zone.paused ? (
                  <Badge variant="destructive">已暂停</Badge>
                ) : (
                  <span className="text-xs text-muted-foreground">正常</span>
                )}
              </TableCell>
              <TableCell className="font-mono text-[11px] text-muted-foreground">
                {zone.id}
              </TableCell>
            </TableRow>
          ))}
        </TableBody>
      </Table>
    </div>
  )
}

// StatCard 展示单个汇总指标，单独处理该项请求失败的情况。
function StatCard({ title, result, render, detail }) {
  if (result.status === 'rejected') {
    return (
      <Card>
        <CardHeader>
          <CardTitle>{title}</CardTitle>
        </CardHeader>
        <CardContent>
          <p className="text-xs text-destructive">
            {result.reason?.message ?? '加载失败'}
          </p>
        </CardContent>
      </Card>
    )
  }

  const data = result.value
  return (
    <Card>
      <CardHeader>
        <CardDescription>{title}</CardDescription>
        <CardTitle className="text-3xl tabular-nums">{render(data)}</CardTitle>
      </CardHeader>
      <CardContent>
        <p className="truncate text-xs text-muted-foreground">{detail(data)}</p>
      </CardContent>
    </Card>
  )
}

function Field({ label, value, mono }) {
  return (
    <div className="flex flex-col gap-1">
      <dt className="text-xs text-muted-foreground">{label}</dt>
      <dd className={mono ? 'font-mono text-xs break-all' : 'text-sm'}>{value}</dd>
    </div>
  )
}
