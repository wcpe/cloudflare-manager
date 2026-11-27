import { useMemo, useState } from 'react'
import {
  AlertTriangleIcon,
  ArrowLeftIcon,
  CheckCircle2Icon,
  DownloadIcon,
  GlobeIcon,
  KeyRoundIcon,
  MailIcon,
  NetworkIcon,
  RefreshCwIcon,
  UserRoundIcon,
  XCircleIcon,
} from 'lucide-react'
import { api } from '@/api'
import { notifier } from '@/components/NotificationCenter'
import { R2CredentialDialog } from '@/components/R2CredentialDialog'
import { LoginCredentialField } from '@/components/LoginCredentialField'
import { useAsyncData } from '@/lib/useAsyncData'
import {
  AddAccountDialog,
  DeleteAccountDialog,
  EditAccountDialog,
} from '@/components/AccountDialogs'
import { Alert, AlertDescription, AlertTitle } from '@/components/ui/alert'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card'
import { Checkbox } from '@/components/ui/checkbox'
import { Tooltip, TooltipContent, TooltipTrigger } from '@/components/ui/tooltip'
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
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'
import { Skeleton } from '@/components/ui/skeleton'
import { Switch } from '@/components/ui/switch'

// 账号列表页面：集中展示全部账户及其关键信息，支持搜索与增删改。
// 与侧边栏的区别是这里信息更全，且可以横向对比多个账户。
// 共享的空数组常量。
// 用 `?? []` 每次渲染都会产生新引用，使依赖它的 useMemo 全部失效——
// 这是 React 里最常见的隐性性能问题。
const EMPTY_LIST = []

