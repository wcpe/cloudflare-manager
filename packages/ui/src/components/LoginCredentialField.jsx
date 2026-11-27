import { useState } from 'react'
import { CopyIcon, EyeIcon, EyeOffIcon, KeyRoundIcon, LockIcon } from 'lucide-react'
import { api } from '@/api'
import { notifier } from '@/components/NotificationCenter'
import { Button } from '@/components/ui/button'

// LoginCredentialField 展示并复制 Cloudflare 控制台的登录邮箱与密码。
//
// 密码默认遮挡且不在列表接口里返回：只有点了「显示」才请求明文。
// 这样打开账号页时，5 个账户的密码不会一次性全落到浏览器里。
export function LoginCredentialField({ account }) {
  const [revealed, setRevealed] = useState(false)
  const [password, setPassword] = useState('')
  const [loading, setLoading] = useState(false)

  const hasPassword = Boolean(account.hasLoginPassword)
  const hasEmail = Boolean(account.loginEmail)

  // 一个都没有时不必占位
  if (!hasEmail && !hasPassword) return null

  async function fetchPlaintext() {
    const data = await api.loginCredential(account.name)
    return data?.password ?? ''
  }

  async function handleToggle() {
    if (revealed) {
      setRevealed(false)
      return
    }
    if (password) {
      setRevealed(true)
      return
    }
    setLoading(true)
    try {
      const pw = await fetchPlaintext()
      setPassword(pw)
      setRevealed(true)
    } catch (err) {
      notifier.error('读取密码失败', err.message)
    } finally {
      setLoading(false)
    }
  }

  async function handleCopy(what) {
    try {
      const value =
        what === 'password' ? password || (await fetchPlaintext()) : account.loginEmail
      if (!value) {
        notifier.error('复制失败', '没有可复制的内容')
        return
      }
      await navigator.clipboard.writeText(value)
      notifier.success('已复制', what === 'password' ? '登录密码' : '登录邮箱')
    } catch (err) {
      notifier.error('复制失败', err.message ?? '浏览器拒绝了剪贴板访问')
    }
  }

  return (
    <div className="flex flex-col gap-1.5 rounded-md border border-dashed border-amber-500/40 bg-amber-500/5 p-3">
      <div className="flex items-center gap-2">
        <LockIcon className="size-3.5 shrink-0 text-amber-600 dark:text-amber-400" />
        <span className="text-xs font-medium">Cloudflare 登录凭据</span>
        <span className="text-[10px] text-amber-600 dark:text-amber-400">明文备忘</span>
      </div>

      {hasEmail ? (
        <div className="flex items-center gap-2 text-xs">
          <span className="w-12 shrink-0 text-muted-foreground">邮箱</span>
          <span className="min-w-0 flex-1 truncate font-mono">{account.loginEmail}</span>
          <Button
            type="button"
            variant="ghost"
            size="icon-xs"
            onClick={() => handleCopy('email')}
            aria-label="复制登录邮箱"
          >
            <CopyIcon />
          </Button>
        </div>
      ) : null}

      {hasPassword ? (
        <div className="flex items-center gap-2 text-xs">
          <span className="w-12 shrink-0 text-muted-foreground">密码</span>
          <span className="min-w-0 flex-1 truncate font-mono">
            {revealed ? password : '••••••••••'}
          </span>
          <Button
            type="button"
            variant="ghost"
            size="icon-xs"
            onClick={handleToggle}
            disabled={loading}
            aria-label={revealed ? '隐藏密码' : '显示密码'}
          >
            {revealed ? <EyeOffIcon /> : <EyeIcon />}
          </Button>
          <Button
            type="button"
            variant="ghost"
            size="icon-xs"
            onClick={() => handleCopy('password')}
            aria-label="复制登录密码"
          >
            <CopyIcon />
          </Button>
        </div>
      ) : (
        <div className="flex items-center gap-2 text-xs text-muted-foreground">
          <KeyRoundIcon className="size-3" />
          未保存登录密码（点「编辑」补充）
        </div>
      )}
    </div>
  )
}
