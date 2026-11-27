import { useState } from 'react'
import {
  BoxesIcon,
  CloudIcon,
  CopyIcon,
  ExternalLinkIcon,
  HardDriveIcon,
  RefreshCwIcon,
  RouteIcon,
  ZapIcon,
} from 'lucide-react'
import { api } from '@/api'
import { notifier } from '@/components/NotificationCenter'
import { useAsyncData } from '@/lib/useAsyncData'
import { Alert, AlertDescription, AlertTitle } from '@/components/ui/alert'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card'
import {
  Empty,
  EmptyDescription,
  EmptyHeader,
  EmptyMedia,
  EmptyTitle,
} from '@/components/ui/empty'
import { Separator } from '@/components/ui/separator'
import { Skeleton } from '@/components/ui/skeleton'
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '@/components/ui/table'

// R2 存储与 Workers 面板。
//
// 两块资源放在同一个面板里，因为它们在 Cloudflare 上经常配套使用
// （Worker 做网关、R2 存文件），切换账户时通常需要一起看。
//
// 能力边界要如实显示：
//   R2 必须先到 Cloudflare 后台开通，未开通时接口返回 enabled=false。
//   这不是错误，界面上要引导用户去开通，而不是弹一个失败提示。

// formatBytes 把字节数转成人类可读的大小。
function formatBytes(n) {
  if (!n || n <= 0) return '0 B'
  const units = ['B', 'KB', 'MB', 'GB', 'TB']
  let v = n
  let i = 0
  while (v >= 1024 && i < units.length - 1) {
    v /= 1024
    i += 1
  }
  return `${v.toFixed(i === 0 ? 0 : 1)} ${units[i]}`
}

export function R2WorkersPanel({ account, onUnauthorized, refreshToken = 0 }) {
  const accountName = account.name
  const [reloadKey, setReloadKey] = useState(0)

  const buckets = useAsyncData(
    () => api.r2Buckets(accountName),
    [accountName, reloadKey, refreshToken],
    { onUnauthorized, cacheKey: `r2buckets:${accountName}` },
  )

  const scripts = useAsyncData(
    () => api.workerScripts(accountName),
    [accountName, reloadKey, refreshToken],
    { onUnauthorized, cacheKey: `workers:${accountName}` },
  )

  const loading = buckets.loading && scripts.loading

  return (
    <div className="flex flex-col gap-6">
      <div className="flex items-center justify-between">
        <div className="text-sm text-muted-foreground">
          R2 对象存储与 Workers 边缘脚本
        </div>
        <Button
          variant="outline"
          size="sm"
          onClick={() => setReloadKey((k) => k + 1)}
          disabled={buckets.loading || scripts.loading}
        >
          <RefreshCwIcon className={loading ? 'animate-spin' : undefined} />
          刷新
        </Button>
      </div>

      <R2Section data={buckets} accountName={accountName} />
      <WorkersSection data={scripts} />
    </div>
  )
}

