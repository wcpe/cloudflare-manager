import { useEffect, useState } from 'react'
import {
  ChevronDownIcon,
  ExternalLinkIcon,
  EyeIcon,
  EyeOffIcon,
} from 'lucide-react'
import { accountsAdmin } from '@/accountsAdmin'
import { ApiError } from '@/api'
import { notifier } from '@/components/NotificationCenter'
import {
  PERMISSION_SETS,
  buildAccountTokenURL,
  buildTokenListURL,
  buildUserTokenURL,
} from '@/lib/cloudflareLinks'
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
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'
import { Separator } from '@/components/ui/separator'
import { Switch } from '@/components/ui/switch'
import { Tabs, TabsList, TabsTrigger } from '@/components/ui/tabs'
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '@/components/ui/table'
import { Textarea } from '@/components/ui/textarea'

// 添加账户对话框。两条路径：
//   单个录入：逐字段填写，必须校验 token 通过才能保存
//   批量导入：粘贴多份凭据，逐条处理并回报每一条的结局
export function AddAccountDialog({ open, onClose, onSaved }) {
  // 当前模式。默认单个录入，批量导入需要用户主动切换。
  const [mode, setMode] = useState('single')

  return (
    <Dialog
      open={open}
      onOpenChange={(next) => {
        if (!next) {
          setMode('single')
          onClose()
        }
      }}
    >
      <DialogContent className="sm:max-w-2xl">
        <DialogHeader>
          <DialogTitle>添加账户</DialogTitle>
          <DialogDescription>
            单个录入会先校验 Token；批量导入按行解析，逐条回报结果。
          </DialogDescription>
        </DialogHeader>

        <Tabs value={mode} onValueChange={setMode}>
          <TabsList className="w-full">
            <TabsTrigger value="single">单个录入</TabsTrigger>
            <TabsTrigger value="bulk">批量导入</TabsTrigger>
          </TabsList>
        </Tabs>

        {mode === 'single' ? (
          <SingleAccountForm onClose={onClose} onSaved={onSaved} />
        ) : (
          <BulkImportForm onClose={onClose} onSaved={onSaved} />
        )}
      </DialogContent>
    </Dialog>
  )
}

