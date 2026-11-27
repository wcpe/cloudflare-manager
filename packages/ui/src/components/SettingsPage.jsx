import { useState } from 'react'
import {
  ArrowLeftIcon,
  CheckIcon,
  CopyIcon,
  DatabaseIcon,
  GaugeIcon,
  HardDriveIcon,
  InfoIcon,
} from 'lucide-react'
import { api } from '@/api'
import { notifier } from '@/components/NotificationCenter'
import { MailSettingsCard } from '@/components/MailSettingsCard'
import { useAsyncData } from '@/lib/useAsyncData'
import { Alert, AlertDescription, AlertTitle } from '@/components/ui/alert'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '@/components/ui/card'
import { Separator } from '@/components/ui/separator'
import { Skeleton } from '@/components/ui/skeleton'

// 设置页。
//
// 这里存放「不属于某个账户、但用户需要确认」的运行环境信息：
// 数据库落在哪里、请求限流当前是什么状态、服务版本与数据规模。
// 数据库路径原本挤在侧边栏底部，占一行又常被截断，移到此处后
// 侧边栏底部腾出位置给设置入口。
export function SettingsPage({ onBack, onUnauthorized }) {
  const settings = useAsyncData(() => api.settings(), [], {
    onUnauthorized,
    cacheKey: 'settings',
    // 运行状态随时可能变化（在飞请求数），不缓存太久
    ttl: 15_000,
  })

  return (
    <div className="flex h-full flex-col">
      <header className="flex h-14 shrink-0 items-center gap-3 border-b border-border bg-card px-6">
        <Button variant="ghost" size="sm" onClick={onBack}>
          <ArrowLeftIcon />
          返回
        </Button>
        <span className="text-muted-foreground">/</span>
        <h1 className="text-base font-semibold tracking-tight">设置</h1>
      </header>

      {/* min-h-0 让内容区自己滚动，而不是把整个页面框架顶高 */}
      <main className="min-h-0 flex-1 overflow-y-auto bg-muted/30 p-6">
        <div className="mx-auto flex max-w-3xl flex-col gap-4">
          {settings.loading ? (
            <>
              <Skeleton className="h-40 w-full" />
              <Skeleton className="h-48 w-full" />
            </>
          ) : null}

          {settings.error ? (
            <Alert variant="destructive">
              <AlertTitle>加载设置失败</AlertTitle>
              <AlertDescription>{settings.error}</AlertDescription>
            </Alert>
          ) : null}

          {settings.data ? (
            <>
              <DatabaseCard data={settings.data} />
              <RateLimitCard rateLimit={settings.data.rateLimit} />
              {/* 邮件通知配置独立拉取：它有自己的保存/测试流程，
                  不必并入 /api/settings 的整体刷新 */}
              <MailSettingsCard onUnauthorized={onUnauthorized} />
              <RuntimeCard data={settings.data} />
            </>
          ) : null}
        </div>
      </main>
    </div>
  )
}

// DatabaseCard 展示 SQLite 数据库位置。
//
// Web 与 MCP 共用同一个库，用户经常需要确认「服务到底读的是哪一份」，
// 所以路径要能完整看到、能一键复制。
function DatabaseCard({ data }) {
  return (
    <Card>
      <CardHeader>
        <div className="flex items-center gap-2">
          <DatabaseIcon className="size-4 text-muted-foreground" />
          <CardTitle>数据库</CardTitle>
        </div>
        <CardDescription>
          Web 与 MCP 服务共用的 SQLite 文件，账户、分组、R2 凭据与摘要快照都存在这里
        </CardDescription>
      </CardHeader>
      <CardContent className="flex flex-col gap-3">
        <CopyableRow label="文件路径" value={data.databasePath} mono />
        <Separator />
        <div className="flex flex-wrap items-center gap-x-6 gap-y-2 text-xs text-muted-foreground">
          <span>
            账户数量 <strong className="text-foreground">{data.accountCount}</strong>
          </span>
          <span>
            服务版本 <strong className="text-foreground">{data.version || '未知'}</strong>
          </span>
        </div>
        <Alert>
          <InfoIcon />
          <AlertDescription>
            用 <code className="font-mono">CF_DATA_DIR</code> 或{' '}
            <code className="font-mono">CF_DB_PATH</code> 环境变量可以改到别的位置，
            两个服务需指向同一个文件才能看到相同的账户。
          </AlertDescription>
        </Alert>
      </CardContent>
    </Card>
  )
}