export function AccountsPage({ onBack, onChanged }) {
  const [keyword, setKeyword] = useState('')
  const [reloadKey, setReloadKey] = useState(0)
  const [dialog, setDialog] = useState(null)
  const [dialogAccount, setDialogAccount] = useState(null)
  // R2 凭据对话框的目标账户
  const [r2Account, setR2Account] = useState(null)
  // 批量拉取身份的进行状态
  const [fetchingIdentities, setFetchingIdentities] = useState(false)

  const data = useAsyncData(
    async () => {
      const [list, summaries, r2] = await Promise.all([
        api.accounts(),
        api.accountSummaries(),
        // R2 凭据取不到不应阻断整个页面，单独容错
        api.r2Credentials().catch(() => ({ credentials: [] })),
      ])
      return {
        list: list.accounts ?? [],
        summaries: summaries.summaries ?? [],
        r2: r2.credentials ?? [],
      }
    },
    [reloadKey],
    { cacheKey: `accountsPage:${reloadKey}` },
  )

  // 账户名 -> 摘要
  const summaryMap = useMemo(() => {
    const map = {}
    for (const s of data.data?.summaries ?? []) map[s.name] = s
    return map
  }, [data.data])

  // accountId -> R2 凭据
  const r2Map = useMemo(() => {
    const map = {}
    for (const c of data.data?.r2 ?? []) map[c.accountId] = c
    return map
  }, [data.data])

  // 空数组用常量，避免每次渲染产生新引用而让下游 useMemo 全部失效
  const accounts = useMemo(() => data.data?.list ?? EMPTY_LIST, [data.data])

  const filtered = useMemo(() => {
    const kw = keyword.trim().toLowerCase()
    if (!kw) return accounts
    return accounts.filter(
      (a) =>
        a.name.toLowerCase().includes(kw) ||
        (a.accountId ?? '').toLowerCase().includes(kw) ||
        (a.remark ?? '').toLowerCase().includes(kw) ||
        (summaryMap[a.name]?.email ?? '').toLowerCase().includes(kw),
    )
  }, [accounts, keyword, summaryMap])

  function handleChanged() {
    setDialog(null)
    setDialogAccount(null)
    setR2Account(null)
    setReloadKey((k) => k + 1)
    // 通知外层（App）账户列表变了，侧边栏需要同步
    onChanged?.()
  }

  // 批量拉取身份信息。cfat_ token 无法访问 /user，
  // 实际是从 /accounts/{id} 的账户名解析出邮箱，可能有解析不出的情况。
  async function handleFetchIdentities() {
    if (fetchingIdentities) return
    setFetchingIdentities(true)
    try {
      const res = await api.fetchAllIdentities()
      const failed = (res.results ?? []).filter((r) => !r.fetched)
      if (failed.length === 0) {
        notifier.success('已拉取全部账户身份', `${res.success} 个账户`)
      } else {
        notifier.warning(
          `已拉取 ${res.success} / ${res.total}`,
          failed.map((f) => `${f.name}：${f.error}`).join('；'),
        )
      }
      setReloadKey((k) => k + 1)
    } catch (err) {
      notifier.error('拉取身份失败', err.message)
    } finally {
      setFetchingIdentities(false)
    }
  }

  return (
    <div className="flex h-full flex-col">
      <header className="flex h-14 shrink-0 items-center gap-3 border-b border-border bg-card px-6">
        <Button variant="ghost" size="sm" onClick={onBack}>
          <ArrowLeftIcon />
          返回
        </Button>
        <span className="text-muted-foreground">/</span>
        <h1 className="text-base font-semibold tracking-tight">账号列表</h1>
        <span className="text-xs text-muted-foreground">
          共 {accounts.length} 个账户
        </span>
      </header>

      <main className="flex-1 overflow-y-auto bg-muted/30 p-6">
        <div className="flex flex-col gap-4">
          {/* 工具栏 */}
          <div className="flex flex-wrap items-center gap-3">
            <Input
              placeholder="按名称 / account_id / 备注 / 邮箱搜索"
              value={keyword}
              onChange={(e) => setKeyword(e.target.value)}
              className="w-80"
            />
            <span className="text-xs text-muted-foreground">
              {filtered.length !== accounts.length
                ? `筛选后 ${filtered.length} 个`
                : ''}
            </span>
            <div className="ml-auto flex gap-2">
              <Button variant="outline" size="sm" onClick={() => setReloadKey((k) => k + 1)}>
                <RefreshCwIcon />
                刷新
              </Button>
              <Button
                variant="outline"
                size="sm"
                onClick={handleFetchIdentities}
                disabled={fetchingIdentities || accounts.length === 0}
                title="从 Cloudflare 拉取邮箱与用户名"
              >
                <UserRoundIcon className={fetchingIdentities ? 'animate-pulse' : undefined} />
                {fetchingIdentities ? '拉取中…' : '拉取身份'}
              </Button>
              <ExportMenu />
              <Button
                size="sm"
                onClick={() => {
                  setDialogAccount(null)
                  setDialog('add')
                }}
              >
                + 添加账户
              </Button>
            </div>
          </div>

          {data.loading ? (
            <div className="grid gap-3">
              {[0, 1, 2].map((i) => (
                <Skeleton key={i} className="h-20 w-full" />
              ))}
            </div>
          ) : null}

          {data.error ? (
            <Alert variant="destructive">
              <AlertTitle>加载账户失败</AlertTitle>
              <AlertDescription>{data.error}</AlertDescription>
            </Alert>
          ) : null}

          {!data.loading && !data.error && filtered.length === 0 ? (
            <Alert>
              <AlertTitle>{accounts.length === 0 ? '还没有任何账户' : '没有匹配的账户'}</AlertTitle>
              <AlertDescription>
                {accounts.length === 0
                  ? '点击右上角「+ 添加账户」录入第一个 Cloudflare 账户。'
                  : '尝试清空搜索条件。'}
              </AlertDescription>
            </Alert>
          ) : null}

          {/* 账户卡片列表：每个账户一张卡，信息比侧边栏更全 */}
          {!data.loading && !data.error
            ? filtered.map((account) => (
                <AccountDetailCard
                  key={account.name}
                  account={account}
                  summary={summaryMap[account.name]}
                  r2={r2Map[account.accountId]}
                  onR2={() => setR2Account(account)}
                  onEdit={() => {
                    setDialogAccount(account)
                    setDialog('edit')
                  }}
                  onDelete={() => {
                    setDialogAccount(account)
                    setDialog('delete')
                  }}
                />
              ))
            : null}
        </div>
      </main>

      <AddAccountDialog
        open={dialog === 'add'}
        onClose={() => setDialog(null)}
        onSaved={handleChanged}
      />
      <EditAccountDialog
        open={dialog === 'edit'}
        account={dialogAccount}
        onClose={() => {
          setDialog(null)
          setDialogAccount(null)
        }}
        onSaved={handleChanged}
      />
      <DeleteAccountDialog
        open={dialog === 'delete'}
        account={dialogAccount}
        onClose={() => {
          setDialog(null)
          setDialogAccount(null)
        }}
        onDeleted={handleChanged}
      />
      <R2CredentialDialog
        open={Boolean(r2Account)}
        account={r2Account}
        credential={r2Account ? r2Map[r2Account.accountId] : null}
        onClose={() => setR2Account(null)}
        onChanged={() => setReloadKey((k) => k + 1)}
      />
    </div>
  )
}