// SingleAccountForm 单个录入。
function SingleAccountForm({ onClose, onSaved }) {
  const [name, setName] = useState('')
  const [token, setToken] = useState('')
  const [accountId, setAccountId] = useState('')
  const [remark, setRemark] = useState('')
  const [note, setNote] = useState('')
  // 控制台登录凭据（明文备忘），可留空
  const [loginEmail, setLoginEmail] = useState('')
  const [loginPassword, setLoginPassword] = useState('')

  const [verifying, setVerifying] = useState(false)
  const [saving, setSaving] = useState(false)
  const [verifyResult, setVerifyResult] = useState(null)
  const [error, setError] = useState('')

  // token 前缀决定这是账户级还是用户级凭证
  const isAccountToken = token.trim().startsWith('cfat_')

  async function handleVerify() {
    setError('')
    setVerifyResult(null)
    setVerifying(true)
    try {
      const result = await accountsAdmin.verifyToken({ token, accountId })
      setVerifyResult(result)

      // 用户级 token 若只对应一个账户，自动填入 account_id 省一次手工操作
      if (
        result.valid &&
        Array.isArray(result.accounts) &&
        result.accounts.length === 1 &&
        !accountId
      ) {
        setAccountId(result.accounts[0].id)
      }
    } catch (err) {
      setError(err instanceof ApiError ? err.message : '校验失败')
    } finally {
      setVerifying(false)
    }
  }

  async function handleSave(event) {
    event.preventDefault()
    if (saving) return

    setError('')
    if (isAccountToken && !accountId.trim()) {
      setError('账户级 token（cfat_）必须填写 account_id')
      return
    }

    setSaving(true)
    try {
      await accountsAdmin.create({
        name, token, accountId, note, remark, loginEmail, loginPassword,
      })
      notifier.success('账户已添加', name)
      onSaved()
    } catch (err) {
      const msg = err instanceof ApiError ? err.message : '保存失败'
      setError(msg)
      notifier.error('添加账户失败', msg)
    } finally {
      setSaving(false)
    }
  }

  return (
    <form onSubmit={handleSave} className="flex flex-col gap-4">
      <TokenHelper />
      <div className="grid gap-3 sm:grid-cols-2">
        <div className="flex flex-col gap-2">
          <Label htmlFor="add-name">账户名称</Label>
          <Input
            id="add-name"
            value={name}
            onChange={(e) => setName(e.target.value)}
            placeholder="例如 公司A"
            required
          />
        </div>

        <div className="flex flex-col gap-2">
          <Label htmlFor="add-remark">我的备注</Label>
          <Input
            id="add-remark"
            value={remark}
            onChange={(e) => setRemark(e.target.value)}
            placeholder="例如 主力账号"
            maxLength={256}
          />
        </div>
      </div>

      <div className="flex flex-col gap-2">
        <Label htmlFor="add-token">API Token</Label>
        <Input
          id="add-token"
          type="password"
          value={token}
          onChange={(e) => {
            setToken(e.target.value)
            setVerifyResult(null)
          }}
          placeholder="cfut_… 或 cfat_…"
          className="font-mono"
          required
        />
      </div>

      <div className="flex flex-col gap-2">
        <Label htmlFor="add-account-id">Account ID</Label>
        <Input
          id="add-account-id"
          value={accountId}
          onChange={(e) => {
            setAccountId(e.target.value)
            setVerifyResult(null)
          }}
          placeholder="32 位十六进制"
          className="font-mono"
          aria-invalid={isAccountToken && !accountId.trim() && token.trim() !== ''}
        />
        <p className="text-xs text-muted-foreground">
          {isAccountToken
            ? '账户级 token（cfat_）必填'
            : '可选。留空则运行时自动探测（需 Account Settings: Read 权限）'}
        </p>
      </div>

      <div className="flex flex-col gap-2">
        <Label htmlFor="add-note">来源说明</Label>
        <Input
          id="add-note"
          value={note}
          onChange={(e) => setNote(e.target.value)}
          placeholder="可选，例如 xxx@outlook.com 的账户"
        />
      </div>

      <div className="flex flex-col gap-2 rounded-md border border-dashed p-3">
        <Label>Cloudflare 登录凭据（可选，明文备忘）</Label>
        <p className="text-[11px] text-muted-foreground">
          与 API Token 无关，仅用于日后登录控制台时查阅。
        </p>
        <div className="grid gap-2 sm:grid-cols-2">
          <Input
            value={loginEmail}
            onChange={(e) => setLoginEmail(e.target.value)}
            placeholder="登录邮箱"
            aria-label="控制台登录邮箱"
          />
          <Input
            type="password"
            value={loginPassword}
            onChange={(e) => setLoginPassword(e.target.value)}
            placeholder="登录密码"
            aria-label="控制台登录密码"
            className="font-mono"
          />
        </div>
      </div>

      <Button
        type="button"
        variant="secondary"
        onClick={handleVerify}
        disabled={verifying || !token.trim()}
      >
        {verifying ? '校验中…' : '校验 Token'}
      </Button>

      {verifyResult ? <VerifyFeedback result={verifyResult} /> : null}
      {error ? (
        <Alert variant="destructive">
          <AlertTitle>保存失败</AlertTitle>
          <AlertDescription>{error}</AlertDescription>
        </Alert>
      ) : null}

      <DialogFooter>
        <Button type="button" variant="outline" onClick={onClose} disabled={saving}>
          取消
        </Button>
        <Button
          type="submit"
          disabled={saving || !name.trim() || !token.trim() || verifyResult?.valid !== true}
        >
          {saving ? '保存中…' : '保存'}
        </Button>
      </DialogFooter>
    </form>
  )
}

// 批量导入支持的分隔符：逗号、制表符、竖线、多个空格。
// 这样从表格粘贴、从 JSON 转换、手写都能用。
const SEPARATOR_RE = /\s*[,|]\s*|\t+|\s{2,}/

