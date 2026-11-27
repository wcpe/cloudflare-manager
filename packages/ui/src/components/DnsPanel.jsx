import { useEffect, useMemo, useState } from 'react'
import { GlobeIcon, PencilIcon, PlusIcon, Trash2Icon } from 'lucide-react'
import { api } from '@/api'
import { useAsyncData, invalidate } from '@/lib/useAsyncData'
import { Alert, AlertDescription, AlertTitle } from '@/components/ui/alert'
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card'
import { Checkbox } from '@/components/ui/checkbox'
import {
  Empty,
  EmptyDescription,
  EmptyHeader,
  EmptyMedia,
  EmptyTitle,
} from '@/components/ui/empty'
import { TrendChart } from '@/components/TrendChart'
import { notifier } from '@/components/NotificationCenter'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'
import { Skeleton } from '@/components/ui/skeleton'
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '@/components/ui/table'
import {
  DnsRecordDialog,
  DeleteDnsRecordDialog,
} from '@/components/DnsRecordDialogs'

// 支持代理开关的记录类型（与后端保持一致）
const PROXIABLE = ['A', 'AAAA', 'CNAME']

// 共享空数组常量，避免 `?? []` 每次渲染产生新引用。
const EMPTY_LIST = []

// 域名与 DNS：先选域名，再展示该域名的记录，支持增删改与过滤。
export function DnsPanel({
  account,
  onUnauthorized,
  refreshToken = 0,
  initialZone = null,
  onZoneConsumed,
}) {
  const accountName = account.name
  const [selectedZone, setSelectedZone] = useState(null)
  const [keyword, setKeyword] = useState('')
  const [typeFilter, setTypeFilter] = useState('all')
  // 对话框状态：create / edit / delete，null 表示关闭
  const [dialog, setDialog] = useState(null)
  const [activeRecord, setActiveRecord] = useState(null)
  // 数据变更后递增，触发列表重新拉取
  const [reloadKey, setReloadKey] = useState(0)
  // 多选：选中的记录 ID 集合
  const [selectedIds, setSelectedIds] = useState(() => new Set())
  const [bulkDeleting, setBulkDeleting] = useState(false)
  // 趋势图天数
  const [trendDays, setTrendDays] = useState(7)

  const zones = useAsyncData(() => api.zones(accountName), [accountName, refreshToken], {
    onUnauthorized,
    cacheKey: `zones:${accountName}`,
  })

  // 外部指定了域名（来自全局搜索跳转）时优先用它
  const effectiveSelected = selectedZone ?? initialZone ?? null
  const currentZone = effectiveSelected ?? zones.data?.zones?.[0]?.name ?? null

  // 消费掉外部的域名指定，避免切走再回来还强行覆盖用户选择
  useEffect(() => {
    if (initialZone && selectedZone === null) {
      setSelectedZone(initialZone)
      onZoneConsumed?.()
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [initialZone])

  const dns = useAsyncData(
    () => (currentZone ? api.dns(accountName, currentZone) : Promise.resolve(null)),
    [accountName, currentZone, reloadKey, refreshToken],
    {
      onUnauthorized,
      cacheKey: currentZone ? `dns:${accountName}:${currentZone}` : undefined,
    },
  )

  // 用 memo 固定引用：`?? []` 每次渲染都产生新数组，
  // 会让下面所有依赖 records 的 useMemo / useEffect 每轮都重算。
  const records = useMemo(() => dns.data?.records ?? EMPTY_LIST, [dns.data])

  // 切换域名或重新加载后，之前选中的记录可能已不存在，清空选择
  useEffect(() => {
    setSelectedIds(new Set())
  }, [currentZone, reloadKey])

  // 流量趋势。只在有域名时请求
  const trend = useAsyncData(
    () => (currentZone ? api.analytics(accountName, currentZone, trendDays) : Promise.resolve(null)),
    [accountName, currentZone, trendDays, refreshToken],
    {
      onUnauthorized,
      cacheKey: currentZone ? `analytics:${accountName}:${currentZone}:${trendDays}` : undefined,
    },
  )

  // 域名下现存的记录类型，用于类型筛选下拉
  const types = useMemo(
    () => [...new Set(records.map((r) => r.type))].sort(),
    [records],
  )

  // 过滤在客户端完成：DNS 记录通常只有几十条，无需再打一次接口
  const filtered = useMemo(() => {
    const kw = keyword.trim().toLowerCase()
    return records.filter((r) => {
      if (typeFilter !== 'all' && r.type !== typeFilter) return false
      if (!kw) return true
      return (
        r.name.toLowerCase().includes(kw) ||
        r.content.toLowerCase().includes(kw) ||
        r.type.toLowerCase().includes(kw)
      )
    })
  }, [records, keyword, typeFilter])

  // 全选/取消全选当前筛选结果
  function toggleAll(checked) {
    if (checked) {
      setSelectedIds(new Set(filtered.map((r) => r.id)))
    } else {
      setSelectedIds(new Set())
    }
  }

  // 批量删除选中记录
  async function handleBulkDelete() {
    if (bulkDeleting || selectedIds.size === 0) return
    const ids = [...selectedIds]
    setBulkDeleting(true)
    try {
      const res = await api.bulkDeleteDns(accountName, currentZone, ids)
      const failed = res.results.filter((r) => !r.ok)
      if (res.deleted > 0) {
        notifier.success(
          `已删除 ${res.deleted} 条 DNS 记录`,
          failed.length > 0 ? `${failed.length} 条失败` : undefined,
        )
      } else {
        notifier.error('批量删除失败', failed[0]?.reason ?? '没有记录被删除')
      }
      setSelectedIds(new Set())
      if (currentZone) invalidate(`dns:${accountName}:${currentZone}`)
      setReloadKey((k) => k + 1)
    } catch (err) {
      notifier.error('批量删除失败', err?.message ?? '请稍后重试')
    } finally {
      setBulkDeleting(false)
    }
  }

  function handleChanged() {
    setDialog(null)
    setActiveRecord(null)
    // DNS 记录变了，把该域名的 DNS 缓存整体失效
    if (currentZone) invalidate(`dns:${accountName}:${currentZone}`)
    setReloadKey((k) => k + 1)
  }

  if (zones.loading) return <Skeleton className="h-64 w-full" />

  if (zones.error) {
    return (
      <Alert variant="destructive">
        <AlertTitle>加载域名失败</AlertTitle>
        <AlertDescription>{zones.error}</AlertDescription>
      </Alert>
    )
  }

  const zoneList = zones.data?.zones ?? []
  if (zoneList.length === 0) {
    return (
      <Empty>
        <EmptyHeader>
          <EmptyMedia variant="icon">
            <GlobeIcon />
          </EmptyMedia>
          <EmptyTitle>该账户下没有域名</EmptyTitle>
          <EmptyDescription>
            此账户尚未接入任何域名，或 token 缺少 Zone: Read 权限。
          </EmptyDescription>
        </EmptyHeader>
      </Empty>
    )
  }

  const zoneInfo = zoneList.find((z) => z.name === currentZone)

  return (
    <div className="flex flex-col gap-4">
      {/* 域名选择 + 操作区 */}
      <div className="flex flex-wrap items-center gap-3">
        <Select value={currentZone ?? ''} onValueChange={setSelectedZone}>
          <SelectTrigger className="w-52">
            <SelectValue placeholder="选择域名" />
          </SelectTrigger>
          <SelectContent>
            {zoneList.map((zone) => (
              <SelectItem key={zone.id} value={zone.name}>
                {zone.name}
                {zone.paused ? '（已暂停）' : ''}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>

        {zoneInfo ? (
          <Badge variant={zoneInfo.status === 'active' ? 'default' : 'secondary'}>
            {zoneInfo.status === 'active' ? '已激活' : zoneInfo.status}
          </Badge>
        ) : null}

        <Input
          placeholder="按名称 / 内容过滤"
          value={keyword}
          onChange={(e) => setKeyword(e.target.value)}
          className="w-56"
        />

        <Select value={typeFilter} onValueChange={setTypeFilter}>
          <SelectTrigger className="w-32">
            <SelectValue>
              {(v) => (v === 'all' ? '全部类型' : v)}
            </SelectValue>
          </SelectTrigger>
          <SelectContent>
            <SelectItem value="all">全部类型</SelectItem>
            {types.map((t) => (
              <SelectItem key={t} value={t}>
                {t}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>

        <span className="text-xs text-muted-foreground">
          共 {dns.data?.total ?? records.length} 条
          {filtered.length !== records.length ? `，筛选后 ${filtered.length} 条` : ''}
        </span>

        <Button
          size="sm"
          className="ml-auto"
          onClick={() => {
            setActiveRecord(null)
            setDialog('create')
          }}
        >
          <PlusIcon />
          添加记录
        </Button>
      </div>

      {/* 选中记录时出现批量操作栏 */}
      {selectedIds.size > 0 ? (
        <div className="flex items-center gap-3 rounded-md border border-primary/30 bg-primary/5 px-3 py-2">
          <span className="text-xs">
            已选中 <span className="font-medium">{selectedIds.size}</span> 条记录
          </span>
          <Button
            variant="ghost"
            size="xs"
            onClick={() => setSelectedIds(new Set())}
            disabled={bulkDeleting}
          >
            取消选择
          </Button>
          <Button
            variant="destructive"
            size="sm"
            className="ml-auto"
            onClick={handleBulkDelete}
            disabled={bulkDeleting}
          >
            <Trash2Icon />
            {bulkDeleting ? '删除中…' : `删除选中（${selectedIds.size}）`}
          </Button>
        </div>
      ) : null}

      {/* 流量趋势 */}
      <Card>
        <CardHeader className="pb-2">
          <div className="flex items-center justify-between">
            <CardTitle className="text-sm">流量趋势</CardTitle>
            <div className="flex gap-1">
              {[1, 7, 14, 30].map((d) => (
                <Button
                  key={d}
                  variant={trendDays === d ? 'secondary' : 'ghost'}
                  size="xs"
                  onClick={() => setTrendDays(d)}
                >
                  {d === 1 ? '24 小时' : `${d} 天`}
                </Button>
              ))}
            </div>
          </div>
        </CardHeader>
        <CardContent>
          {trend.loading ? <Skeleton className="h-44 w-full" /> : null}
          {trend.error ? (
            <div className="text-xs text-destructive">趋势加载失败：{trend.error}</div>
          ) : null}
          {!trend.loading && !trend.error ? (
            <TrendChart points={trend.data ?? []} />
          ) : null}
        </CardContent>
      </Card>

      {dns.loading ? <Skeleton className="h-40 w-full" /> : null}

      {dns.error ? (
        <Alert variant="destructive">
          <AlertTitle>加载 DNS 记录失败</AlertTitle>
          <AlertDescription>{dns.error}</AlertDescription>
        </Alert>
      ) : null}

      {!dns.loading && !dns.error && records.length === 0 ? (
        <Empty>
          <EmptyHeader>
            <EmptyMedia variant="icon">
              <GlobeIcon />
            </EmptyMedia>
            <EmptyTitle>该域名下暂无 DNS 记录</EmptyTitle>
            <EmptyDescription>
              {currentZone} 目前没有配置任何解析记录，点击「添加记录」新建一条。
            </EmptyDescription>
          </EmptyHeader>
        </Empty>
      ) : null}

      {!dns.loading && !dns.error && filtered.length > 0 ? (
        <div className="rounded-lg border">
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead className="w-10">
                  <Checkbox
                    checked={
                      filtered.length > 0 && filtered.every((r) => selectedIds.has(r.id))
                    }
                    onCheckedChange={(v) => toggleAll(Boolean(v))}
                    aria-label="全选当前记录"
                  />
                </TableHead>
                <TableHead className="w-20">类型</TableHead>
                <TableHead>名称</TableHead>
                <TableHead>内容</TableHead>
                <TableHead className="w-24">代理</TableHead>
                <TableHead className="w-20">TTL</TableHead>
                <TableHead className="w-24 text-right">操作</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {filtered.map((record) => (
                <TableRow
                  key={record.id}
                  data-selected={selectedIds.has(record.id) || undefined}
                  className="data-selected:bg-accent/40"
                >
                  <TableCell>
                    <Checkbox
                      checked={selectedIds.has(record.id)}
                      onCheckedChange={(v) => {
                        setSelectedIds((prev) => {
                          const next = new Set(prev)
                          if (v) next.add(record.id)
                          else next.delete(record.id)
                          return next
                        })
                      }}
                      aria-label={`选择 ${record.name}`}
                    />
                  </TableCell>
                  <TableCell>
                    <Badge variant="secondary">{record.type}</Badge>
                  </TableCell>
                  <TableCell className="font-mono text-xs">{record.name}</TableCell>
                  <TableCell className="max-w-md truncate font-mono text-xs">
                    {record.content}
                  </TableCell>
                  <TableCell>
                    {PROXIABLE.includes(record.type) ? (
                      record.proxied ? (
                        <Badge>已代理</Badge>
                      ) : (
                        <span className="text-xs text-muted-foreground">DNS only</span>
                      )
                    ) : (
                      <span className="text-xs text-muted-foreground">—</span>
                    )}
                  </TableCell>
                  <TableCell className="text-xs">
                    {record.ttl === 1 ? '自动' : record.ttl}
                  </TableCell>
                  <TableCell className="text-right">
                    <div className="flex justify-end gap-1">
                      <Button
                        variant="ghost"
                        size="icon-xs"
                        aria-label="编辑记录"
                        onClick={() => {
                          setActiveRecord(record)
                          setDialog('edit')
                        }}
                      >
                        <PencilIcon />
                      </Button>
                      <Button
                        variant="ghost"
                        size="icon-xs"
                        className="text-destructive hover:bg-destructive/10 hover:text-destructive"
                        aria-label="删除记录"
                        onClick={() => {
                          setActiveRecord(record)
                          setDialog('delete')
                        }}
                      >
                        <Trash2Icon />
                      </Button>
                    </div>
                  </TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
        </div>
      ) : null}

      {!dns.loading && !dns.error && records.length > 0 && filtered.length === 0 ? (
        <Empty>
          <EmptyHeader>
            <EmptyTitle>没有匹配的记录</EmptyTitle>
            <EmptyDescription>尝试清空过滤条件或切换类型。</EmptyDescription>
          </EmptyHeader>
        </Empty>
      ) : null}

      <DnsRecordDialog
        open={dialog === 'create' || dialog === 'edit'}
        mode={dialog === 'edit' ? 'edit' : 'create'}
        accountName={accountName}
        zone={currentZone}
        record={activeRecord}
        onClose={() => {
          setDialog(null)
          setActiveRecord(null)
        }}
        onSaved={handleChanged}
      />

      <DeleteDnsRecordDialog
        open={dialog === 'delete'}
        accountName={accountName}
        zone={currentZone}
        record={activeRecord}
        onClose={() => {
          setDialog(null)
          setActiveRecord(null)
        }}
        onDeleted={handleChanged}
      />
    </div>
  )
}