// AccountDetailCard 展示单个账户的完整信息。
function AccountDetailCard({ account, summary, r2, onR2, onEdit, onDelete }) {
  const loaded = Boolean(summary)
  const reachable = summary?.reachable ?? true

  // 身份信息优先用本地库里的值（account），其次用摘要里实时解析的（summary）。
  // 来源标记决定是否加「推断」标注——解析出来的邮箱可能不是用户真实登录邮箱。
  const email = account.email || summary?.email || ''
  const emailInferred = account.emailSource !== 'manual' && Boolean(account.email)
  const username = account.username || ''

  return (
    <Card>
      <CardHeader>
        <div className="flex items-start justify-between gap-4">
          <div className="min-w-0 flex-1">
            <CardTitle className="flex items-center gap-2">
              <span className="truncate">{account.name}</span>
              <Badge variant={account.kind === 'cfat' ? 'default' : 'secondary'}>
                {account.kind}
              </Badge>
              {loaded ? (
                reachable ? (
                  <span className="flex items-center gap-1 text-xs font-normal text-emerald-600">
                    <CheckCircle2Icon className="size-3" />
                    可用
                  </span>
                ) : (
                  <span className="flex items-center gap-1 text-xs font-normal text-destructive">
                    <XCircleIcon className="size-3" />
                    不可用
                  </span>
                )
              ) : null}
            </CardTitle>
            <div className="mt-1 flex flex-col gap-0.5 text-xs text-muted-foreground">
              {email ? (
                <span className="flex items-center gap-1.5">
                  <MailIcon className="size-3" />
                  {email}
                  {emailInferred ? (
                    <Tooltip>
                      <TooltipTrigger
                        render={
                          <span className="cursor-help rounded bg-amber-500/15 px-1 text-[10px] text-amber-700 dark:text-amber-400" />
                        }
                      >
                        推断
                      </TooltipTrigger>
                      <TooltipContent side="top" className="max-w-64">
                        从 Cloudflare 账户名解析得到，可能不是你登录用的邮箱。
                        账户级 token（cfat_）无法访问 /user 接口，拿不到真实登录邮箱。
                      </TooltipContent>
                    </Tooltip>
                  ) : null}
                </span>
              ) : (
                <span className="italic">邮箱未设置（点「编辑」填写）</span>
              )}
              {username ? (
                <span className="flex items-center gap-1.5">
                  <UserRoundIcon className="size-3" />
                  {username}
                </span>
              ) : null}
              <span className="font-mono">{account.accountId || '（未配置 account_id）'}</span>
            </div>
          </div>
          <div className="flex shrink-0 gap-2">
            <Button variant="outline" size="sm" onClick={onEdit}>
              编辑
            </Button>
            <Button
              variant="outline"
              size="sm"
              className="text-destructive hover:bg-destructive/10 hover:text-destructive"
              onClick={onDelete}
            >
              删除
            </Button>
          </div>
        </div>
      </CardHeader>

      <CardContent className="flex flex-col gap-4">
        {account.remark ? (
          <div className="rounded-md bg-primary/10 px-2 py-1 text-sm text-primary">
            {account.remark}
          </div>
        ) : null}

        {/* 资源统计 */}
        <div className="grid gap-3 sm:grid-cols-3">
          <StatBox
            icon={<GlobeIcon className="size-3.5" />}
            label="域名"
            value={loaded ? `${summary.zoneCount} 个` : '—'}
            detail={
              loaded && summary.zones?.length
                ? summary.zones.join('、') + (summary.zonesMore > 0 ? ` 等` : '')
                : null
            }
          />
          <StatBox
            icon={<NetworkIcon className="size-3.5" />}
            label="Tunnel"
            value={loaded ? `${summary.tunnelCount} 个` : '—'}
            detail={
              loaded && summary.tunnelCount > 0
                ? `${summary.healthyTunnels} 个正常`
                : null
            }
          />
          <StatBox
            icon={<AlertTriangleIcon className="size-3.5" />}
            label="举报"
            value={loaded ? `${summary.abuseReportCount} 条` : '—'}
            detail={
              loaded && summary.abuseHasPending ? '含待处理' : null
            }
            danger={loaded && summary.abuseHasPending}
          />
        </div>

        {/* Cloudflare 控制台登录凭据（明文备忘） */}
        <LoginCredentialField account={account} />

        {/* R2 存储凭据 */}
        <div className="rounded-md border p-3">
          <div className="flex items-center justify-between gap-3">
            <div className="flex min-w-0 items-center gap-2">
              <KeyRoundIcon className="size-3.5 shrink-0 text-muted-foreground" />
              <span className="text-xs font-medium">R2 存储凭据</span>
              {r2 ? (
                <Badge variant="secondary" className="h-4 px-1.5 text-[10px]">
                  已配置
                </Badge>
              ) : (
                <span className="text-xs text-muted-foreground">未配置</span>
              )}
            </div>
            <Button variant="ghost" size="xs" onClick={onR2}>
              {r2 ? '管理' : '配置'}
            </Button>
          </div>
          {r2 ? (
            <div className="mt-2 grid gap-1 text-xs text-muted-foreground sm:grid-cols-2">
              <Meta label="Access Key" value={r2.accessKey} mono />
              <Meta label="端点" value={r2.endpoint} mono />
              {r2.note ? <Meta label="备注" value={r2.note} /> : null}
            </div>
          ) : (
            <p className="mt-1.5 text-xs text-muted-foreground">
              如需用 S3 客户端或 R2 API 访问存储桶，在这里录入 Access Key 与 Secret。
              它与 API Token 是两套独立凭据，不能互相替代。
            </p>
          )}
        </div>

        {/* 元信息 */}
        <div className="grid gap-2 text-xs text-muted-foreground sm:grid-cols-2">
          <Meta label="token" value={account.tokenMasked} mono />
          <Meta label="创建于" value={formatTime(summary?.createdAt ?? account.createdAt)} />
          <Meta label="更新于" value={formatTime(summary?.updatedAt ?? account.updatedAt)} />
          {account.identityFetchedAt ? (
            <Meta label="身份拉取于" value={formatTime(account.identityFetchedAt)} />
          ) : null}
          {account.note ? <Meta label="来源说明" value={account.note} /> : null}
        </div>

        {/* 错误信息 */}
        {summary?.reachErr || summary?.zoneError || summary?.tunnelError || summary?.abuseError ? (
          <Alert variant="destructive">
            <AlertTitle>部分数据加载失败</AlertTitle>
            <AlertDescription>
              <ul className="flex list-disc flex-col gap-0.5 pl-4">
                {summary.reachErr ? <li>账户：{summary.reachErr}</li> : null}
                {summary.zoneError ? <li>域名：{summary.zoneError}</li> : null}
                {summary.tunnelError ? <li>Tunnel：{summary.tunnelError}</li> : null}
                {summary.abuseError ? <li>举报：{summary.abuseError}</li> : null}
              </ul>
            </AlertDescription>
          </Alert>
        ) : null}
      </CardContent>
    </Card>
  )
}