// R2Section 展示存储桶列表与 S3 接入信息。
function R2Section({ data, accountName }) {
  if (data.loading) return <Skeleton className="h-48 w-full" />

  if (data.error) {
    return (
      <Alert variant="destructive">
        <AlertTitle>加载 R2 存储桶失败</AlertTitle>
        <AlertDescription>{data.error}</AlertDescription>
      </Alert>
    )
  }

  const payload = data.data ?? {}
  const list = payload.buckets ?? []
  const enabled = payload.enabled !== false

  return (
    <Card>
      <CardHeader>
        <CardTitle className="flex items-center gap-2 text-sm">
          <HardDriveIcon className="size-4" />
          R2 对象存储
          {enabled ? (
            <Badge variant="secondary" className="h-4 px-1.5 text-[10px]">
              {list.length} 个桶
            </Badge>
          ) : (
            <Badge variant="outline" className="h-4 px-1.5 text-[10px]">
              未开通
            </Badge>
          )}
        </CardTitle>
      </CardHeader>

      <CardContent className="flex flex-col gap-4">
        {/* 未开通时给出明确指引，而不是留空白 */}
        {!enabled ? (
          <Alert>
            <AlertTitle>该账户尚未开通 R2</AlertTitle>
            <AlertDescription className="flex flex-col gap-2">
              <span>{payload.reason}</span>
              <a
                href="https://dash.cloudflare.com/?to=/:account/r2"
                target="_blank"
                rel="noreferrer"
                className="inline-flex w-fit items-center gap-1 text-primary hover:underline"
              >
                打开 Cloudflare R2 页面
                <ExternalLinkIcon className="size-3" />
              </a>
            </AlertDescription>
          </Alert>
        ) : null}

        {enabled && list.length === 0 ? (
          <Empty className="border-0 py-8">
            <EmptyHeader>
              <EmptyMedia variant="icon">
                <BoxesIcon />
              </EmptyMedia>
              <EmptyTitle className="text-sm">还没有存储桶</EmptyTitle>
              <EmptyDescription className="text-xs">
                到 Cloudflare 后台或使用 S3 客户端创建第一个桶。
              </EmptyDescription>
            </EmptyHeader>
          </Empty>
        ) : null}

        {enabled && list.length > 0 ? (
          <div className="rounded-md border">
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead className="h-8 text-xs">桶名</TableHead>
                  <TableHead className="h-8 w-24 text-xs">地域</TableHead>
                  <TableHead className="h-8 w-28 text-xs">存储类别</TableHead>
                  <TableHead className="h-8 w-24 text-xs">对象数</TableHead>
                  <TableHead className="h-8 w-24 text-xs">已用空间</TableHead>
                  <TableHead className="h-8 w-32 text-xs">创建时间</TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {list.map((b) => (
                  <TableRow key={b.name}>
                    <TableCell className="font-mono text-xs">{b.name}</TableCell>
                    <TableCell className="text-xs">{b.location || '—'}</TableCell>
                    <TableCell className="text-xs">{b.storageClass || '—'}</TableCell>
                    <TableCell className="text-xs">
                      {b.usageError ? (
                        <span className="text-muted-foreground">不可用</span>
                      ) : (
                        (b.objectCount ?? 0).toLocaleString()
                      )}
                    </TableCell>
                    <TableCell className="text-xs">
                      {b.usageError ? (
                        <span className="text-muted-foreground">不可用</span>
                      ) : (
                        formatBytes(b.payloadSize)
                      )}
                    </TableCell>
                    <TableCell className="text-xs text-muted-foreground">
                      {b.creationDate
                        ? new Date(b.creationDate).toLocaleString('zh-CN')
                        : '—'}
                    </TableCell>
                  </TableRow>
                ))}
              </TableBody>
            </Table>
          </div>
        ) : null}

        {/* S3 接入信息：这两项在配 S3 客户端时必用，直接给出可复制形态 */}
        {enabled && payload.endpoint ? (
          <>
            <Separator />
            <S3EndpointBlock endpoint={payload.endpoint} accountName={accountName} />
          </>
        ) : null}
      </CardContent>
    </Card>
  )
}

// S3EndpointBlock 展示 S3 兼容端点，并提供一键复制。
function S3EndpointBlock({ endpoint, accountName }) {
  async function copy(value, label) {
    try {
      await navigator.clipboard.writeText(value)
      notifier.success('已复制', label)
    } catch {
      notifier.error('复制失败', '浏览器拒绝了剪贴板访问')
    }
  }

  return (
    <div className="flex flex-col gap-2">
      <div className="flex items-center gap-1 text-xs font-medium">
        <CloudIcon className="size-3.5" />
        S3 API 接入
      </div>
      <div className="grid gap-2 text-xs sm:grid-cols-[8rem_1fr_auto] sm:items-center">
        <span className="text-muted-foreground">端点</span>
        <span className="font-mono break-all">{endpoint}</span>
        <Button
          variant="outline"
          size="icon-xs"
          onClick={() => copy(endpoint, 'S3 端点')}
          aria-label="复制 S3 端点"
        >
          <CopyIcon />
        </Button>

        <span className="text-muted-foreground">访问密钥</span>
        <span className="text-muted-foreground">
          在「账号列表」里为 {accountName} 配置，列表中默认脱敏，需要时再展开复制。
        </span>
        <span />
      </div>
    </div>
  )
}

