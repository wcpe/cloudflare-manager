import { useEffect, useState } from 'react'
import {
  KeyIcon,
  NetworkIcon,
  PencilIcon,
  PlusIcon,
  Trash2Icon,
  RefreshCwIcon,
} from 'lucide-react'
import { api, ApiError } from '@/api'
import { useAsyncData, invalidate } from '@/lib/useAsyncData'
import { LiveDuration, formatDuration } from '@/components/LiveDuration'
import {
  CreateTunnelDialog,
  DeleteTunnelDialog,
  TunnelTokenDialog,
} from '@/components/TunnelDialogs'
import { Alert, AlertDescription, AlertTitle } from '@/components/ui/alert'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { Skeleton } from '@/components/ui/skeleton'
import {
  Empty,
  EmptyDescription,
  EmptyHeader,
  EmptyMedia,
  EmptyTitle,
} from '@/components/ui/empty'
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '@/components/ui/table'

// Tunnel 状态到徽章变体与中文标签的映射
const statusVariant = {
  healthy: 'default',
  degraded: 'secondary',
  down: 'destructive',
  inactive: 'outline',
}
const statusLabel = {
  healthy: '正常',
  degraded: '降级',
  down: '不可用',
  inactive: '未激活',
}

// Tunnel 列表。每行可展开查看并编辑 ingress 配置。
export function TunnelsPanel({ account, onUnauthorized, refreshToken = 0 }) {
  const accountName = account.name
  const [expanded, setExpanded] = useState(null)
  const [reloadKey, setReloadKey] = useState(0)
  // 三个 Tunnel 管理对话框
  const [creating, setCreating] = useState(false)
  const [deleting, setDeleting] = useState(null)
  const [tokenTarget, setTokenTarget] = useState(null)

  const tunnels = useAsyncData(
    () => api.tunnels(accountName),
    [accountName, reloadKey, refreshToken],
    { onUnauthorized, cacheKey: `tunnels:${accountName}` },
  )

  if (tunnels.loading) return <Skeleton className="h-64 w-full" />

  if (tunnels.error) {
    return (
      <Alert variant="destructive">
        <AlertTitle>加载 Tunnel 失败</AlertTitle>
        <AlertDescription>{tunnels.error}</AlertDescription>
      </Alert>
    )
  }

  const list = tunnels.data?.tunnels ?? []

  // 三个管理对话框在空列表和有列表时都要能打开，所以渲染函数复用
  const dialogs = (
    <>
      <CreateTunnelDialog
        open={creating}
        accountName={accountName}
        onClose={() => setCreating(false)}
        onCreated={() => {
          invalidate(`tunnels:${accountName}`)
          setReloadKey((k) => k + 1)
        }}
      />
      <DeleteTunnelDialog
        open={Boolean(deleting)}
        accountName={accountName}
        tunnel={deleting}
        onClose={() => setDeleting(null)}
        onDeleted={() => {
          invalidate(`tunnels:${accountName}`)
          if (deleting?.id) invalidate(`tunnelConfig:${accountName}:${deleting.id}`)
          setDeleting(null)
          setExpanded(null)
          setReloadKey((k) => k + 1)
        }}
      />
      <TunnelTokenDialog
        open={Boolean(tokenTarget)}
        accountName={accountName}
        tunnel={tokenTarget}
        onClose={() => setTokenTarget(null)}
      />
    </>
  )

  if (list.length === 0) {
    return (
      <div className="flex flex-col gap-3">
        <Empty>
          <EmptyHeader>
            <EmptyMedia variant="icon">
              <NetworkIcon />
            </EmptyMedia>
            <EmptyTitle>该账户下没有 Tunnel</EmptyTitle>
            <EmptyDescription>
              可以直接在这里创建。创建后需要拿到连接 token，在目标机器上运行 cloudflared
              才能建立连接。
            </EmptyDescription>
          </EmptyHeader>
        </Empty>
        <div className="flex gap-2">
          <Button size="sm" onClick={() => setCreating(true)}>
            <PlusIcon />
            创建 Tunnel
          </Button>
          <Button variant="outline" size="sm" onClick={() => setReloadKey((k) => k + 1)}>
            <RefreshCwIcon />
            刷新
          </Button>
        </div>
        {dialogs}
      </div>
    )
  }

  return (
    <div className="flex flex-col gap-3">
      <div className="flex items-center justify-between">
        <span className="text-xs text-muted-foreground">共 {list.length} 个 Tunnel</span>
        <div className="flex gap-2">
          <Button size="sm" onClick={() => setCreating(true)}>
            <PlusIcon />
            创建 Tunnel
          </Button>
          <Button variant="outline" size="sm" onClick={() => setReloadKey((k) => k + 1)}>
            <RefreshCwIcon />
            刷新
          </Button>
        </div>
      </div>

      <div className="rounded-lg border">
        <Table>
          <TableHeader>
            <TableRow>
              <TableHead>名称</TableHead>
              <TableHead className="w-24">状态</TableHead>
              <TableHead className="w-28">配置来源</TableHead>
              <TableHead className="w-20">连接数</TableHead>
              <TableHead className="w-32">在线时长</TableHead>
              <TableHead className="w-44 text-right">操作</TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            {list.map((tunnel) => (
              <TunnelRow
                key={tunnel.id}
                tunnel={tunnel}
                accountName={accountName}
                expanded={expanded === tunnel.id}
                onToggle={() => setExpanded(expanded === tunnel.id ? null : tunnel.id)}
                onUnauthorized={onUnauthorized}
                onChanged={() => setReloadKey((k) => k + 1)}
                onShowToken={() => setTokenTarget(tunnel)}
                onDelete={() => setDeleting(tunnel)}
                refreshToken={refreshToken}
              />
            ))}
          </TableBody>
        </Table>
      </div>

      {dialogs}
    </div>
  )
}