// BulkImportForm 批量导入。
//
// 每行一条：名称, token, account_id, 备注
// account_id 与备注可省略，但 cfat_ 开头必须有 account_id。
function BulkImportForm({ onClose, onSaved }) {
  const [text, setText] = useState('')
  const [verify, setVerify] = useState(false)
  const [submitting, setSubmitting] = useState(false)
  const [error, setError] = useState('')
  // 导入结果，提交后展示
  const [results, setResults] = useState(null)

  // 实时解析预览：用户能看到每行被解析成什么，避免格式猜错
  const parsed = parseBulkText(text)

  async function handleImport() {
    if (submitting) return
    setError('')
    setResults(null)

    if (parsed.items.length === 0) {
      setError('没有解析到任何有效行')
      return
    }

    setSubmitting(true)
    try {
      const res = await accountsAdmin.bulkImport({
        items: parsed.items.map((it) => ({ ...it, verify })),
      })
      setResults(res)
      const skipped = res.results.filter((r) => r.status === 'skipped').length
      const failed = res.results.filter((r) => r.status === 'failed').length
      if (res.created > 0) {
        notifier.success(
          `已导入 ${res.created} 个账户`,
          skipped > 0 || failed > 0 ? `跳过 ${skipped} · 失败 ${failed}` : undefined,
        )
        onSaved()
      } else {
        notifier.warning('没有账户被导入', `跳过 ${skipped} · 失败 ${failed}`)
      }
    } catch (err) {
      const msg = err instanceof ApiError ? err.message : '导入失败，请稍后重试'
      setError(msg)
      notifier.error('批量导入失败', msg)
    } finally {
      setSubmitting(false)
    }
  }

  return (
    <div className="flex flex-col gap-4">
      <div className="flex flex-col gap-2">
        <Label htmlFor="bulk-text">凭据列表</Label>
        <Textarea
          id="bulk-text"
          value={text}
          onChange={(e) => setText(e.target.value)}
          placeholder={
            '每行一个账户，用逗号 / 制表符 / 竖线分隔：\n' +
            '公司A, cfat_xxxxxxxx, 0123456789abcdef0123456789abcdef, 主力账号\n' +
            '公司B, cfut_yyyyyyyy, , 测试用\n' +
            '# 以 # 开头的行会被忽略'
          }
          className="min-h-40 font-mono text-xs"
        />
        <div className="flex items-center justify-between text-[11px] text-muted-foreground">
          <span>
            列顺序：名称, token, account_id（可选）, 备注（可选）
          </span>
          <span>
            {parsed.valid > 0 ? `已解析 ${parsed.valid} 条` : ''}
            {parsed.invalid > 0 ? ` · ${parsed.invalid} 行有误` : ''}
          </span>
        </div>
      </div>

      {/* 解析预览仅在有内容时展示，避免空对话框显得杂乱 */}
      {parsed.items.length > 0 ? (
        <div className="flex flex-col gap-2">
          <span className="text-xs font-medium">解析预览</span>
          <div className="max-h-48 overflow-y-auto rounded-md border">
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead className="h-8 w-10 text-xs">#</TableHead>
                  <TableHead className="h-8 text-xs">名称</TableHead>
                  <TableHead className="h-8 text-xs">token</TableHead>
                  <TableHead className="h-8 text-xs">account_id</TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {parsed.items.map((item, i) => (
                  <TableRow key={i}>
                    <TableCell className="p-2 text-[11px] text-muted-foreground">
                      {i + 1}
                    </TableCell>
                    <TableCell className="p-2 text-[11px]">
                      {item.name || (
                        <span className="text-muted-foreground">（用 account_id 生成）</span>
                      )}
                    </TableCell>
                    <TableCell className="p-2 font-mono text-[11px]">
                      {item.token ? maskToken(item.token) : (
                        <span className="text-destructive">缺失</span>
                      )}
                    </TableCell>
                    <TableCell className="p-2 font-mono text-[11px]">
                      {item.account_id ? item.account_id.slice(0, 8) + '…' : '—'}
                    </TableCell>
                  </TableRow>
                ))}
              </TableBody>
            </Table>
          </div>
        </div>
      ) : null}

      {parsed.errors.length > 0 ? (
        <Alert variant="destructive">
          <AlertTitle>{parsed.errors.length} 行无法解析</AlertTitle>
          <AlertDescription>
            <ul className="flex list-disc flex-col gap-0.5 pl-4 text-xs">
              {parsed.errors.slice(0, 5).map((e, i) => (
                <li key={i}>{e}</li>
              ))}
              {parsed.errors.length > 5 ? (
                <li>还有 {parsed.errors.length - 5} 行…</li>
              ) : null}
            </ul>
          </AlertDescription>
        </Alert>
      ) : null}

      <Separator />

      <div className="flex items-start justify-between gap-3 rounded-md border p-3">
        <div className="flex flex-col gap-0.5">
          <Label htmlFor="bulk-verify">导入前校验 token</Label>
          <span className="text-[11px] text-muted-foreground">
            开启后会逐个调用 Cloudflare 校验，条数多时较慢；校验失败的条目不导入
          </span>
        </div>
        <Switch
          id="bulk-verify"
          checked={verify}
          onCheckedChange={(v) => setVerify(Boolean(v))}
        />
      </div>

      {error ? (
        <Alert variant="destructive">
          <AlertTitle>导入失败</AlertTitle>
          <AlertDescription>{error}</AlertDescription>
        </Alert>
      ) : null}

      {/* 导入结果：逐条展示结局 */}
      {results ? (
        <div className="flex flex-col gap-2">
          <div className="flex items-center gap-2 text-sm">
            <span className="font-medium">导入结果</span>
            <Badge variant="default">成功 {results.created}</Badge>
            <Badge variant="secondary">
              跳过 {results.results.filter((r) => r.status === 'skipped').length}
            </Badge>
            <Badge variant="destructive">
              失败 {results.results.filter((r) => r.status === 'failed').length}
            </Badge>
          </div>
          <div className="max-h-48 overflow-y-auto rounded-md border">
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead className="h-8 text-xs">名称</TableHead>
                  <TableHead className="h-8 w-20 text-xs">结果</TableHead>
                  <TableHead className="h-8 text-xs">说明</TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {results.results.map((r) => (
                  <TableRow key={r.index}>
                    <TableCell className="p-2 text-[11px]">{r.name}</TableCell>
                    <TableCell className="p-2">
                      <Badge
                        variant={
                          r.status === 'created'
                            ? 'default'
                            : r.status === 'skipped'
                              ? 'secondary'
                              : 'destructive'
                        }
                        className="h-4 px-1.5 text-[10px]"
                      >
                        {r.status === 'created'
                          ? '已创建'
                          : r.status === 'skipped'
                            ? '已跳过'
                            : '失败'}
                      </Badge>
                    </TableCell>
                    <TableCell className="p-2 text-[11px] text-muted-foreground">
                      {r.reason ?? (r.verified ? 'token 校验通过' : '')}
                    </TableCell>
                  </TableRow>
                ))}
              </TableBody>
            </Table>
          </div>
        </div>
      ) : null}

      <DialogFooter>
        <Button type="button" variant="outline" onClick={onClose} disabled={submitting}>
          {results ? '关闭' : '取消'}
        </Button>
        <Button
          type="button"
          onClick={handleImport}
          disabled={submitting || parsed.items.length === 0}
        >
          {submitting
            ? '导入中…'
            : `导入 ${parsed.items.length > 0 ? parsed.items.length + ' 个账户' : ''}`}
        </Button>
      </DialogFooter>
    </div>
  )
}

