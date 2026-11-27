import { useEffect, useState } from 'react'
import { api, ApiError } from '@/api'
import { Alert, AlertDescription, AlertTitle } from '@/components/ui/alert'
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
import { Switch } from '@/components/ui/switch'
import { notifier } from '@/components/NotificationCenter'

// 支持的记录类型（与后端 validDNSTypes 保持一致）
const RECORD_TYPES = [
  'A',
  'AAAA',
  'CNAME',
  'MX',
  'TXT',
  'NS',
  'SRV',
  'CAA',
  'PTR',
  'HTTPS',
  'SVCB',
]

// 支持橙云代理的类型
const PROXIABLE = ['A', 'AAAA', 'CNAME']

// TTL 可选值。1 表示 Cloudflare 自动。
const TTL_OPTIONS = [
  { value: '1', label: '自动' },
  { value: '60', label: '1 分钟' },
  { value: '300', label: '5 分钟' },
  { value: '600', label: '10 分钟' },
  { value: '1800', label: '30 分钟' },
  { value: '3600', label: '1 小时' },
  { value: '7200', label: '2 小时' },
  { value: '86400', label: '1 天' },
]

const EMPTY_FORM = {
  type: 'A',
  name: '',
  content: '',
  ttl: '1',
  proxied: false,
  priority: '',
  comment: '',
}