function StatBox({ icon, label, value, detail, danger }) {
  return (
    <div className="rounded-md border p-3">
      <div className="flex items-center gap-1 text-xs text-muted-foreground">
        {icon}
        {label}
      </div>
      <div
        className={`mt-1 text-lg font-semibold tabular-nums ${
          danger ? 'text-destructive' : ''
        }`}
      >
        {value}
      </div>
      {detail ? (
        <div className="mt-0.5 truncate text-[11px] text-muted-foreground">{detail}</div>
      ) : null}
    </div>
  )
}

function Meta({ label, value, mono }) {
  return (
    <div className="flex gap-2">
      <span className="shrink-0">{label}</span>
      <span className={mono ? 'truncate font-mono' : 'truncate'}>{value || '—'}</span>
    </div>
  )
}

function formatTime(value) {
  if (!value) return '—'
  const d = new Date(value)
  if (Number.isNaN(d.getTime())) return value
  return d.toLocaleString('zh-CN', { hour12: false })
}

// ExportMenu 导出账户列表。
//
// 默认导出脱敏 token 的文件；「含明文 token」需要用户在对话框里
// 二次确认，避免误把凭据写进网盘或聊天记录。
function ExportMenu() {
  const [open, setOpen] = useState(false)
  const [format, setFormat] = useState('json')
  const [includeTokens, setIncludeTokens] = useState(false)
  // 含明文时必须先勾选这个确认项才能导出
  const [acknowledged, setAcknowledged] = useState(false)

  function handleExport() {
    const params = new URLSearchParams({ format })
    if (includeTokens) params.set('include_tokens', 'true')
    // 直接触发浏览器下载，不经 fetch：后端已设好 Content-Disposition
    window.location.href = `/api/accounts/export?${params}`
    notifier.success(
      '导出已开始',
      includeTokens ? '文件含明文 token，请妥善保管' : `格式：${format.toUpperCase()}`,
    )
    setOpen(false)
  }

  const canExport = !includeTokens || acknowledged

  return (
    <>
      <Button variant="outline" size="sm" onClick={() => setOpen(true)}>
        <DownloadIcon />
        导出
      </Button>

      <Dialog
        open={open}
        onOpenChange={(next) => {
          if (!next) {
            setOpen(false)
            setAcknowledged(false)
          }
        }}
      >
        <DialogContent className="sm:max-w-lg">
          <DialogHeader>
            <DialogTitle>导出账户</DialogTitle>
            <DialogDescription>
              导出文件可用于外部备份，也可直接粘贴回「批量导入」恢复账户。
            </DialogDescription>
          </DialogHeader>

          <div className="flex flex-col gap-4">
            <div className="flex flex-col gap-2">
              <Label htmlFor="export-format">格式</Label>
              <Select
                value={format}
                onValueChange={(v) => {
                  setFormat(v)
                  setAcknowledged(false)
                }}
              >
                <SelectTrigger id="export-format">
                  <SelectValue>
                    {(v) => EXPORT_FORMATS.find((f) => f.value === v)?.label ?? v}
                  </SelectValue>
                </SelectTrigger>
                <SelectContent>
                  {EXPORT_FORMATS.map((f) => (
                    <SelectItem key={f.value} value={f.value}>
                      {f.label}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
              <span className="text-[11px] text-muted-foreground">
                {EXPORT_FORMATS.find((f) => f.value === format)?.hint}
              </span>
            </div>

            <div className="flex items-start justify-between gap-3 rounded-md border p-3">
              <div className="flex flex-col gap-0.5">
                <Label htmlFor="export-tokens">包含明文 token</Label>
                <span className="text-[11px] text-muted-foreground">
                  关闭时 token 会被脱敏（如 cfat_xxxx…yyyy），仅能用于核对
                </span>
              </div>
              <Switch
                id="export-tokens"
                checked={includeTokens}
                onCheckedChange={(v) => {
                  setIncludeTokens(Boolean(v))
                  setAcknowledged(false)
                }}
              />
            </div>

            {includeTokens ? (
              <>
                <Alert variant="destructive">
                  <AlertTitle>明文 token 等同于账户凭据</AlertTitle>
                  <AlertDescription>
                    导出文件里若含完整 token，任何人都能用它操作该账户的全部资源。
                    请勿上传网盘、提交到代码仓库或通过聊天工具传输。
                  </AlertDescription>
                </Alert>

                <div className="flex items-start gap-2 rounded-md border p-3">
                  <Checkbox
                    id="export-ack"
                    checked={acknowledged}
                    onCheckedChange={(v) => setAcknowledged(Boolean(v))}
                    className="mt-0.5"
                  />
                  <Label htmlFor="export-ack" className="text-xs font-normal leading-snug">
                    我了解该文件包含明文凭据，会妥善保管并在用完后删除
                  </Label>
                </div>
              </>
            ) : null}
          </div>

          <DialogFooter>
            <Button type="button" variant="outline" onClick={() => setOpen(false)}>
              取消
            </Button>
            <Button type="button" onClick={handleExport} disabled={!canExport}>
              导出
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </>
  )
}

const EXPORT_FORMATS = [
  {
    value: 'json',
    label: 'JSON',
    hint: '结构完整，适合程序读取或长期归档',
  },
  {
    value: 'csv',
    label: 'CSV',
    hint: '带 UTF-8 BOM，Excel 打开中文不乱码',
  },
  {
    value: 'text',
    label: '纯文本',
    hint: '列格式与「批量导入」一致，可直接粘贴回去恢复',
  },
]
