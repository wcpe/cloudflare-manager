import { useState } from 'react'
import { CheckCircle2Icon, RefreshCwIcon } from 'lucide-react'
import { api } from '@/api'
import { useAsyncData, invalidate } from '@/lib/useAsyncData'
import { AppealDialog } from '@/components/AppealDialog'
import { Alert, AlertDescription, AlertTitle } from '@/components/ui/alert'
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
  Empty,
  EmptyDescription,
  EmptyHeader,
  EmptyMedia,
  EmptyTitle,
} from '@/components/ui/empty'
import { Tabs, TabsList, TabsTrigger } from '@/components/ui/tabs'
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '@/components/ui/table'

// 举报类型的中文说明。
//
// 这张表是唯一来源：筛选下拉、表格徽章、详情都从这里取，
// 避免出现「下拉写着 PHISH 钓鱼、表格却只显示 PHISH」的不一致。
//
// short 用于表格徽章（窄），full 用于下拉与提示（完整解释）。
const REPORT_TYPE_MAP = {
  PHISH: { short: '钓鱼', full: 'PHISH 钓鱼站点' },
  TM: { short: '商标', full: 'TM 商标侵权' },
  DMCA: { short: '版权', full: 'DMCA 版权侵权' },
  GEN: { short: '通用', full: 'GEN 通用滥用' },
  THREAT: { short: '威胁', full: 'THREAT 威胁与恶意内容' },
  EMER: { short: '紧急', full: 'EMER 紧急处置' },
  REG_WHO: { short: '注册信息', full: 'REG_WHO 域名注册信息滥用' },
  NCSEI: { short: '儿童安全', full: 'NCSEI 儿童性剥削内容' },
  NETWORK: { short: '网络', full: 'NETWORK 网络层滥用' },
  COPYRIGHT: { short: '版权', full: 'COPYRIGHT 版权侵权' },
  TRADEMARK: { short: '商标', full: 'TRADEMARK 商标侵权' },
  FRAUD: { short: '欺诈', full: 'FRAUD 欺诈' },
  MALWARE: { short: '恶意软件', full: 'MALWARE 恶意软件' },
  SPAM: { short: '垃圾信息', full: 'SPAM 垃圾信息' },
  OTHER: { short: '其他', full: 'OTHER 其他' },
}

// 举报类型的下拉选项。由映射表派生，新增类型只需改上面一处。
const REPORT_TYPES = [
  { value: 'all', label: '全部类型' },
  ...Object.entries(REPORT_TYPE_MAP).map(([value, v]) => ({
    value,
    label: v.full,
  })),
]

// 处置（mitigation）类型的英文原文 -> 中文。
// 这些值来自 Cloudflare 的 mitigations 子资源，未收录的按原文显示。
const MITIGATION_TYPE_MAP = {
  phishing_interstitial: '钓鱼拦截页',
  phishing: '钓鱼处置',
  malware_interstitial: '恶意软件拦截页',
  malware: '恶意软件处置',
  trademark: '商标处置',
  trademark_interstitial: '商标拦截页',
  copyright: '版权处置',
  dmca: 'DMCA 下架',
  abuse: '滥用处置',
  url_pattern: 'URL 模式',
}

// 处置对象类型的英文 -> 中文
const ENTITY_TYPE_MAP = {
  url_pattern: 'URL 模式',
  url: 'URL',
  domain: '域名',
  hostname: '主机名',
  ip: 'IP 地址',
}

const REPORT_STATUS = [
  { value: 'all', label: '全部状态' },
  { value: 'accepted', label: '已认定' },
  { value: 'in_review', label: '审核中' },
]

// 处置状态。cancelled / removed 是终态，能拉到已结案的举报。
const MITIGATION_STATUS = [
  { value: 'all', label: '全部处置' },
  { value: 'pending', label: '待生效' },
  { value: 'active', label: '生效中' },
  { value: 'in_review', label: '复议中' },
  { value: 'cancelled', label: '已取消' },
  { value: 'removed', label: '已撤销' },
]

const SORT_OPTIONS = [
  { value: 'cdate DESC', label: '时间 新→旧' },
  { value: 'cdate ASC', label: '时间 旧→新' },
  { value: 'status ASC', label: '状态' },
  { value: 'type ASC', label: '类型' },
  { value: 'domain ASC', label: '域名' },
]

