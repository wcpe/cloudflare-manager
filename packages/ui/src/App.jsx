import { useCallback, useEffect, useState } from 'react'
import { RefreshCwIcon } from 'lucide-react'
import { api, UnauthorizedError } from '@/api'
import { clear as clearQueryCache, invalidate } from '@/lib/queryCache'
import { useAsyncData } from '@/lib/useAsyncData'
import { TooltipProvider } from '@/components/ui/tooltip'

// 让某个账户名下的全部缓存失效。前缀覆盖 zones/dns/tunnels/tunnelConfig/abuse/mitigations/overview。
function invalidateQueryData(accountName) {
  for (const prefix of [
    'zones:',
    'dns:',
    'tunnels:',
    'tunnelConfig:',
    'abuse:',
    'mitigations:',
    'overview:',
  ]) {
    invalidate(prefix + accountName)
  }
}
import { Login } from '@/components/Login'
import { AccountList } from '@/components/AccountList'
import {
  AddAccountDialog,
  DeleteAccountDialog,
  EditAccountDialog,
} from '@/components/AccountDialogs'
import { OverviewPanel } from '@/components/OverviewPanel'
import { DnsPanel } from '@/components/DnsPanel'
import { TunnelsPanel } from '@/components/TunnelsPanel'
import { AbusePanel } from '@/components/AbusePanel'
import { R2WorkersPanel } from '@/components/R2WorkersPanel'
import { AccountsPage } from '@/components/AccountsPage'
import { SettingsPage } from '@/components/SettingsPage'
import { NotificationsPage } from '@/components/NotificationsPage'
import { NotificationBell, notifier } from '@/components/NotificationCenter'
import { Toaster } from '@/components/ui/sonner'
import { TopProgressBar } from '@/components/TopProgressBar'
import { GlobalSearch } from '@/components/GlobalSearch'
import { Alert, AlertDescription, AlertTitle } from '@/components/ui/alert'
import { Button } from '@/components/ui/button'
import { Skeleton } from '@/components/ui/skeleton'
import { Tabs, TabsList, TabsTrigger } from '@/components/ui/tabs'
import { Separator } from '@/components/ui/separator'

const PANELS = [
  { key: 'overview', label: '概览' },
  { key: 'dns', label: '域名与 DNS' },
  { key: 'tunnels', label: 'Tunnel' },
  { key: 'storage', label: 'R2 与 Workers' },
  { key: 'abuse', label: '举报' },
]