// parseBulkText 把多行文本解析成账户列表。
// 支持 # 注释、空行、以及多种列分隔符。
export function parseBulkText(text) {
  const items = []
  const errors = []
  let invalid = 0

  const lines = text.split('\n')
  for (let i = 0; i < lines.length; i++) {
    const raw = lines[i].trim()
    // 跳过空行与注释行
    if (raw === '' || raw.startsWith('#')) continue

    const parts = raw.split(SEPARATOR_RE).map((p) => p.trim())
    const [name = '', token = '', accountId = '', note = ''] = parts

    if (!token) {
      invalid++
      errors.push(`第 ${i + 1} 行缺少 token`)
      continue
    }
    // cfat_ 必须有 account_id，否则入库后无法定位账户
    if (token.startsWith('cfat_') && !accountId) {
      invalid++
      errors.push(`第 ${i + 1} 行是账户级 token，缺少 account_id`)
      continue
    }
    if (!name && !accountId) {
      invalid++
      errors.push(`第 ${i + 1} 行缺少名称，且没有 account_id 可用于生成`)
      continue
    }
    if (parts.length > 4) {
      invalid++
      errors.push(`第 ${i + 1} 行有 ${parts.length} 列，最多 4 列（备注里不能含分隔符）`)
      continue
    }

    items.push({
      name,
      token,
      account_id: accountId,
      note,
    })
  }

  return { items, errors, invalid, valid: items.length }
}