function TunnelRow({
  tunnel,
  accountName,
  expanded,
  onToggle,
  onUnauthorized,
  onChanged,
  onShowToken,
  onDelete,
  refreshToken = 0,
}) {
  return (
    <>
      <TableRow>
        <TableCell>
          <div className="font-medium">{tunnel.name}</div>
          <div className="font-mono text-[11px] text-muted-foreground">{tunnel.id}</div>
        </TableCell>
        <TableCell>
          <Badge variant={statusVariant[tunnel.status] ?? 'outline'}>
            {statusLabel[tunnel.status] ?? tunnel.status}
          </Badge>
        </TableCell>
        <TableCell className="text-xs">
          {tunnel.configSrc === 'cloudflare' ? (
            <Badge variant="secondary">远程管理</Badge>
          ) : (
            <Badge variant="outline">本地配置</Badge>
          )}
        </TableCell>
        <TableCell className="text-xs tabular-nums">{tunnel.connections}</TableCell>
        <TableCell className="text-xs">
          {tunnel.connections > 0 && tunnel.connsActiveAt ? (
            <LiveDuration since={tunnel.connsActiveAt} endedAt={tunnel.connsInactiveAt} />
          ) : (
            <span className="text-muted-foreground">
              {tunnel.connsInactiveAt ? '已断开' : '未连接'}
            </span>
          )}
        </TableCell>
        <TableCell className="text-right">
          <div className="flex justify-end gap-1">
            <Button variant="outline" size="sm" onClick={onToggle}>
              {expanded ? '收起' : '配置'}
            </Button>
            <Button
              variant="ghost"
              size="icon-sm"
              aria-label="查看连接 token"
              onClick={onShowToken}
            >
              <KeyIcon />
            </Button>
            <Button
              variant="ghost"
              size="icon-sm"
              aria-label="删除 Tunnel"
              className="text-destructive hover:bg-destructive/10 hover:text-destructive"
              onClick={onDelete}
            >
              <Trash2Icon />
            </Button>
          </div>
        </TableCell>
      </TableRow>

      {expanded ? (
        <TableRow>
          <TableCell colSpan={6} className="bg-muted/40">
            <TunnelConfig
              accountName={accountName}
              tunnel={tunnel}
              onUnauthorized={onUnauthorized}
              onChanged={onChanged}
              refreshToken={refreshToken}
            />
          </TableCell>
        </TableRow>
      ) : null}
    </>
  )
}

