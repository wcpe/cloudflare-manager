import { useCallback, useEffect, useState } from 'react'
import { MailIcon, SendIcon } from 'lucide-react'
import { api, UnauthorizedError } from '@/api'
import { notifier } from '@/components/NotificationCenter'
import { Alert, AlertDescription } from '@/components/ui/alert'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '@/components/ui/card'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { Separator } from '@/components/ui/separator'
import { Switch } from '@/components/ui/switch'
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'

// 邮件通知配置卡片。
//
// 密码的处理是这里最需要小心的部分：
// 服务端不会回传明文，只给 hasPassword 标记。
// 因此输入框在「已配置」时显示占位符而不是值，
// 用户不填就表示保持不变，填了才覆盖。
//
// 这条约定必须在前端体现清楚，否则用户会以为密码丢了而反复重填。

const TLS_MODES = [
  { value: 'ssl', label: 'SSL（465 端口，连上即加密）' },
  { value: 'starttls', label: 'STARTTLS（587 端口，连接后升级）' },
  { value: 'none', label: '不加密（仅限内网中继）' },
]

// 常见服务商的预填值，省去用户查文档。
const PRESETS = [
  { name: 'QQ 邮箱', host: 'smtp.qq.com', port: 465, tlsMode: 'ssl' },
  { name: '163 邮箱', host: 'smtp.163.com', port: 465, tlsMode: 'ssl' },
  { name: 'Gmail', host: 'smtp.gmail.com', port: 587, tlsMode: 'starttls' },
  { name: 'Outlook', host: 'smtp-mail.outlook.com', port: 587, tlsMode: 'starttls' },
]