// maskToken 只露前后几位，避免在预览表里完整显示凭据。
function maskToken(token) {
  if (token.length <= 12) return token
  return `${token.slice(0, 8)}…${token.slice(-4)}`
}

// VerifyFeedback 展示 token 校验结果。
function VerifyFeedback({ result }) {
  if (!result.valid) {
    return (
      <Alert variant="destructive">
        <AlertTitle>Token 无效</AlertTitle>
        <AlertDescription>
          {result.error ?? '无法通过校验'}
          {result.needsAccountID ? '（请先填写 account_id 后再校验）' : ''}
        </AlertDescription>
      </Alert>
    )
  }

  return (
    <Alert>
      <AlertTitle>Token 有效</AlertTitle>
      <AlertDescription>
        类型：{result.kind === 'cfat' ? '账户级（cfat）' : '用户级（cfut）'}
        {result.status ? ` · 状态：${result.status}` : ''}
        {Array.isArray(result.accounts) && result.accounts.length > 0 ? (
          <div className="mt-1">
            可访问账户：
            {result.accounts.map((a) => `${a.name}（${a.id}）`).join('、')}
          </div>
        ) : null}
      </AlertDescription>
    </Alert>
  )
}

// EditAccountDialog 修改已有账户。
// token 必须完整重新输入 —— 前端从不知道旧 token，也就不可能泄露它。
export function EditAccountDialog({ open, account, onClose, onSaved }) {
  const [name, setName] = useState('')
  const [token, setToken] = useState('')
  const [accountId, setAccountId] = useState('')
  const [note, setNote] = useState('')
  const [remark, setRemark] = useState('')
  // 身份信息：手填后来源会变成 manual，自动拉取不再覆盖
  const [email, setEmail] = useState('')
  const [username, setUsername] = useState('')
  // Cloudflare 控制台登录凭据（明文备忘）
  const [loginEmail, setLoginEmail] = useState('')
  const [loginPassword, setLoginPassword] = useState('')
  const [showPassword, setShowPassword] = useState(false)

  const [saving, setSaving] = useState(false)
  const [error, setError] = useState('')

  // 每次打开时用当前账户重置表单。
  // 不能用 useState 的初始值：组件在关闭时并未卸载，
  // 重新打开另一个账户（或同一个账户改过字段后）都会残留旧值。
  useEffect(() => {
    if (!open || !account) return
    setName(account.name ?? '')
    setAccountId(account.accountId ?? '')
    setNote(account.note ?? '')
    setRemark(account.remark ?? '')
    setEmail(account.email ?? '')
    setUsername(account.username ?? '')
    setLoginEmail(account.loginEmail ?? '')
    // 密码不在列表接口里返回，打开时是空的。
    // 用「已保存」标记告诉用户库里有没有，留空表示不改。
    setLoginPassword('')
    setShowPassword(false)
    setToken('')
    setError('')
    setSaving(false)
  }, [open, account])

  function handleOpenChange(next) {
    if (!next) {
      setToken('')
      setError('')
      setSaving(false)
      onClose()
    }
  }

  async function handleSave(event) {
    event.preventDefault()
    if (saving) return
    setError('')
    setSaving(true)

    try {
      const patch = {}
      if (name !== account.name) patch.name = name
      if (token.trim() !== '') patch.token = token.trim()
      if (accountId !== account.accountId) patch.accountId = accountId
      if (note !== account.note) patch.note = note
      if (remark !== (account.remark ?? '')) patch.remark = remark
      // 只有实际改动了才提交，避免把自动拉取的值标成 manual
      if (email !== (account.email ?? '')) patch.email = email
      if (username !== (account.username ?? '')) patch.username = username
      // 登录凭据：邮箱改了才提交；密码留空表示不修改
      if (loginEmail !== (account.loginEmail ?? '')) patch.loginEmail = loginEmail
      if (loginPassword !== '') patch.loginPassword = loginPassword

      if (Object.keys(patch).length === 0) {
        handleOpenChange(false)
        return
      }

      await accountsAdmin.update(account.name, patch)
      setToken('')
      notifier.success('账户已更新', name)
      onSaved()
    } catch (err) {
      const msg = err instanceof ApiError ? err.message : '保存失败'
      setError(msg)
      notifier.error('更新账户失败', msg)
    } finally {
      setSaving(false)
    }
  }

  if (!account) return null

  return (
    <Dialog open={open} onOpenChange={handleOpenChange}>
      <DialogContent className="sm:max-w-lg">
        <DialogHeader>
          <DialogTitle>编辑账户</DialogTitle>
          <DialogDescription>{account.name}</DialogDescription>
        </DialogHeader>

        <form onSubmit={handleSave} className="flex flex-col gap-4">
          <div className="flex flex-col gap-2">
            <Label htmlFor="edit-name">账户名称</Label>
            <Input
              id="edit-name"
              value={name}
              onChange={(e) => setName(e.target.value)}
              required
            />
          </div>

          <div className="flex flex-col gap-2">
            <Label htmlFor="edit-token">API Token</Label>
            <Input
              id="edit-token"
              type="password"
              value={token}
              onChange={(e) => setToken(e.target.value)}
              placeholder="留空则不修改"
              className="font-mono"
            />
            <p className="text-xs text-muted-foreground">当前：{account.tokenMasked}</p>
          </div>

          <div className="flex flex-col gap-2">
            <Label htmlFor="edit-account-id">Account ID</Label>
            <Input
              id="edit-account-id"
              value={accountId}
              onChange={(e) => setAccountId(e.target.value)}
              className="font-mono"
              placeholder="32 位十六进制"
            />
          </div>

          <div className="grid gap-4 sm:grid-cols-2">
            <div className="flex flex-col gap-2">
              <Label htmlFor="edit-email">邮箱</Label>
              <Input
                id="edit-email"
                type="email"
                value={email}
                onChange={(e) => setEmail(e.target.value)}
                placeholder="owner@example.com"
              />
              <span className="text-[11px] text-muted-foreground">
                {account.emailSource === 'manual'
                  ? '已手动填写，自动拉取不会覆盖'
                  : account.emailSource === 'fetched'
                    ? '由 Cloudflare 自动解析，可手动改正'
                    : '可留空，之后用「拉取身份」自动填充'}
              </span>
            </div>
            <div className="flex flex-col gap-2">
              <Label htmlFor="edit-username">用户名</Label>
              <Input
                id="edit-username"
                value={username}
                onChange={(e) => setUsername(e.target.value)}
                placeholder="默认取邮箱前缀"
              />
              <span className="text-[11px] text-muted-foreground">
                {account.usernameSource === 'manual'
                  ? '已手动填写，自动拉取不会覆盖'
                  : 'Cloudflare 不提供用户名字段，默认为邮箱前缀'}
              </span>
            </div>
          </div>

          <div className="flex flex-col gap-2">
            <Label htmlFor="edit-remark">我的备注</Label>
            <Input
              id="edit-remark"
              value={remark}
              onChange={(e) => setRemark(e.target.value)}
              placeholder="例如：主力账号 / 测试用 / 客户 A"
              maxLength={256}
            />
            <span className="text-[11px] text-muted-foreground">
              显示在侧边栏账户卡片上，方便快速识别该切哪个账号
            </span>
          </div>

          <div className="flex flex-col gap-2">
            <Label>Cloudflare 登录凭据（明文备忘）</Label>
            <p className="text-[11px] text-muted-foreground">
              仅用于日后登录 Cloudflare 控制台时查阅。API 调用不需要账号密码，
              它和上面的 API Token 是两回事。
            </p>
            <div className="grid gap-2 sm:grid-cols-2">
              <Input
                value={loginEmail}
                onChange={(e) => setLoginEmail(e.target.value)}
                placeholder="登录邮箱"
                aria-label="控制台登录邮箱"
              />
              <div className="flex gap-2">
                <Input
                  type={showPassword ? 'text' : 'password'}
                  value={loginPassword}
                  onChange={(e) => setLoginPassword(e.target.value)}
                  placeholder={account.hasLoginPassword ? '已保存，留空则不修改' : '登录密码'}
                  aria-label="控制台登录密码"
                  className="font-mono"
                />
                <Button
                  type="button"
                  variant="outline"
                  size="icon-sm"
                  onClick={() => setShowPassword((v) => !v)}
                  aria-label={showPassword ? '隐藏密码' : '显示密码'}
                >
                  {showPassword ? <EyeOffIcon /> : <EyeIcon />}
                </Button>
              </div>
            </div>
            <span className="text-[11px] text-amber-600 dark:text-amber-400">
              密码以明文存入本地数据库，能读取该数据库文件的人即可看到。
            </span>
          </div>

          <div className="flex flex-col gap-2">
            <Label htmlFor="edit-note">来源说明</Label>
            <Input
              id="edit-note"
              value={note}
              onChange={(e) => setNote(e.target.value)}
              placeholder="例如：xxx@outlook.com 的账户（域名 example.com）"
            />
          </div>

          {error ? (
            <Alert variant="destructive">
              <AlertDescription>{error}</AlertDescription>
            </Alert>
          ) : null}

          <DialogFooter>
            <Button
              type="button"
              variant="outline"
              onClick={() => handleOpenChange(false)}
              disabled={saving}
            >
              取消
            </Button>
            <Button type="submit" disabled={saving || !name.trim()}>
              {saving ? '保存中…' : '保存'}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  )
}