function TunnelConfig({ accountName, tunnel, onUnauthorized, onChanged, refreshToken = 0 }) {
  const [reloadKey, setReloadKey] = useState(0)
  const [editing, setEditing] = useState(false)

  const config = useAsyncData(
    () => api.tunnelConfig(accountName, tunnel.id),
    [accountName, tunnel.id, reloadKey, refreshToken],
    { onUnauthorized, cacheKey: `tunnelConfig:${accountName}:${tunnel.id}` },
  )

  // 详情块与配置加载无关，先渲染出来
  const detail = (
    <div className="flex flex-col gap-3 pb-3">
      <div className="grid gap-3 sm:grid-cols-3">
        <DetailBox
          label="Tunnel 存活"
          value={<LiveDuration since={tunnel.createdAt} />}
          hint={tunnel.createdAt ? new Date(tunnel.createdAt).toLocaleString('zh-CN') : ''}
        />
        <DetailBox
          label="本次在线"
          value={
            tunnel.connections > 0 ? (
              <LiveDuration since={tunnel.connsActiveAt} endedAt={tunnel.connsInactiveAt} />
            ) : (
              <span className="text-muted-foreground">未连接</span>
            )
          }
          hint={
            tunnel.connsActiveAt ? new Date(tunnel.connsActiveAt).toLocaleString('zh-CN') : ''
          }
        />
        <DetailBox
          label="连接数"
          value={tunnel.connections}
          hint={
            tunnel.connections > 0 && tunnel.oldestConnAt
              ? `最久连接已 ${formatDuration(Date.now() - new Date(tunnel.oldestConnAt).getTime())}`
              : ''
          }
        />
      </div>

      {Array.isArray(tunnel.connList) && tunnel.connList.length > 0 ? (
        <div className="flex flex-col gap-1">
          <span className="text-xs font-medium text-muted-foreground">连接明细</span>
          <div className="rounded-md border">
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead className="h-8 text-xs">机房</TableHead>
                  <TableHead className="h-8 text-xs">来源 IP</TableHead>
                  <TableHead className="h-8 text-xs">客户端版本</TableHead>
                  <TableHead className="h-8 text-xs">已连接</TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {tunnel.connList.map((c) => (
                  <TableRow key={c.id}>
                    <TableCell className="p-2 font-mono text-[11px]">
                      {c.coloName || '—'}
                      {c.pendingReconnect ? (
                        <span className="ml-1 text-amber-600">重连中</span>
                      ) : null}
                    </TableCell>
                    <TableCell className="p-2 font-mono text-[11px]">
                      {c.originIP || '—'}
                    </TableCell>
                    <TableCell className="p-2 font-mono text-[11px]">
                      {c.clientVersion || '—'}
                    </TableCell>
                    <TableCell className="p-2 text-[11px]">
                      <LiveDuration since={c.openedAt} />
                    </TableCell>
                  </TableRow>
                ))}
              </TableBody>
            </Table>
          </div>
        </div>
      ) : null}
    </div>
  )

  if (config.loading)
    return (
      <div className="py-2">
        {detail}
        <Skeleton className="h-20 w-full" />
      </div>
    )

  if (config.error) {
    return (
      <Alert variant="destructive">
        <AlertTitle>加载配置失败</AlertTitle>
        <AlertDescription>{config.error}</AlertDescription>
      </Alert>
    )
  }

  const data = config.data
  const remote = tunnel.configSrc === 'cloudflare'

  // local 模式的配置在本机 config.yml 里，服务端读不到也改不了
  if (data?.note || !remote) {
    return (
      <div className="flex flex-col gap-2 py-2">
        {detail}
        <Alert>
          <AlertTitle>无法在此修改配置</AlertTitle>
          <AlertDescription>
            {data?.note ??
              '该 Tunnel 使用本地配置文件（config.yml），请到运行 cloudflared 的机器上修改。'}
          </AlertDescription>
        </Alert>
      </div>
    )
  }

  const ingress = data?.config?.ingress
  const rules = Array.isArray(ingress) ? ingress : []

  return (
    <div className="flex flex-col gap-2 py-2">
      {detail}
      <div className="flex items-center justify-between">
        <span className="text-xs font-medium text-muted-foreground">ingress 规则</span>
        <div className="flex gap-2">
          <Button variant="ghost" size="sm" onClick={() => setReloadKey((k) => k + 1)}>
            <RefreshCwIcon />
            刷新
          </Button>
          <Button size="sm" onClick={() => setEditing(true)}>
            <PencilIcon />
            编辑规则
          </Button>
        </div>
      </div>

      {rules.length === 0 ? (
        <Alert>
          <AlertTitle>尚未配置 ingress 规则</AlertTitle>
          <AlertDescription>该 Tunnel 还没有任何公网主机名映射。</AlertDescription>
        </Alert>
      ) : (
        <Table>
          <TableHeader>
            <TableRow>
              <TableHead>主机名</TableHead>
              <TableHead>路径</TableHead>
              <TableHead>目标服务</TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            {rules.map((rule, index) => (
              <TableRow key={`${rule.hostname ?? 'default'}-${index}`}>
                <TableCell className="font-mono text-xs">
                  {rule.hostname ?? <span className="text-muted-foreground">（兜底规则）</span>}
                </TableCell>
                <TableCell className="font-mono text-xs">{rule.path ?? '/'}</TableCell>
                <TableCell className="font-mono text-xs break-all">
                  {rule.service ?? '—'}
                </TableCell>
              </TableRow>
            ))}
          </TableBody>
        </Table>
      )}

      <IngressEditorDialog
        open={editing}
        accountName={accountName}
        tunnel={tunnel}
        rules={rules}
        onClose={() => setEditing(false)}
        onSaved={() => {
          setEditing(false)
          setReloadKey((k) => k + 1)
          onChanged?.()
        }}
      />
    </div>
  )
}