export function MailSettingsCard({ onUnauthorized }) {
  const [loading, setLoading] = useState(true)
  const [saving, setSaving] = useState(false)
  const [testing, setTesting] = useState(false)
  // 服务端状态：hasPassword / dailyLimit / sentToday
  const [meta, setMeta] = useState({ hasPassword: false, dailyLimit: 20, sentToday: 0 })

  const [form, setForm] = useState({
    enabled: false,
    host: '',
    port: 465,
    username: '',
    password: '',
    fromAddr: '',
    toAddrs: '',
    tlsMode: 'ssl',
  })

  // load 包在 useCallback 里，让 useEffect 的依赖可被静态检查。
  // 它依赖 onUnauthorized：会话失效时要交给上层登出。
  const load = useCallback(async () => {
    setLoading(true)
    try {
      const data = await api.mailSettings()
      const s = data?.settings ?? {}
      setForm({
        enabled: Boolean(s.enabled),
        host: s.host ?? '',
        port: s.port ?? 465,
        username: s.username ?? '',
        // 密码永远是空的：服务端不回传明文
        password: '',
        fromAddr: s.fromAddr ?? '',
        toAddrs: s.toAddrs ?? '',
        tlsMode: s.tlsMode ?? 'ssl',
      })
      setMeta({
        hasPassword: Boolean(s.hasPassword),
        dailyLimit: s.dailyLimit ?? 20,
        sentToday: s.sentToday ?? 0,
      })
    } catch (err) {
      // 会话失效时交给上层登出，而不是弹一个用户无法处理的错误
      if (err instanceof UnauthorizedError) {
        onUnauthorized?.()
        return
      }
      notifier.error('读取邮件配置失败', err.message)
    } finally {
      setLoading(false)
    }
  }, [onUnauthorized])

  useEffect(() => {
    load()
  }, [load])

  function patch(field, value) {
    setForm((f) => ({ ...f, [field]: value }))
  }

  async function handleSave() {
    if (saving) return
    setSaving(true)
    try {
      const payload = {
        enabled: form.enabled,
        host: form.host.trim(),
        port: Number(form.port) || 465,
        username: form.username.trim(),
        fromAddr: form.fromAddr.trim(),
        toAddrs: form.toAddrs.trim(),
        tlsMode: form.tlsMode,
      }
      // 只在用户真的输入了新密码时才提交该字段。
      // 传空串会被服务端忽略，但省略更明确。
      if (form.password !== '') payload.password = form.password

      await api.saveMailSettings(payload)
      notifier.success('已保存邮件配置', form.enabled ? '发现新高危举报时会发送提醒' : '通知已关闭')
      // 重新拉一次：拿回 hasPassword 与更新后的状态
      await load()
    } catch (err) {
      notifier.error('保存失败', err.message)
    } finally {
      setSaving(false)
    }
  }

  async function handleTest() {
    if (testing) return
    setTesting(true)
    try {
      const res = await api.testMail()
      notifier.success('测试邮件已发送', `收件人：${(res?.recipients ?? []).join(', ')}`)
    } catch (err) {
      notifier.error('测试失败', err.message)
    } finally {
      setTesting(false)
    }
  }

  return (
    <Card>
      <CardHeader>
        <div className="flex items-center gap-2">
          <MailIcon className="size-4 text-muted-foreground" />
          <CardTitle>邮件通知</CardTitle>
          {form.enabled ? (
            <Badge variant="outline" className="border-emerald-500/50 text-emerald-600">
              已启用
            </Badge>
          ) : (
            <Badge variant="outline">未启用</Badge>
          )}
        </div>
        <CardDescription>
          发现新的高危举报（钓鱼、紧急、威胁、儿童安全）时发送邮件提醒。
          商标与版权类不发信，避免邮件过多而失去价值。
        </CardDescription>
      </CardHeader>

      <CardContent className="flex flex-col gap-4">
        {loading ? (
          <p className="text-xs text-muted-foreground">加载中…</p>
        ) : (
          <>
            {/* 启用开关 */}
            <div className="flex items-center justify-between gap-3 rounded-lg border p-3">
              <div className="flex flex-col gap-0.5">
                <span className="text-sm font-medium">启用邮件通知</span>
                <span className="text-xs text-muted-foreground">
                  关闭后不影响后台巡检，只是不再发信
                </span>
              </div>
              <Switch
                checked={form.enabled}
                onCheckedChange={(v) => patch('enabled', v)}
              />
            </div>

            {/* 常见服务商快捷填充 */}
            <div className="flex flex-wrap items-center gap-2">
              <span className="text-xs text-muted-foreground">快速填充：</span>
              {PRESETS.map((p) => (
                <Button
                  key={p.name}
                  type="button"
                  variant="outline"
                  size="xs"
                  onClick={() =>
                    setForm((f) => ({
                      ...f,
                      host: p.host,
                      port: p.port,
                      tlsMode: p.tlsMode,
                    }))
                  }
                >
                  {p.name}
                </Button>
              ))}
            </div>

            <div className="grid gap-3 sm:grid-cols-2">
              <div className="flex flex-col gap-1.5">
                <Label htmlFor="mail-host" className="text-xs">
                  SMTP 服务器
                </Label>
                <Input
                  id="mail-host"
                  value={form.host}
                  onChange={(e) => patch('host', e.target.value)}
                  placeholder="smtp.qq.com"
                />
              </div>

              <div className="flex flex-col gap-1.5">
                <Label htmlFor="mail-port" className="text-xs">
                  端口
                </Label>
                <Input
                  id="mail-port"
                  type="number"
                  value={form.port}
                  onChange={(e) => patch('port', e.target.value)}
                  placeholder="465"
                />
              </div>

              <div className="flex flex-col gap-1.5 sm:col-span-2">
                <Label className="text-xs">加密方式</Label>
                <Select
                  value={form.tlsMode}
                  onValueChange={(v) => patch('tlsMode', v)}
                >
                  <SelectTrigger>
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    {TLS_MODES.map((m) => (
                      <SelectItem key={m.value} value={m.value}>
                        {m.label}
                      </SelectItem>
                    ))}
                  </SelectContent>
                </Select>
              </div>

              <div className="flex flex-col gap-1.5">
                <Label htmlFor="mail-user" className="text-xs">
                  SMTP 用户名
                </Label>
                <Input
                  id="mail-user"
                  value={form.username}
                  onChange={(e) => patch('username', e.target.value)}
                  placeholder="通常就是完整邮箱地址"
                />
              </div>

              <div className="flex flex-col gap-1.5">
                <Label htmlFor="mail-pass" className="text-xs">
                  密码 / 授权码
                </Label>
                <Input
                  id="mail-pass"
                  type="password"
                  value={form.password}
                  onChange={(e) => patch('password', e.target.value)}
                  // 已配置时不显示任何值，只提示「留空即保持不变」。
                  // 这是服务端不回传明文的直接后果，必须说清楚。
                  placeholder={meta.hasPassword ? '已保存，留空则保持不变' : 'QQ/163 需使用授权码'}
                />
                {meta.hasPassword ? (
                  <span className="text-[10px] text-muted-foreground">
                    出于安全考虑，已保存的密码不会显示。只在需要更换时填写。
                  </span>
                ) : null}
              </div>

              <div className="flex flex-col gap-1.5">
                <Label htmlFor="mail-from" className="text-xs">
                  发件人地址
                </Label>
                <Input
                  id="mail-from"
                  value={form.fromAddr}
                  onChange={(e) => patch('fromAddr', e.target.value)}
                  placeholder="留空则使用上面的用户名"
                />
              </div>

              <div className="flex flex-col gap-1.5">
                <Label htmlFor="mail-to" className="text-xs">
                  收件人
                </Label>
                <Input
                  id="mail-to"
                  value={form.toAddrs}
                  onChange={(e) => patch('toAddrs', e.target.value)}
                  placeholder="多个收件人用逗号分隔"
                />
              </div>
            </div>

            <Alert>
              <MailIcon />
              <AlertDescription className="text-xs">
                今日已发送 <strong>{meta.sentToday}</strong> / {meta.dailyLimit} 封。
                每日上限用于防止误配置导致刷屏；达到上限后仅写日志，不影响巡检。
              </AlertDescription>
            </Alert>

            <Separator />

            <div className="flex flex-wrap items-center gap-2">
              <Button size="sm" onClick={handleSave} disabled={saving}>
                {saving ? '保存中…' : '保存配置'}
              </Button>
              <Button
                size="sm"
                variant="outline"
                onClick={handleTest}
                disabled={testing}
              >
                <SendIcon />
                {testing ? '发送中…' : '发送测试邮件'}
              </Button>
              <span className="text-xs text-muted-foreground">
                测试使用已保存的配置，请先保存
              </span>
            </div>
          </>
        )}
      </CardContent>
    </Card>
  )
}
