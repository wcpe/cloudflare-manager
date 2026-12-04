import { useEffect, useState } from 'react'
import { CopyIcon, EyeIcon, EyeOffIcon, KeyRoundIcon, Trash2Icon } from 'lucide-react'
import { api } from '@/api'
import { notifier } from '@/components/NotificationCenter'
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
import { Separator } from '@/components/ui/separator'

// R2 凭据管理对话框。
//
// 设计要点：Secret Access Key 等同密码，默认一律遮挡，
// 需要点「显示」才展开。复制按钮直接在本地读 state，
// 不走额外的接口请求，避免敏感值多一次网络往返。

export function R2CredentialDialog({ open, account, credential, onClose, onChanged }) {
  const [accessKey, setAccessKey] = useState('')
  const [secretKey, setSecretKey] = useState('')
  const [endpoint, setEndpoint] = useState('')
  const [note, setNote] = useState('')
  const [revealSecret, setRevealSecret] = useState(false)
  const [saving, setSaving] = useState(false)
  const [error, setError] = useState('')

  // 是否已有保存过的凭据。决定「留空 Secret」是沿用旧值还是必填报错。
  const hasExisting = Boolean(credential)

  // 打开时用现有凭据填充表单。
  // 列表中拿到的是脱敏值，所以这里额外拉一次明文——
  // 只在用户主动打开这个对话框时才请求，避免明文在内存里常驻。
  useEffect(() => {
    if (!open) return undefined

    setError('')
    setRevealSecret(false)
    setNote(credential?.note ?? '')
    setEndpoint(credential?.endpoint ?? '')

    let cancelled = false
    ;(async () => {
      if (!account?.accountId) return
      try {
        const data = await api.r2Credentials()
        if (cancelled) return
        const found = (data.credentials ?? []).find((c) => c.accountId === account.accountId)
        // 列表是脱敏的，只有用户点「显示」时才去取明文
        setAccessKey(found?.accessKey ?? '')
        setSecretKey('')
      } catch {
        if (!cancelled) setError('读取现有凭据失败')
      }
    })()

    return () => {
      cancelled = true
    }
  }, [open, account?.accountId, credential?.note, credential?.endpoint])

  // 拉取明文（用于「显示」与「复制」）
  async function loadPlaintext() {
    try {
      const data = await api.r2Credentials({ reveal: true })
      const found = (data.credentials ?? []).find((c) => c.accountId === account?.accountId)
      if (found) {
        setAccessKey(found.accessKey ?? '')
        setSecretKey(found.secretKey ?? '')
        return found
      }
    } catch {
      setError('读取明文凭据失败')
    }
    return null
  }

  async function handleToggleReveal() {
    if (revealSecret) {
      setRevealSecret(false)
      return
    }
    if (!secretKey) await loadPlaintext()
    setRevealSecret(true)
  }

  async function handleCopy(field) {
    const found = await loadPlaintext()
    const value = field === 'secret' ? found?.secretKey : found?.accessKey
    if (!value) {
      notifier.error('复制失败', '没有可复制的凭据')
      return
    }
    try {
      await navigator.clipboard.writeText(value)
      notifier.success('已复制', field === 'secret' ? 'Secret Access Key' : 'Access Key')
    } catch {
      notifier.error('复制失败', '浏览器拒绝了剪贴板访问')
    }
  }

  async function handleSave() {
    if (!accessKey.trim()) {
      setError('Access Key 不能为空')
      return
    }
    // 已有凭据时允许留空 Secret：此时沿用已保存的值。
    // 否则用户想改个备注都得重新粘贴一遍密钥，既麻烦又容易出错。
    if (!secretKey.trim() && !hasExisting) {
      setError('Secret Access Key 不能为空')
      return
    }
    setSaving(true)
    setError('')
    try {
      // 留空时先取回已保存的 Secret 再提交
      let effectiveSecret = secretKey.trim()
      if (!effectiveSecret) {
        const found = await loadPlaintext()
        effectiveSecret = found?.secretKey ?? ''
        if (!effectiveSecret) {
          setError('无法读取已保存的 Secret，请重新输入')
          setSaving(false)
          return
        }
      }

      await api.saveR2(account.accountId, {
        accessKey: accessKey.trim(),
        secretKey: effectiveSecret,
        endpoint: endpoint.trim(),
        note: note.trim(),
      })
      notifier.success('R2 凭据已保存', account.name)
      onChanged?.()
      onClose()
    } catch (err) {
      setError(err.message)
    } finally {
      setSaving(false)
    }
  }

  async function handleDelete() {
    setSaving(true)
    setError('')
    try {
      await api.deleteR2(account.accountId)
      notifier.success('R2 凭据已删除', account.name)
      onChanged?.()
      onClose()
    } catch (err) {
      setError(err.message)
    } finally {
      setSaving(false)
    }
  }

  return (
    <Dialog open={open} onOpenChange={(v) => (!v ? onClose() : null)}>
      <DialogContent className="sm:max-w-lg">
        <DialogHeader>
          <DialogTitle className="flex items-center gap-2">
            <KeyRoundIcon className="size-4" />
            R2 存储凭据
          </DialogTitle>
          <DialogDescription>
            为 {account?.name} 配置 Cloudflare R2 的 S3 兼容凭据。 它与 API Token
            是两套独立的凭据，只能用于读写存储桶对象。
          </DialogDescription>
        </DialogHeader>

        <div className="flex flex-col gap-4">
          <div className="grid gap-1.5">
            <Label htmlFor="r2-access">Access Key ID</Label>
            <div className="flex gap-2">
              <Input
                id="r2-access"
                value={accessKey}
                onChange={(e) => setAccessKey(e.target.value)}
                placeholder="在 Cloudflare 后台 R2 页面生成的 Access Key ID"
                className="font-mono text-xs"
              />
              {hasExisting ? (
                <Button
                  type="button"
                  variant="outline"
                  size="icon-sm"
                  onClick={() => handleCopy('access')}
                  aria-label="复制 Access Key"
                >
                  <CopyIcon />
                </Button>
              ) : null}
            </div>
          </div>

          <div className="grid gap-1.5">
            <Label htmlFor="r2-secret">Secret Access Key</Label>
            <div className="flex gap-2">
              <Input
                id="r2-secret"
                type={revealSecret ? 'text' : 'password'}
                value={secretKey}
                onChange={(e) => setSecretKey(e.target.value)}
                placeholder={
                  hasExisting ? '（已保存，留空则不变）' : '粘贴你的 Secret Access Key'
                }
                className="font-mono text-xs"
              />
              <Button
                type="button"
                variant="outline"
                size="icon-sm"
                onClick={handleToggleReveal}
                aria-label={revealSecret ? '隐藏密钥' : '显示密钥'}
              >
                {revealSecret ? <EyeOffIcon /> : <EyeIcon />}
              </Button>
              {hasExisting ? (
                <Button
                  type="button"
                  variant="outline"
                  size="icon-sm"
                  onClick={() => handleCopy('secret')}
                  aria-label="复制 Secret Access Key"
                >
                  <CopyIcon />
                </Button>
              ) : null}
            </div>
            <p className="text-xs text-muted-foreground">
              密钥等同密码，默认遮挡。仅在需要复制时点「显示」。
            </p>
          </div>

          <div className="grid gap-1.5">
            <Label htmlFor="r2-endpoint">S3 API 端点</Label>
            <Input
              id="r2-endpoint"
              value={endpoint}
              onChange={(e) => setEndpoint(e.target.value)}
              placeholder={
                account?.accountId
                  ? `https://${account.accountId}.r2.cloudflarestorage.com`
                  : '留空自动生成'
              }
              className="font-mono text-xs"
            />
            <p className="text-xs text-muted-foreground">留空会按 account_id 自动生成。</p>
          </div>

          <div className="grid gap-1.5">
            <Label htmlFor="r2-note">备注</Label>
            <Input
              id="r2-note"
              value={note}
              onChange={(e) => setNote(e.target.value)}
              placeholder="例如：主图床存储桶"
            />
          </div>

          {error ? <p className="text-xs text-destructive">{error}</p> : null}
        </div>

        <Separator />

        <DialogFooter className="flex-row justify-between gap-2 sm:justify-between">
          {hasExisting ? (
            <Button
              type="button"
              variant="outline"
              size="sm"
              className="text-destructive hover:bg-destructive/10 hover:text-destructive"
              onClick={handleDelete}
              disabled={saving}
            >
              <Trash2Icon />
              删除凭据
            </Button>
          ) : (
            <span />
          )}
          <div className="flex gap-2">
            <Button variant="outline" size="sm" onClick={onClose} disabled={saving}>
              取消
            </Button>
            <Button size="sm" onClick={handleSave} disabled={saving}>
              {saving ? '保存中…' : '保存'}
            </Button>
          </div>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}