// 编辑 ingress 规则。最后一条必须是不带 hostname 的兜底规则，这是 Cloudflare 的要求。
function IngressEditorDialog({ open, accountName, tunnel, rules, onClose, onSaved }) {
  // 编辑态的本地形列表。兜底规则单独维护，避免用户误删。
  const [hostRules, setHostRules] = useState([])
  const [fallbackService, setFallbackService] = useState('http_status:404')
  const [error, setError] = useState('')
  const [submitting, setSubmitting] = useState(false)

  useEffect(() => {
    if (!open) return
    setError('')
    const withHost = []
    let fallback = 'http_status:404'
    for (const rule of rules) {
      if (rule.hostname) {
        withHost.push({
          hostname: rule.hostname,
          path: rule.path ?? '',
          service: rule.service ?? '',
        })
      } else if (rule.service) {
        fallback = rule.service
      }
    }
    setHostRules(withHost)
    setFallbackService(fallback)
  }, [open, rules])

  function updateRule(index, key, value) {
    setHostRules((prev) =>
      prev.map((rule, i) => (i === index ? { ...rule, [key]: value } : rule)),
    )
  }

  function addRule() {
    setHostRules((prev) => [...prev, { hostname: '', path: '', service: '' }])
  }

  function removeRule(index) {
    setHostRules((prev) => prev.filter((_, i) => i !== index))
  }

  async function handleSubmit(event) {
    event.preventDefault()
    if (submitting) return
    setError('')

    // 校验：主机名只能是完整主机名，服务目标必填
    const normalized = []
    for (let i = 0; i < hostRules.length; i++) {
      const rule = hostRules[i]
      const hostname = rule.hostname.trim()
      const service = rule.service.trim()
      if (!hostname) {
        setError(`第 ${i + 1} 条规则缺少主机名`)
        return
      }
      if (!service) {
        setError(`第 ${i + 1} 条规则缺少目标服务，例如 http://localhost:8080`)
        return
      }
      normalized.push({
        hostname,
        service,
        ...(rule.path.trim() ? { path: rule.path.trim() } : {}),
      })
    }

    const fallback = fallbackService.trim()
    if (!fallback) {
      setError('兜底规则的目标服务不能为空')
      return
    }
    // 兜底规则必须放在最后一位
    normalized.push({ service: fallback })

    setSubmitting(true)
    try {
      await api.updateTunnelConfig(accountName, tunnel.id, normalized)
      onSaved()
    } catch (err) {
      setError(err instanceof ApiError ? err.message : '保存失败，请稍后重试')
    } finally {
      setSubmitting(false)
    }
  }

  return (
    <Dialog open={open} onOpenChange={(next) => (!next ? onClose() : null)}>
      <DialogContent className="sm:max-w-2xl">
        <DialogHeader>
          <DialogTitle>编辑 ingress 规则</DialogTitle>
          <DialogDescription>
            {tunnel.name} · 保存后会立即覆盖该 Tunnel 的远程配置
          </DialogDescription>
        </DialogHeader>

        <form onSubmit={handleSubmit} className="flex flex-col gap-4">
          <div className="flex flex-col gap-2">
            <div className="flex items-center justify-between">
              <span className="text-sm font-medium">主机名映射</span>
              <Button type="button" variant="outline" size="sm" onClick={addRule}>
                <PlusIcon />
                添加规则
              </Button>
            </div>

            {hostRules.length === 0 ? (
              <p className="rounded-md border border-dashed p-4 text-center text-xs text-muted-foreground">
                还没有主机名映射，点击「添加规则」新建一条
              </p>
            ) : (
              <div className="flex flex-col gap-2">
                {hostRules.map((rule, index) => (
                  <div key={index} className="flex items-end gap-2">
                    <div className="flex flex-1 flex-col gap-1">
                      <Label htmlFor={`host-${index}`} className="text-xs">
                        主机名
                      </Label>
                      <Input
                        id={`host-${index}`}
                        value={rule.hostname}
                        onChange={(e) => updateRule(index, 'hostname', e.target.value)}
                        placeholder="app.example.com"
                        className="font-mono text-xs"
                      />
                    </div>
                    <div className="w-28 flex flex-col gap-1">
                      <Label htmlFor={`path-${index}`} className="text-xs">
                        路径
                      </Label>
                      <Input
                        id={`path-${index}`}
                        value={rule.path}
                        onChange={(e) => updateRule(index, 'path', e.target.value)}
                        placeholder="/"
                        className="font-mono text-xs"
                      />
                    </div>
                    <div className="flex flex-1 flex-col gap-1">
                      <Label htmlFor={`svc-${index}`} className="text-xs">
                        目标服务
                      </Label>
                      <Input
                        id={`svc-${index}`}
                        value={rule.service}
                        onChange={(e) => updateRule(index, 'service', e.target.value)}
                        placeholder="http://localhost:8080"
                        className="font-mono text-xs"
                      />
                    </div>
                    <Button
                      type="button"
                      variant="ghost"
                      size="icon-sm"
                      className="mb-0.5 text-destructive hover:bg-destructive/10 hover:text-destructive"
                      aria-label="删除这条规则"
                      onClick={() => removeRule(index)}
                    >
                      <Trash2Icon />
                    </Button>
                  </div>
                ))}
              </div>
            )}
          </div>

          <div className="flex flex-col gap-2">
            <Label htmlFor="fallback-service" className="text-sm font-medium">
              兜底规则目标（最后一条，必须存在）
            </Label>
            <Input
              id="fallback-service"
              value={fallbackService}
              onChange={(e) => setFallbackService(e.target.value)}
              placeholder="http_status:404"
              className="font-mono text-xs"
            />
            <span className="text-xs text-muted-foreground">
              未匹配任何主机名的请求走这条。默认 http_status:404 表示直接返回 404。
            </span>
          </div>

          {error ? (
            <Alert variant="destructive">
              <AlertTitle>保存失败</AlertTitle>
              <AlertDescription>{error}</AlertDescription>
            </Alert>
          ) : null}

          <DialogFooter>
            <Button type="button" variant="outline" onClick={onClose}>
              取消
            </Button>
            <Button type="submit" disabled={submitting}>
              {submitting ? '保存中…' : '保存配置'}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  )
}

// DetailBox 展示一个带标签的指标值。
function DetailBox({ label, value, hint }) {
  return (
    <div className="rounded-md border p-2.5">
      <div className="text-[11px] text-muted-foreground">{label}</div>
      <div className="mt-0.5 text-sm font-medium">{value}</div>
      {hint ? (
        <div className="mt-0.5 truncate text-[10px] text-muted-foreground">{hint}</div>
      ) : null}
    </div>
  )
}