// 从 URL hash 解出当前页面。
// 未知 hash 一律回落到首页，避免手输错地址时白屏。
function readPageFromHash() {
  const hash = window.location.hash.replace(/^#\/?/, '')
  if (hash === 'accounts' || hash === 'settings' || hash === 'main') return hash
  // 默认落在通告首页：用户最关心「有没有被举报」
  return 'home'
}

export default function App() {
  const [session, setSession] = useState(null)
  const [checking, setChecking] = useState(true)
  const [accounts, setAccounts] = useState([])
  const [accountsError, setAccountsError] = useState('')
  const [activeAccount, setActiveAccount] = useState(null)
  const [panel, setPanel] = useState('overview')
  const [dark, setDark] = useState(
    () => window.matchMedia?.('(prefers-color-scheme: dark)').matches ?? false,
  )

  // 全局搜索面板
  const [searchOpen, setSearchOpen] = useState(false)
  // 从搜索结果跳转时，指定 DnsPanel 应选中的域名
  const [pendingZone, setPendingZone] = useState(null)

  // 页面级路由。主界面、账号列表与设置页三个页面。
  // 用 location.hash 同步，这样刷新页面或前进/后退都能保持位置。
  const [page, setPage] = useState(() => readPageFromHash())

  // hash 变化时同步状态，让浏览器的前进/后退按钮可用
  useEffect(() => {
    function onHashChange() {
      setPage(readPageFromHash())
    }
    window.addEventListener('hashchange', onHashChange)
    return () => window.removeEventListener('hashchange', onHashChange)
  }, [])

  function navigateTo(next) {
    // 首页是默认页，用空 hash 表示，这样刷新后仍停在首页
    window.location.hash = next === 'home' ? '' : `#/${next}`
    setPage(next)
  }

  // 全局快捷键：
  //   Cmd/Ctrl+K  打开全局搜索
  //   Cmd/Ctrl+1~4 切到对应面板
  //   Cmd/Ctrl+[ / ]  上一个/下一个账户
  useEffect(() => {
    function onKeyDown(e) {
      const mod = e.metaKey || e.ctrlKey
      if (!mod) return

      // Cmd/Ctrl+K：全局搜索
      if (e.key.toLowerCase() === 'k') {
        e.preventDefault()
        setSearchOpen((v) => !v)
        return
      }

      // Cmd/Ctrl+1~4：切面板。用 e.code 判数字，避免输入法/布局差异
      const digitMatch = /^Digit([1-5])$/.exec(e.code)
      if (digitMatch) {
        e.preventDefault()
        const idx = Number(digitMatch[1]) - 1
        if (PANELS[idx]) setPanel(PANELS[idx].key)
        return
      }

      // Cmd/Ctrl+[ / ]：切换账户
      if (e.key === '[' || e.key === ']') {
        e.preventDefault()
        setActiveAccount((prev) => {
          if (accounts.length === 0) return prev
          const cur = accounts.findIndex((a) => a.name === prev)
          const delta = e.key === ']' ? 1 : -1
          // 循环切换
          const next = (cur + delta + accounts.length) % accounts.length
          return accounts[next]?.name ?? prev
        })
      }
    }

    window.addEventListener('keydown', onKeyDown)
    return () => window.removeEventListener('keydown', onKeyDown)
  }, [accounts])

  // 账户管理对话框状态。三个对话框互斥，同时只可能打开一个。
  const [dialog, setDialog] = useState(null) // 'add' | 'edit' | 'delete' | null
  const [dialogAccount, setDialogAccount] = useState(null)
  const [reloadKey, setReloadKey] = useState(0)

  // 深色模式跟随系统设置变化
  useEffect(() => {
    document.documentElement.classList.toggle('dark', dark)
  }, [dark])

  const handleUnauthorized = useCallback(() => {
    // 会话结束时清空查询缓存，避免下一个登录者看到上一个账号的数据
    clearQueryCache()
    setSession(null)
    setAccounts([])
    setActiveAccount(null)
  }, [])

  // 首次挂载时确认登录状态；未登录则展示登录页
  useEffect(() => {
    let cancelled = false
    ;(async () => {
      try {
        const me = await api.me()
        if (!cancelled) setSession(me)
      } catch (err) {
        if (!(err instanceof UnauthorizedError) && !cancelled) {
          // 服务不可达时也要给出提示，而不是空白页
          setAccountsError(err.message)
        }
      } finally {
        if (!cancelled) setChecking(false)
      }
    })()
    return () => {
      cancelled = true
    }
  }, [])

  // 登录后加载账户列表。reloadKey 变化时重新拉取，
  // 用于账户增删改之后刷新界面。
  useEffect(() => {
    if (!session) return
    let cancelled = false
    ;(async () => {
      try {
        const data = await api.accounts()
        if (cancelled) return
        const list = data.accounts ?? []
        setAccounts(list)
        setAccountsError('')
        // 当前选中的账户可能已被删除，这时回退到第一个
        setActiveAccount((prev) => {
          if (prev && list.some((a) => a.name === prev)) return prev
          return list[0]?.name ?? null
        })
      } catch (err) {
        if (cancelled) return
        if (err instanceof UnauthorizedError) {
          handleUnauthorized()
          return
        }
        setAccountsError(err.message)
      }
    })()
    return () => {
      cancelled = true
    }
  }, [session, handleUnauthorized, reloadKey])

  // 侧边栏摘要：邮箱、域名缩略、Tunnel/举报计数与时间戳。
  // 键里带上账户名集合，增删账户后自动失效；30 秒 TTL 内切换不重复请求。
  const summaryKey = accounts.map((a) => a.name).join(',')
  // 侧边栏摘要：邮箱、域名缩略、Tunnel/举报计数与时间戳。
  //
  // 后端已把摘要持久化到 SQLite，默认直接返回快照（毫秒级），
  // 由巡检轮询在后台刷新。因此这里的 TTL 可以放长：
  // 刷新压力已经从「每次打开页面都打 Cloudflare」转移到后台。
  const summaries = useAsyncData(
    () => (accounts.length > 0 ? api.accountSummaries() : Promise.resolve(null)),
    [summaryKey],
    {
      onUnauthorized: handleUnauthorized,
      cacheKey: summaryKey ? `summaries:${summaryKey}` : undefined,
      // 2 分钟：与巡检覆盖一圈的节奏大致对齐，
      // 既不会长时间停在旧数据，也不会频繁请求
      ttl: 120_000,
    },
  )

  // 「刷新」按钮：清掉前端缓存与服务端缓存，再让所有面板重新拉取。
  //
  // 两步缺一不可：只清前端会立刻从服务端缓存拿回同样的旧数据，
  // 只清服务端则前端缓存仍会挡住请求。
  const [refreshing, setRefreshing] = useState(false)
  const [refreshToken, setRefreshToken] = useState(0)

  // 刷新 = 让服务端重新抓一遍最新数据并写入快照历史。
  //
  // 刻意不清前端缓存：
  //   - 清缓存只是让界面重发请求，本身不产生新数据
  //   - 服务端刷新已经把结果写回最新快照，重新挂载时自然会拿到新值
  //   - 丢掉缓存会让正在看的面板闪一下骨架屏，体验反而更差
  // 递增 refreshToken 让各面板重新挂载并读取最新的快照。
  async function handleRefresh() {
    if (refreshing) return
    setRefreshing(true)
    try {
      const res = await api.refresh()
      const at = res?.results?.[0]?.refreshedAt
      notifier.success(
        '已刷新',
        at ? `数据已重新抓取（${new Date(at).toLocaleTimeString('zh-CN')}）` : '数据已重新抓取',
      )
    } catch (err) {
      notifier.error('刷新失败', err.message)
    } finally {
      // 无论成功与否都让面板重新读一次，失败时也能看到错误提示
      setRefreshToken((n) => n + 1)
      setReloadKey((n) => n + 1)
      setRefreshing(false)
    }
  }

  // 只刷新某个账户：服务端重新抓取并追加快照历史。
  // 同样不清缓存——理由与全量刷新一致，清掉只会让界面闪一下。
  async function handleRefreshAccount(account) {
    if (!account?.name) return
    try {
      const res = await api.refresh(account.name)
      notifier.success(
        `已刷新 ${account.name}`,
        res?.ok === false ? '部分数据源未取到，详情见面板' : '数据已重新抓取并记入历史',
      )
      setRefreshToken((n) => n + 1)
    } catch (err) {
      notifier.error(`刷新 ${account.name} 失败`, err.message)
    }
  }

  // 账户变更后的统一刷新入口
  function handleAccountsChanged() {
    setDialog(null)
    setDialogAccount(null)
    notifier.success('账户已更新', '列表与摘要已重新加载')
    // 账户的 token / account_id 可能变了，清掉它名下的全部派生数据
    if (dialogAccount?.name) invalidateQueryData(dialogAccount.name)
    setReloadKey((n) => n + 1)
  }

  async function handleLogout() {
    try {
      await api.logout()
    } catch {
      // 登出失败也要清空本地状态，避免停留在半登录界面上
    }
    handleUnauthorized()
  }

  if (checking) {
    return (
      <div className="flex min-h-full items-center justify-center">
        <Skeleton className="h-6 w-32" />
      </div>
    )
  }

  if (!session) {
    return (
      <Login
        onSuccess={(s) => {
          setSession(s)
          notifier.success('登录成功', s?.username)
        }}
      />
    )
  }

  // 账号列表是独立页面，覆盖整个内容区
  if (page === 'accounts') {
    return (
      <TooltipProvider delay={300}>
        <AccountsPage onBack={() => navigateTo('main')} onChanged={handleAccountsChanged} />
      </TooltipProvider>
    )
  }

  // 设置页同样是整页视图：它不依赖当前选中的账户
  if (page === 'settings') {
    return (
      <TooltipProvider delay={300}>
        <SettingsPage onBack={() => navigateTo('main')} onUnauthorized={handleUnauthorized} />
      </TooltipProvider>
    )
  }

  const current = accounts.find((a) => a.name === activeAccount) ?? null

  return (
    <TooltipProvider delay={300}>
      <Toaster />
      <TopProgressBar />
      <GlobalSearch
        open={searchOpen}
        onOpenChange={setSearchOpen}
        accounts={accounts}
        onPick={(r) => {
          // 搜索结果点击：切到对应账户与面板
          if (r.account) setActiveAccount(r.account)
          setPanel(r.kind === 'tunnel' ? 'tunnels' : r.kind === 'dns' ? 'dns' : 'overview')
          if (r.kind === 'dns') setPendingZone(r.zone ?? null)
          if (r.kind === 'zone') setPendingZone(r.name ?? null)
          notifier.info(`已跳转到 ${r.account}`, r.name)
        }}
      />
      <div className="flex h-full flex-col bg-background text-foreground">
        <header className="flex h-14 shrink-0 items-center justify-between border-b border-border bg-card px-6">
          <div className="flex items-center gap-3">
            <h1 className="text-base font-semibold tracking-tight">Cloudflare 多账户管理</h1>
            <Separator orientation="vertical" className="h-4" />
            <span className="text-sm text-muted-foreground">{session.username}</span>
          </div>
          <div className="flex items-center gap-2">
            <NotificationBell onUnauthorized={handleUnauthorized} />
            <Button
              variant="ghost"
              size="sm"
              onClick={handleRefresh}
              disabled={refreshing}
              aria-label="刷新全部数据"
            >
              <RefreshCwIcon className={refreshing ? 'animate-spin' : undefined} />
              {refreshing ? '刷新中…' : '刷新'}
            </Button>
            <Button variant="ghost" size="sm" onClick={() => setDark((v) => !v)}>
              {dark ? '浅色' : '深色'}
            </Button>
            <Button variant="outline" size="sm" onClick={handleLogout}>
              退出登录
            </Button>
          </div>
        </header>

        <div className="flex min-h-0 flex-1">
          <AccountList
            accounts={accounts}
            summaries={summaries.data?.summaries}
            activeName={activeAccount}
            onSelect={(name) => {
              // 只切换账户，不动 panel：用户通常想在同一个视图里对比两个账户
              setActiveAccount(name)
              // 从首页切账户时回到主视图，否则点了账户界面没有任何反应
              if (page === 'home') navigateTo('main')
            }}
            onAdd={() => {
              setDialogAccount(null)
              setDialog('add')
            }}
            onEdit={(account) => {
              setDialogAccount(account)
              setDialog('edit')
            }}
            onDelete={(account) => {
              setDialogAccount(account)
              setDialog('delete')
            }}
            onRefreshAccount={handleRefreshAccount}
            onOpenAccounts={() => navigateTo('accounts')}
            onOpenSettings={() => navigateTo('settings')}
            onOpenHome={() => navigateTo('home')}
            onHome={page === 'home'}
            // 拖拽改变分组后重新加载账户列表，让 groupId 与 position 同步
            onAccountMoved={() => setReloadKey((n) => n + 1)}
          />

          {page === 'home' ? (
            // 首页：全账户举报通告。侧边栏保留，方便看到通告后直接切换账户
            <NotificationsPage
              onUnauthorized={handleUnauthorized}
              onPickAccount={(name) => {
                setActiveAccount(name)
                navigateTo('main')
              }}
            />
          ) : (
            <main className="min-w-0 flex-1 overflow-y-auto bg-muted/30 p-6">
              {accountsError ? (
                <Alert variant="destructive">
                  <AlertTitle>无法加载账户列表</AlertTitle>
                  <AlertDescription>{accountsError}</AlertDescription>
                </Alert>
              ) : null}

              {!accountsError && accounts.length === 0 ? (
                <Alert>
                  <AlertTitle>尚未配置任何账户</AlertTitle>
                  <AlertDescription>
                    点击左侧「+ 添加」录入第一个 Cloudflare 账户。
                  </AlertDescription>
                </Alert>
              ) : null}

              {current ? (
                <div className="flex flex-col gap-6">
                  <Tabs value={panel} onValueChange={setPanel}>
                    <TabsList>
                      {PANELS.map((item) => (
                        <TabsTrigger key={item.key} value={item.key}>
                          {item.label}
                        </TabsTrigger>
                      ))}
                    </TabsList>
                  </Tabs>

                  {panel === 'overview' ? (
                    <OverviewPanel
                      account={current}
                      onUnauthorized={handleUnauthorized}
                      refreshToken={refreshToken}
                    />
                  ) : null}
                  {panel === 'dns' ? (
                    <DnsPanel
                      account={current}
                      onUnauthorized={handleUnauthorized}
                      refreshToken={refreshToken}
                      initialZone={pendingZone}
                      onZoneConsumed={() => setPendingZone(null)}
                    />
                  ) : null}
                  {panel === 'tunnels' ? (
                    <TunnelsPanel
                      account={current}
                      onUnauthorized={handleUnauthorized}
                      refreshToken={refreshToken}
                    />
                  ) : null}
                  {panel === 'storage' ? (
                    <R2WorkersPanel
                      account={current}
                      onUnauthorized={handleUnauthorized}
                      refreshToken={refreshToken}
                    />
                  ) : null}
                  {panel === 'abuse' ? (
                    <AbusePanel
                      account={current}
                      onUnauthorized={handleUnauthorized}
                      refreshToken={refreshToken}
                    />
                  ) : null}
                </div>
              ) : null}
            </main>
          )}
        </div>

        {/* 账户管理对话框。三个互斥，由 dialog 状态控制。 */}
        <AddAccountDialog
          open={dialog === 'add'}
          onClose={() => setDialog(null)}
          onSaved={handleAccountsChanged}
        />
        <EditAccountDialog
          open={dialog === 'edit'}
          account={dialogAccount}
          onClose={() => {
            setDialog(null)
            setDialogAccount(null)
          }}
          onSaved={handleAccountsChanged}
        />
        <DeleteAccountDialog
          open={dialog === 'delete'}
          account={dialogAccount}
          onClose={() => {
            setDialog(null)
            setDialogAccount(null)
          }}
          onDeleted={handleAccountsChanged}
        />
      </div>
    </TooltipProvider>
  )
}