// DeleteAccountDialog 删除确认。要求输入账户名，防止误点删除。
export function DeleteAccountDialog({ open, account, onClose, onDeleted }) {
  const [confirmText, setConfirmText] = useState('')
  const [deleting, setDeleting] = useState(false)
  const [error, setError] = useState('')

  useEffect(() => {
    if (open) {
      setConfirmText('')
      setError('')
    }
  }, [open])

  async function handleDelete() {
    if (deleting) return
    setError('')
    setDeleting(true)
    try {
      await accountsAdmin.remove(account.name)
      notifier.success('账户已删除', account.name)
      onDeleted()
    } catch (err) {
      const msg = err instanceof ApiError ? err.message : '删除失败'
      setError(msg)
      notifier.error('删除账户失败', msg)
    } finally {
      setDeleting(false)
    }
  }

  if (!account) return null

  const matched = confirmText.trim() === account.name

  return (
    <Dialog
      open={open}
      onOpenChange={(next) => {
        if (!next) onClose()
      }}
    >
      <DialogContent className="sm:max-w-md">
        <DialogHeader>
          <DialogTitle>删除账户</DialogTitle>
          <DialogDescription>
            数据会从数据库移除，Cloudflare 侧的资源配置不受影响。
          </DialogDescription>
        </DialogHeader>

        <div className="flex flex-col gap-2">
          <Label htmlFor="delete-confirm">
            请输入 <span className="font-mono">{account.name}</span> 以确认
          </Label>
          <Input
            id="delete-confirm"
            value={confirmText}
            onChange={(e) => setConfirmText(e.target.value)}
            placeholder={account.name}
            className="font-mono"
            autoComplete="off"
          />
        </div>

        {error ? (
          <Alert variant="destructive">
            <AlertDescription>{error}</AlertDescription>
          </Alert>
        ) : null}

        <DialogFooter>
          <Button type="button" variant="outline" onClick={onClose} disabled={deleting}>
            取消
          </Button>
          <Button
            type="button"
            variant="destructive"
            disabled={!matched || deleting}
            onClick={handleDelete}
          >
            {deleting ? '删除中…' : '确认删除'}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}

// TokenHelper 引导用户去 Cloudflare 创建 token 再粘贴回来。
//
// 我们不收集账号密码，也不做 OAuth：用户在自己已登录的浏览器里
// 创建 token，复制后粘贴到这里即可。链接用官方模板 URL 预填好权限，
// 用户只需确认创建。
function TokenHelper() {
  const [open, setOpen] = useState(false)
  const [preset, setPreset] = useState('full')
  const [tokenKind, setTokenKind] = useState('user')

  const url =
    tokenKind === 'account'
      ? buildAccountTokenURL(preset)
      : buildUserTokenURL(preset)

  const set = PERMISSION_SETS[preset]

  return (
    <div className="flex flex-col gap-2 rounded-md border bg-muted/30 p-3">
      <button
        type="button"
        className="flex w-full items-center gap-2 text-left text-sm font-medium"
        onClick={() => setOpen((v) => !v)}
      >
        <ExternalLinkIcon className="size-3.5 shrink-0" />
        还没有 token？点这里去 Cloudflare 创建
        <ChevronDownIcon
          className={`ml-auto size-3.5 shrink-0 transition-transform ${
            open ? 'rotate-180' : ''
          }`}
        />
      </button>

      {open ? (
        <div className="flex flex-col gap-3 pt-1">
          <div className="grid gap-2 sm:grid-cols-2">
            <div className="flex flex-col gap-1">
              <Label className="text-[11px]">token 类型</Label>
              <Select value={tokenKind} onValueChange={setTokenKind}>
                <SelectTrigger className="h-8">
                  <SelectValue>
                    {(v) => (v === 'account' ? '账户级（cfat_）' : '用户级（cfut_）')}
                  </SelectValue>
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value="user">用户级（cfut_）</SelectItem>
                  <SelectItem value="account">账户级（cfat_）</SelectItem>
                </SelectContent>
              </Select>
            </div>

            <div className="flex flex-col gap-1">
              <Label className="text-[11px]">权限预设</Label>
              <Select value={preset} onValueChange={setPreset}>
                <SelectTrigger className="h-8">
                  <SelectValue>
                    {(v) => PERMISSION_SETS[v]?.label ?? v}
                  </SelectValue>
                </SelectTrigger>
                <SelectContent>
                  {Object.entries(PERMISSION_SETS).map(([key, val]) => (
                    <SelectItem key={key} value={key}>
                      {val.label}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            </div>
          </div>

          <div className="flex flex-col gap-1 text-[11px] text-muted-foreground">
            <span>{set.hint}</span>
            <span className="font-mono">
              {set.permissions.map((p) => `${p.key}:${p.type}`).join(' · ')}
            </span>
          </div>

          <Button
            type="button"
            variant="secondary"
            size="sm"
            onClick={() => window.open(url, '_blank', 'noopener,noreferrer')}
          >
            <ExternalLinkIcon />
            在 Cloudflare 打开创建页
          </Button>

          {tokenKind === 'account' ? (
            <span className="text-[11px] text-amber-600">
              账户级 token 创建页需要你再选一次目标账户，且必须把 account_id
              一起填进下面的表单。
            </span>
          ) : null}

          <div className="text-[11px] text-muted-foreground">
            创建页已预填权限。登录后确认创建 → 复制 token → 回到这里粘贴。
            也可以
            <button
              type="button"
              className="mx-1 text-primary underline-offset-2 hover:underline"
              onClick={() => window.open(buildTokenListURL(), '_blank', 'noopener,noreferrer')}
            >
              直接查看已有 token
            </button>
            复用。
          </div>
        </div>
      ) : null}
    </div>
  )
}