// WorkerRoutes 折叠展示路由。
//
// 实际账户里一个 Worker 可能绑定几百条路由（按子域、路径各一条），
// 全部铺开会把面板撑成几千像素，因此默认只显示前若干条。
function WorkerRoutes({ routes }) {
  const [showAll, setShowAll] = useState(false)
  const PREVIEW = 8
  const visible = showAll ? routes : routes.slice(0, PREVIEW)
  const hidden = routes.length - visible.length

  return (
    <div className="mt-2 flex flex-col gap-1">
      <div className="flex items-center gap-1 text-xs text-muted-foreground">
        <RouteIcon className="size-3" />
        路由（{routes.length}）
      </div>
      <ul className="flex flex-col gap-0.5">
        {visible.map((rt) => (
          <li key={rt} className="font-mono text-xs break-all">
            {rt}
          </li>
        ))}
      </ul>
      {hidden > 0 ? (
        <Button
          type="button"
          variant="link"
          size="xs"
          className="h-auto w-fit p-0 text-xs"
          onClick={() => setShowAll(true)}
        >
          还有 {hidden} 条，展开全部
        </Button>
      ) : null}
      {showAll && routes.length > PREVIEW ? (
        <Button
          type="button"
          variant="link"
          size="xs"
          className="h-auto w-fit p-0 text-xs"
          onClick={() => setShowAll(false)}
        >
          收起
        </Button>
      ) : null}
    </div>
  )
}

// WorkersSection 展示 Workers 脚本与它们的路由。
function WorkersSection({ data }) {
  if (data.loading) return <Skeleton className="h-48 w-full" />

  if (data.error) {
    return (
      <Alert variant="destructive">
        <AlertTitle>加载 Workers 失败</AlertTitle>
        <AlertDescription>{data.error}</AlertDescription>
      </Alert>
    )
  }

  const list = data.data?.scripts ?? []

  return (
    <Card>
      <CardHeader>
        <CardTitle className="flex items-center gap-2 text-sm">
          <ZapIcon className="size-4" />
          Workers 边缘脚本
          <Badge variant="secondary" className="h-4 px-1.5 text-[10px]">
            {list.length} 个
          </Badge>
        </CardTitle>
      </CardHeader>

      <CardContent>
        {list.length === 0 ? (
          <Empty className="border-0 py-8">
            <EmptyHeader>
              <EmptyMedia variant="icon">
                <ZapIcon />
              </EmptyMedia>
              <EmptyTitle className="text-sm">还没有 Workers 脚本</EmptyTitle>
              <EmptyDescription className="text-xs">
                部署脚本后会在这里显示，并附带绑定的路由。
              </EmptyDescription>
            </EmptyHeader>
          </Empty>
        ) : (
          <div className="flex flex-col gap-3">
            {list.map((w) => (
              <div key={w.id} className="rounded-md border p-3">
                <div className="flex flex-wrap items-center gap-2">
                  <span className="font-mono text-sm font-medium">{w.id}</span>
                  {w.usageModel ? (
                    <Badge variant="outline" className="h-4 px-1.5 text-[10px]">
                      {w.usageModel}
                    </Badge>
                  ) : null}
                  {w.hasModules ? (
                    <Badge variant="secondary" className="h-4 px-1.5 text-[10px]">
                      ES Module
                    </Badge>
                  ) : null}
                  {w.deployedVia ? (
                    <span className="text-[10px] text-muted-foreground">
                      由 {w.deployedVia} 部署
                    </span>
                  ) : null}
                </div>

                <div className="mt-2 grid gap-1 text-xs text-muted-foreground sm:grid-cols-2">
                  <span>
                    处理器：
                    {w.handlers?.length ? w.handlers.join('、') : '—'}
                  </span>
                  <span>
                    修改于：
                    {w.modifiedOn ? new Date(w.modifiedOn).toLocaleString('zh-CN') : '—'}
                  </span>
                </div>

                {w.routes?.length > 0 ? (
                  <WorkerRoutes routes={w.routes} />
                ) : (
                  <div className="mt-2 text-xs text-muted-foreground">
                    未绑定路由（仅可通过 workers.dev 子域访问）
                  </div>
                )}
              </div>
            ))}
          </div>
        )}
      </CardContent>
    </Card>
  )
}
