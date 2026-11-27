import { useEffect, useState } from 'react'
import { api, ApiError } from '@/api'
import { Alert, AlertDescription, AlertTitle } from '@/components/ui/alert'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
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
import { notifier } from '@/components/NotificationCenter'

const CONFIG_SRC = [
  { value: 'cloudflare', label: '远程管理（推荐）', hint: '配置存于 Cloudflare，可在本页面直接编辑 ingress' },
  { value: 'local', label: '本地配置', hint: '配置存于目标机器的 config.yml，本页面只能查看' },
]

// 创建 Tunnel。成功后立刻展示连接 token 与运行命令，
// 用户拿它到目标机器执行 `cloudflared tunnel run --token ...` 即可连线。
export function CreateTunnelDialog({ open, accountName, onClose, onCreated }) {
  const [name, setName] = useState('')
  const [configSrc, setConfigSrc] = useState('cloudflare')
  const [error, setError] = useState('')
  const [submitting, setSubmitting] = useState(false)
  // 创建成功后展示 token
  const [created, setCreated] = useState(null)

  useEffect(() => {
    if (!open) return
    setError('')
    setCreated(null)
    setName('')
    setConfigSrc('cloudflare')
  }, [open])

  async function handleCreate(event) {
    event.preventDefault()
    if (submitting) return

    const trimmed = name.trim()
    if (!trimmed) {
      setError('Tunnel 名称不能为空')
      return
    }

    setError('')
    setSubmitting(true)
    try {
      const result = await api.createTunnel(accountName, {
        name: trimmed,
        configSrc,
      })
      const tunnelId = result?.tunnel?.id
      // 创建成功后顺手取 token，让用户不用再点一次
      let tokenInfo = null
      if (tunnelId) {
        try {
          tokenInfo = await api.tunnelToken(accountName, tunnelId)
        } catch {
          // token 取失败不影响 Tunnel 已创建的事实，提示用户稍后单独获取
        }
      }
      setCreated({ tunnel: result?.tunnel, token: tokenInfo })
      notifier.success('Tunnel 已创建', result?.tunnel?.name ?? trimmed)
      onCreated?.(result?.tunnel)
    } catch (err) {
      const msg = err instanceof ApiError ? err.message : '创建失败，请稍后重试'
      setError(msg)
      notifier.error('Tunnel 创建失败', msg)
    } finally {
      setSubmitting(false)
    }
  }

  async function copy(text) {
    try {
      await navigator.clipboard.writeText(text)
    } catch {
      // 剪贴板不可用（非 HTTPS 或权限被拒）时静默失败，用户可手动选中复制
    }
  }

  return (
    <Dialog open={open} onOpenChange={(next) => (!next ? onClose() : null)}>
      <DialogContent className="sm:max-w-xl">
        <DialogHeader>
          <DialogTitle>创建 Tunnel</DialogTitle>
          <DialogDescription>
            创建后需要拿到 token，在目标机器上运行 cloudflared 才能建立连接
          </DialogDescription>
        </DialogHeader>

        {created ? (
          <div className="flex flex-col gap-4">
            <Alert>
              <AlertTitle>Tunnel 已创建</AlertTitle>
              <AlertDescription>
                {created.tunnel?.name} · {created.tunnel?.id}
              </AlertDescription>
            </Alert>

            {created.token?.token ? (
              <>
                <div className="flex flex-col gap-2">
                  <Label>连接 token</Label>
                  <div className="flex gap-2">
                    <Input
                      readOnly
                      value={created.token.token}
                      className="font-mono text-xs"
                      onFocus={(e) => e.target.select()}
                    />
                    <Button
                      type="button"
                      variant="outline"
                      onClick={() => copy(created.token.token)}
                    >
                      复制
                    </Button>
                  </div>
                  <span className="text-[11px] text-destructive">
                    这个 token 等同于 Tunnel 的运行凭据，请勿外传。
                  </span>
                </div>

                <div className="flex flex-col gap-2">
                  <Label>在目标机器上执行</Label>
                  <div className="flex gap-2">
                    <Input
                      readOnly
                      value={created.token.runCommand}
                      className="font-mono text-xs"
                      onFocus={(e) => e.target.select()}
                    />
                    <Button
                      type="button"
                      variant="outline"
                      onClick={() => copy(created.token.runCommand)}
                    >
                      复制
                    </Button>
                  </div>
                </div>
              </>
            ) : (
              <Alert>
                <AlertTitle>未能自动获取 token</AlertTitle>
                <AlertDescription>
                  Tunnel 已创建成功，请在列表里点「查看 token」单独获取。
                </AlertDescription>
              </Alert>
            )}
          </div>
        ) : (
          <form onSubmit={handleCreate} className="flex flex-col gap-4">
            <div className="flex flex-col gap-2">
              <Label htmlFor="tunnel-name">名称</Label>
              <Input
                id="tunnel-name"
                value={name}
                onChange={(e) => setName(e.target.value)}
                placeholder="my-tunnel"
                className="font-mono"
                required
              />
              <span className="text-[11px] text-muted-foreground">
                建议用「域名-用途」的形式，便于在多账户间区分
              </span>
            </div>

            <div className="flex flex-col gap-2">
              <Label htmlFor="tunnel-config-src">配置方式</Label>
              <Select value={configSrc} onValueChange={setConfigSrc}>
                <SelectTrigger id="tunnel-config-src">
                  <SelectValue>
                    {(v) => CONFIG_SRC.find((o) => o.value === v)?.label ?? v}
                  </SelectValue>
                </SelectTrigger>
                <SelectContent>
                  {CONFIG_SRC.map((o) => (
                    <SelectItem key={o.value} value={o.value}>
                      {o.label}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
              <span className="text-[11px] text-muted-foreground">
                {CONFIG_SRC.find((o) => o.value === configSrc)?.hint}
              </span>
            </div>

            {error ? (
              <Alert variant="destructive">
                <AlertTitle>创建失败</AlertTitle>
                <AlertDescription>{error}</AlertDescription>
              </Alert>
            ) : null}

            <DialogFooter>
              <Button type="button" variant="outline" onClick={onClose}>
                取消
              </Button>
              <Button type="submit" disabled={submitting}>
                {submitting ? '创建中…' : '创建'}
              </Button>
            </DialogFooter>
          </form>
        )}

        {created ? (
          <>
            <Separator />
            <DialogFooter>
              <Button type="button" onClick={onClose}>
                完成
              </Button>
            </DialogFooter>
          </>
        ) : null}
      </DialogContent>
    </Dialog>
  )
}

// 删除 Tunnel。默认拒绝有活跃连接的 Tunnel，必须显式确认强制删除。
export function DeleteTunnelDialog({ open, accountName, tunnel, onClose, onDeleted }) {
  const [confirmText, setConfirmText] = useState('')
  const [force, setForce] = useState(false)
  const [error, setError] = useState('')
  const [submitting, setSubmitting] = useState(false)

  useEffect(() => {
    if (!open) return
    setConfirmText('')
    setForce(false)
    setError('')
  }, [open])

  const hasConnections = (tunnel?.connections ?? 0) > 0
  const expected = tunnel?.name ?? ''
  const matched = confirmText.trim() === expected
  // 有活跃连接时必须额外勾选强制删除
  const ready = matched && (!hasConnections || force)

  async function handleDelete() {
    if (submitting || !ready) return
    setError('')
    setSubmitting(true)
    try {
      await api.deleteTunnel(accountName, tunnel.id, { force: hasConnections })
      notifier.success('Tunnel 已删除', tunnel.name)
      onDeleted()
    } catch (err) {
      const msg = err instanceof ApiError ? err.message : '删除失败，请稍后重试'
      setError(msg)
      notifier.error('Tunnel 删除失败', msg)
    } finally {
      setSubmitting(false)
    }
  }

  return (
    <Dialog open={open} onOpenChange={(next) => (!next ? onClose() : null)}>
      <DialogContent className="sm:max-w-md">
        <DialogHeader>
          <DialogTitle>删除 Tunnel</DialogTitle>
          <DialogDescription>
            删除后该 Tunnel 的 ingress 配置一并丢失，Cloudflare 侧不可恢复。
          </DialogDescription>
        </DialogHeader>

        {tunnel ? (
          <div className="flex flex-col gap-2 rounded-md border bg-muted/40 p-3 text-xs">
            <div className="flex gap-2">
              <span className="text-muted-foreground">名称</span>
              <span className="font-mono">{tunnel.name}</span>
            </div>
            <div className="flex gap-2">
              <span className="text-muted-foreground">ID</span>
              <span className="font-mono break-all">{tunnel.id}</span>
            </div>
            <div className="flex gap-2">
              <span className="text-muted-foreground">活跃连接</span>
              <span className="font-mono">{tunnel.connections ?? 0}</span>
            </div>
          </div>
        ) : null}

        {hasConnections ? (
          <Alert variant="destructive">
            <AlertTitle>该 Tunnel 仍在提供服务</AlertTitle>
            <AlertDescription>
              它还有 {tunnel.connections} 个活跃连接，删除会立即中断正在使用的入口。
              建议先停掉目标机器上的 cloudflared 再删。
            </AlertDescription>
          </Alert>
        ) : null}

        <div className="flex flex-col gap-2">
          <Label htmlFor="tunnel-delete-confirm">
            请输入 <span className="font-mono">{expected}</span> 以确认
          </Label>
          <Input
            id="tunnel-delete-confirm"
            value={confirmText}
            onChange={(e) => setConfirmText(e.target.value)}
            placeholder={expected}
            className="font-mono"
            autoComplete="off"
          />
        </div>

        {hasConnections ? (
          <div className="flex items-start gap-2 text-xs">
            <Checkbox
              id="tunnel-force"
              checked={force}
              onCheckedChange={(v) => setForce(Boolean(v))}
              className="mt-0.5"
            />
            <Label htmlFor="tunnel-force" className="text-xs font-normal leading-snug">
              我确认要强制删除：先断开所有连接，再删除 Tunnel
            </Label>
          </div>
        ) : null}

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
            disabled={!ready || submitting}
            onClick={handleDelete}
          >
            {submitting ? '删除中…' : '确认删除'}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}

// 展示 Tunnel 的连接 token。用于创建后单独获取，或重新获取。
export function TunnelTokenDialog({ open, accountName, tunnel, onClose }) {
  const [info, setInfo] = useState(null)
  const [error, setError] = useState('')
  const [loading, setLoading] = useState(false)

  useEffect(() => {
    if (!open || !tunnel?.id) return
    let cancelled = false
    setLoading(true)
    setError('')
    setInfo(null)
    ;(async () => {
      try {
        const data = await api.tunnelToken(accountName, tunnel.id)
        if (!cancelled) setInfo(data)
      } catch (err) {
        if (!cancelled) {
          setError(err instanceof ApiError ? err.message : '获取 token 失败')
        }
      } finally {
        if (!cancelled) setLoading(false)
      }
    })()
    return () => {
      cancelled = true
    }
  }, [open, accountName, tunnel?.id])

  async function copy(text) {
    try {
      await navigator.clipboard.writeText(text)
    } catch {
      // 剪贴板权限被拒时忽略
    }
  }

  return (
    <Dialog open={open} onOpenChange={(next) => (!next ? onClose() : null)}>
      <DialogContent className="sm:max-w-xl">
        <DialogHeader>
          <DialogTitle>连接 token</DialogTitle>
          <DialogDescription>{tunnel?.name} · 用于在目标机器运行 cloudflared</DialogDescription>
        </DialogHeader>

        {loading ? <p className="text-xs text-muted-foreground">加载中…</p> : null}

        {error ? (
          <Alert variant="destructive">
            <AlertTitle>获取失败</AlertTitle>
            <AlertDescription>{error}</AlertDescription>
          </Alert>
        ) : null}

        {info ? (
          <div className="flex flex-col gap-4">
            <div className="flex flex-col gap-2">
              <Label>token</Label>
              <div className="flex gap-2">
                <Input
                  readOnly
                  value={info.token}
                  className="font-mono text-xs"
                  onFocus={(e) => e.target.select()}
                />
                <Button type="button" variant="outline" onClick={() => copy(info.token)}>
                  复制
                </Button>
              </div>
              <span className="text-[11px] text-destructive">
                等同于运行凭据，泄露后他人可以接管该 Tunnel 的连接。
              </span>
            </div>

            <div className="flex flex-col gap-2">
              <Label>运行命令</Label>
              <div className="flex gap-2">
                <Input
                  readOnly
                  value={info.runCommand}
                  className="font-mono text-xs"
                  onFocus={(e) => e.target.select()}
                />
                <Button
                  type="button"
                  variant="outline"
                  onClick={() => copy(info.runCommand)}
                >
                  复制
                </Button>
              </div>
            </div>
          </div>
        ) : null}

        <DialogFooter>
          <Button type="button" onClick={onClose}>
            关闭
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}