const statusLabel = {
  accepted: '已认定',
  in_review: '审核中',
  denied: '已驳回',
  pending: '待处理',
}

// 处置（mitigation）自己的状态词，与举报状态是两套不同的取值，
// 混用同一张表会显示成英文原文（active / removed）。
const mitigationStatusLabel = {
  active: '生效中',
  pending: '待生效',
  in_review: '复议中',
  cancelled: '已取消',
  removed: '已撤销',
}

// 类型取值转中文短标签（表格徽章用）。
// 未收录的类型保留原文，避免把未知类型吞成「未知」而看不出实际值。
function typeShort(raw) {
  if (!raw) return '—'
  return REPORT_TYPE_MAP[raw]?.short ?? raw
}

// 类型取值转中文完整说明（tooltip / 详情用）
function typeFull(raw) {
  if (!raw) return '—'
  return REPORT_TYPE_MAP[raw]?.full ?? raw
}

function mitigationTypeLabel(raw) {
  if (!raw) return '—'
  return MITIGATION_TYPE_MAP[raw] ?? raw
}

function entityTypeLabel(raw) {
  if (!raw) return '—'
  return ENTITY_TYPE_MAP[raw] ?? raw
}

// 举报查询：received（别人举报我）与 submitted（我提交的举报）两个视角。
export function AbusePanel({ account, onUnauthorized, refreshToken = 0 }) {
  const accountName = account.name
  const [action, setAction] = useState('received')
  const [status, setStatus] = useState('all')
  const [type, setType] = useState('all')
  // 本次新增的筛选维度
  const [mitigationStatus, setMitigationStatus] = useState('all')
  const [search, setSearch] = useState('')
  const [domain, setDomain] = useState('')
  const [dateFrom, setDateFrom] = useState('')
  const [dateTo, setDateTo] = useState('')
  const [sort, setSort] = useState('cdate DESC')
  const [page, setPage] = useState(1)
  const [pageSize, setPageSize] = useState(20)
  const [expanded, setExpanded] = useState(null)
  const [reloadKey, setReloadKey] = useState(0)
  // 复议对话框：记录目标举报与其处置明细
  const [appealTarget, setAppealTarget] = useState(null)

  // 组装查询参数。值为 all 或空字符串时表示不加该条件。
  const filterParams = {
    action,
    status: status === 'all' ? undefined : status,
    type: type === 'all' ? undefined : type,
    mitigationStatus: mitigationStatus === 'all' ? undefined : mitigationStatus,
    search: search.trim() || undefined,
    domain: domain.trim() || undefined,
    createdAfter: dateFrom || undefined,
    createdBefore: dateTo || undefined,
    sort,
    page,
    perPage: pageSize,
  }

  const reports = useAsyncData(
    () => api.abuseReports(accountName, filterParams),
    [
      accountName,
      action,
      status,
      type,
      mitigationStatus,
      search,
      domain,
      dateFrom,
      dateTo,
      sort,
      page,
      pageSize,
      reloadKey,
      refreshToken,
    ],
    {
      onUnauthorized,
      cacheKey: `abuse:${accountName}:${JSON.stringify(filterParams)}`,
    },
  )

  // 任一筛选变化都回到第 1 页，否则会停在空页上
  function resetPage() {
    setPage(1)
    setExpanded(null)
  }

  // 分页信息由服务端返回
  const pageInfo = {
    page: reports.data?.page ?? 1,
    perPage: reports.data?.perPage ?? pageSize,
    total: reports.data?.total ?? 0,
    get totalPages() {
      return Math.max(1, Math.ceil(this.total / (this.perPage || 20)))
    },
  }

  return (
    <div className="flex flex-col gap-4">
      <div className="flex flex-wrap items-center gap-3">
        <Tabs
          value={action}
          onValueChange={(next) => {
            setAction(next)
            setExpanded(null)
          }}
        >
          <TabsList>
            <TabsTrigger value="received">收到的举报</TabsTrigger>
            <TabsTrigger value="submitted">我提交的举报</TabsTrigger>
          </TabsList>
        </Tabs>

        {/* 状态与类型筛选只对 received 有意义，submitted 接口不支持这两个参数 */}
        {action === 'received' ? (
          <>
            <Select
              value={status}
              onValueChange={(v) => {
                setStatus(v)
                setExpanded(null)
              }}
            >
              <SelectTrigger className="w-32">
                <SelectValue>
                  {(v) => REPORT_STATUS.find((o) => o.value === v)?.label ?? v}
                </SelectValue>
              </SelectTrigger>
              <SelectContent>
                {REPORT_STATUS.map((opt) => (
                  <SelectItem key={opt.value} value={opt.value}>
                    {opt.label}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>

            <Select
              value={type}
              onValueChange={(v) => {
                setType(v)
                setExpanded(null)
              }}
            >
              <SelectTrigger className="w-44">
                <SelectValue>
                  {(v) => REPORT_TYPES.find((o) => o.value === v)?.label ?? v}
                </SelectValue>
              </SelectTrigger>
              <SelectContent>
                {REPORT_TYPES.map((opt) => (
                  <SelectItem key={opt.value} value={opt.value}>
                    {opt.label}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
          </>
        ) : null}

        <Button
          variant="outline"
          size="sm"
          className="ml-auto"
          onClick={() => setReloadKey((k) => k + 1)}
        >
          <RefreshCwIcon />
          刷新
        </Button>
      </div>

      {/* 第二行筛选：处置状态、时间范围、搜索、排序 */}
      {action === 'received' ? (
        <div className="flex flex-wrap items-center gap-2 rounded-md border bg-muted/20 p-2">
          <Select
            value={mitigationStatus}
            onValueChange={(v) => {
              setMitigationStatus(v)
              resetPage()
            }}
          >
            <SelectTrigger className="h-8 w-32">
              <SelectValue>
                {(v) => MITIGATION_STATUS.find((o) => o.value === v)?.label ?? v}
              </SelectValue>
            </SelectTrigger>
            <SelectContent>
              {MITIGATION_STATUS.map((opt) => (
                <SelectItem key={opt.value} value={opt.value}>
                  {opt.label}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>

          <div className="flex items-center gap-1">
            <Input
              type="date"
              value={dateFrom}
              onChange={(e) => {
                setDateFrom(e.target.value)
                resetPage()
              }}
              className="h-8 w-36 text-xs"
              aria-label="起始日期"
            />
            <span className="text-xs text-muted-foreground">至</span>
            <Input
              type="date"
              value={dateTo}
              onChange={(e) => {
                setDateTo(e.target.value)
                resetPage()
              }}
              className="h-8 w-36 text-xs"
              aria-label="结束日期"
            />
          </div>

          <Input
            placeholder="搜索单号或域名"
            value={search}
            onChange={(e) => {
              setSearch(e.target.value)
              resetPage()
            }}
            className="h-8 w-40 text-xs"
          />

          <Input
            placeholder="按域名过滤"
            value={domain}
            onChange={(e) => {
              setDomain(e.target.value)
              resetPage()
            }}
            className="h-8 w-36 text-xs"
          />

          <Select
            value={sort}
            onValueChange={(v) => {
              setSort(v)
              resetPage()
            }}
          >
            <SelectTrigger className="h-8 w-32">
              <SelectValue>
                {(v) => SORT_OPTIONS.find((o) => o.value === v)?.label ?? v}
              </SelectValue>
            </SelectTrigger>
            <SelectContent>
              {SORT_OPTIONS.map((opt) => (
                <SelectItem key={opt.value} value={opt.value}>
                  {opt.label}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>

          {/* 有任意筛选条件时给个一键清空 */}
          {mitigationStatus !== 'all' || search || domain || dateFrom || dateTo ? (
            <Button
              variant="ghost"
              size="xs"
              onClick={() => {
                setMitigationStatus('all')
                setSearch('')
                setDomain('')
                setDateFrom('')
                setDateTo('')
                resetPage()
              }}
            >
              清空筛选
            </Button>
          ) : null}
        </div>
      ) : null}

      {reports.loading ? <Skeleton className="h-40 w-full" /> : null}

      {reports.error ? (
        <Alert variant="destructive">
          <AlertTitle>加载举报失败</AlertTitle>
          <AlertDescription>{reports.error}</AlertDescription>
        </Alert>
      ) : null}

      {!reports.loading && !reports.error
        ? action === 'received'
          ? (
              <ReceivedReports
                data={reports.data}
                accountName={accountName}
                expanded={expanded}
                onToggle={(id) => setExpanded(expanded === id ? null : id)}
                onUnauthorized={onUnauthorized}
                onAppeal={(report, mitigations) => setAppealTarget({ report, mitigations })}
              />
            )
          : <SubmittedReports data={reports.data} />
        : null}

      {/* 分页 */}
      {action === 'received' && !reports.loading && !reports.error && pageInfo.total > 0 ? (
        <div className="flex flex-wrap items-center gap-3 text-xs">
          <span className="text-muted-foreground">
            共 {pageInfo.total} 条 · 第 {pageInfo.page} / {pageInfo.totalPages} 页
          </span>
          <div className="ml-auto flex items-center gap-2">
            <Select
              value={String(pageSize)}
              onValueChange={(v) => {
                setPageSize(Number(v))
                resetPage()
              }}
            >
              <SelectTrigger className="h-7 w-24 text-xs">
                <SelectValue>{(v) => `每页 ${v}`}</SelectValue>
              </SelectTrigger>
              <SelectContent>
                {[10, 20, 50, 100].map((n) => (
                  <SelectItem key={n} value={String(n)}>
                    每页 {n}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
            <Button
              variant="outline"
              size="xs"
              disabled={pageInfo.page <= 1}
              onClick={() => {
                setPage((p) => Math.max(1, p - 1))
                setExpanded(null)
              }}
            >
              上一页
            </Button>
            <Button
              variant="outline"
              size="xs"
              disabled={pageInfo.page >= pageInfo.totalPages}
              onClick={() => {
                setPage((p) => p + 1)
                setExpanded(null)
              }}
            >
              下一页
            </Button>
          </div>
        </div>
      ) : null}

      <AppealDialog
        open={Boolean(appealTarget)}
        accountName={accountName}
        report={appealTarget?.report}
        mitigations={appealTarget?.mitigations}
        onClose={() => setAppealTarget(null)}
        onAppealed={() => {
          // 复议后处置状态会变，把该举报的处置缓存失效并刷新列表
          if (appealTarget?.report?.id) {
            invalidate(`mitigations:${accountName}:${appealTarget.report.id}`)
          }
          setAppealTarget(null)
          setReloadKey((k) => k + 1)
        }}
      />
    </div>
  )
}

function ReceivedReports({ data, accountName, expanded, onToggle, onUnauthorized, onAppeal }) {
  // 接口在无举报时返回 reports: null，与空数组语义相同，都是「没有」
  if (data?.empty || !data?.reports || data.reports.length === 0) {
    return (
      <Empty>
        <EmptyHeader>
          <EmptyMedia variant="icon">
            <CheckCircle2Icon />
          </EmptyMedia>
          <EmptyTitle>没有符合条件的举报</EmptyTitle>
          <EmptyDescription>
            当前筛选条件下没有生效中的滥用举报，账户处于正常状态。
          </EmptyDescription>
        </EmptyHeader>
      </Empty>
    )
  }

  return (
    <div className="rounded-lg border">
      {/* table-fixed 让列宽按下面声明的比例分配，
          而不是由内容撑开：单号是定长 16 位十六进制，
          交给 auto 布局会按字体宽度抢走空间，把域名列挤成一条。 */}
      <Table className="table-fixed">
        <TableHeader>
          <TableRow>
            <TableHead className="w-[7.5rem]">单号</TableHead>
            <TableHead>域名</TableHead>
            <TableHead className="w-20">类型</TableHead>
            <TableHead className="w-20">状态</TableHead>
            <TableHead className="w-32">时间</TableHead>
            <TableHead className="w-16 text-right">操作</TableHead>
          </TableRow>
        </TableHeader>
        <TableBody>
          {data.reports.map((report) => (
            <ReportRow
              key={report.id}
              report={report}
              accountName={accountName}
              expanded={expanded === report.id}
              onToggle={() => onToggle(report.id)}
              onUnauthorized={onUnauthorized}
              onAppeal={onAppeal}
            />
          ))}
        </TableBody>
      </Table>
    </div>
  )
}

function ReportRow({ report, accountName, expanded, onToggle, onUnauthorized, onAppeal }) {
  // 列表接口自带 mitigation_summary，不展开也能看出有没有处置在进行。
  // 之前只在展开的详情里汇总，收起的行看不出「有没有被下架」。
  const ms = report.mitigation_summary ?? {}
  const activeCount = ms.active_count ?? 0
  const reviewCount = ms.in_review_count ?? 0
  const pendingCount = ms.pending_count ?? 0
  const removedCount = ms.removed_count ?? 0

  return (
    <>
      <TableRow>
        <TableCell className="truncate font-mono text-[11px]" title={report.id}>
          {report.id}
        </TableCell>
        <TableCell className="truncate text-xs" title={report.domain}>
          <div className="flex flex-col gap-0.5">
            <span className="truncate">{report.domain}</span>
            {/* 处置摘要：让用户不展开就知道这条举报有没有真的下架 */}
            {activeCount > 0 || reviewCount > 0 || pendingCount > 0 || removedCount > 0 ? (
              <span className="flex flex-wrap gap-1 text-[10px] text-muted-foreground">
                {activeCount > 0 ? <span className="text-destructive">生效 {activeCount}</span> : null}
                {pendingCount > 0 ? <span>待生效 {pendingCount}</span> : null}
                {reviewCount > 0 ? <span>复议中 {reviewCount}</span> : null}
                {removedCount > 0 ? <span>已撤销 {removedCount}</span> : null}
              </span>
            ) : null}
          </div>
        </TableCell>
        <TableCell>
          {/* 显示中文短标签，原文放进 title 便于对照 Cloudflare 控制台 */}
          <Badge variant="secondary" title={typeFull(report.type)}>
            {typeShort(report.type)}
          </Badge>
        </TableCell>
        <TableCell>
          <Badge
            variant={
              report.status === 'accepted'
                ? 'destructive'
                : report.status === 'denied'
                  ? 'secondary'
                  : 'outline'
            }
          >
            {statusLabel[report.status] ?? report.status}
          </Badge>
        </TableCell>
        <TableCell className="text-xs whitespace-nowrap">
          {/* 日期与时间用固定宽度字体，避免数字宽度不一致导致列跳动 */}
          {report.cdate
            ? new Date(report.cdate).toLocaleString('zh-CN', { hour12: false })
            : '—'}
        </TableCell>
        <TableCell className="text-right">
          <Button
            type="button"
            variant="link"
            size="xs"
            className="h-auto p-0 text-xs"
            onClick={onToggle}
          >
            {expanded ? '收起' : '详情'}
          </Button>
        </TableCell>
      </TableRow>

      {expanded ? (
        <TableRow>
          <TableCell colSpan={6} className="bg-muted/40">
            <ReportDetail
              report={report}
              accountName={accountName}
              onUnauthorized={onUnauthorized}
              onAppeal={onAppeal}
            />
          </TableCell>
        </TableRow>
      ) : null}
    </>
  )
}

// ReportDetail 在展开时才拉取单条举报的完整详情。
//
// 列表接口只给摘要（id/domain/type/status/cdate/mitigation_summary），
// 举报理由、涉及作品、被举报 URL 都只存在于单条详情里。
// 因此这里必须单独请求，否则这些字段永远显示 —。
function ReportDetail({ report, accountName, onUnauthorized, onAppeal }) {
  const summary = report.mitigation_summary ?? {}

  const detail = useAsyncData(
    () => api.abuseReportDetail(accountName, report.id),
    [accountName, report.id],
    { onUnauthorized, cacheKey: `abuseDetail:${accountName}:${report.id}` },
  )

  const full = detail.data?.report ?? {}
  // 详情未到之前先用列表里的摘要字段兜底，避免闪空
  const justification = full.justification ?? report.justification ?? ''
  const originalWork = full.original_work ?? report.original_work ?? ''
  const urls = full.urls ?? report.urls ?? []

  return (
    <div className="flex flex-col gap-4 py-2">
      {detail.error ? (
        <div className="text-xs text-destructive">举报详情加载失败：{detail.error}</div>
      ) : null}

      <div className="grid grid-cols-1 gap-4 text-xs sm:grid-cols-2">
        {/* 举报理由与涉及作品常常是整段英文，占满整行才不会被挤成细条 */}
        <Field
          label="举报理由"
          full
          value={
            detail.loading && !justification ? (
              <Skeleton className="h-3 w-32" />
            ) : (
              justification || '举报方未填写'
            )
          }
        />
        <Field
          label="涉及作品或品牌"
          full
          value={
            detail.loading && !originalWork ? (
              <Skeleton className="h-3 w-32" />
            ) : (
              originalWork || '举报方未填写'
            )
          }
        />
        <Field label="举报类型" value={typeFull(full.type ?? report.type)} />
        <Field
          label="当前状态"
          value={statusLabel[full.status ?? report.status] ?? (full.status ?? report.status) ?? '—'}
        />
        <Field
          label="举报单号"
          value={<span className="font-mono">{report.id}</span>}
        />
        <Field label="被举报域名" value={report.domain || '—'} />
        <Field
          label="举报时间"
          value={
            report.cdate ? new Date(report.cdate).toLocaleString('zh-CN', { hour12: false }) : '—'
          }
        />
        <Field
          label="等待期"
          value={
            (full.has_pending_notice ?? report.has_pending_notice)
              ? '处于通知与下架等待期'
              : '否'
          }
        />
        <Field
          label="处置汇总"
          value={`已确认 ${summary.accepted_url_count ?? 0} · 生效 ${summary.active_count ?? 0} · 审核中 ${summary.in_review_count ?? 0} · 待生效 ${summary.pending_count ?? 0} · 已取消 ${summary.cancelled_count ?? 0} · 已撤销 ${summary.removed_count ?? 0}`}
        />
        <Field
          label="已转交外部主机商"
          value={summary.external_host_notified ? '是' : '否'}
        />
        <Field
          label="举报人"
          value={
            full.submitter?.company ??
            full.submitter?.name ??
            full.submitter?.email ??
            // 该接口不返回举报人信息时如实说明，而不是留一个 — 让人以为加载失败
            'Cloudflare 未提供'
          }
        />
      </div>

      {Array.isArray(urls) && urls.length > 0 ? (
        <div className="min-w-0 text-xs">
          <div className="text-muted-foreground">被举报 URL（{urls.length} 个）</div>
          <ul className="mt-1 flex flex-col gap-0.5">
            {urls.map((u) => (
              <li key={u} className="font-mono break-all">
                {u}
              </li>
            ))}
          </ul>
        </div>
      ) : detail.loading ? null : (
        // 明确告知没有 URL，而不是留空白让人以为是加载失败
        <div className="text-xs text-muted-foreground">该举报未列出具体 URL。</div>
      )}

      {/* 处置明细需要单独请求 mitigations 子资源 */}
      <MitigationList
        accountName={accountName}
        reportId={report.id}
        onUnauthorized={onUnauthorized}
        onAppeal={(mitigations) => onAppeal?.(report, mitigations)}
      />
    </div>
  )
}

// 读取某条举报的处置明细。没有处置时后端返回空数组。
function MitigationList({ accountName, reportId, onUnauthorized, onAppeal }) {
  const mitigations = useAsyncData(
    () => api.abuseMitigations(accountName, reportId),
    [accountName, reportId],
    { onUnauthorized, cacheKey: `mitigations:${accountName}:${reportId}` },
  )

  if (mitigations.loading) return <Skeleton className="h-12 w-full" />

  if (mitigations.error) {
    return (
      <div className="text-xs text-muted-foreground">
        处置明细加载失败：{mitigations.error}
      </div>
    )
  }

  const list = mitigations.data?.mitigations ?? []
  if (list.length === 0) {
    return (
      <div className="text-xs text-muted-foreground">
        该举报尚未产生处置动作（未下架任何 URL）。
      </div>
    )
  }

  // 只有处于生效中/待生效的处置才值得复议
  const appealableCount = list.filter(
    (m) => m.status === 'active' || m.status === 'pending',
  ).length

  return (
    <div className="text-xs">
      <div className="mb-1 flex items-center justify-between">
        <span className="text-muted-foreground">处置明细（共 {list.length} 条）</span>
        {appealableCount > 0 ? (
          <Button
            type="button"
            variant="outline"
            size="xs"
            onClick={() => onAppeal?.(list)}
          >
            申请复议（{appealableCount} 条可复议）
          </Button>
        ) : null}
      </div>
      <div className="rounded-md border">
        <Table>
          <TableHeader>
            <TableRow>
              <TableHead className="h-8 text-xs">URL</TableHead>
              <TableHead className="h-8 w-28 text-xs">处置类型</TableHead>
              <TableHead className="h-8 w-24 text-xs">状态</TableHead>
              <TableHead className="h-8 w-36 text-xs">生效时间</TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            {list.map((item, index) => (
              <TableRow key={item.id ?? index}>
                <TableCell className="font-mono text-[11px] break-all">
                  {/* Cloudflare 的字段是 entity_id（形如 ah1.me/c/IDF/a/xxx），
                      不是 url；早期只认 url 导致整列显示 — */}
                  {item.entity_id ?? item.url ?? item.action ?? '—'}
                </TableCell>
                <TableCell className="text-[11px]">
                  <div className="flex flex-col">
                    <span>{mitigationTypeLabel(item.type ?? item.mitigation_type)}</span>
                    {/* 处置对象类型（URL 模式 / 域名等）同样需要中文 */}
                    {item.entity_type ? (
                      <span className="text-[10px] text-muted-foreground">
                        {entityTypeLabel(item.entity_type)}
                      </span>
                    ) : null}
                  </div>
                </TableCell>
                <TableCell className="text-[11px]">
                  {item.status ? (
                    <Badge
                      variant={
                        item.status === 'active'
                          ? 'destructive'
                          : item.status === 'removed'
                            ? 'secondary'
                            : 'outline'
                      }
                      className="h-4 px-1.5 text-[10px]"
                    >
                      {mitigationStatusLabel[item.status] ?? item.status}
                    </Badge>
                  ) : (
                    '—'
                  )}
                </TableCell>
                <TableCell className="text-[11px]">
                  {item.effective_date ?? item.cdate
                    ? new Date(item.effective_date ?? item.cdate).toLocaleString('zh-CN')
                    : '—'}
                </TableCell>
              </TableRow>
            ))}
          </TableBody>
        </Table>
      </div>
    </div>
  )
}

// Field 是详情里的一个「标签 + 值」条目。
//
// min-w-0 不能省：它作为 grid 子项时，最小宽度默认是内容宽度，
// 长文本（举报理由常常是整段英文）撑不破容器就会溢出到相邻列，
// 视觉上就是两段文字叠在一起。配合 break-words 让它正常折行。
function Field({ label, value, full }) {
  return (
    <div className={full ? 'min-w-0 sm:col-span-2' : 'min-w-0'}>
      <div className="mb-0.5 text-muted-foreground">{label}</div>
      <div className="break-words whitespace-pre-wrap">{value}</div>
    </div>
  )
}

function SubmittedReports({ data }) {
  const list = data?.submitted ?? []
  if (list.length === 0) {
    return (
      <Empty>
        <EmptyHeader>
          <EmptyTitle>尚未提交过举报</EmptyTitle>
          <EmptyDescription>你还没有通过该账户提交过滥用举报。</EmptyDescription>
        </EmptyHeader>
      </Empty>
    )
  }

  return (
    <div className="rounded-lg border">
      <Table>
        <TableHeader>
          <TableRow>
            <TableHead>单号</TableHead>
            <TableHead>域名</TableHead>
            <TableHead className="w-24">状态</TableHead>
            <TableHead className="w-36">提交时间</TableHead>
            <TableHead>驳回原因</TableHead>
          </TableRow>
        </TableHeader>
        <TableBody>
          {list.map((report) => (
            <TableRow key={report.id}>
              <TableCell className="font-mono text-[11px]">{report.id}</TableCell>
              <TableCell className="text-xs">{report.domain}</TableCell>
              <TableCell>
                <Badge
                  variant={
                    report.status === 'accepted'
                      ? 'default'
                      : report.status === 'denied'
                        ? 'destructive'
                        : 'outline'
                  }
                >
                  {statusLabel[report.status] ?? report.status}
                </Badge>
              </TableCell>
              <TableCell className="text-xs">
                {report.cdate ? new Date(report.cdate).toLocaleString('zh-CN') : '—'}
              </TableCell>
              <TableCell className="text-xs">{report.denial_reason ?? '—'}</TableCell>
            </TableRow>
          ))}
        </TableBody>
      </Table>
    </div>
  )
}