// RateLimitCard 展示 Cloudflare 请求限流状态。
//
// 关键信息是「当前速率有没有被降过」：429 之后限流器会自适应打八折，
// 用户看到速率低于配置值时就知道账号最近被限过流。
function RateLimitCard({ rateLimit }) {
  if (!rateLimit) {
    return (
      <Card>
        <CardHeader>
          <div className="flex items-center gap-2">
            <GaugeIcon className="size-4 text-muted-foreground" />
            <CardTitle>请求限流</CardTitle>
          </div>
        </CardHeader>
        <CardContent>
          <p className="text-sm text-muted-foreground">当前后端未提供限流状态。</p>
        </CardContent>
      </Card>
    )
  }

  // 速率低于配置值，说明发生过 429 自适应降速
  const throttled = rateLimit.perSecond < rateLimit.configuredPerSecond - 1e-9

  return (
    <Card>
      <CardHeader>
        <div className="flex items-center gap-2">
          <GaugeIcon className="size-4 text-muted-foreground" />
          <CardTitle>请求限流</CardTitle>
          {throttled ? (
            <Badge variant="outline" className="border-amber-500/50 text-amber-600">
              已降速
            </Badge>
          ) : (
            <Badge variant="outline" className="border-emerald-500/50 text-emerald-600">
              正常
            </Badge>
          )}
        </div>
        <CardDescription>
          所有出站 Cloudflare 请求共用一个全局令牌桶，账户再多也不会集中打爆接口
        </CardDescription>
      </CardHeader>
      <CardContent className="flex flex-col gap-4">
        <div className="grid grid-cols-2 gap-4 sm:grid-cols-4">
          <Stat
            label="当前速率"
            value={`${rateLimit.perSecond.toFixed(2)}/秒`}
            highlight={throttled}
          />
          <Stat label="配置速率" value={`${rateLimit.configuredPerSecond.toFixed(2)}/秒`} />
          <Stat label="突发上限" value={String(rateLimit.burst)} />
          <Stat label="并发上限" value={String(rateLimit.maxConcurrent)} />
        </div>
        <Separator />
        <div className="flex items-center justify-between text-xs text-muted-foreground">
          <span>
            当前在飞请求 <strong className="text-foreground">{rateLimit.inflight}</strong> 个
          </span>
          {throttled ? (
            <span className="text-amber-600">
              收到过 429，速率已自动下调；重启服务可恢复
            </span>
          ) : null}
        </div>
      </CardContent>
    </Card>
  )
}

// RuntimeCard 展示服务端运行环境，排查问题时常需要这些值。
function RuntimeCard({ data }) {
  return (
    <Card>
      <CardHeader>
        <div className="flex items-center gap-2">
          <HardDriveIcon className="size-4 text-muted-foreground" />
          <CardTitle>运行环境</CardTitle>
        </div>
        <CardDescription>服务端的构建与平台信息</CardDescription>
      </CardHeader>
      <CardContent className="grid grid-cols-1 gap-3 sm:grid-cols-2">
        <Meta label="服务版本" value={data.version} />
        <Meta label="Go 版本" value={data.goVersion} mono />
        <Meta label="运行平台" value={data.platform} mono />
        <Meta label="服务器时间" value={formatTime(data.serverTime)} />
      </CardContent>
    </Card>
  )
}

function Stat({ label, value, highlight }) {
  return (
    <div className="flex flex-col gap-1">
      <span className="text-xs text-muted-foreground">{label}</span>
      <span
        className={
          highlight
            ? 'text-lg font-semibold tabular-nums text-amber-600'
            : 'text-lg font-semibold tabular-nums'
        }
      >
        {value}
      </span>
    </div>
  )
}

function Meta({ label, value, mono }) {
  return (
    <div className="flex flex-col gap-0.5">
      <span className="text-xs text-muted-foreground">{label}</span>
      <span className={mono ? 'font-mono text-sm break-all' : 'text-sm'}>{value || '—'}</span>
    </div>
  )
}

// CopyableRow 显示一个可复制的单行值。
//
// 路径往往很长，这里允许换行而不是截断——用户需要看全才能判断读的是哪份文件。
function CopyableRow({ label, value, mono }) {
  const [copied, setCopied] = useState(false)

  async function handleCopy() {
    try {
      await navigator.clipboard.writeText(value)
      setCopied(true)
      notifier.success('已复制', label)
      setTimeout(() => setCopied(false), 1500)
    } catch (err) {
      notifier.error('复制失败', err.message)
    }
  }

  return (
    <div className="flex flex-col gap-1">
      <span className="text-xs text-muted-foreground">{label}</span>
      <div className="flex items-start gap-2">
        <code
          className={
            mono
              ? 'min-w-0 flex-1 rounded bg-muted px-2 py-1.5 font-mono text-xs leading-relaxed break-all'
              : 'min-w-0 flex-1 rounded bg-muted px-2 py-1.5 text-xs leading-relaxed break-all'
          }
        >
          {value || '—'}
        </code>
        <Button
          variant="ghost"
          size="icon-sm"
          onClick={handleCopy}
          aria-label={`复制${label}`}
          title="复制"
        >
          {copied ? <CheckIcon /> : <CopyIcon />}
        </Button>
      </div>
    </div>
  )
}

function formatTime(value) {
  if (!value) return '—'
  const d = new Date(value)
  if (Number.isNaN(d.getTime())) return value
  return d.toLocaleString('zh-CN', { hour12: false })
}