// 新建 / 编辑 DNS 记录的对话框。
// mode=create 时全部字段可填；mode=edit 时预填现有值，只提交改动过的字段。
export function DnsRecordDialog({
  open,
  mode,
  accountName,
  zone,
  record,
  onClose,
  onSaved,
}) {
  const [form, setForm] = useState(EMPTY_FORM)
  const [error, setError] = useState('')
  const [submitting, setSubmitting] = useState(false)

  // 每次打开时按 mode 重置表单
  useEffect(() => {
    if (!open) return
    setError('')
    if (mode === 'edit' && record) {
      setForm({
        type: record.type,
        name: record.name,
        content: record.content,
        ttl: String(record.ttl ?? 1),
        proxied: Boolean(record.proxied),
        priority: record.priority != null ? String(record.priority) : '',
        comment: record.comment ?? '',
      })
    } else {
      // 新建时默认把域名作为名称后缀提示，减少手工输入
      setForm({ ...EMPTY_FORM, name: zone ? `www.${zone}` : '' })
    }
  }, [open, mode, record, zone])

  function update(key, value) {
    setForm((prev) => ({ ...prev, [key]: value }))
  }

  const canProxy = PROXIABLE.includes(form.type)
  const needsPriority = form.type === 'MX' || form.type === 'SRV'

  async function handleSubmit(event) {
    event.preventDefault()
    if (submitting) return

    setError('')

    // 前端先做一轮明显错误拦截，减少一次往返
    const name = form.name.trim()
    if (!name) {
      setError('记录名不能为空，请填写完整记录名（如 www.example.com）')
      return
    }
    if (name.startsWith('/')) {
      setError('记录名必须填完整记录名，不能以斜杠开头')
      return
    }
    const content = form.content.trim()
    if (!content) {
      setError('记录值不能为空')
      return
    }

    const payload = {
      type: form.type,
      name,
      content,
      ttl: Number(form.ttl),
      comment: form.comment.trim(),
    }
    // 只有支持代理的类型才提交 proxied，否则接口会拒绝
    if (canProxy) payload.proxied = form.proxied
    if (needsPriority && form.priority.trim() !== '') {
      payload.priority = Number(form.priority)
    }

    setSubmitting(true)
    try {
      if (mode === 'edit') {
        await api.updateDns(accountName, zone, record.id, payload)
        notifier.success('DNS 记录已更新', `${payload.type} ${payload.name}`)
      } else {
        await api.createDns(accountName, zone, payload)
        notifier.success('DNS 记录已创建', `${payload.type} ${payload.name}`)
      }
      onSaved()
    } catch (err) {
      const msg = err instanceof ApiError ? err.message : '保存失败，请稍后重试'
      setError(msg)
      notifier.error('DNS 记录保存失败', msg)
    } finally {
      setSubmitting(false)
    }
  }

  return (
    <Dialog open={open} onOpenChange={(next) => (!next ? onClose() : null)}>
      <DialogContent className="sm:max-w-lg">
        <DialogHeader>
          <DialogTitle>{mode === 'edit' ? '编辑 DNS 记录' : '添加 DNS 记录'}</DialogTitle>
          <DialogDescription>
            {zone}
            {mode === 'edit' && record ? ` · ${record.name}` : ''}
          </DialogDescription>
        </DialogHeader>

        <form onSubmit={handleSubmit} className="flex flex-col gap-4">
          <div className="grid grid-cols-3 gap-3">
            <div className="flex flex-col gap-2">
              <Label htmlFor="dns-type">类型</Label>
              <Select value={form.type} onValueChange={(v) => update('type', v)}>
                <SelectTrigger id="dns-type">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  {RECORD_TYPES.map((t) => (
                    <SelectItem key={t} value={t}>
                      {t}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            </div>

            <div className="col-span-2 flex flex-col gap-2">
              <Label htmlFor="dns-name">记录名</Label>
              <Input
                id="dns-name"
                value={form.name}
                onChange={(e) => update('name', e.target.value)}
                placeholder={`www.${zone ?? 'example.com'}`}
                className="font-mono"
                required
              />
            </div>
          </div>

          <div className="flex flex-col gap-2">
            <Label htmlFor="dns-content">记录值</Label>
            <Input
              id="dns-content"
              value={form.content}
              onChange={(e) => update('content', e.target.value)}
              placeholder={
                form.type === 'A'
                  ? '192.0.2.1'
                  : form.type === 'AAAA'
                    ? '2001:db8::1'
                    : form.type === 'CNAME'
                      ? 'target.example.com'
                      : '按记录类型填写'
              }
              className="font-mono"
              required
            />
          </div>

          <div className="grid grid-cols-2 gap-3">
            <div className="flex flex-col gap-2">
              <Label htmlFor="dns-ttl">TTL</Label>
              <Select value={form.ttl} onValueChange={(v) => update('ttl', v)}>
                <SelectTrigger id="dns-ttl">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  {TTL_OPTIONS.map((opt) => (
                    <SelectItem key={opt.value} value={opt.value}>
                      {opt.label}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            </div>

            {needsPriority ? (
              <div className="flex flex-col gap-2">
                <Label htmlFor="dns-priority">优先级</Label>
                <Input
                  id="dns-priority"
                  type="number"
                  min="0"
                  value={form.priority}
                  onChange={(e) => update('priority', e.target.value)}
                  placeholder="10"
                />
              </div>
            ) : null}
          </div>

          {canProxy ? (
            <div className="flex items-center justify-between rounded-md border p-3">
              <div className="flex flex-col gap-0.5">
                <Label htmlFor="dns-proxied">Cloudflare 代理</Label>
                <span className="text-xs text-muted-foreground">
                  开启后流量经 Cloudflare 转发（橙云），隐藏源站 IP
                </span>
              </div>
              <Switch
                id="dns-proxied"
                checked={form.proxied}
                onCheckedChange={(v) => update('proxied', v)}
              />
            </div>
          ) : null}

          <div className="flex flex-col gap-2">
            <Label htmlFor="dns-comment">备注（可选）</Label>
            <Input
              id="dns-comment"
              value={form.comment}
              onChange={(e) => update('comment', e.target.value)}
              placeholder="便于日后识别的说明"
            />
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
              {submitting ? '保存中…' : '保存'}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  )
}

// 删除 DNS 记录的确认对话框。删除是真实改动线上解析，要求输入记录名确认。
export function DeleteDnsRecordDialog({
  open,
  accountName,
  zone,
  record,
  onClose,
  onDeleted,
}) {
  const [confirmText, setConfirmText] = useState('')
  const [error, setError] = useState('')
  const [submitting, setSubmitting] = useState(false)

  useEffect(() => {
    if (open) {
      setConfirmText('')
      setError('')
    }
  }, [open])

  async function handleDelete() {
    if (submitting) return
    setError('')
    setSubmitting(true)
    try {
      await api.deleteDns(accountName, zone, record.id)
      notifier.success('DNS 记录已删除', record.name)
      onDeleted()
    } catch (err) {
      const msg = err instanceof ApiError ? err.message : '删除失败，请稍后重试'
      setError(msg)
      notifier.error('DNS 记录删除失败', msg)
    } finally {
      setSubmitting(false)
    }
  }

  const expected = record?.name ?? ''
  const matched = confirmText.trim() === expected

  return (
    <Dialog open={open} onOpenChange={(next) => (!next ? onClose() : null)}>
      <DialogContent className="sm:max-w-md">
        <DialogHeader>
          <DialogTitle>删除 DNS 记录</DialogTitle>
          <DialogDescription>
            此操作会立即删除线上解析，不可撤销。
          </DialogDescription>
        </DialogHeader>

        {record ? (
          <div className="flex flex-col gap-2 rounded-md border bg-muted/40 p-3 text-xs">
            <div className="flex gap-2">
              <span className="text-muted-foreground">类型</span>
              <span className="font-mono">{record.type}</span>
            </div>
            <div className="flex gap-2">
              <span className="text-muted-foreground">名称</span>
              <span className="font-mono break-all">{record.name}</span>
            </div>
            <div className="flex gap-2">
              <span className="text-muted-foreground">内容</span>
              <span className="font-mono break-all">{record.content}</span>
            </div>
          </div>
        ) : null}

        <div className="flex flex-col gap-2">
          <Label htmlFor="dns-delete-confirm">
            请输入 <span className="font-mono">{expected}</span> 以确认
          </Label>
          <Input
            id="dns-delete-confirm"
            value={confirmText}
            onChange={(e) => setConfirmText(e.target.value)}
            placeholder={expected}
            className="font-mono"
            autoComplete="off"
          />
        </div>

        {error ? (
          <Alert variant="destructive">
            <AlertTitle>删除失败</AlertTitle>
            <AlertDescription>{error}</AlertDescription>
          </Alert>
        ) : null}

        <DialogFooter>
          <Button type="button" variant="outline" onClick={onClose}>
            取消
          </Button>
          <Button
            type="button"
            variant="destructive"
            disabled={!matched || submitting}
            onClick={handleDelete}
          >
            {submitting ? '删除中…' : '确认删除'}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}
